package authapi

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/theoneandonlyenx/arrgo/internal/auth"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

func TestSessionCookieSecureFollowsRequestScheme(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	users := auth.NewUserService(db.DB)
	if _, err := users.CreateUser("admin", "correct-horse"); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	New(users, auth.NewSessionService(db.DB)).RegisterRoutes(router)

	for _, tc := range []struct {
		name   string
		tls    bool
		header string
		want   bool
	}{
		{name: "plain http", want: false},
		{name: "direct tls", tls: true, want: true},
		{name: "proxy https", header: "https", want: true},
		{name: "proxy http", header: "http", want: false},
	} {
		for _, path := range []string{"/login", "/logout"} {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"username":"admin","password":"correct-horse"}`))
			if tc.tls {
				req.TLS = &tls.ConnectionState{}
			}
			if tc.header != "" {
				req.Header.Set("X-Forwarded-Proto", tc.header)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			cookies := rec.Result().Cookies()
			if len(cookies) != 1 || cookies[0].Name != auth.SessionCookieName {
				t.Fatalf("%s %s: cookies = %v", tc.name, path, cookies)
			}
			if cookies[0].Secure != tc.want {
				t.Errorf("%s %s: Secure = %v, want %v", tc.name, path, cookies[0].Secure, tc.want)
			}
		}
	}
}

type authFixture struct {
	t        *testing.T
	router   chi.Router
	users    *auth.UserService
	sessions *auth.SessionService
	pending  bool
}

func newAuthFixture(t *testing.T) *authFixture {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "auth.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &authFixture{t: t, router: chi.NewRouter(), users: auth.NewUserService(db.DB), sessions: auth.NewSessionService(db.DB)}
	h := New(f.users, f.sessions)
	h.SetupPending = func() bool { return f.pending }
	h.RegisterRoutes(f.router)
	return f
}

func (f *authFixture) do(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return rec
}

func (f *authFixture) check(cookie *http.Cookie) AuthCheckResponse {
	f.t.Helper()
	var out AuthCheckResponse
	if err := json.Unmarshal(f.do(http.MethodGet, "/check", "", cookie).Body.Bytes(), &out); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func sessionCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.SessionCookieName && c.Value != "" {
			return c
		}
	}
	t.Fatalf("no session cookie (status %d, body %s)", rec.Code, rec.Body.String())
	return nil
}

func TestSetupCreatesFirstAdminOnlyWhileNoUserExists(t *testing.T) {
	f := newAuthFixture(t)
	if got := f.check(nil); got.Authenticated || got.Setup != "admin" {
		t.Fatalf("fresh install check = %+v, want setup=admin", got)
	}
	if rec := f.do(http.MethodPost, "/setup", `{"username":"me","password":"short"}`, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("short password status %d", rec.Code)
	}

	rec := f.do(http.MethodPost, "/setup", `{"username":" me ","password":"long-enough"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("setup status %d: %s", rec.Code, rec.Body.String())
	}
	cookie := sessionCookie(t, rec)
	f.pending = true
	if got := f.check(cookie); !got.Authenticated || got.Username != "me" || got.Setup != "settings" {
		t.Fatalf("after setup check = %+v, want signed in as me with settings pending", got)
	}

	if rec := f.do(http.MethodPost, "/setup", `{"username":"intruder","password":"long-enough"}`, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("second setup status %d, want 403", rec.Code)
	}
	if _, err := f.users.GetUserByUsername("intruder"); !errors.Is(err, auth.ErrUserNotFound) {
		t.Fatalf("second setup created a user: %v", err)
	}
	if got := f.check(nil); got.Setup != "" {
		t.Fatalf("signed-out check after setup = %+v; must reveal nothing", got)
	}
}

func TestChangePasswordKeepsThisSessionAndSignsOutOthers(t *testing.T) {
	f := newAuthFixture(t)
	if _, err := f.users.CreateUser("admin", "old-password"); err != nil {
		t.Fatal(err)
	}
	login := func() *http.Cookie {
		return sessionCookie(t, f.do(http.MethodPost, "/login", `{"username":"admin","password":"old-password"}`, nil))
	}
	mine, other := login(), login()

	if rec := f.do(http.MethodPost, "/password", `{"currentPassword":"old-password","newPassword":"new-password"}`, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("signed-out change status %d, want 401", rec.Code)
	}
	if rec := f.do(http.MethodPost, "/password", `{"currentPassword":"wrong","newPassword":"new-password"}`, mine); rec.Code != http.StatusForbidden {
		t.Fatalf("wrong current password status %d, want 403", rec.Code)
	}
	if rec := f.do(http.MethodPost, "/password", `{"currentPassword":"old-password","newPassword":"short"}`, mine); rec.Code != http.StatusBadRequest {
		t.Fatalf("short new password status %d, want 400", rec.Code)
	}

	rec := f.do(http.MethodPost, "/password", `{"currentPassword":"old-password","newPassword":"new-password"}`, mine)
	if rec.Code != http.StatusOK {
		t.Fatalf("change status %d: %s", rec.Code, rec.Body.String())
	}
	if got := f.check(sessionCookie(t, rec)); !got.Authenticated {
		t.Fatal("this browser must stay signed in")
	}
	if got := f.check(other); got.Authenticated {
		t.Fatal("other sessions must be signed out")
	}
	if _, err := f.users.Authenticate("admin", "new-password"); err != nil {
		t.Fatalf("new password must work: %v", err)
	}
}

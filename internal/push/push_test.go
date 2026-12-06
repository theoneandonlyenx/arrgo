package push

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"

	"github.com/SherClockHolmes/webpush-go"
	"github.com/go-chi/chi/v5"
)

func newService(t *testing.T) *Service {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "push.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s, err := NewService(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestVAPIDKeysArePersisted(t *testing.T) {
	s := newService(t)
	again, err := NewService(s.db)
	if err != nil || again.publicKey != s.publicKey || s.publicKey == "" {
		t.Fatalf("keys changed across restarts: %v", err)
	}
}

func TestSendDeliversAndPrunesGoneSubscriptions(t *testing.T) {
	s := newService(t)
	s.endpointOK = func(string) bool { return true }
	var hits int
	gone := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if gone {
			w.WriteHeader(http.StatusGone)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	// A real browser key pair so the payload can be encrypted.
	_, pub, _ := webpush.GenerateVAPIDKeys()
	router := chi.NewRouter()
	router.Route("/push", s.RegisterRoutes)
	body := `{"endpoint":"` + srv.URL + `/x","keys":{"p256dh":"` + pub + `","auth":"c2VjcmV0c2VjcmV0c2Vj"}}`
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("POST", "/push/subscribe", strings.NewReader(body)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("subscribe: %d %s", rec.Code, rec.Body)
	}

	if n := s.Send(context.Background(), Message{Title: "t"}); n != 1 || hits != 1 {
		t.Fatalf("sent=%d hits=%d", n, hits)
	}
	gone = true
	if n := s.Send(context.Background(), Message{Title: "t"}); n != 0 {
		t.Fatalf("gone subscription counted as sent: %d", n)
	}
	var left int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM push_subscriptions`).Scan(&left)
	if left != 0 {
		t.Fatalf("gone subscription not pruned: %d left", left)
	}
}

func TestSubscribeRejectsNonHTTPSAndIncompleteKeys(t *testing.T) {
	s := newService(t)
	router := chi.NewRouter()
	router.Route("/push", s.RegisterRoutes)
	for _, body := range []string{
		`{"endpoint":"http://localhost/x","keys":{"p256dh":"a","auth":"b"}}`,
		`{"endpoint":"https://push.example/x","keys":{"p256dh":"","auth":"b"}}`,
		`nope`,
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", "/push/subscribe", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: got %d", body, rec.Code)
		}
	}
}

func TestSendSignsWithAValidSubscriberClaim(t *testing.T) {
	s := newService(t)
	s.endpointOK = func(string) bool { return true }
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	_, pub, _ := webpush.GenerateVAPIDKeys()
	router := chi.NewRouter()
	router.Route("/push", s.RegisterRoutes)
	body := `{"endpoint":"` + srv.URL + `/x","keys":{"p256dh":"` + pub + `","auth":"c2VjcmV0c2VjcmV0c2Vj"}}`
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/push/subscribe", strings.NewReader(body)))
	if n := s.Send(context.Background(), Message{Title: "t"}); n != 1 {
		t.Fatalf("sent=%d", n)
	}

	// Authorization: vapid t=<JWT>, k=<public key>
	token := strings.TrimPrefix(strings.SplitN(auth, ",", 2)[0], "vapid t=")
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("no JWT in Authorization header %q", auth)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims struct {
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		t.Fatal(err)
	}
	if claims.Sub != "https://github.com/theoneandonlyenx/arrgo" {
		t.Fatalf("sub claim = %q, want the project URL (Apple rejects malformed contacts)", claims.Sub)
	}
}

func TestSendFailureLogOmitsEndpoint(t *testing.T) {
	s := newService(t)
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	endpoint := srv.URL + "/capability-token"
	srv.Close()
	_, pub, _ := webpush.GenerateVAPIDKeys()
	if err := s.save(subscription{Endpoint: endpoint, Keys: struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	}{P256dh: pub, Auth: "c2VjcmV0c2VjcmV0c2Vj"}}); err != nil {
		t.Fatal(err)
	}

	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	if n := s.Send(context.Background(), Message{Title: "t"}); n != 0 {
		t.Fatalf("sent=%d to a closed endpoint", n)
	}
	if !strings.Contains(logged.String(), "push: send") || strings.Contains(logged.String(), "capability-token") {
		t.Fatalf("log = %q", logged.String())
	}
}

func TestRegisteredReportsWhetherTheServerKnowsAnEndpoint(t *testing.T) {
	s := newService(t)
	router := chi.NewRouter()
	router.Route("/push", s.RegisterRoutes)
	post := func(path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", path, strings.NewReader(body)))
		return rec
	}
	const endpoint = `{"endpoint":"https://push.example/device"}`

	if rec := post("/push/registered", endpoint); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"known":false`) {
		t.Fatalf("unknown endpoint: %d %s", rec.Code, rec.Body)
	}
	if rec := post("/push/subscribe", `{"endpoint":"https://push.example/device","keys":{"p256dh":"a","auth":"b"}}`); rec.Code != http.StatusNoContent {
		t.Fatalf("subscribe: %d", rec.Code)
	}
	if rec := post("/push/registered", endpoint); !strings.Contains(rec.Body.String(), `"known":true`) {
		t.Fatalf("known endpoint: %s", rec.Body)
	}
	if rec := post("/push/registered", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty endpoint: %d", rec.Code)
	}
}

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/apikeys"
	"github.com/theoneandonlyenx/arrgo/internal/auth"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/logger"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
)

type keyRouteGroup struct {
	name    string
	method  string
	path    string
	host    string
	allowed []apikeys.Scope
}

func TestAPIKeyScopesOnlyAllowedOnOwnRouteGroup(t *testing.T) {
	srv := setupTestServer()
	groups := []keyRouteGroup{
		{name: "radarr", method: http.MethodGet, path: "/api/v3/system/status", host: "radarr:8090", allowed: []apikeys.Scope{apikeys.ScopeRadarr}},
		{name: "sonarr", method: http.MethodGet, path: "/api/v3/system/status", host: "sonarr:8090", allowed: []apikeys.Scope{apikeys.ScopeSonarr}},
		{name: "push", method: http.MethodPost, path: "/api/v3/release/push", host: "radarr:8090", allowed: []apikeys.Scope{apikeys.ScopePush}},
		{name: "admin read", method: http.MethodGet, path: "/api/admin/version", allowed: []apikeys.Scope{apikeys.ScopeRead, apikeys.ScopeAdmin}},
		{name: "admin write", method: http.MethodPost, path: "/api/admin/settings/api-keys", allowed: []apikeys.Scope{apikeys.ScopeAdmin}},
	}
	scopes := apikeys.AllScopes
	for _, group := range groups {
		for _, scope := range scopes {
			name := fmt.Sprintf("%s-%s", group.name, scope)
			t.Run(name, func(t *testing.T) {
				token, _, err := srv.apiKeys.Create(context.Background(), name, []apikeys.Scope{scope})
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest(group.method, group.path, strings.NewReader(`{}`))
				req.Host = group.host
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Api-Key", token)
				rec := httptest.NewRecorder()
				srv.router.ServeHTTP(rec, req)

				allowed := false
				for _, want := range group.allowed {
					allowed = allowed || scope == want
				}
				if allowed {
					if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
						t.Fatalf("status = %d, want key allowed: %s", rec.Code, rec.Body.String())
					}
					return
				}
				if rec.Code != http.StatusForbidden {
					t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
				}
			})
		}
	}
}

func TestReadScopeDeniedSensitiveAdminRoutes(t *testing.T) {
	srv := setupTestServer()
	ctx := context.Background()
	readKey, _, err := srv.apiKeys.Create(ctx, "widget", []apikeys.Scope{apikeys.ScopeRead})
	if err != nil {
		t.Fatal(err)
	}
	adminKey, _, err := srv.apiKeys.Create(ctx, "admin", []apikeys.Scope{apikeys.ScopeAdmin})
	if err != nil {
		t.Fatal(err)
	}
	status := func(path, key string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Api-Key", key)
		rec := httptest.NewRecorder()
		srv.router.ServeHTTP(rec, req)
		return rec.Code
	}
	if !readScopeDenied("/API/ADMIN/BACKUPS/example.db/download") {
		t.Fatal("deny list is not case-insensitive")
	}
	for _, path := range []string{
		"/api/admin/backups/example.db/download",
		"/api/admin/settings/api-keys",
		"/api/admin/system/logs",
	} {
		if code := status(path, readKey); code != http.StatusForbidden {
			t.Fatalf("%s with read key: status = %d, want 403", path, code)
		}
		if code := status(path, adminKey); code == http.StatusUnauthorized || code == http.StatusForbidden {
			t.Fatalf("%s with admin key: status = %d, want allowed", path, code)
		}
	}

	// The logs route needs a real logger; the shared test server has none.
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	loggerSvc := logger.NewService(db.DB)
	logSrv := New(&config.Config{}, db, nil, nil, nil, nil, nil, settings.NewService(db.DB), nil, nil, nil, loggerSvc, nil, nil)
	logKey, _, err := logSrv.apiKeys.Create(ctx, "log-admin", []apikeys.Scope{apikeys.ScopeAdmin})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/admin/system/logs", nil)
	req.Header.Set("X-Api-Key", logKey)
	rec := httptest.NewRecorder()
	logSrv.router.ServeHTTP(rec, req)
	if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
		t.Fatalf("logs with admin key: status = %d, want allowed", rec.Code)
	}
}

func TestBootstrapAPIKeyCreatesOnlyOnce(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	settingsSvc := settings.NewService(db.DB)
	userSvc := auth.NewUserService(db.DB)
	sessionSvc := auth.NewSessionService(db.DB)
	user, err := userSvc.CreateUser("bootstrap", "password")
	if err != nil {
		t.Fatal(err)
	}
	session, err := sessionSvc.CreateSession(user)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(&config.Config{}, db, nil, nil, nil, nil, nil, settingsSvc, userSvc, sessionSvc, nil, nil, nil, nil)

	bootstrap := func(cookie bool) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/settings/api-keys/bootstrap", nil)
		if cookie {
			req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: session})
		}
		rec := httptest.NewRecorder()
		srv.router.ServeHTTP(rec, req)
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body
	}

	if code, _ := bootstrap(false); code != http.StatusUnauthorized {
		t.Fatalf("anonymous bootstrap status = %d, want 401", code)
	}
	code, first := bootstrap(true)
	if code != http.StatusOK || first["created"] != true {
		t.Fatalf("first bootstrap = %d %v, want created", code, first)
	}
	token, _ := first["apiKey"].(string)
	if token == "" {
		t.Fatalf("first bootstrap returned no key: %v", first)
	}
	code, second := bootstrap(true)
	if code != http.StatusOK || second["created"] != false || second["apiKey"] != nil {
		t.Fatalf("second bootstrap = %d %v, want no key", code, second)
	}
	var active int
	if err := db.QueryRow(`SELECT COUNT(*) FROM api_keys WHERE revoked_at IS NULL`).Scan(&active); err != nil {
		t.Fatal(err)
	}
	if active != 1 {
		t.Fatalf("active keys = %d, want 1", active)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v3/system/status", nil)
	req.Host = "radarr:8090"
	req.Header.Set("X-Api-Key", token)
	rec := httptest.NewRecorder()
	srv.router.ServeHTTP(rec, req)
	if rec.Code == http.StatusUnauthorized {
		t.Fatalf("bootstrap key was revoked: %d", rec.Code)
	}
}

func TestAPIKeyLookupOrder(t *testing.T) {
	srv := setupTestServer()
	ctx := context.Background()
	radarrKey, _, err := srv.apiKeys.Create(ctx, "radarr", []apikeys.Scope{apikeys.ScopeRadarr})
	if err != nil {
		t.Fatal(err)
	}
	sonarrKey, _, err := srv.apiKeys.Create(ctx, "sonarr", []apikeys.Scope{apikeys.ScopeSonarr})
	if err != nil {
		t.Fatal(err)
	}
	status := func(header, query, bearer string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/v3/system/status", nil)
		req.Host = "radarr:8090"
		if header != "" {
			req.Header.Set("X-Api-Key", header)
		}
		if query != "" {
			q := req.URL.Query()
			q.Set("apikey", query)
			req.URL.RawQuery = q.Encode()
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		srv.router.ServeHTTP(rec, req)
		return rec.Code
	}

	if code := status(radarrKey, sonarrKey, ""); code != http.StatusOK {
		t.Fatalf("header over query: status = %d, want the radarr key to win", code)
	}
	if code := status("", radarrKey, sonarrKey); code != http.StatusOK {
		t.Fatalf("query over bearer: status = %d, want the radarr key to win", code)
	}
	if code := status("", "", radarrKey); code != http.StatusOK {
		t.Fatalf("bearer only: status = %d, want 200", code)
	}
	if code := status("wrong", radarrKey, ""); code != http.StatusUnauthorized {
		t.Fatalf("wrong header fell through to query: status = %d, want 401", code)
	}
	if code := status("", "wrong", radarrKey); code != http.StatusUnauthorized {
		t.Fatalf("wrong query fell through to bearer: status = %d, want 401", code)
	}
	if code := status("", "", "wrong"); code != http.StatusUnauthorized {
		t.Fatalf("wrong bearer: status = %d, want 401", code)
	}
}

func TestRevokedAPIKeyFailsOnNextRequest(t *testing.T) {
	srv := setupTestServer()
	ctx := context.Background()
	token, key, err := srv.apiKeys.Create(ctx, "temporary", []apikeys.Scope{apikeys.ScopeRadarr})
	if err != nil {
		t.Fatal(err)
	}
	request := func() int {
		req := httptest.NewRequest(http.MethodGet, "/api/v3/system/status", nil)
		req.Host = "radarr:8090"
		req.Header.Set("X-Api-Key", token)
		rec := httptest.NewRecorder()
		srv.router.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := request(); code == http.StatusUnauthorized {
		t.Fatalf("key rejected before revoke: %d", code)
	}
	if err := srv.apiKeys.Revoke(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	if code := request(); code != http.StatusUnauthorized {
		t.Fatalf("revoked key status = %d, want 401", code)
	}
}

func TestLegacyKeyMigrationAcrossServerBuilds(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	settingsSvc := settings.NewService(db.DB)
	const legacy = "legacy-seerr-key"
	if err := settingsSvc.Set(settings.KeyAPIKey, legacy); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Media: config.MediaConfig{MoviesPath: "/media/movies", ShowsPath: "/media/tv"}}
	userSvc := auth.NewUserService(db.DB)
	sessionSvc := auth.NewSessionService(db.DB)
	build := func() *Server {
		return New(cfg, db, nil, nil, nil, nil, nil, settingsSvc, userSvc, sessionSvc, nil, nil, nil, nil)
	}
	status := func(srv *Server, path, host string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = host
		req.Header.Set("X-Api-Key", legacy)
		rec := httptest.NewRecorder()
		srv.router.ServeHTTP(rec, req)
		return rec.Code
	}
	keyCount := func() int {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM api_keys`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	srv := build()
	for _, target := range []struct{ path, host string }{
		{"/api/v3/system/status", "radarr:8090"},
		{"/api/v3/system/status", "sonarr:8090"},
	} {
		if code := status(srv, target.path, target.host); code == http.StatusUnauthorized {
			t.Fatalf("%s rejected the migrated key: %d", target.host, code)
		}
	}
	keys, err := srv.apiKeys.List(context.Background())
	if err != nil || len(keys) != 1 {
		t.Fatalf("keys = %+v, %v; want one Seerr key", keys, err)
	}
	if keys[0].Name != apikeys.LegacyName || !keys[0].Has(apikeys.ScopeRadarr) || !keys[0].Has(apikeys.ScopeSonarr) || !keys[0].Has(apikeys.ScopePush) {
		t.Fatalf("migrated key = %+v", keys[0])
	}

	// A second process start must not create another key.
	build()
	if n := keyCount(); n != 1 {
		t.Fatalf("second start created %d keys, want 1", n)
	}

	if err := srv.apiKeys.Revoke(context.Background(), keys[0].ID); err != nil {
		t.Fatal(err)
	}
	srv = build()
	if n := keyCount(); n != 1 {
		t.Fatalf("revoked Seerr key came back: %d keys", n)
	}
	if code := status(srv, "/api/v3/system/status", "radarr:8090"); code != http.StatusUnauthorized {
		t.Fatalf("revoked legacy key status = %d, want 401", code)
	}
}

func TestAPIKeyEndpointsNeverReturnStoredSecrets(t *testing.T) {
	srv := setupTestServer()
	ctx := context.Background()
	token, _, err := srv.apiKeys.Create(ctx, "Homepage", []apikeys.Scope{apikeys.ScopeRead})
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/api/admin/settings/api-keys", "/api/admin/settings/api-key"} {
		req := srv.makeAuthenticatedRequest(http.MethodGet, path)
		rec := httptest.NewRecorder()
		srv.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d: %s", path, rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if strings.Contains(body, token) || strings.Contains(body, "key_hash") {
			t.Fatalf("%s leaked a stored secret: %s", path, body)
		}
		if !strings.Contains(body, `"name":"Homepage"`) || !strings.Contains(body, `"read"`) {
			t.Fatalf("%s missing key metadata: %s", path, body)
		}
	}
}

func TestAdminAPIKeyCreateAndRevokeLifecycle(t *testing.T) {
	srv := setupTestServer()
	create := srv.makeAuthenticatedRequest(http.MethodPost, "/api/admin/settings/api-keys")
	create.Body = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"autobrr","scopes":["push"]}`)).Body
	rec := httptest.NewRecorder()
	srv.router.ServeHTTP(rec, create)
	if rec.Code != http.StatusOK {
		t.Fatalf("create status = %d: %s", rec.Code, rec.Body.String())
	}
	var created struct {
		APIKey string      `json:"apiKey"`
		Key    apikeys.Key `json:"key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.APIKey == "" || created.Key.ID == 0 || len(created.Key.Scopes) != 1 || created.Key.Scopes[0] != apikeys.ScopePush {
		t.Fatalf("created = %+v", created)
	}

	push := func() int {
		req := httptest.NewRequest(http.MethodPost, "/api/v3/release/push", strings.NewReader(`{}`))
		req.Host = "radarr:8090"
		req.Header.Set("X-Api-Key", created.APIKey)
		rec := httptest.NewRecorder()
		srv.router.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := push(); code == http.StatusUnauthorized || code == http.StatusForbidden {
		t.Fatalf("new push key rejected: %d", code)
	}

	revoke := srv.makeAuthenticatedRequest(http.MethodPost, fmt.Sprintf("/api/admin/settings/api-keys/%d/revoke", created.Key.ID))
	rec = httptest.NewRecorder()
	srv.router.ServeHTTP(rec, revoke)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revoke status = %d: %s", rec.Code, rec.Body.String())
	}
	if code := push(); code != http.StatusUnauthorized {
		t.Fatalf("revoked push key status = %d, want 401", code)
	}
}

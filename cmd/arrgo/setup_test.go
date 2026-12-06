package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/api/admin"
	"github.com/theoneandonlyenx/arrgo/internal/auth"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/events"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/library"
	"github.com/theoneandonlyenx/arrgo/internal/server"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

func clearArrgoEnv(t *testing.T) {
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "ARRGO__") {
			t.Setenv(name, "")
		}
	}
}

// TestZeroConfigBootReachesSetupAndAppliesSettingsLive follows main's wiring
// from no config file and no ARRGO__* variables through the setup flow.
func TestZeroConfigBootReachesSetupAndAppliesSettingsLive(t *testing.T) {
	clearArrgoEnv(t)
	t.Chdir(t.TempDir())
	cfg, err := config.Load("config.yaml")
	if err != nil {
		t.Fatalf("zero-config load: %v", err)
	}
	db, err := database.New(cfg.Database)
	if err != nil {
		t.Fatalf("default database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	settingsSvc := settings.NewService(db.DB)
	tmdbKey, err := seedSettings(settingsSvc, cfg)
	if err != nil || tmdbKey != "" || cfg.MediaPaths().MoviesPath != "" {
		t.Fatalf("seed from zero config = %q, %+v, %v", tmdbKey, cfg.MediaPaths(), err)
	}
	qbt := downloader.NewSwitchable()
	if err := admin.ConnectDownloader(fulfillment.NewRepository(db.DB), qbt); err != nil || qbt.Configured() {
		t.Fatalf("qBittorrent without a connection: configured=%v err=%v", qbt.Configured(), err)
	}
	tmdbServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("api_key") != "tmdb-good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(tmdbServer.Close)
	tmdbClient := tmdb.NewClient(tmdbKey)
	tmdbClient.SetBaseURL(tmdbServer.URL)
	librarySvc, err := library.New(db, cfg.MediaPaths().MoviesPath, nil, time.Hour, false, fulfillment.RealClock{})
	if err != nil {
		t.Fatalf("library without a movies folder: %v", err)
	}
	settingsSvc.OnChange(applySettingChanges(cfg, tmdbClient, librarySvc))

	users := auth.NewUserService(db.DB)
	srv := server.New(cfg, db, nil, qbt, nil, nil, tmdbClient, settingsSvc, users, auth.NewSessionService(db.DB), events.NewManager(), nil, nil, nil)
	call := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}
	check := func(cookie *http.Cookie) (out struct {
		Authenticated bool   `json:"authenticated"`
		Setup         string `json:"setup"`
	}) {
		t.Helper()
		if err := json.Unmarshal(call(http.MethodGet, "/api/auth/check", "", cookie).Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	if got := check(nil); got.Setup != "admin" {
		t.Fatalf("fresh install check = %+v, want setup=admin", got)
	}
	// Without an account, only admin creation is open; every settings step needs the session.
	for _, path := range []string{"/api/admin/settings/tmdb", "/api/admin/settings/media", "/api/admin/qbittorrent", "/api/admin/settings/api-key"} {
		if rec := call(http.MethodGet, path, "", nil); rec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s before setup = %d, want 401", path, rec.Code)
		}
	}
	if rec := call(http.MethodPut, "/api/admin/settings/tmdb", `{"apiKey":"tmdb-good"}`, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous TMDb write = %d, want 401", rec.Code)
	}

	rec := call(http.MethodPost, "/api/auth/setup", `{"username":"admin","password":"correct-horse"}`, nil)
	var cookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.SessionCookieName {
			cookie = c
		}
	}
	if rec.Code != http.StatusOK || cookie == nil {
		t.Fatalf("admin setup = %d %s", rec.Code, rec.Body.String())
	}
	if got := check(cookie); !got.Authenticated || got.Setup != "settings" {
		t.Fatalf("after admin step = %+v, want settings pending", got)
	}

	media := t.TempDir()
	movies, shows := filepath.Join(media, "movies"), filepath.Join(media, "tv")
	if rec := call(http.MethodPut, "/api/admin/settings/media", `{"moviesPath":"`+movies+`","showsPath":"`+shows+`"}`, cookie); rec.Code != http.StatusOK {
		t.Fatalf("media step = %d %s", rec.Code, rec.Body.String())
	}
	if got := cfg.MediaPaths(); got.MoviesPath != movies || got.ShowsPath != shows {
		t.Fatalf("media folders not applied live: %+v", got)
	}
	if scan, err := librarySvc.Scan(t.Context()); err != nil || scan.RootPath != movies {
		t.Fatalf("library still scans the old folder: %+v, %v", scan, err)
	}

	if rec := call(http.MethodPut, "/api/admin/settings/tmdb", `{"apiKey":"tmdb-good"}`, cookie); rec.Code != http.StatusOK {
		t.Fatalf("TMDb step = %d %s", rec.Code, rec.Body.String())
	}
	if !tmdbClient.HasAPIKey() {
		t.Fatal("TMDb key not applied to the running client")
	}
	if got := check(cookie); got.Setup != "settings" {
		t.Fatalf("before the person finishes = %+v; a reload must not skip the optional steps", got)
	}
	if rec := call(http.MethodPost, "/api/admin/settings/setup-complete", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous finish = %d, want 401", rec.Code)
	}
	if rec := call(http.MethodPost, "/api/admin/settings/setup-complete", "", cookie); rec.Code != http.StatusNoContent {
		t.Fatalf("finish = %d %s", rec.Code, rec.Body.String())
	}
	if got := check(cookie); got.Setup != "" {
		t.Fatalf("after finishing = %+v, want setup done", got)
	}

	// A restart reads the database, and config no longer overrides it.
	cfg.TMDB.APIKey, cfg.Media = "from-env", config.MediaConfig{MoviesPath: "/env/movies", ShowsPath: "/env/tv"}
	if key, err := seedSettings(settingsSvc, cfg); err != nil || key != "tmdb-good" || cfg.MediaPaths().MoviesPath != movies {
		t.Fatalf("restart seed = %q, %+v, %v; the database must win", key, cfg.MediaPaths(), err)
	}
}

func TestWorkingInstallSkipsSetupButPartialOneDoesNot(t *testing.T) {
	db := newTestDB(t)
	settingsSvc := settings.NewService(db.DB)
	cfg := &config.Config{}
	cfg.SetMediaPaths(config.MediaConfig{MoviesPath: "/media/movies", ShowsPath: "/media/tv"})

	if err := skipSetupForWorkingInstall(settingsSvc, cfg, ""); err != nil {
		t.Fatal(err)
	}
	if done, _ := settingsSvc.Get(settings.KeySetupCompleted); done != "" {
		t.Fatal("an install without a TMDb key must still see setup")
	}
	if err := skipSetupForWorkingInstall(settingsSvc, cfg, "tmdb-key"); err != nil {
		t.Fatal(err)
	}
	if done, _ := settingsSvc.Get(settings.KeySetupCompleted); done == "" {
		t.Fatal("an already working install must skip setup")
	}
}

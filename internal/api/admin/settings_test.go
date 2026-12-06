package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

type memorySettings map[string]string

func (m memorySettings) GetAPIKey() (string, error)        { return m[settings.KeyAPIKey], nil }
func (m memorySettings) RegenerateAPIKey() (string, error) { return m[settings.KeyAPIKey], nil }
func (m memorySettings) Get(key string) (string, error)    { return m[key], nil }
func (m memorySettings) Set(key, value string) error       { m[key] = value; return nil }

func settingsRouter(store memorySettings, client *tmdb.Client, cfg *config.Config) http.Handler {
	h := New(nil, nil, store, nil, client, nil, nil, nil, cfg, nil, nil)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	return r
}

func sendJSON(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, bytes.NewReader(raw)))
	return rec
}

func TestUpdateMediaSettingsCreatesFoldersAndSaves(t *testing.T) {
	store := memorySettings{}
	root := t.TempDir()
	h := settingsRouter(store, nil, &config.Config{})
	movies, shows := filepath.Join(root, "movies"), filepath.Join(root, "tv")

	for _, bad := range []map[string]string{
		{"moviesPath": "relative/movies", "showsPath": shows},
		{"moviesPath": movies, "showsPath": ""},
		{"moviesPath": movies, "showsPath": movies + "/"},
	} {
		if rec := sendJSON(t, h, http.MethodPut, "/settings/media", bad); rec.Code != http.StatusBadRequest {
			t.Fatalf("%v: status %d, want 400", bad, rec.Code)
		}
	}
	if len(store) != 0 {
		t.Fatalf("rejected folders were saved: %v", store)
	}

	rec := sendJSON(t, h, http.MethodPut, "/settings/media", map[string]string{"moviesPath": movies + "/", "showsPath": shows})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if store[settings.KeyMoviesPath] != movies || store[settings.KeyShowsPath] != shows {
		t.Fatalf("saved %v", store)
	}
	for _, dir := range []string{movies, shows} {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Fatalf("folder %s was not created: %v", dir, err)
		}
	}
}

func TestUpdateTMDBSettingsSavesOnlyAcceptedKeys(t *testing.T) {
	tmdbServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("api_key") != "good-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(tmdbServer.Close)
	client := tmdb.NewClient("")
	client.SetBaseURL(tmdbServer.URL)
	store := memorySettings{}
	h := settingsRouter(store, client, &config.Config{})

	if rec := sendJSON(t, h, http.MethodPut, "/settings/tmdb", map[string]string{"apiKey": "wrong"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("rejected key status %d", rec.Code)
	}
	if rec := sendJSON(t, h, http.MethodGet, "/settings/tmdb", nil); !bytes.Contains(rec.Body.Bytes(), []byte(`"configured":false`)) {
		t.Fatalf("a rejected key must not be saved: %s", rec.Body.String())
	}
	if rec := sendJSON(t, h, http.MethodPut, "/settings/tmdb", map[string]string{"apiKey": " good-key "}); rec.Code != http.StatusOK {
		t.Fatalf("accepted key status %d: %s", rec.Code, rec.Body.String())
	}
	if store[settings.KeyTMDBAPIKey] != "good-key" {
		t.Fatalf("saved %v", store)
	}
	if rec := sendJSON(t, h, http.MethodGet, "/settings/tmdb", nil); bytes.Contains(rec.Body.Bytes(), []byte("good-key")) {
		t.Fatalf("the key must never be returned: %s", rec.Body.String())
	}
}

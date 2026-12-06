package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/events"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/server"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
)

func TestPublicAPIKeyIntegration(t *testing.T) {
	configContent := `
server:
  port: 8090
  host: "localhost"
database:
  path: ":memory:"
tmdb:
  api_key: "test-tmdb-key"
qbittorrent:
  url: "http://localhost:8080"
  api_key: "test-qbittorrent-api-key"
media:
  movies_path: "/media/movies"
  shows_path: "/media/tv"
quality:
  preferred: ["1080p"]
indexers:
  bitsearch:
    enabled: true
  torrentdownload:
    enabled: true
  eztv:
    enabled: true
`

	tmpfile, err := os.CreateTemp("", "radarr-api-test-*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmpfile.Name())

	if _, err := tmpfile.Write([]byte(configContent)); err != nil {
		t.Fatal(err)
	}
	if err := tmpfile.Close(); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.Load(tmpfile.Name())
	if err != nil {
		t.Fatalf("Failed to load config: %v", err)
	}

	db := newTestDatabase(t, cfg.Database)
	defer db.Close()

	qualityRepo := quality.NewRepository(db)
	qualitySvc := quality.NewService(qualityRepo)
	eventMgr := events.NewManager()
	movieSvc := movies.NewService(db, cfg, nil, nil, qualitySvc, eventMgr, nil, nil)
	settingsSvc := settings.NewService(db.DB)

	settingsSvc.Set("api_key", "seerr-secret-key-12345")

	userSvc, sessionSvc := NewMockAuthServices(db.DB)

	srv := server.New(cfg, db, nil, nil, movieSvc, qualitySvc, nil, settingsSvc, userSvc, sessionSvc, eventMgr, nil, nil, nil)

	t.Run("Request without API key should be rejected", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/api/v3/system/status", nil)
		rec := httptest.NewRecorder()

		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Errorf("Expected status 401, got %d", rec.Code)
		}

		var response map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err == nil {
			if response["error"] != "Unauthorized - API key required" {
				t.Errorf("Expected error message 'Unauthorized', got '%s'", response["error"])
			}
		}
	})

	t.Run("Request with wrong API key should be rejected", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/api/v3/system/status", nil)
		req.Header.Set("X-Api-Key", "wrong-api-key")
		rec := httptest.NewRecorder()

		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Errorf("Expected status 401, got %d", rec.Code)
		}
	})

	t.Run("Request with correct API key in header should succeed", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/api/v3/system/status", nil)
		req.Header.Set("X-Api-Key", "seerr-secret-key-12345")
		rec := httptest.NewRecorder()

		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("Expected status 200, got %d: %s", rec.Code, rec.Body.String())
		}

		var status map[string]interface{}
		if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
			t.Fatalf("Failed to parse response: %v", err)
		}

		if _, ok := status["version"]; !ok {
			t.Error("Expected 'version' field in response")
		}
	})

	t.Run("Request with correct API key in query param should succeed", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/api/v3/system/status?apikey=seerr-secret-key-12345", nil)
		rec := httptest.NewRecorder()

		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("Expected status 200, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("Quality profiles endpoint should respect API key", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/api/v3/qualityProfile", nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Errorf("Expected status 401 without API key, got %d", rec.Code)
		}

		req = httptest.NewRequest("GET", "/api/v3/qualityProfile", nil)
		req.Header.Set("X-Api-Key", "seerr-secret-key-12345")
		rec = httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("Expected status 200 with API key, got %d", rec.Code)
		}
	})

	t.Run("Root folders endpoint should respect API key", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/api/v3/rootFolder", nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Errorf("Expected status 401 without API key, got %d", rec.Code)
		}

		req = httptest.NewRequest("GET", "/api/v3/rootFolder", nil)
		req.Header.Set("X-Api-Key", "seerr-secret-key-12345")
		rec = httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("Expected status 200 with API key, got %d", rec.Code)
		}

		var folders []map[string]interface{}
		if err := json.Unmarshal(rec.Body.Bytes(), &folders); err != nil {
			t.Fatalf("Failed to parse response: %v", err)
		}

		if len(folders) == 0 {
			t.Error("Expected at least one root folder")
		}
	})
}

// The public API rejects keyless requests even when no API key has been set.
func TestPublicAPIRequiresKeyWhenUnset(t *testing.T) {
	configContent := `
server:
  port: 8090
  host: "localhost"
database:
  path: ":memory:"
tmdb:
  api_key: "test-tmdb-key"
qbittorrent:
  url: "http://localhost:8080"
  api_key: "test-qbittorrent-api-key"
media:
  movies_path: "/media/movies"
  shows_path: "/media/tv"
quality:
  preferred: ["1080p"]
indexers:
  bitsearch:
    enabled: true
  torrentdownload:
    enabled: true
  eztv:
    enabled: true
`

	tmpfile, err := os.CreateTemp("", "radarr-api-test-*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmpfile.Name())

	if _, err := tmpfile.Write([]byte(configContent)); err != nil {
		t.Fatal(err)
	}
	if err := tmpfile.Close(); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.Load(tmpfile.Name())
	if err != nil {
		t.Fatalf("Failed to load config: %v", err)
	}

	db := newTestDatabase(t, cfg.Database)
	defer db.Close()

	qualityRepo := quality.NewRepository(db)
	qualitySvc := quality.NewService(qualityRepo)
	eventMgr2 := events.NewManager()
	movieSvc := movies.NewService(db, cfg, nil, nil, qualitySvc, eventMgr2, nil, nil)
	settingsSvc := settings.NewService(db.DB)

	userSvc, sessionSvc := NewMockAuthServices(db.DB)

	srv := server.New(cfg, db, nil, nil, movieSvc, qualitySvc, nil, settingsSvc, userSvc, sessionSvc, eventMgr2, nil, nil, nil)

	t.Run("Request without API key is rejected when no API key is set", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/api/v3/system/status", nil)
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, req)

		if rr.Code != http.StatusUnauthorized {
			t.Errorf("Expected status 401 when no API key provided, got %d", rr.Code)
		}
	})
}

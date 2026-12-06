package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
)

func TestServerRoutes(t *testing.T) {
	cfg := &config.Config{
		Server: config.ServerConfig{
			Port: 8080,
			Host: "localhost",
		},
	}
	mockSettings := NewMockSettingsService()
	mockUser, mockSession := NewMockAuthServices()
	srv := New(cfg, nil, nil, nil, nil, nil, nil, mockSettings, mockUser, mockSession, nil, nil, nil, nil)

	t.Run("GET /health", func(t *testing.T) {
		req, err := http.NewRequest("GET", "/health", nil)
		if err != nil {
			t.Fatal(err)
		}

		rr := httptest.NewRecorder()
		srv.router.ServeHTTP(rr, req)

		if status := rr.Code; status != http.StatusOK {
			t.Errorf("handler returned wrong status code: got %v want %v", status, http.StatusOK)
		}

		var response map[string]string
		err = json.Unmarshal(rr.Body.Bytes(), &response)
		if err != nil {
			t.Fatalf("could not unmarshal response: %v", err)
		}

		if response["status"] != "ok" {
			t.Errorf("handler returned unexpected body: got %v want %v", response["status"], "ok")
		}
	})

	t.Run("GET /api/admin/version - protected route", func(t *testing.T) {
		req, err := http.NewRequest("GET", "/api/admin/version", nil)
		if err != nil {
			t.Fatal(err)
		}

		rr := httptest.NewRecorder()
		srv.router.ServeHTTP(rr, req)

		if status := rr.Code; status != http.StatusUnauthorized {
			t.Errorf("handler returned wrong status code: got %v want %v", status, http.StatusUnauthorized)
		}
	})

	t.Run("GET / (index.html)", func(t *testing.T) {
		req, err := http.NewRequest("GET", "/", nil)
		if err != nil {
			t.Fatal(err)
		}

		rr := httptest.NewRecorder()
		srv.router.ServeHTTP(rr, req)

		if status := rr.Code; status != http.StatusOK {
			t.Errorf("handler returned wrong status code: got %v want %v", status, http.StatusOK)
		}

		expected := "<arrgo-app>"
		if !strings.Contains(rr.Body.String(), expected) {
			t.Errorf("handler returned unexpected body: got %v want substring %v", rr.Body.String(), expected)
		}
	})
}

func TestServerServesHomeScreenIconsAtTheRoot(t *testing.T) {
	mockUser, mockSession := NewMockAuthServices()
	srv := New(&config.Config{}, nil, nil, nil, nil, nil, nil, NewMockSettingsService(), mockUser, mockSession, nil, nil, nil, nil)
	for path, want := range map[string]string{
		"/apple-touch-icon.png":             "image/png",
		"/apple-touch-icon-precomposed.png": "image/png",
		"/favicon.ico":                      "image/png",
		"/static/manifest.webmanifest":      "application/manifest+json",
	} {
		rr := httptest.NewRecorder()
		srv.router.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code != http.StatusOK || !strings.HasPrefix(rr.Header().Get("Content-Type"), want) {
			t.Errorf("%s: got %d %q, want 200 %s", path, rr.Code, rr.Header().Get("Content-Type"), want)
		}
	}
	rr := httptest.NewRecorder()
	srv.router.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/", nil))
	if rr.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("index.html Cache-Control = %q, want no-cache", rr.Header().Get("Cache-Control"))
	}
}

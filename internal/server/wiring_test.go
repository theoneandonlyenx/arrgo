package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/library"
	"github.com/theoneandonlyenx/arrgo/internal/wanted"
)

type fakeWanted struct{}

func (fakeWanted) Cutoff(wanted.Kind) ([]wanted.Record, error) { return nil, nil }
func (fakeWanted) SearchAll(wanted.Kind) (int, error)          { return 0, nil }
func (fakeWanted) Search(context.Context, int64) (bool, error) { return false, nil }

func TestAdminCutoffListUsesWantedSetAfterNew(t *testing.T) {
	srv := setupTestServer()
	srv.SetWanted(fakeWanted{}) // main.go wires it after New builds the routes
	rr := httptest.NewRecorder()
	srv.router.ServeHTTP(rr, srv.makeAuthenticatedRequest(http.MethodGet, "/api/admin/wanted/cutoff?kind=all"))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rr.Code, rr.Body)
	}
}

type fakeLibrary struct{}

func (fakeLibrary) Health() (*library.Health, error) { return &library.Health{}, nil }
func (fakeLibrary) Observations(int64) ([]*library.Observation, error) {
	return nil, nil
}
func (fakeLibrary) Scan(context.Context) (*library.Scan, error) { return &library.Scan{}, nil }
func (fakeLibrary) Adopt(int64, string) (*library.Observation, error) {
	return &library.Observation{}, nil
}

func TestAdminLibraryUsesLibrarySetAfterNew(t *testing.T) {
	srv := setupTestServer()
	srv.SetLibrary(fakeLibrary{}) // main.go wires the library after New builds the routes
	rr := httptest.NewRecorder()
	srv.router.ServeHTTP(rr, srv.makeAuthenticatedRequest(http.MethodGet, "/api/admin/library/health"))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rr.Code, rr.Body)
	}
}

func TestRegeneratedAPIKeyAppliesWithoutRestart(t *testing.T) {
	srv := setupTestServer()
	oldKey := "test-api-key-1234567890abcdef"
	status := func(host, key string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/v3/system/status", nil)
		req.Host = host
		req.Header.Set("X-Api-Key", key)
		rr := httptest.NewRecorder()
		srv.router.ServeHTTP(rr, req)
		return rr.Code
	}
	for _, host := range []string{"radarr", "sonarr"} {
		if code := status(host, oldKey); code == http.StatusUnauthorized {
			t.Fatalf("%s: current key rejected", host)
		}
	}

	req := srv.makeAuthenticatedRequest(http.MethodPost, "/api/admin/settings/api-key/regenerate")
	rr := httptest.NewRecorder()
	srv.router.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("regenerate status = %d: %s", rr.Code, rr.Body.String())
	}
	var body struct {
		APIKey string `json:"apiKey"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || body.APIKey == "" {
		t.Fatalf("regenerate body = %s, err = %v", rr.Body.String(), err)
	}

	for _, host := range []string{"radarr", "sonarr"} {
		if code := status(host, oldKey); code != http.StatusUnauthorized {
			t.Fatalf("%s: old key status = %d, want 401", host, code)
		}
		if code := status(host, body.APIKey); code == http.StatusUnauthorized {
			t.Fatalf("%s: new key rejected", host)
		}
	}
}

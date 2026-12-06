package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"

	"github.com/go-chi/chi/v5"
)

type fakeSeerrSource struct {
	config    *fulfillment.SeerrIntegrationRuntimeConfig
	health    *fulfillment.SeerrIntegrationHealth
	err       error
	updateErr error
}

func (f *fakeSeerrSource) GetSeerrIntegration() (*fulfillment.SeerrIntegration, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.config == nil {
		return nil, fulfillment.ErrNotFound
	}
	return &f.config.SeerrIntegration, nil
}

func (f *fakeSeerrSource) UpdateSeerrIntegration(fulfillment.SeerrIntegrationInput, int, time.Time) (*fulfillment.SeerrIntegration, error) {
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	if f.config == nil {
		return nil, fulfillment.ErrNotFound
	}
	return &f.config.SeerrIntegration, nil
}

func (f *fakeSeerrSource) SeerrIntegrationCredentials() (string, string, bool, error) {
	if f.config == nil {
		return "", "", false, fulfillment.ErrNotFound
	}
	return f.config.BaseURL, f.config.APIKey, f.config.Enabled, nil
}

func (f *fakeSeerrSource) SeerrIntegrationRuntimeConfig() (*fulfillment.SeerrIntegrationRuntimeConfig, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.config == nil {
		return nil, fulfillment.ErrNotFound
	}
	return f.config, nil
}

func (f *fakeSeerrSource) RecordSeerrHealth(fulfillment.SeerrIntegrationHealth) error { return nil }

func (f *fakeSeerrSource) GetSeerrIntegrationHealth() (*fulfillment.SeerrIntegrationHealth, error) {
	if f.health == nil {
		return nil, fulfillment.ErrNotFound
	}
	return f.health, nil
}

func (f *fakeSeerrSource) ListSeerrIntegrationDiagnostics(int) ([]fulfillment.SeerrIntegrationDiagnostic, error) {
	return nil, nil
}

func (f *fakeSeerrSource) ListSeerrIntegrationEvents(int) ([]fulfillment.SeerrIntegrationDiagnostic, error) {
	return nil, nil
}

func (f *fakeSeerrSource) AcquireSeerrIntegrationGate(time.Time, time.Duration) error { return nil }

func (f *fakeSeerrSource) ApplySeerrRetryAfter(time.Time, time.Duration) error { return nil }

func seerrTestServer(t *testing.T, gotKey *string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/status", func(w http.ResponseWriter, r *http.Request) {
		*gotKey = r.Header.Get("X-Api-Key")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"version":"3.0.0"}`))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func seerrHandler(source SeerrIntegrationSource) http.Handler {
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetSeerrIntegration(source)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	return r
}

func postJSON(t *testing.T, handler http.Handler, path string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body == nil {
		req = httptest.NewRequest(http.MethodPost, path, nil)
	} else {
		req = httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestAdminTestSeerrDraft(t *testing.T) {
	var gotKey string
	server := seerrTestServer(t, &gotKey)
	handler := seerrHandler(&fakeSeerrSource{})

	draft := map[string]any{
		"baseUrl": server.URL, "apiKey": "draft-token",
		"timeoutSeconds": 15, "minimumVersionMajor": 3, "rateLimitSeconds": 1,
	}
	body, _ := json.Marshal(draft)
	rec := postJSON(t, handler, "/seerr/test", body)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if gotKey != "draft-token" {
		t.Errorf("server saw X-Api-Key %q, want %q", gotKey, "draft-token")
	}
	var health fulfillment.SeerrIntegrationHealth
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if health.State != "healthy" || health.Version != "3.0.0" {
		t.Errorf("unexpected health: %+v", health)
	}
}

func TestAdminTestSeerrDraftRejectsInvalidURL(t *testing.T) {
	handler := seerrHandler(&fakeSeerrSource{})
	draft := map[string]any{
		"baseUrl": "not a url", "apiKey": "tok",
		"timeoutSeconds": 15, "minimumVersionMajor": 3, "rateLimitSeconds": 1,
	}
	body, _ := json.Marshal(draft)
	rec := postJSON(t, handler, "/seerr/test", body)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestAdminTestSeerrDraftRequiresURL(t *testing.T) {
	handler := seerrHandler(&fakeSeerrSource{})
	draft := map[string]any{
		"apiKey":         "tok",
		"timeoutSeconds": 15, "minimumVersionMajor": 3, "rateLimitSeconds": 1,
	}
	body, _ := json.Marshal(draft)
	rec := postJSON(t, handler, "/seerr/test", body)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 (body: %s)", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "Seerr URL is required\n" {
		t.Errorf("unexpected body: %q", rec.Body.String())
	}
}

func TestAdminTestSeerrDraftBlankKeyFallsBackToPersisted(t *testing.T) {
	var gotKey string
	server := seerrTestServer(t, &gotKey)
	persisted := &fulfillment.SeerrIntegrationRuntimeConfig{
		SeerrIntegration: fulfillment.SeerrIntegration{
			BaseURL: server.URL, Enabled: true, TimeoutSeconds: 15,
			MinimumVersionMajor: 3, RateLimitSeconds: 1, Revision: 2,
		},
		APIKey: "persisted-key",
	}
	handler := seerrHandler(&fakeSeerrSource{config: persisted})

	draft := map[string]any{
		"baseUrl": server.URL, "apiKey": "",
		"timeoutSeconds": 15, "minimumVersionMajor": 3, "rateLimitSeconds": 1,
	}
	body, _ := json.Marshal(draft)
	rec := postJSON(t, handler, "/seerr/test", body)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if gotKey != "persisted-key" {
		t.Errorf("server saw X-Api-Key %q, want persisted key %q", gotKey, "persisted-key")
	}
}

func TestAdminTestSeerrDraftBlankKeyWithoutPersistedRejected(t *testing.T) {
	handler := seerrHandler(&fakeSeerrSource{})
	draft := map[string]any{
		"baseUrl": "http://seerr.example", "apiKey": "",
		"timeoutSeconds": 15, "minimumVersionMajor": 3, "rateLimitSeconds": 1,
	}
	body, _ := json.Marshal(draft)
	rec := postJSON(t, handler, "/seerr/test", body)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 (body: %s)", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "Seerr API token is required\n" {
		t.Errorf("unexpected body: %q", rec.Body.String())
	}
}

func TestAdminTestSeerrEmptyBodyTestsPersistedConfig(t *testing.T) {
	var gotKey string
	server := seerrTestServer(t, &gotKey)
	persisted := &fulfillment.SeerrIntegrationRuntimeConfig{
		SeerrIntegration: fulfillment.SeerrIntegration{
			BaseURL: server.URL, Enabled: true, TimeoutSeconds: 15,
			MinimumVersionMajor: 3, RateLimitSeconds: 1, Revision: 1,
		},
		APIKey: "persisted-key",
	}
	handler := seerrHandler(&fakeSeerrSource{config: persisted})

	rec := postJSON(t, handler, "/seerr/test", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if gotKey != "persisted-key" {
		t.Errorf("server saw X-Api-Key %q, want %q", gotKey, "persisted-key")
	}
}

func TestAdminTestSeerrEmptyObjectBodyFallsBackToPersisted(t *testing.T) {
	// "{}" must test the saved integration, not fail as an empty draft ("Seerr URL is required").
	persisted := &fulfillment.SeerrIntegrationRuntimeConfig{
		SeerrIntegration: fulfillment.SeerrIntegration{
			BaseURL: "http://seerr.example", Enabled: false,
			TimeoutSeconds: 15, MinimumVersionMajor: 3, RateLimitSeconds: 1, Revision: 1,
		},
		APIKey: "persisted-key",
	}
	handler := seerrHandler(&fakeSeerrSource{config: persisted})
	rec := postJSON(t, handler, "/seerr/test", []byte("{}"))
	if rec.Code != http.StatusBadRequest || rec.Body.String() != "Seerr integration is not configured\n" {
		t.Fatalf("expected persisted-path 'not configured', got %d %q", rec.Code, rec.Body.String())
	}
}

func TestAdminTestSeerrPersistedNotConfigured(t *testing.T) {
	handler := seerrHandler(&fakeSeerrSource{})
	rec := postJSON(t, handler, "/seerr/test", nil)
	if rec.Code != http.StatusBadRequest || rec.Body.String() != "Seerr integration is not configured\n" {
		t.Fatalf("expected 400 'not configured', got %d %q", rec.Code, rec.Body.String())
	}
}

func TestAdminUpdateSeerrSurfacesValidationError(t *testing.T) {
	source := &fakeSeerrSource{updateErr: errors.New("invalid Seerr base URL")}
	handler := seerrHandler(source)
	body, _ := json.Marshal(map[string]any{
		"baseUrl": "seerr:5055", "enabled": true, "revision": 0,
	})
	req := httptest.NewRequest(http.MethodPut, "/seerr", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 (body: %s)", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "Seerr configuration update failed: invalid Seerr base URL\n" {
		t.Errorf("unexpected body: %q", rec.Body.String())
	}
}

func TestAdminUpdateSeerrConflictIsDistinct(t *testing.T) {
	source := &fakeSeerrSource{updateErr: fulfillment.ErrConflict}
	handler := seerrHandler(source)
	body, _ := json.Marshal(map[string]any{"revision": 0})
	req := httptest.NewRequest(http.MethodPut, "/seerr", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || rec.Body.String() != "Seerr configuration is stale\n" {
		t.Fatalf("expected 409 stale, got %d %q", rec.Code, rec.Body.String())
	}
}

var _ SeerrIntegrationSource = (*fakeSeerrSource)(nil)

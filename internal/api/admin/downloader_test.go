package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"

	"github.com/go-chi/chi/v5"
)

type fakeDownloader struct {
	name string
	caps []downloader.Capability
}

func (f fakeDownloader) Name() string { return f.name }
func (f fakeDownloader) Capabilities() downloader.Capabilities {
	var c downloader.Capabilities
	c.Add(f.caps...)
	return c
}

type fakeDownloaderReconciliationSource struct {
	health       *fulfillment.DownloaderHealth
	healthErr    error
	reconcileErr error
	calls        int
}

func (f *fakeDownloaderReconciliationSource) DownloaderHealth() (*fulfillment.DownloaderHealth, error) {
	return f.health, f.healthErr
}

func (f *fakeDownloaderReconciliationSource) Reconcile(context.Context) error {
	f.calls++
	return f.reconcileErr
}

func TestAdminDownloaderCapabilities(t *testing.T) {
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, fakeDownloader{
		name: "qBittorrent", caps: []downloader.Capability{downloader.CapabilityAdd, downloader.CapabilityList},
	})
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/downloader/capabilities", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	var out struct {
		Name         string   `json:"name"`
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Name != "qBittorrent" || len(out.Capabilities) != 2 || out.Capabilities[0] != "add" || out.Capabilities[1] != "list" {
		t.Errorf("response = %+v", out)
	}
}

func TestAdminDownloaderCapabilitiesWithoutClient(t *testing.T) {
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/downloader/capabilities", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var out struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Capabilities) != 0 {
		t.Errorf("expected no capabilities, got %+v", out)
	}
}

func TestAdminDownloaderHealth(t *testing.T) {
	lastAttempt := time.Date(2026, 8, 23, 12, 1, 0, 0, time.UTC)
	lastSuccess := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	nextAction := time.Date(2026, 8, 23, 12, 2, 0, 0, time.UTC)
	updated := time.Date(2026, 8, 23, 12, 1, 1, 0, time.UTC)
	fake := &fakeDownloaderReconciliationSource{health: &fulfillment.DownloaderHealth{
		Name: "qBittorrent", State: "degraded", Reason: "unavailable",
		LastAttemptAt: lastAttempt, LastSuccessAt: lastSuccess, NextActionAt: nextAction, UpdatedAt: updated,
		AffectedAttemptIDs: []int64{7, 9}, OrphanHashes: []string{"orphan-a"},
	}}
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, fake)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/downloader/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	var out struct {
		Name               string    `json:"name"`
		State              string    `json:"state"`
		Reason             string    `json:"reason"`
		LastAttemptAt      time.Time `json:"lastAttemptAt"`
		LastSuccessAt      time.Time `json:"lastSuccessAt"`
		NextActionAt       time.Time `json:"nextActionAt"`
		UpdatedAt          time.Time `json:"updatedAt"`
		AffectedAttemptIDs []int64   `json:"affectedAttemptIds"`
		OrphanHashes       []string  `json:"orphanHashes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Name != "qBittorrent" || out.State != "degraded" || out.Reason != "unavailable" ||
		!out.LastAttemptAt.Equal(lastAttempt) || !out.LastSuccessAt.Equal(lastSuccess) ||
		!out.NextActionAt.Equal(nextAction) || !out.UpdatedAt.Equal(updated) ||
		len(out.AffectedAttemptIDs) != 2 || out.AffectedAttemptIDs[0] != 7 || out.AffectedAttemptIDs[1] != 9 ||
		len(out.OrphanHashes) != 1 || out.OrphanHashes[0] != "orphan-a" {
		t.Errorf("response = %+v", out)
	}
}

func TestAdminDownloaderHealthWithoutSource(t *testing.T) {
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/downloader/health", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
	if got := rec.Result().Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("content type = %q, want application/json", got)
	}
	var out struct {
		State  string `json:"state"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.State != "degraded" || out.Reason != "not_configured" {
		t.Errorf("response = %+v", out)
	}
}

func TestAdminDownloaderHealthFailureDoesNotExposeSourceError(t *testing.T) {
	fake := &fakeDownloaderReconciliationSource{healthErr: errors.New("https://operator:secret@qbit.example unavailable")}
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, fake)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/downloader/health", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
	if body := rec.Body.String(); body == "" || strings.Contains(body, "operator:secret") || strings.Contains(body, "qbit.example") {
		t.Errorf("unsafe failure response %q", body)
	}
}

func TestAdminDownloaderReconcile(t *testing.T) {
	fake := &fakeDownloaderReconciliationSource{health: &fulfillment.DownloaderHealth{State: "healthy"}}
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, fake)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/downloader/reconcile", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	if fake.calls != 1 {
		t.Fatalf("reconcile calls = %d, want 1", fake.calls)
	}
	var out struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.State != "healthy" {
		t.Errorf("state = %q, want healthy", out.State)
	}
}

func TestAdminDownloaderReconcileFailureDoesNotExposeSourceError(t *testing.T) {
	fake := &fakeDownloaderReconciliationSource{reconcileErr: errors.New("https://operator:secret@qbit.example unavailable")}
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, fake)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/downloader/reconcile", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
	if body := rec.Body.String(); body == "" || strings.Contains(body, "operator:secret") || strings.Contains(body, "qbit.example") {
		t.Errorf("unsafe failure response %q", body)
	}
}

func TestAdminDownloaderReconcileTypedFailureReturnsServiceUnavailable(t *testing.T) {
	fake := &fakeDownloaderReconciliationSource{reconcileErr: &downloader.Error{
		Kind: downloader.ErrKindUnavailable, Op: "list", Msg: "downloader unavailable",
	}}
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, fake)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/downloader/reconcile", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
	var out struct {
		State  string `json:"state"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.State != "degraded" || out.Reason != "reconcile_failed" {
		t.Fatalf("response = %+v, want degraded reconcile_failed", out)
	}
}

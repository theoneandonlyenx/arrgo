package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"

	"github.com/go-chi/chi/v5"
)

type fakeWorkSource struct{ items []fulfillment.WorkStatusView }

func (f fakeWorkSource) ListWorkItems() ([]fulfillment.WorkStatusView, error) { return f.items, nil }

func TestAdminListWork(t *testing.T) {
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, fakeWorkSource{
		items: []fulfillment.WorkStatusView{{ID: 1, Kind: "job", State: fulfillment.WorkFailed, Attempts: 3, MaxAttempts: 3, LastError: "boom"}},
	}, nil)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	req := httptest.NewRequest(http.MethodGet, "/work", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	var items []fulfillment.WorkStatusView
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(items) != 1 || items[0].Kind != "job" || items[0].State != fulfillment.WorkFailed {
		t.Errorf("items %+v", items)
	}
}

func TestAdminListWorkWithoutScheduler(t *testing.T) {
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/work", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if !bytes.HasPrefix(bytes.TrimSpace(rec.Body.Bytes()), []byte("[")) {
		t.Errorf("expected JSON array, got %q", rec.Body.String())
	}
	var items []fulfillment.WorkStatusView
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(items) != 0 {
		t.Errorf("expected empty list, got %+v", items)
	}
}

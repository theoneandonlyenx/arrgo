package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/library"

	"github.com/go-chi/chi/v5"
)

type fakeLibrarySource struct {
	health    *library.Health
	scanCalls int
	adopted   string
}

func (f *fakeLibrarySource) Health() (*library.Health, error) { return f.health, nil }
func (f *fakeLibrarySource) Observations(int64) ([]*library.Observation, error) {
	return f.health.Review, nil
}
func (f *fakeLibrarySource) Scan(context.Context) (*library.Scan, error) {
	f.scanCalls++
	return f.health.Latest, nil
}
func (f *fakeLibrarySource) Adopt(id int64, key string) (*library.Observation, error) {
	f.adopted = key
	for _, item := range f.health.Review {
		if item.ID == id {
			item.Adopted = true
			return item, nil
		}
	}
	return nil, nil
}

func TestAdminLibraryHealthScanAndExplicitAdoption(t *testing.T) {
	source := &fakeLibrarySource{health: &library.Health{Latest: &library.Scan{ID: 7, State: "completed"}, Counts: map[library.State]int{library.StateUnmatched: 1}, Review: []*library.Observation{{ID: 9, ScanID: 7, State: library.StateMatched, Path: "/media/movies/Match.mkv"}}}}
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetLibrary(source)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	for _, request := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/library/health", nil),
		httptest.NewRequest(http.MethodPost, "/library/scan", nil),
		httptest.NewRequest(http.MethodPost, "/library/observations/9/adopt", strings.NewReader(`{"idempotencyKey":"adopt-9"}`)),
	} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, request)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s status = %d: %s", request.Method, request.URL, rec.Code, rec.Body.String())
		}
	}
	if source.scanCalls != 1 || source.adopted != "adopt-9" || !source.health.Review[0].Adopted {
		t.Fatalf("source = %#v", source)
	}
}

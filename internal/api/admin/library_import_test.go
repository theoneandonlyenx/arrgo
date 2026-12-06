package admin

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/libraryimport"
)

type fakeLibraryImport struct {
	matchErr error
	queueErr error
	updated  libraryimport.ItemUpdate
	queued   libraryimport.QueueRequest
	limit    int
}

func (f *fakeLibraryImport) Overview() (*libraryimport.Overview, error) {
	return &libraryimport.Overview{Items: []*libraryimport.Item{{ID: 1, State: libraryimport.StateMatched}}}, nil
}
func (f *fakeLibraryImport) Scan(context.Context) (*libraryimport.Overview, error) {
	return f.Overview()
}
func (f *fakeLibraryImport) MatchNext(_ context.Context, limit int) (libraryimport.MatchProgress, error) {
	f.limit = limit
	return libraryimport.MatchProgress{Matched: limit, Remaining: 3}, f.matchErr
}
func (f *fakeLibraryImport) UpdateItem(_ context.Context, id int64, u libraryimport.ItemUpdate) (*libraryimport.Item, error) {
	if id == 404 {
		return nil, libraryimport.ErrNotFound
	}
	if id == 409 {
		return nil, fmt.Errorf("item 409: %w", libraryimport.ErrItemBusy)
	}
	f.updated = u
	return &libraryimport.Item{ID: id}, nil
}
func (f *fakeLibraryImport) Queue(_ context.Context, req libraryimport.QueueRequest) (*libraryimport.QueueResult, error) {
	f.queued = req
	return &libraryimport.QueueResult{Queued: len(req.ItemIDs)}, f.queueErr
}

func TestLibraryImportRoutesMapRequestsAndErrors(t *testing.T) {
	fake := &fakeLibraryImport{}
	r := chi.NewRouter()
	RegisterLibraryImportRoutes(r, func() LibraryImportSource { return fake })
	do := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodGet, "/library-import/", "", 200},
		{http.MethodGet, "/library-import", "", 200},
		{http.MethodPost, "/library-import/scan", "", 200},
		{http.MethodPost, "/library-import/match", "", 200},
		{http.MethodPatch, "/library-import/items/7", `{"tmdbId":949}`, 200},
		{http.MethodPatch, "/library-import/items/7", `{"skip":true}`, 200},
		{http.MethodPatch, "/library-import/items/7", `{}`, 400},
		{http.MethodPatch, "/library-import/items/7", `{"tmdbId":0}`, 400},
		{http.MethodPatch, "/library-import/items/x", `{"skip":true}`, 400},
		{http.MethodPatch, "/library-import/items/404", `{"skip":true}`, 404},
		{http.MethodPatch, "/library-import/items/409", `{"skip":true}`, 409},
		{http.MethodPost, "/library-import/import", `{"itemIds":[1,2],"qualityProfileId":1,"monitored":true,"monitoringMode":"all"}`, 200},
		{http.MethodPost, "/library-import/import", `not json`, 400},
	} {
		if rec := do(tc.method, tc.path, tc.body); rec.Code != tc.want {
			t.Fatalf("%s %s %s = %d (%s), want %d", tc.method, tc.path, tc.body, rec.Code, rec.Body.String(), tc.want)
		}
	}
	if fake.limit != matchBatch || fake.updated.Skip == nil || !*fake.updated.Skip || len(fake.queued.ItemIDs) != 2 || fake.queued.MonitoringMode != "all" {
		t.Fatalf("fake = %#v", fake)
	}

	fake.matchErr = fmt.Errorf("search: %w", libraryimport.ErrTMDbUnavailable)
	if rec := do(http.MethodPost, "/library-import/match", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("match outage = %d", rec.Code)
	}
	fake.queueErr = libraryimport.ErrNothingToImport
	if rec := do(http.MethodPost, "/library-import/import", `{"itemIds":[1]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("nothing to import = %d", rec.Code)
	}
}

func TestLibraryImportRoutesUnconfigured(t *testing.T) {
	r := chi.NewRouter()
	RegisterLibraryImportRoutes(r, func() LibraryImportSource { return nil })
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library-import/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", rec.Code)
	}
}

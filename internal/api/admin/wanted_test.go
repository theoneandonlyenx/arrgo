package admin

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/wanted"

	"github.com/go-chi/chi/v5"
)

type fakeWanted struct {
	records   []wanted.Record
	kind      wanted.Kind
	searched  int64
	searchErr error
}

func (f *fakeWanted) Cutoff(kind wanted.Kind) ([]wanted.Record, error) {
	f.kind = kind
	return f.records, nil
}
func (f *fakeWanted) SearchAll(kind wanted.Kind) (int, error) {
	f.kind = kind
	return len(f.records), nil
}
func (f *fakeWanted) Search(_ context.Context, id int64) (bool, error) {
	f.searched = id
	return f.searchErr == nil, f.searchErr
}

func serveWanted(source WantedSource, method, target, body string) *httptest.ResponseRecorder {
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	if source != nil {
		h.SetWanted(source)
	}
	router := chi.NewRouter()
	h.RegisterRoutes(router)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(method, target, strings.NewReader(body)))
	return recorder
}

func TestAdminWantedCutoffList(t *testing.T) {
	source := &fakeWanted{records: []wanted.Record{{IntentID: 1, Kind: wanted.KindMovie, MovieID: 5, Title: "Dune"}}}
	rec := serveWanted(source, http.MethodGet, "/wanted/cutoff?kind=movie", "")
	if rec.Code != http.StatusOK || source.kind != wanted.KindMovie || !strings.Contains(rec.Body.String(), `"records":[{"intentId":1,"kind":"movie","movieId":5`) || !strings.Contains(rec.Body.String(), `"total":1`) {
		t.Fatalf("status=%d kind=%s body=%s", rec.Code, source.kind, rec.Body.String())
	}
	rec = serveWanted(&fakeWanted{}, http.MethodGet, "/wanted/cutoff", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"records":[],"total":0}` {
		t.Fatalf("empty: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := serveWanted(source, http.MethodGet, "/wanted/cutoff?kind=series", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad kind status=%d", rec.Code)
	}
}

func TestAdminWantedCutoffSearch(t *testing.T) {
	source := &fakeWanted{records: []wanted.Record{{IntentID: 1}, {IntentID: 2}}}
	rec := serveWanted(source, http.MethodPost, "/wanted/cutoff/search", `{"intentId":5}`)
	if rec.Code != http.StatusOK || source.searched != 5 || strings.TrimSpace(rec.Body.String()) != `{"grabbed":true}` {
		t.Fatalf("search: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = serveWanted(source, http.MethodPost, "/wanted/cutoff/search", `{"all":true,"kind":"episode"}`)
	if rec.Code != http.StatusAccepted || source.kind != wanted.KindEpisode || strings.TrimSpace(rec.Body.String()) != `{"queued":2}` {
		t.Fatalf("search all: status=%d body=%s", rec.Code, rec.Body.String())
	}
	for name, body := range map[string]string{"malformed": `{`, "unknown field": `{"id":5}`, "no target": `{}`, "bad kind": `{"all":true,"kind":"x"}`} {
		if rec := serveWanted(source, http.MethodPost, "/wanted/cutoff/search", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status=%d, want 400", name, rec.Code)
		}
	}
	rec = serveWanted(&fakeWanted{searchErr: wanted.ErrNotCutoffUnmet}, http.MethodPost, "/wanted/cutoff/search", `{"intentId":7}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("not cutoff unmet: status=%d", rec.Code)
	}
	rec = serveWanted(&fakeWanted{searchErr: errors.New("indexers down")}, http.MethodPost, "/wanted/cutoff/search", `{"intentId":7}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("search failure: status=%d", rec.Code)
	}
}

func TestAdminWantedRequiresSource(t *testing.T) {
	if rec := serveWanted(nil, http.MethodGet, "/wanted/cutoff", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("list status=%d", rec.Code)
	}
	if rec := serveWanted(nil, http.MethodPost, "/wanted/cutoff/search", `{"intentId":1}`); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("search status=%d", rec.Code)
	}
}

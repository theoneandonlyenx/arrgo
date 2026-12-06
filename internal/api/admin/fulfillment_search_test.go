package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"

	"github.com/go-chi/chi/v5"
)

type fakeFulfillmentSearch struct {
	result *fulfillment.SearchResult
	err    error
}

func (f fakeFulfillmentSearch) Search(context.Context, int64, fulfillment.SearchTrigger, fulfillment.Actor, string) (*fulfillment.SearchResult, error) {
	return f.result, f.err
}
func (f fakeFulfillmentSearch) Refresh(context.Context, int64, fulfillment.SearchTrigger, fulfillment.Actor, string) (*fulfillment.SearchResult, error) {
	return f.result, f.err
}
func (f fakeFulfillmentSearch) History(int64) (*fulfillment.SearchResult, error) {
	return f.result, f.err
}
func (f fakeFulfillmentSearch) ReRankStale(context.Context) (int, error) {
	return 0, f.err
}

func TestAdminFulfillmentSearchMapsCommandConflicts(t *testing.T) {
	for _, kind := range []fulfillment.CommandErrorKind{fulfillment.ErrKindConflict, fulfillment.ErrKindInvalidTransition} {
		t.Run(string(kind), func(t *testing.T) {
			h := NewWithManagedIndexersAndSearch(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
				fakeFulfillmentSearch{err: &fulfillment.CommandError{Kind: kind, Message: "conflict"}})
			router := chi.NewRouter()
			h.RegisterRoutes(router)
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/fulfillment/intents/1/search", nil))
			if recorder.Code != http.StatusConflict {
				t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
			}
		})
	}
}

func TestAdminFulfillmentHistoryExposesStableSources(t *testing.T) {
	h := NewWithManagedIndexersAndSearch(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		fakeFulfillmentSearch{result: &fulfillment.SearchResult{Reservoir: []*fulfillment.CandidateReservoirEntry{{
			Sources: []fulfillment.SourceReference{{ConfigurationID: 42, Name: "Private tracker", Kind: "torznab"}},
		}}}})
	router := chi.NewRouter()
	h.RegisterRoutes(router)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/fulfillment/intents/1/reservoir", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"configurationId":42`) || !strings.Contains(recorder.Body.String(), `"name":"Private tracker"`) {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestAdminFulfillmentSearchMapsCommandNotFound(t *testing.T) {
	h := NewWithManagedIndexersAndSearch(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		fakeFulfillmentSearch{err: &fulfillment.CommandError{Kind: fulfillment.ErrKindNotFound, Message: "missing"}})
	router := chi.NewRouter()
	h.RegisterRoutes(router)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/fulfillment/intents/1/search-history", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
}

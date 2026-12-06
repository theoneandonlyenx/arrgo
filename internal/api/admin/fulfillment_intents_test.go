package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"

	"github.com/go-chi/chi/v5"
)

func TestAdminFulfillmentIntentsListsDurableIntents(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: t.TempDir() + "/arrgo.db"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo := fulfillment.NewRepository(db.DB)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:1", Title: "Arrival", Year: 2016, Monitored: true, State: fulfillment.IntentWanted, PolicyVersion: 1, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetFulfillmentIntents(repo)
	router := chi.NewRouter()
	h.RegisterRoutes(router)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/fulfillment/intents", nil))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"title":"Arrival"`) || !strings.Contains(recorder.Body.String(), `"state":"intent.wanted"`) {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestAdminFulfillmentIntentsRequiresSource(t *testing.T) {
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/fulfillment/intents", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d, want %d", recorder.Code, http.StatusServiceUnavailable)
	}
}

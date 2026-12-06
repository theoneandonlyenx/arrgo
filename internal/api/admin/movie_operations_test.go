package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"

	"github.com/go-chi/chi/v5"
)

type movieOperationControl struct {
	command fulfillment.InterventionCommand
}

func (f *movieOperationControl) Execute(_ context.Context, _ fulfillment.Actor, command fulfillment.InterventionCommand) (*fulfillment.InterventionResult, error) {
	f.command = command
	return &fulfillment.InterventionResult{}, nil
}
func (f *movieOperationControl) Status(int64) (*fulfillment.Intent, bool, error) {
	return nil, false, fulfillment.ErrNotFound
}

func TestMovieOperationsUsesMovieScopedActionAndRejectsStaleCommands(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	svc := movies.NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	movie := &movies.Movie{TmdbID: 99, Title: "Scoped", Year: 2026, Monitored: true, QualityProfileID: 1}
	if err := movies.NewRepository(db).Create(movie); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:99", Title: movie.Title, Year: movie.Year, Monitored: true, State: fulfillment.IntentWanted, Reason: fulfillment.ReasonCandidatesReady, PolicyVersion: 2, CreatedAt: now, UpdatedAt: now}
	if err := fulfillment.NewRepository(db.DB).CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	movie.FulfillmentIntentID = intent.ID
	if err := movies.NewRepository(db).Update(movie); err != nil {
		t.Fatal(err)
	}
	control := &movieOperationControl{}
	h := New(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetFulfillmentIntervention(control)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	request := httptest.NewRequest(http.MethodPost, "/movie/1/operations/retry", strings.NewReader(`{"version":2,"idempotencyKey":"retry-1"}`))
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || control.command.Action != fulfillment.InterventionRetry || control.command.IntentID != intent.ID {
		t.Fatalf("status=%d command=%#v", recorder.Code, control.command)
	}
	if strings.Contains(recorder.Body.String(), "intentId") || strings.Contains(recorder.Body.String(), "attemptId") {
		t.Fatalf("movie operations leaked opaque target identifiers: %s", recorder.Body.String())
	}
	stale := httptest.NewRequest(http.MethodPost, "/movie/1/operations/retry", strings.NewReader(`{"version":1,"idempotencyKey":"retry-2"}`))
	recorder = httptest.NewRecorder()
	router.ServeHTTP(recorder, stale)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("stale status=%d, want 409", recorder.Code)
	}
	if !strings.Contains(recorder.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("stale content-type=%q, want JSON", recorder.Header().Get("Content-Type"))
	}
	var refreshed movies.Operations
	if err := json.NewDecoder(recorder.Body).Decode(&refreshed); err != nil {
		t.Fatalf("decode refreshed operations: %v", err)
	}
	if refreshed.Movie == nil || refreshed.Movie.ID != movie.ID || refreshed.Version != 2 {
		t.Fatalf("stale response = %#v, want refreshed movie projection", refreshed)
	}
	bad := httptest.NewRequest(http.MethodPost, "/movie/1/operations/import_again", strings.NewReader(`{"version":2,"idempotencyKey":"bad-1"}`))
	recorder = httptest.NewRecorder()
	router.ServeHTTP(recorder, bad)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("disallowed status=%d, want 409", recorder.Code)
	}
}

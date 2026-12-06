package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/auth"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"

	"github.com/go-chi/chi/v5"
)

type fakeFulfillmentIntervention struct {
	calls int
	actor fulfillment.Actor
}

func (f *fakeFulfillmentIntervention) Execute(_ context.Context, actor fulfillment.Actor, _ fulfillment.InterventionCommand) (*fulfillment.InterventionResult, error) {
	f.calls++
	f.actor = actor
	return &fulfillment.InterventionResult{}, nil
}

func TestAdminFulfillmentInterventionUsesAuthenticatedActor(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	users := auth.NewUserService(db.DB)
	user, err := users.CreateUser("operator", "password")
	if err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewSessionService(db.DB)
	sessionID, err := sessions.CreateSession(user)
	if err != nil {
		t.Fatal(err)
	}
	source := &fakeFulfillmentIntervention{}
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetFulfillmentIntervention(source)
	router := chi.NewRouter()
	router.Use(sessions.RequireAuth)
	h.RegisterRoutes(router)
	request := httptest.NewRequest(http.MethodPost, "/fulfillment/intents/1/interventions", strings.NewReader(`{"version":1,"idempotencyKey":"key","action":"retry"}`))
	request.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: sessionID})
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || source.actor != fulfillment.Actor("user:"+strconv.Itoa(user.ID)) {
		t.Fatalf("status=%d actor=%q, want authenticated user", recorder.Code, source.actor)
	}
}

func (f *fakeFulfillmentIntervention) Status(int64) (*fulfillment.Intent, bool, error) {
	return &fulfillment.Intent{}, false, nil
}

func TestAdminFulfillmentInterventionRejectsMalformedCommands(t *testing.T) {
	for _, body := range []string{
		`{"idempotencyKey":"key","action":"retry"}`,
		`{"version":1,"idempotencyKey":"key","action":"unknown"}`,
		`{"version":1,"idempotencyKey":"key","action":"retry","extra":true}`,
		`{"version":1,"idempotencyKey":"key","action":"retry"} trailing`,
	} {
		source := &fakeFulfillmentIntervention{}
		h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		h.SetFulfillmentIntervention(source)
		router := chi.NewRouter()
		h.RegisterRoutes(router)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/fulfillment/intents/1/interventions", strings.NewReader(body)))
		if recorder.Code != http.StatusBadRequest || source.calls != 0 {
			t.Fatalf("body=%s status=%d calls=%d, want 400 without execution", body, recorder.Code, source.calls)
		}
	}
}

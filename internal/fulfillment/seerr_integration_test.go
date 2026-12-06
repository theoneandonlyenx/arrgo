package fulfillment

import (
	"errors"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

func TestSeerrIntegrationConfigRedactsTokenAndRejectsStaleRevision(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	created, err := repo.UpdateSeerrIntegration(SeerrIntegrationInput{
		BaseURL: "https://seerr.example",
		APIKey:  "secret-token",
	}, 0, testClock)
	if err != nil {
		t.Fatal(err)
	}
	if created.APIKey != "" || !created.HasAPIKey || created.Revision != 1 {
		t.Fatalf("redacted config = %#v", created)
	}
	_, err = repo.UpdateSeerrIntegration(SeerrIntegrationInput{BaseURL: "https://next.example"}, 0, testClock)
	if err != ErrConflict {
		t.Fatalf("stale update error = %v, want ErrConflict", err)
	}
	updated, err := repo.UpdateSeerrIntegration(SeerrIntegrationInput{BaseURL: "https://next.example"}, created.Revision, testClock)
	if err != nil {
		t.Fatal(err)
	}
	if updated.BaseURL != "https://next.example" || !updated.HasAPIKey || updated.Revision != 2 {
		t.Fatalf("updated config = %#v", updated)
	}
}

func TestSeerrIntegrationGateAndHistoryAreDurable(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	if _, err := repo.UpdateSeerrIntegration(SeerrIntegrationInput{BaseURL: "https://seerr.example"}, 0, testClock); err != nil {
		t.Fatal(err)
	}
	if err := repo.AcquireSeerrIntegrationGate(testClock, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := repo.AcquireSeerrIntegrationGate(testClock.Add(time.Second), time.Minute); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("gate error = %v, want ErrRateLimited", err)
	}
	if err := repo.RecordSeerrHealth(SeerrIntegrationHealth{State: "degraded", Category: "rate_limited", Message: "retry later", UpdatedAt: testClock}); err != nil {
		t.Fatal(err)
	}
	diagnostics, err := repo.ListSeerrIntegrationDiagnostics(10)
	if err != nil || len(diagnostics) != 1 || diagnostics[0].Message != "retry later" {
		t.Fatalf("diagnostics = %#v, err=%v", diagnostics, err)
	}
	events, err := repo.ListSeerrIntegrationEvents(10)
	if err != nil || len(events) != 1 || events[0].Category != "rate_limited" {
		t.Fatalf("events = %#v, err=%v", events, err)
	}
}

func TestSeerrHealthHeartbeatDoesNotAppendBlankDiagnostics(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	if _, err := repo.UpdateSeerrIntegration(SeerrIntegrationInput{BaseURL: "https://seerr.example"}, 0, testClock); err != nil {
		t.Fatal(err)
	}
	// A successful reconcile records a healthy heartbeat with no category or
	// message; it must update the health row without polluting the
	// diagnostics/events lists with blank entries.
	if err := repo.RecordSeerrHealth(SeerrIntegrationHealth{State: "healthy", Version: "3.4.1", LastContactAt: testClock, UpdatedAt: testClock}); err != nil {
		t.Fatal(err)
	}
	diagnostics, err := repo.ListSeerrIntegrationDiagnostics(10)
	if err != nil || len(diagnostics) != 0 {
		t.Fatalf("expected no diagnostics for a healthy heartbeat, got %#v err=%v", diagnostics, err)
	}
	events, err := repo.ListSeerrIntegrationEvents(10)
	if err != nil || len(events) != 0 {
		t.Fatalf("expected no events for a healthy heartbeat, got %#v err=%v", events, err)
	}
	health, err := repo.GetSeerrIntegrationHealth()
	if err != nil {
		t.Fatal(err)
	}
	if health.State != "healthy" || health.Version != "3.4.1" {
		t.Fatalf("health = %#v, want healthy 3.4.1", health)
	}
}

func TestSeerrIntegrationHealthSurvivesRestartWithoutSecretLeak(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	if _, err := repo.UpdateSeerrIntegration(SeerrIntegrationInput{BaseURL: "https://seerr.example", APIKey: "secret"}, 0, testClock); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordSeerrHealth(SeerrIntegrationHealth{State: "degraded", Category: "unauthorized", Message: "token rejected", UpdatedAt: testClock}); err != nil {
		t.Fatal(err)
	}
	if err := td.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	health, err := NewRepository(reopened.DB).GetSeerrIntegrationHealth()
	if err != nil {
		t.Fatal(err)
	}
	if health.State != "degraded" || health.Category != "unauthorized" || health.Message != "token rejected" {
		t.Fatalf("health = %#v", health)
	}
}

func TestSeerrIntegrationRejectsEnabledWithoutURL(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	if _, err := repo.UpdateSeerrIntegration(SeerrIntegrationInput{Enabled: true}, 0, testClock); err == nil {
		t.Fatal("enabled integration without a URL was accepted")
	}
	// A disabled row with no URL is a legitimate "configure later" state.
	disabled, err := repo.UpdateSeerrIntegration(SeerrIntegrationInput{Enabled: false}, 0, testClock)
	if err != nil {
		t.Fatal(err)
	}
	if disabled.Enabled {
		t.Fatal("expected a disabled row")
	}
}

func TestSeerrIntegrationRejectsUserinfoAndPersistsRuntimeLimits(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	for _, value := range []string{"https://token@seerr.example", "https://seerr.example?token=secret"} {
		if _, err := repo.UpdateSeerrIntegration(SeerrIntegrationInput{BaseURL: value, APIKey: "secret"}, 0, testClock); err == nil {
			t.Fatalf("unsafe URL was accepted: %q", value)
		}
	}
	created, err := repo.UpdateSeerrIntegration(SeerrIntegrationInput{
		BaseURL:             "https://seerr.example/base",
		APIKey:              "secret",
		TimeoutSeconds:      23,
		MinimumVersionMajor: 3,
		RateLimitSeconds:    7,
	}, 0, testClock)
	if err != nil {
		t.Fatal(err)
	}
	if created.TimeoutSeconds != 23 || created.MinimumVersionMajor != 3 || created.RateLimitSeconds != 7 {
		t.Fatalf("persisted limits = %#v", created)
	}
	if err := repo.ApplySeerrRetryAfter(testClock, 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := repo.AcquireSeerrIntegrationGate(testClock.Add(time.Minute), time.Second); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("gate error = %v, want ErrRateLimited", err)
	}
}

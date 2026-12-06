package fulfillment

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

func reliabilityAttempt(t *testing.T, repo *Repository, key string, state AttemptState, reason string, sources []SourceReference) *DownloadAttempt {
	t.Helper()
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, key))
	run := &SearchRun{IntentID: intent.ID, Trigger: TriggerAuto, Query: "Test Movie", State: SearchCompleted, Reason: ReasonSearchCompleted, StartedAt: testClock, FinishedAt: testClock}
	if err := repo.CreateSearchRun(run); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal([]indexer.Torrent{{SourceConfigurationID: 7, Uploader: "Uploader"}})
	parsed, _ := json.Marshal(struct {
		Release *parser.ParsedRelease `json:"release"`
	}{Release: &parser.ParsedRelease{Group: "Group"}})
	candidate := &ReleaseCandidate{SearchRunID: run.ID, InfoHash: "0123456789abcdef0123456789abcdef01234567", Indexer: "test", Sources: sources, Title: "Test", Raw: string(raw), Parsed: parsed, Accepted: true}
	if err := repo.CreateCandidate(candidate); err != nil {
		t.Fatal(err)
	}
	attempt := &DownloadAttempt{IntentID: intent.ID, CandidateID: candidate.ID, AttemptNumber: 1, InfoHash: candidate.InfoHash, State: state, Reason: reason, PolicyVersion: 1}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	return attempt
}

func TestSourceReliabilityRecordsImportedFractionallyAndSurvivesRestart(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	clock := &fakeClock{now: testClock}
	service, err := NewSourceReliabilityService(repo, clock, DefaultSourceReliabilityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	attempt := reliabilityAttempt(t, repo, "tmdb:reliability-restart", AttemptImported, ReasonAttemptImportCompleted,
		[]SourceReference{{ConfigurationID: 7, Name: "one"}, {ConfigurationID: 8, Name: "two"}})
	if recorded, err := service.RecordAttempt(attempt.ID); err != nil || !recorded {
		t.Fatalf("record = %t, %v", recorded, err)
	}
	if got, err := repo.GetSourceReliability(1, "indexer", "configuration:7"); err != nil || got.SuccessWeight != 0.5 {
		t.Fatalf("first indexer = %#v, %v", got, err)
	}
	if got, err := repo.GetSourceReliability(1, "group", "group"); err != nil || got.SuccessWeight != 1 {
		t.Fatalf("group = %#v, %v", got, err)
	}

	if err := td.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.New(config.DatabaseConfig{Path: td.path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted, err := NewSourceReliabilityService(NewRepository(reopened.DB), clock, DefaultSourceReliabilityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.RecordEligibleOutcomes(); err != nil {
		t.Fatal(err)
	}
	if got, err := NewRepository(reopened.DB).GetSourceReliability(1, "indexer", "configuration:7"); err != nil || got.SuccessWeight != 0.5 {
		t.Fatalf("restart duplicated evidence: %#v, %v", got, err)
	}
}

func TestSourceReliabilityExcludesCancellationLocalAndImportFailures(t *testing.T) {
	repo := NewRepository(newTestDB(t).db.DB)
	clock := &fakeClock{now: testClock}
	service, err := NewSourceReliabilityService(repo, clock, DefaultSourceReliabilityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	for n, terminal := range []struct {
		state  AttemptState
		reason string
	}{
		{AttemptCancelled, ReasonAttemptCancelledUser},
		{AttemptFailed, ReasonAttemptFailedDownloaderError},
		{AttemptFailed, ReasonAttemptImportFailed},
	} {
		attempt := reliabilityAttempt(t, repo, "tmdb:excluded-"+string(rune('a'+n)), terminal.state, terminal.reason, []SourceReference{{ConfigurationID: 7}})
		if recorded, err := service.RecordAttempt(attempt.ID); err != nil || recorded {
			t.Fatalf("excluded %s recorded=%t err=%v", terminal.reason, recorded, err)
		}
	}
	if _, err := repo.GetSourceReliability(1, "indexer", "configuration:7"); err != ErrNotFound {
		t.Fatalf("excluded outcome created aggregate: %v", err)
	}
}

func TestSourceReliabilityHealthFailureAndDecayClamp(t *testing.T) {
	repo := NewRepository(newTestDB(t).db.DB)
	clock := &fakeClock{now: testClock}
	policy := SourceReliabilityPolicy{Version: 1, MinimumSamples: 3, HalfLife: time.Hour, MaxAdjustment: 2}
	service, err := NewSourceReliabilityService(repo, clock, policy)
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 3; n++ {
		attempt := reliabilityAttempt(t, repo, "tmdb:success-"+string(rune('a'+n)), AttemptImported, ReasonAttemptImportCompleted, []SourceReference{{ConfigurationID: 7}})
		if ok, err := service.RecordAttempt(attempt.ID); err != nil || !ok {
			t.Fatalf("success %d = %t, %v", n, ok, err)
		}
	}
	failed := reliabilityAttempt(t, repo, "tmdb:failed", AttemptActive, ReasonAttemptAddSucceeded, []SourceReference{{ConfigurationID: 7}})
	health := &AttemptHealth{AttemptID: failed.ID, State: "failed", Reason: "sustained_no_progress", PolicyVersion: 1, ObservedAt: clock.Now(), DecidedAt: clock.Now(), NextEvaluationAt: clock.Now(), Evidence: []byte(`{"source_attributable":true}`)}
	if _, err := repo.RecordAttemptHealth(&AttemptObservation{AttemptID: failed.ID, Status: ObservationPresent, Torrent: downloader.Torrent{}, ObservedAt: clock.Now()}, health, 1); err != nil {
		t.Fatal(err)
	}
	failed.State, failed.Reason = AttemptFailed, ReasonAttemptFailedHealth
	if err := repo.UpdateAttempt(failed); err != nil {
		t.Fatal(err)
	}
	if ok, err := service.RecordAttempt(failed.ID); err != nil || !ok {
		t.Fatalf("health failure = %t, %v", ok, err)
	}

	evaluation := &indexer.PolicyEvaluation{Accepted: true, Total: 4}
	if err := service.Apply(evaluation, []SourceReference{{ConfigurationID: 7}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if evaluation.Total != 5 || evaluation.Components[len(evaluation.Components)-1].Name != "historical_reliability" {
		t.Fatalf("clamped evaluation = %#v", evaluation)
	}
	clock.now = clock.now.Add(2 * time.Hour)
	decayed := &indexer.PolicyEvaluation{Accepted: true, Total: 4}
	if err := service.Apply(decayed, []SourceReference{{ConfigurationID: 7}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if decayed.Total != 4 {
		t.Fatalf("expired sparse evidence changed score: %#v", decayed)
	}
}

func TestSourceReliabilityDecaysEachOutcomeAtItsOwnTimestamp(t *testing.T) {
	repo := NewRepository(newTestDB(t).db.DB)
	clock := &fakeClock{now: testClock}
	service, err := NewSourceReliabilityService(repo, clock, SourceReliabilityPolicy{Version: 1, MinimumSamples: 1, HalfLife: time.Hour, MaxAdjustment: 10})
	if err != nil {
		t.Fatal(err)
	}
	failed := reliabilityAttempt(t, repo, "tmdb:old-failure", AttemptActive, ReasonAttemptAddSucceeded, []SourceReference{{ConfigurationID: 7}})
	health := &AttemptHealth{AttemptID: failed.ID, State: "failed", Reason: "sustained_no_progress", Evidence: []byte(`{"source_attributable":true}`), ObservedAt: clock.Now(), DecidedAt: clock.Now(), NextEvaluationAt: clock.Now()}
	if _, err := repo.RecordAttemptHealth(&AttemptObservation{AttemptID: failed.ID, Status: ObservationPresent, ObservedAt: clock.Now()}, health, 1); err != nil {
		t.Fatal(err)
	}
	failed.State, failed.Reason = AttemptFailed, ReasonAttemptFailedHealth
	if err := repo.UpdateAttempt(failed); err != nil {
		t.Fatal(err)
	}
	if ok, err := service.RecordAttempt(failed.ID); err != nil || !ok {
		t.Fatalf("old failure = %t, %v", ok, err)
	}
	clock.now = clock.now.Add(2 * time.Hour)
	success := reliabilityAttempt(t, repo, "tmdb:new-success", AttemptImported, ReasonAttemptImportCompleted, []SourceReference{{ConfigurationID: 7}})
	if ok, err := service.RecordAttempt(success.ID); err != nil || !ok {
		t.Fatalf("new success = %t, %v", ok, err)
	}
	evaluation := &indexer.PolicyEvaluation{Accepted: true, Total: 4}
	if err := service.Apply(evaluation, []SourceReference{{ConfigurationID: 7}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if evaluation.Total != 10 {
		t.Fatalf("per-outcome decay score = %#v, want 10", evaluation)
	}
}

func TestSourceReliabilityRequiresPersistedSourceAttributionAndIsolatesPolicyVersions(t *testing.T) {
	repo := NewRepository(newTestDB(t).db.DB)
	clock := &fakeClock{now: testClock}
	v1, err := NewSourceReliabilityService(repo, clock, SourceReliabilityPolicy{Version: 1, MinimumSamples: 1, HalfLife: time.Hour, MaxAdjustment: 5})
	if err != nil {
		t.Fatal(err)
	}
	local := reliabilityAttempt(t, repo, "tmdb:local-failure", AttemptActive, ReasonAttemptAddSucceeded, []SourceReference{{ConfigurationID: 7}})
	health := &AttemptHealth{AttemptID: local.ID, State: "failed", Reason: "sustained_no_progress", Evidence: []byte(`{"source_attributable":false}`), ObservedAt: clock.Now(), DecidedAt: clock.Now(), NextEvaluationAt: clock.Now()}
	if _, err := repo.RecordAttemptHealth(&AttemptObservation{AttemptID: local.ID, Status: ObservationPresent, ObservedAt: clock.Now()}, health, 1); err != nil {
		t.Fatal(err)
	}
	local.State, local.Reason = AttemptFailed, ReasonAttemptFailedHealth
	if err := repo.UpdateAttempt(local); err != nil {
		t.Fatal(err)
	}
	if ok, err := v1.RecordAttempt(local.ID); err != nil || ok {
		t.Fatalf("local health failure recorded=%t err=%v", ok, err)
	}
	success := reliabilityAttempt(t, repo, "tmdb:versioned-success", AttemptImported, ReasonAttemptImportCompleted, []SourceReference{{ConfigurationID: 7}})
	if ok, err := v1.RecordAttempt(success.ID); err != nil || !ok {
		t.Fatalf("v1 success = %t, %v", ok, err)
	}
	v2, err := NewSourceReliabilityService(repo, clock, SourceReliabilityPolicy{Version: 2, MinimumSamples: 1, HalfLife: time.Hour, MaxAdjustment: 5})
	if err != nil {
		t.Fatal(err)
	}
	neutral := &indexer.PolicyEvaluation{Accepted: true, Total: 4}
	if err := v2.Apply(neutral, []SourceReference{{ConfigurationID: 7}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if neutral.Total != 4 {
		t.Fatalf("v1 evidence leaked into v2: %#v", neutral)
	}
	if err := v2.RecordEligibleOutcomes(); err != nil {
		t.Fatalf("rebuild v2 evidence: %v", err)
	}
	if _, err := repo.GetSourceReliability(1, "indexer", "configuration:7"); err != nil {
		t.Fatalf("v1 aggregate missing: %v", err)
	}
	if got, err := repo.GetSourceReliability(2, "indexer", "configuration:7"); err != nil || got.SuccessWeight != 1 {
		t.Fatalf("v2 aggregate = %#v, %v", got, err)
	}
}

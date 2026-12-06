package fulfillment

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestRepositoryCandidateDownloadRankingRoundTrip(t *testing.T) {
	repo := NewRepository(newTestDB(t).db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:rank"))
	attempt := &DownloadAttempt{IntentID: intent.ID, AttemptNumber: 1, InfoHash: "abc123",
		State: AttemptActive, Reason: ReasonAttemptAddSucceeded, DownloaderHash: "abc123", PolicyVersion: 1}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatalf("create attempt: %v", err)
	}
	now := testClock

	created := &CandidateDownloadRanking{
		IntentID:              intent.ID,
		CanonicalHash:         "ABC123",
		SearchScore:           24.0,
		SearchRank:            1,
		NormalizedSearchPrior: 28.8,
		DownloadScore:         10.5,
		ScorePolicyVersion:    1,
		Evidence:              []byte(`{"migratedFrom":"release_blacklist"}`),
		Disposition:           CandidateCooling,
		ConditionReason:       "reversible_health_evidence_migrated",
		CooldownUntil:         now.Add(30 * time.Minute),
		LastObservedAt:        now,
		LastAttemptID:         attempt.ID,
		ConnectedSources:      2,
		Availability:          1.2,
		TrialCount:            1,
		ReturnCount:           0,
		CreatedAt:             now,
		UpdatedAt:             now,
	}
	if err := repo.UpsertCandidateDownloadRanking(created); err != nil {
		t.Fatalf("upsert ranking: %v", err)
	}
	got, err := repo.GetCandidateDownloadRanking(intent.ID, "abc123")
	if err != nil {
		t.Fatalf("get ranking: %v", err)
	}
	created.ID = got.ID
	if !reflect.DeepEqual(got, created) {
		t.Errorf("round-trip mismatch:\n got %+v\nwant %+v", got, created)
	}

	updated := *created
	updated.DownloadScore = 55.0
	updated.Disposition = CandidateCurrent
	updated.ConditionReason = ""
	if err := repo.UpsertCandidateDownloadRanking(&updated); err != nil {
		t.Fatalf("upsert ranking update: %v", err)
	}
	again, err := repo.GetCandidateDownloadRanking(intent.ID, "abc123")
	if err != nil {
		t.Fatalf("get ranking after update: %v", err)
	}
	if again.ID != created.ID {
		t.Errorf("upsert created duplicate row: id %d != %d", again.ID, created.ID)
	}
	if again.DownloadScore != 55.0 || again.Disposition != CandidateCurrent {
		t.Errorf("updated row not persisted: %+v", again)
	}

	second := &CandidateDownloadRanking{
		IntentID:           intent.ID,
		CanonicalHash:      "DEF456",
		SearchScore:        10.0,
		DownloadScore:      70.0,
		ScorePolicyVersion: 1,
		Evidence:           []byte("{}"),
		Disposition:        CandidateEligible,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	if err := repo.UpsertCandidateDownloadRanking(second); err != nil {
		t.Fatalf("upsert second ranking: %v", err)
	}
	list, err := repo.ListCandidateDownloadRankings(intent.ID)
	if err != nil {
		t.Fatalf("list rankings: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("list length = %d, want 2", len(list))
	}
	if list[0].CanonicalHash != "def456" || list[1].CanonicalHash != "abc123" {
		t.Errorf("list order wrong: %s, %s (want download score desc)", list[0].CanonicalHash, list[1].CanonicalHash)
	}
}

func TestRepositoryCandidateSwitchDecisionIdempotent(t *testing.T) {
	repo := NewRepository(newTestDB(t).db.DB)
	intent := mustCreateIntent(t, repo, newIntent(MediaTypeMovie, "tmdb:switch"))
	from := &DownloadAttempt{IntentID: intent.ID, AttemptNumber: 1, InfoHash: "abc123",
		State: AttemptActive, Reason: ReasonAttemptAddSucceeded, DownloaderHash: "abc123", PolicyVersion: 1}
	if err := repo.CreateAttempt(from); err != nil {
		t.Fatalf("create from attempt: %v", err)
	}
	to := &DownloadAttempt{IntentID: intent.ID, AttemptNumber: 2, InfoHash: "def456",
		State: AttemptActive, Reason: ReasonAttemptAddSucceeded, DownloaderHash: "def456", PolicyVersion: 1}
	if err := repo.CreateAttempt(to); err != nil {
		t.Fatalf("create to attempt: %v", err)
	}
	now := testClock

	d := &CandidateSwitchDecision{
		IntentID:       intent.ID,
		FromAttemptID:  from.ID,
		ToAttemptID:    to.ID,
		FromHash:       "ABC123",
		ToHash:         "DEF456",
		DecisionKind:   SwitchTrial,
		FromScore:      12.0,
		ToScore:        45.0,
		Margin:         33.0,
		Reason:         "observed_alternative_beats_current",
		Evidence:       []byte(`{"window":"10m"}`),
		PolicyVersion:  1,
		IdempotencyKey: "switch:intent:1:trial:abc123:def456",
		CreatedAt:      now,
	}
	if err := repo.RecordCandidateSwitchDecision(d); err != nil {
		t.Fatalf("record decision: %v", err)
	}
	got, err := repo.GetCandidateSwitchDecision(d.IdempotencyKey)
	if err != nil {
		t.Fatalf("get decision: %v", err)
	}
	d.ID = got.ID
	// canonicalOrLegacyHash lowercases stored hashes; align the expected value.
	d.FromHash = "abc123"
	d.ToHash = "def456"
	d.ActivationState = "pending"
	d.ActivationEvidence = []byte("{}")
	if !reflect.DeepEqual(got, d) {
		t.Errorf("round-trip mismatch:\n got %+v\nwant %+v", got, d)
	}

	if err := repo.RecordCandidateSwitchDecision(d); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("replay error = %v, want ErrDuplicate", err)
	}

	decisions, err := repo.ListCandidateSwitchDecisions(intent.ID)
	if err != nil {
		t.Fatalf("list decisions: %v", err)
	}
	if len(decisions) != 1 {
		t.Fatalf("decision count = %d, want 1", len(decisions))
	}

	count, err := repo.CountCandidateSwitchDecisionsSince(intent.ID, now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("count decisions: %v", err)
	}
	if count != 1 {
		t.Errorf("window count = %d, want 1", count)
	}
	count, err = repo.CountCandidateSwitchDecisionsSince(intent.ID, now.Add(time.Hour))
	if err != nil {
		t.Fatalf("count decisions future window: %v", err)
	}
	if count != 0 {
		t.Errorf("window count after time = %d, want 0", count)
	}
}

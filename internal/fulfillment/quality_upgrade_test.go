package fulfillment

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestCreateQualityUpgradeSuccessorAtomicallyReopensFulfilledIntent(t *testing.T) {
	repo, engine, clock, _ := newEngineFixture(t)
	intent := newIntent(MediaTypeMovie, "quality-upgrade")
	intent.State = IntentFulfilled
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal([]map[string]string{{"magnet": "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"}})
	if err != nil {
		t.Fatal(err)
	}
	run := &SearchRun{IntentID: intent.ID, Trigger: TriggerAuto, Query: "Upgrade", State: SearchCompleted, StartedAt: clock.Now(), FinishedAt: clock.Now()}
	if err := repo.CreateSearchRun(run); err != nil {
		t.Fatal(err)
	}
	candidate := &ReleaseCandidate{SearchRunID: run.ID, InfoHash: "0123456789abcdef0123456789abcdef01234567", Title: "Upgrade", Raw: string(raw)}
	if err := repo.CreateCandidate(candidate); err != nil {
		t.Fatal(err)
	}
	entry := &CandidateReservoirEntry{IntentID: intent.ID, InfoHash: candidate.InfoHash, SourceCandidateID: candidate.ID, Raw: candidate.Raw, Accepted: true, PolicyVersion: 1}

	attempt, err := engine.CreateQualityUpgradeSuccessor(intent.ID, entry, ActorSystem, "quality-upgrade")
	if err != nil {
		t.Fatal(err)
	}
	if attempt.State != AttemptPending {
		t.Fatalf("attempt state = %s", attempt.State)
	}
	got, err := repo.GetIntent(intent.ID)
	if err != nil || got.State != IntentAttempting {
		t.Fatalf("intent = %#v, %v", got, err)
	}
	transitions, err := repo.ListTransitionsByEntity(EntityIntent, intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(transitions) != 2 || transitions[0].ToState != string(IntentWanted) || transitions[1].ToState != string(IntentAttempting) {
		t.Fatalf("transitions = %#v", transitions)
	}
}

// Two episode intents matched by the same season pack must never both download
// it; the second is fulfilled by coverage sync once the first imports.
func TestCreateControllerSuccessorRejectsSeasonPackDuplicateAcrossIntents(t *testing.T) {
	repo, engine, clock, _ := newEngineFixture(t)
	hash := "0123456789abcdef0123456789abcdef01234567"
	magnet := "magnet:?xt=urn:btih:" + hash
	raw, err := json.Marshal([]map[string]string{{"magnet": magnet}})
	if err != nil {
		t.Fatal(err)
	}

	episode1 := newIntent(MediaTypeEpisode, "tmdb:1:s01e01")
	episode1.State = IntentWanted
	if err := repo.CreateIntent(episode1); err != nil {
		t.Fatal(err)
	}
	episode2 := newIntent(MediaTypeEpisode, "tmdb:1:s01e02")
	episode2.State = IntentWanted
	if err := repo.CreateIntent(episode2); err != nil {
		t.Fatal(err)
	}

	run := &SearchRun{IntentID: episode1.ID, Trigger: TriggerAuto, Query: "Pack", State: SearchCompleted, StartedAt: clock.Now(), FinishedAt: clock.Now()}
	if err := repo.CreateSearchRun(run); err != nil {
		t.Fatal(err)
	}
	candidate := &ReleaseCandidate{SearchRunID: run.ID, InfoHash: hash, Title: "Season Pack", Raw: string(raw)}
	if err := repo.CreateCandidate(candidate); err != nil {
		t.Fatal(err)
	}

	entry1 := &CandidateReservoirEntry{IntentID: episode1.ID, InfoHash: hash, SourceCandidateID: candidate.ID, Raw: candidate.Raw, Accepted: true, PolicyVersion: 1}
	firstAttempt, err := engine.CreateControllerSuccessor(episode1.ID, entry1, ActorSystem, "s01e01-pack")
	if err != nil {
		t.Fatalf("create first successor: %v", err)
	}

	entry2 := &CandidateReservoirEntry{IntentID: episode2.ID, InfoHash: hash, SourceCandidateID: candidate.ID, Raw: candidate.Raw, Accepted: true, PolicyVersion: 1}
	_, err = engine.CreateControllerSuccessor(episode2.ID, entry2, ActorSystem, "s01e02-pack")
	if !errors.Is(err, ErrAttemptInFlightElsewhere) {
		t.Fatalf("want ErrAttemptInFlightElsewhere, got %v", err)
	}

	attempts, err := repo.ListAttemptsByIntent(episode2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 0 {
		t.Errorf("second episode intent should have no attempt, got %d", len(attempts))
	}
	got, err := repo.GetIntent(episode2.ID)
	if err != nil || got.State != IntentWanted {
		t.Fatalf("second episode intent = %#v, %v, want still wanted", got, err)
	}
	if firstAttempt.State != AttemptPending {
		t.Fatalf("first attempt state = %s", firstAttempt.State)
	}
}

package shows

import (
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

func seedEpisodeDownloadAttempt(t *testing.T, db *database.DB, intentID int64, attemptState fulfillment.AttemptState, observedAt time.Time) *fulfillment.DownloadAttempt {
	t.Helper()
	repo := fulfillment.NewRepository(db.DB)
	run := &fulfillment.SearchRun{IntentID: intentID, Trigger: fulfillment.TriggerAuto, Query: "Ops", State: fulfillment.SearchCompleted, StartedAt: observedAt}
	if err := repo.CreateSearchRun(run); err != nil {
		t.Fatal(err)
	}
	candidate := &fulfillment.ReleaseCandidate{SearchRunID: run.ID, InfoHash: "ep-hash", Indexer: "eztv", Title: "Ops.S01E01.1080p.WEB.x264-GRP", SizeBytes: 2_000_000_000, Seeds: 60, Peers: 10, Accepted: true, Score: 34, Rank: 1}
	if err := repo.CreateCandidate(candidate); err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intentID, CandidateID: candidate.ID, AttemptNumber: 1, InfoHash: candidate.InfoHash, State: attemptState, Reason: "seed", DownloaderHash: candidate.InfoHash, Progress: 0.0}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	torrent := downloader.Torrent{Hash: candidate.InfoHash, Name: candidate.Title, State: downloader.StateDownloading, Progress: 0.55, Size: 2_000_000_000, Speed: 8_000_000, AmountLeft: 900_000_000, ConnectedSeeds: 5, ConnectedPeers: 2, SwarmSeeds: 60, SwarmPeers: 10, Ratio: 0.05, ETA: 113}
	if err := repo.UpsertAttemptObservation(&fulfillment.AttemptObservation{AttemptID: attempt.ID, Status: fulfillment.ObservationPresent, Torrent: torrent, ObservedAt: observedAt}); err != nil {
		t.Fatal(err)
	}
	return attempt
}

func TestDownloadsProjectsActiveEpisodeAttempt(t *testing.T) {
	svc, db := newOperationService(t)
	show := seedOperationShow(t, svc, 71)
	intentID := seedEpisodeIntent(t, db, 71, 1, 1, fulfillment.IntentAttempting, fulfillment.ReasonAttemptCreated, 3)
	seedEpisodeDownloadAttempt(t, db, intentID, fulfillment.AttemptActive, time.Now().UTC())

	rows, err := svc.Downloads("active", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("active scope = %#v, want one episode row", rows)
	}
	row := rows[0]
	if row.MediaType != "episode" {
		t.Fatalf("mediaType = %q, want episode", row.MediaType)
	}
	if row.Show == nil || row.Show.ID != show.ID || row.Show.Title != show.Title {
		t.Fatalf("show = %#v, want seeded show", row.Show)
	}
	if row.Episode == nil || row.Episode.Season != 1 || row.Episode.Episode != 1 || row.Episode.Title != "Pilot" {
		t.Fatalf("episode = %#v, want S01E01 Pilot", row.Episode)
	}
	if !row.Active {
		t.Fatalf("row not active: %#v", row)
	}
	if row.Attempt == nil || row.Attempt.Release != "Ops.S01E01.1080p.WEB.x264-GRP" || row.Attempt.DownloadState != string(downloader.StateDownloading) || row.Attempt.Speed != 8_000_000 {
		t.Fatalf("attempt = %#v, want release + telemetry", row.Attempt)
	}
	// The Downloads page renders a row's action buttons straight from this field.
	if len(row.Actions) == 0 {
		t.Fatalf("episode download row has no actions: %#v", row)
	}
	if row.Version == 0 {
		t.Fatalf("episode download row has no version for optimistic-concurrency actions: %#v", row)
	}
}

func TestDownloadsScopesIncludeEpisodeRows(t *testing.T) {
	svc, db := newOperationService(t)
	now := time.Now().UTC()

	_ = seedOperationShow(t, svc, 72)
	activeIntent := seedEpisodeIntent(t, db, 72, 1, 1, fulfillment.IntentAttempting, fulfillment.ReasonAttemptCreated, 3)
	seedEpisodeDownloadAttempt(t, db, activeIntent, fulfillment.AttemptActive, now)

	doneIntent := seedEpisodeIntent(t, db, 72, 1, 2, fulfillment.IntentFulfilled, fulfillment.ReasonFulfilledViaImport, 3)
	seedEpisodeDownloadAttempt(t, db, doneIntent, fulfillment.AttemptImported, now.Add(-time.Hour))

	active, err := svc.Downloads("active", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].Episode.Episode != 1 || !active[0].Active {
		t.Fatalf("active scope = %#v, want only S01E01", active)
	}

	recent, err := svc.Downloads("recent", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 1 || recent[0].Episode.Episode != 2 || recent[0].Active {
		t.Fatalf("recent scope = %#v, want only finished S01E02", recent)
	}
	if recent[0].FinishedAt == "" {
		t.Fatalf("recent row missing finishedAt: %#v", recent[0])
	}

	all, err := svc.Downloads("all", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("all scope = %#v, want both episode rows", all)
	}
	if all[0].Active == all[1].Active {
		t.Fatalf("all scope should lead with the active row: %#v", all)
	}
	if _, err := svc.Downloads("bogus", true, nil); err == nil {
		t.Fatal("invalid scope accepted")
	}
}

func TestDownloadsShowEpisodesThatNeedTheUserBeforeAnyDownload(t *testing.T) {
	svc, db := newOperationService(t)
	_ = seedOperationShow(t, svc, 73)
	seedEpisodeIntent(t, db, 73, 1, 1, fulfillment.IntentNeedsAttention, fulfillment.ReasonNeedsAttentionNoCandidates, 3)
	seedEpisodeIntent(t, db, 73, 1, 2, fulfillment.IntentWanted, fulfillment.ReasonIntentCreated, 3)

	rows, err := svc.Downloads("active", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Episode == nil || rows[0].Episode.Episode != 1 || rows[0].Attempt != nil {
		t.Fatalf("active rows = %#v, want only the episode that needs the user, with no attempt", rows)
	}
}

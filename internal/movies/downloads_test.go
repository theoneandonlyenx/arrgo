package movies

import (
	"fmt"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

func seedDownloadAttempt(t *testing.T, repo *fulfillment.Repository, movie *Movie, intent *fulfillment.Intent, attemptState fulfillment.AttemptState, observedAt time.Time) *fulfillment.DownloadAttempt {
	t.Helper()
	run := &fulfillment.SearchRun{IntentID: intent.ID, Trigger: fulfillment.TriggerAuto, Query: movie.Title, State: fulfillment.SearchCompleted, StartedAt: observedAt}
	if err := repo.CreateSearchRun(run); err != nil {
		t.Fatal(err)
	}
	candidate := &fulfillment.ReleaseCandidate{SearchRunID: run.ID, InfoHash: movie.Title + "-hash", Indexer: "eztv", Title: movie.Title + ".2026.1080p.WEB.x264-GRP", SizeBytes: 5_000_000_000, Seeds: 120, Peers: 40, Accepted: true, Score: 34, Rank: 1}
	if err := repo.CreateCandidate(candidate); err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, CandidateID: candidate.ID, AttemptNumber: 1, InfoHash: candidate.InfoHash, State: attemptState, Reason: "seed", DownloaderHash: candidate.InfoHash, Progress: 0.0}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	torrent := downloader.Torrent{Hash: candidate.InfoHash, Name: candidate.Title, State: downloader.StateDownloading, Progress: 0.42, Size: 5_000_000_000, Speed: 12_500_000, AmountLeft: 2_900_000_000, ConnectedSeeds: 8, ConnectedPeers: 3, SwarmSeeds: 120, SwarmPeers: 40, Ratio: 0.1, ETA: 232}
	if err := repo.UpsertAttemptObservation(&fulfillment.AttemptObservation{AttemptID: attempt.ID, Status: fulfillment.ObservationPresent, Torrent: torrent, ObservedAt: observedAt}); err != nil {
		t.Fatal(err)
	}
	return attempt
}

func TestDownloadsScopesAndSorts(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	repo := fulfillment.NewRepository(db.DB)
	now := time.Now().UTC()

	movieA := &Movie{TmdbID: 51, Title: "Active Movie", Year: 2026, Monitored: true, QualityProfileID: 1}
	if err := svc.repo.Create(movieA); err != nil {
		t.Fatal(err)
	}
	intentA := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:51", Title: movieA.Title, Year: movieA.Year, Monitored: true, State: fulfillment.IntentWanted, Reason: fulfillment.ReasonCandidatesReady, PolicyVersion: 3, CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateIntent(intentA); err != nil {
		t.Fatal(err)
	}
	movieA.FulfillmentIntentID = intentA.ID
	if err := NewRepository(db).Update(movieA); err != nil {
		t.Fatal(err)
	}
	attemptA := seedDownloadAttempt(t, repo, movieA, intentA, fulfillment.AttemptActive, now)

	movieB := &Movie{TmdbID: 52, Title: "Done Movie", Year: 2026, Monitored: true, QualityProfileID: 1}
	if err := svc.repo.Create(movieB); err != nil {
		t.Fatal(err)
	}
	intentB := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:52", Title: movieB.Title, Year: movieB.Year, Monitored: true, State: fulfillment.IntentFulfilled, Reason: fulfillment.ReasonFulfilledViaImport, PolicyVersion: 3, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour)}
	if err := repo.CreateIntent(intentB); err != nil {
		t.Fatal(err)
	}
	movieB.FulfillmentIntentID = intentB.ID
	if err := NewRepository(db).Update(movieB); err != nil {
		t.Fatal(err)
	}
	seedDownloadAttempt(t, repo, movieB, intentB, fulfillment.AttemptImported, now.Add(-time.Hour))

	// Orphan intent with downloader activity but no movie: must never surface.
	intentOrphan := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:53", Title: "Orphan", Year: 2026, Monitored: true, State: fulfillment.IntentWanted, Reason: fulfillment.ReasonCandidatesReady, PolicyVersion: 3, CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateIntent(intentOrphan); err != nil {
		t.Fatal(err)
	}
	orphanRun := &fulfillment.SearchRun{IntentID: intentOrphan.ID, Trigger: fulfillment.TriggerAuto, Query: "Orphan", State: fulfillment.SearchCompleted, StartedAt: now}
	if err := repo.CreateSearchRun(orphanRun); err != nil {
		t.Fatal(err)
	}
	orphanCandidate := &fulfillment.ReleaseCandidate{SearchRunID: orphanRun.ID, InfoHash: "orphan-hash", Indexer: "eztv", Title: "Orphan.2026.1080p.WEB.x264-GRP", SizeBytes: 4_000_000_000, Seeds: 5, Peers: 2, Accepted: true, Score: 20, Rank: 1}
	if err := repo.CreateCandidate(orphanCandidate); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateAttempt(&fulfillment.DownloadAttempt{IntentID: intentOrphan.ID, CandidateID: orphanCandidate.ID, AttemptNumber: 1, InfoHash: "orphan-hash", State: fulfillment.AttemptActive, Reason: "seed", DownloaderHash: "orphan-hash", Progress: 0.1}); err != nil {
		t.Fatal(err)
	}

	active, err := svc.Downloads("active", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].Movie.ID != movieA.ID || !active[0].Active {
		t.Fatalf("active scope = %#v, want only movie A", active)
	}
	if active[0].Attempt == nil || active[0].Attempt.Release != movieA.Title+".2026.1080p.WEB.x264-GRP" || active[0].Attempt.DownloadState != string(downloader.StateDownloading) || active[0].Attempt.Speed != 12_500_000 {
		t.Fatalf("active row attempt = %#v, want release + telemetry", active[0].Attempt)
	}
	if len(active[0].Actions) == 0 || active[0].Actions[0].Name != "retry" {
		t.Fatalf("active row actions = %#v, want retry", active[0].Actions)
	}
	if active[0].Movie.ID != movieA.ID {
		t.Fatalf("attempt id mismatch: attemptA.IntentID=%d row intent movie=%d", attemptA.IntentID, active[0].Movie.ID)
	}

	recent, err := svc.Downloads("recent", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 1 || recent[0].Movie.ID != movieB.ID || recent[0].Active {
		t.Fatalf("recent scope = %#v, want only movie B", recent)
	}
	if recent[0].FinishedAt == "" {
		t.Fatalf("recent row missing finishedAt: %#v", recent[0])
	}
	if len(recent[0].Actions) != 0 {
		t.Fatalf("fulfilled row actions = %#v, want none", recent[0].Actions)
	}

	all, err := svc.Downloads("all", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].Movie.ID != movieA.ID || all[1].Movie.ID != movieB.ID {
		t.Fatalf("all scope = %#v, want A then B", all)
	}
	if all[0].Active == all[1].Active {
		t.Fatalf("all scope should lead with the active row: %#v", all)
	}
}

func TestDownloadsProjectsRankingAndSwitchDecisions(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	repo := fulfillment.NewRepository(db.DB)
	now := time.Now().UTC()

	movieA := &Movie{TmdbID: 61, Title: "Ranked Movie", Year: 2026, Monitored: true, QualityProfileID: 1}
	if err := svc.repo.Create(movieA); err != nil {
		t.Fatal(err)
	}
	intentA := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:61", Title: movieA.Title, Year: movieA.Year, Monitored: true, State: fulfillment.IntentWanted, Reason: fulfillment.ReasonCandidatesReady, PolicyVersion: 3, CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateIntent(intentA); err != nil {
		t.Fatal(err)
	}
	movieA.FulfillmentIntentID = intentA.ID
	if err := NewRepository(db).Update(movieA); err != nil {
		t.Fatal(err)
	}
	attemptA := seedDownloadAttempt(t, repo, movieA, intentA, fulfillment.AttemptActive, now)
	currentHash := attemptA.InfoHash
	otherHash := "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"

	for _, e := range []*fulfillment.CandidateReservoirEntry{
		{IntentID: intentA.ID, InfoHash: currentHash, Title: movieA.Title + ".2026.1080p.WEB.x264-GRP", Indexers: []string{"eztv"}, Score: 34, Rank: 1, Accepted: true, PolicyVersion: 3, FirstSeenAt: now, LastSeenAt: now},
		{IntentID: intentA.ID, InfoHash: otherHash, Title: movieA.Title + ".2026.720p.WEB.x264-GRP", Indexers: []string{"eztv"}, Score: 90, Rank: 2, Accepted: true, PolicyVersion: 3, FirstSeenAt: now, LastSeenAt: now},
	} {
		if err := repo.UpsertReservoirEntry(e); err != nil {
			t.Fatal(err)
		}
	}

	rankings := []*fulfillment.CandidateDownloadRanking{
		{IntentID: intentA.ID, CanonicalHash: currentHash, SearchScore: 34, SearchRank: 1, NormalizedSearchPrior: 20, DownloadScore: 55, ScorePolicyVersion: 3, Evidence: []byte(`{"completion_score":20,"predicted_seconds":1800}`), Disposition: fulfillment.CandidateCurrent, LastAttemptID: attemptA.ID, PredictedRemainingSeconds: 1800, ObservedRollingSpeedBytesPerSecond: 12_500_000, ConnectedSources: 8, Availability: 1, CreatedAt: now, UpdatedAt: now},
		{IntentID: intentA.ID, CanonicalHash: otherHash, SearchScore: 90, SearchRank: 2, NormalizedSearchPrior: 80, DownloadScore: 100, ScorePolicyVersion: 3, Evidence: []byte(`{}`), Disposition: fulfillment.CandidateCooling, CooldownUntil: now.Add(30 * time.Minute), LastAttemptID: 0, CreatedAt: now, UpdatedAt: now},
	}
	for _, r := range rankings {
		if err := repo.UpsertCandidateDownloadRanking(r); err != nil {
			t.Fatal(err)
		}
	}

	trial := &fulfillment.CandidateSwitchDecision{IntentID: intentA.ID, FromAttemptID: attemptA.ID, ToAttemptID: 0, FromHash: currentHash, ToHash: otherHash, DecisionKind: fulfillment.SwitchTrial, FromScore: 55, ToScore: 100, Margin: 15, Reason: "superior_alternative", Evidence: []byte(`{}`), PolicyVersion: 3, IdempotencyKey: "trial-key", CreatedAt: now.Add(-time.Hour)}
	ret := &fulfillment.CandidateSwitchDecision{IntentID: intentA.ID, FromAttemptID: 0, ToAttemptID: attemptA.ID, FromHash: otherHash, ToHash: currentHash, DecisionKind: fulfillment.SwitchReturn, FromScore: 100, ToScore: 55, Margin: 20, Reason: "better_progress", Evidence: []byte(`{}`), PolicyVersion: 3, IdempotencyKey: "return-key", CreatedAt: now}
	for _, d := range []*fulfillment.CandidateSwitchDecision{trial, ret} {
		if err := repo.RecordCandidateSwitchDecision(d); err != nil {
			t.Fatal(err)
		}
	}

	rows, err := svc.Downloads("active", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("active scope = %#v, want 1 row", rows)
	}
	row := rows[0]
	if row.PredictedRemainingSeconds != 1800 {
		t.Fatalf("predictedRemainingSeconds=%d want 1800", row.PredictedRemainingSeconds)
	}
	if len(row.SwitchDecisions) != 2 {
		t.Fatalf("switchDecisions=%#v want 2", row.SwitchDecisions)
	}
	first := row.SwitchDecisions[0]
	if first.Kind != "return" || first.FromRelease != movieA.Title+".2026.720p.WEB.x264-GRP" || first.ToRelease != movieA.Title+".2026.1080p.WEB.x264-GRP" || first.ActivationState != "pending" || first.FromScore != 100 || first.Margin != 20 {
		t.Fatalf("newest decision=%#v want return with resolved titles and pending activation", first)
	}

	ops, err := svc.Operations(movieA.ID, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops.Candidates) != 2 {
		t.Fatalf("candidates=%#v want 2", ops.Candidates)
	}
	current := ops.Candidates[0]
	if current.SearchScore != 20 || current.DownloadScore != 55 || current.DownloadDisposition != "current" || current.PredictedRemainingSeconds != 1800 {
		t.Fatalf("current candidate=%#v want search/download score + disposition + prediction", current)
	}
	if len(current.DownloadComponents) == 0 || current.DownloadComponents[0].Name != "completion" {
		t.Fatalf("current candidate downloadComponents=%#v want decoded evidence", current.DownloadComponents)
	}
	cooling := ops.Candidates[1]
	if cooling.DownloadDisposition != "cooling" || cooling.CooldownUntil == "" {
		t.Fatalf("cooling candidate=%#v want disposition + cooldown window", cooling)
	}
}

func TestDownloadsInvalidScope(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	if _, err := svc.Downloads("bogus", true, nil); err == nil {
		t.Fatal("invalid scope accepted")
	}
}

func TestDownloadsShowRequestsThatHaveNotReachedTheDownloader(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	repo := fulfillment.NewRepository(db.DB)
	now := time.Now().UTC()
	seed := func(tmdb int, title string, state fulfillment.IntentState, reason string, release time.Time) {
		t.Helper()
		movie := &Movie{TmdbID: tmdb, Title: title, Year: 2026, Monitored: true, QualityProfileID: 1, ReleaseAt: release, DigitalReleaseAt: release}
		if err := svc.repo.Create(movie); err != nil {
			t.Fatal(err)
		}
		intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: fmt.Sprintf("tmdb:%d", tmdb), Title: title, Year: 2026, Monitored: true, State: state, Reason: reason, PolicyVersion: 1, CreatedAt: now, UpdatedAt: now}
		if err := repo.CreateIntent(intent); err != nil {
			t.Fatal(err)
		}
		movie.FulfillmentIntentID = intent.ID
		if err := NewRepository(db).Update(movie); err != nil {
			t.Fatal(err)
		}
	}
	seed(61, "Just Requested", fulfillment.IntentWanted, fulfillment.ReasonIntentCreated, now.Add(-365*24*time.Hour))
	seed(62, "Nothing Found", fulfillment.IntentNeedsAttention, fulfillment.ReasonNeedsAttentionNoCandidates, now.Add(-365*24*time.Hour))
	seed(63, "Not Out Yet", fulfillment.IntentWanted, fulfillment.ReasonIntentCreated, now.Add(90*24*time.Hour))

	rows, err := svc.Downloads("active", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	titles := map[string]bool{}
	for _, row := range rows {
		titles[row.Movie.Title] = true
		if row.Attempt != nil {
			t.Fatalf("row %q has an attempt it never made: %+v", row.Movie.Title, row.Attempt)
		}
	}
	if !titles["Just Requested"] || !titles["Nothing Found"] {
		t.Fatalf("active rows = %v, want the new request and the one that needs the user", titles)
	}
	if titles["Not Out Yet"] {
		t.Fatal("a movie waiting for its release date is not something ArrGo is fetching yet")
	}
}

package movies

import (
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

func TestOperationsProjectsOnlyStateGuidedMovieControls(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	movie := &Movie{TmdbID: 42, Title: "Operations", Year: 2026, Monitored: true, QualityProfileID: 1}
	if err := svc.repo.Create(movie); err != nil {
		t.Fatal(err)
	}

	withoutIntent, err := svc.Operations(movie.ID, true, nil)
	if err != nil || withoutIntent.State != "not_requested" || len(withoutIntent.Actions) != 0 {
		t.Fatalf("without intent = %#v, %v", withoutIntent, err)
	}

	now := time.Now().UTC()
	repo := fulfillment.NewRepository(db.DB)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:42", Title: movie.Title, Year: movie.Year, Monitored: true, State: fulfillment.IntentNeedsAttention, Reason: fulfillment.ReasonNeedsAttentionNoCandidates, PolicyVersion: 3, CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	movie.FulfillmentIntentID = intent.ID
	if err := NewRepository(db).Update(movie); err != nil {
		t.Fatal(err)
	}

	operations, err := svc.Operations(movie.ID, true, &fulfillment.DownloaderHealth{Name: "qBittorrent", State: "degraded", Reason: "connection refused"})
	if err != nil {
		t.Fatal(err)
	}
	if operations.Version != 3 || operations.Degradation == nil || operations.Degradation.Reason != "connection refused" {
		t.Fatalf("operations = %#v", operations)
	}
	if len(operations.Actions) == 0 || operations.Actions[0].Name != "retry" || operations.Actions[0].Enabled {
		t.Fatalf("actions = %#v, want disabled retry", operations.Actions)
	}
	if _, err := operations.Command("cancel_intent", 0); err == nil {
		t.Fatal("degraded action unexpectedly accepted")
	}
}

func TestOperationsProjectsScoreComponentsFromCorruptEvidence(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	movie := &Movie{TmdbID: 44, Title: "Corrupt evidence", Year: 2026, Monitored: true, QualityProfileID: 1}
	if err := svc.repo.Create(movie); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	repo := fulfillment.NewRepository(db.DB)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:44", Title: movie.Title, Year: movie.Year, Monitored: true, State: fulfillment.IntentWanted, Reason: fulfillment.ReasonCandidatesReady, PolicyVersion: 3, CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	movie.FulfillmentIntentID = intent.ID
	if err := NewRepository(db).Update(movie); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertReservoirEntry(&fulfillment.CandidateReservoirEntry{IntentID: intent.ID, InfoHash: "broken", Title: "Broken evidence", Accepted: true, Rank: 1, PolicyVersion: 3, PolicyEvidence: []byte("not json"), FirstSeenAt: now, LastSeenAt: now}); err != nil {
		t.Fatal(err)
	}
	operations, err := svc.Operations(movie.ID, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(operations.Candidates) != 1 || len(operations.Candidates[0].Components) != 0 {
		t.Fatalf("corrupt evidence projection = %#v, want no components and no failure", operations.Candidates)
	}
}

func TestOperationsMakesOnlyAcceptedCandidatesSelectable(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	movie := &Movie{TmdbID: 43, Title: "Candidate controls", Year: 2026, Monitored: true, QualityProfileID: 1}
	if err := svc.repo.Create(movie); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	repo := fulfillment.NewRepository(db.DB)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:43", Title: movie.Title, Year: movie.Year, Monitored: true, State: fulfillment.IntentWanted, Reason: fulfillment.ReasonCandidatesReady, PolicyVersion: 3, CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	movie.FulfillmentIntentID = intent.ID
	if err := NewRepository(db).Update(movie); err != nil {
		t.Fatal(err)
	}
	acceptedEvidence := []byte(`{"policyVersion":3,"accepted":true,"rejections":[],"total":34,"components":[{"name":"codec","score":15,"detail":"x264 preferred"},{"name":"quality","score":15,"detail":"preferred quality"},{"name":"size","score":4,"detail":"close to preferred size"}]}`)
	for _, entry := range []*fulfillment.CandidateReservoirEntry{
		{IntentID: intent.ID, InfoHash: "accepted", Title: "Accepted", Accepted: true, Rank: 1, PolicyVersion: 3, PolicyEvidence: acceptedEvidence, FirstSeenAt: now, LastSeenAt: now},
		{IntentID: intent.ID, InfoHash: "rejected", Title: "Rejected", Accepted: false, RejectReason: "wrong quality", Rank: 2, PolicyVersion: 3, FirstSeenAt: now, LastSeenAt: now},
	} {
		if err := repo.UpsertReservoirEntry(entry); err != nil {
			t.Fatal(err)
		}
	}

	operations, err := svc.Operations(movie.ID, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !operations.Candidates[0].Selectable || operations.Candidates[1].Selectable {
		t.Fatalf("candidate selection = %#v, want only accepted candidate selectable", operations.Candidates)
	}
	if len(operations.Candidates[0].Components) != 3 || operations.Candidates[0].Components[0].Name != "codec" || operations.Candidates[0].Components[0].Score != 15 || operations.Candidates[0].Components[0].Detail != "x264 preferred" {
		t.Fatalf("candidate components = %#v, want decoded codec/quality/size breakdown", operations.Candidates[0].Components)
	}
	if len(operations.Candidates[1].Components) != 0 {
		t.Fatalf("evidence-less candidate components = %#v, want none", operations.Candidates[1].Components)
	}
	if _, err := operations.Command("choose_candidate", 2); err == nil {
		t.Fatal("rejected candidate unexpectedly commandable")
	}
}

func TestOperationsProjectsReleaseTelemetryAndSeerrLink(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	movie := &Movie{TmdbID: 45, Title: "Live telemetry", Year: 2026, Monitored: true, QualityProfileID: 1}
	if err := svc.repo.Create(movie); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	repo := fulfillment.NewRepository(db.DB)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:45", Title: movie.Title, Year: movie.Year, Monitored: true, State: fulfillment.IntentWanted, Reason: fulfillment.ReasonCandidatesReady, PolicyVersion: 3, CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	movie.FulfillmentIntentID = intent.ID
	if err := NewRepository(db).Update(movie); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.UpdateSeerrIntegration(fulfillment.SeerrIntegrationInput{BaseURL: "http://seerr:5055", PublicURL: "https://requests.example.com", APIKey: "secret", Enabled: true, TimeoutSeconds: 15, MinimumVersionMajor: 3, RateLimitSeconds: 1}, 0, now); err != nil {
		t.Fatal(err)
	}
	server, err := repo.EnsureExternalServer(&fulfillment.ExternalServer{Source: "seerr", ServerKey: "seerr:default", BaseURL: "http://seerr:5055", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateExternalLink(&fulfillment.ExternalLink{IntentID: intent.ID, ServerID: server.ID, Source: "seerr", RequestID: "77", UserID: "user-9", UserDisplayName: "Ada Lovelace", URL: "http://seerr:5055/request/77", RemoteStatus: "pendingapproval", LastSyncAt: now}); err != nil {
		t.Fatal(err)
	}
	entry := &fulfillment.CandidateReservoirEntry{IntentID: intent.ID, InfoHash: "abc", Title: "Telemetry.2026.1080p.WEB.x264-GRP", Accepted: true, Rank: 1, PolicyVersion: 3, FirstSeenAt: now, LastSeenAt: now}
	if err := repo.UpsertReservoirEntry(entry); err != nil {
		t.Fatal(err)
	}
	run := &fulfillment.SearchRun{IntentID: intent.ID, Trigger: fulfillment.TriggerAuto, Query: "Telemetry 2026", State: fulfillment.SearchCompleted, StartedAt: now}
	if err := repo.CreateSearchRun(run); err != nil {
		t.Fatal(err)
	}
	candidate := &fulfillment.ReleaseCandidate{SearchRunID: run.ID, InfoHash: "abc", Indexer: "eztv", Title: "Telemetry.2026.1080p.WEB.x264-GRP", SizeBytes: 5_000_000_000, Seeds: 120, Peers: 40, Accepted: true, Score: 34, Rank: 1}
	if err := repo.CreateCandidate(candidate); err != nil {
		t.Fatal(err)
	}
	entry.SourceCandidateID = candidate.ID
	if err := repo.UpsertReservoirEntry(entry); err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, CandidateID: candidate.ID, AttemptNumber: 1, InfoHash: "abc", State: fulfillment.AttemptActive, Reason: fulfillment.ReasonAttemptObservedActive, DownloaderHash: "abc", Progress: 0.42}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	torrent := downloader.Torrent{Hash: "abc", Name: "Telemetry.2026.1080p.WEB.x264-GRP", State: downloader.StateDownloading, Progress: 0.42, Size: 5_000_000_000, Speed: 12_500_000, AmountLeft: 2_900_000_000, ConnectedSeeds: 8, ConnectedPeers: 3, SwarmSeeds: 120, SwarmPeers: 40, Ratio: 0.1, ETA: 232}
	if err := repo.UpsertAttemptObservation(&fulfillment.AttemptObservation{AttemptID: attempt.ID, Status: fulfillment.ObservationPresent, Torrent: torrent, ObservedAt: now}); err != nil {
		t.Fatal(err)
	}

	operations, err := svc.Operations(movie.ID, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if operations.Attempt == nil || operations.Attempt.Release != "Telemetry.2026.1080p.WEB.x264-GRP" || operations.Attempt.DownloadState != string(downloader.StateDownloading) {
		t.Fatalf("attempt projection = %#v, want release + download state", operations.Attempt)
	}
	if operations.Attempt.Speed != 12_500_000 || operations.Attempt.Seeds != 8 || operations.Attempt.Peers != 3 || operations.Attempt.SizeBytes != 5_000_000_000 || operations.Attempt.AmountLeft != 2_900_000_000 {
		t.Fatalf("telemetry projection = %#v", operations.Attempt)
	}
	if len(operations.Candidates) != 1 || operations.Candidates[0].SizeBytes != 5_000_000_000 || operations.Candidates[0].Seeds != 120 {
		t.Fatalf("candidates = %#v, want the advertised size and seeders", operations.Candidates)
	}
	if len(operations.External) != 1 || operations.External[0].Requester != "Ada Lovelace" || operations.External[0].URL != "https://requests.example.com/request/77" || operations.External[0].Status != "pendingapproval" {
		t.Fatalf("external projection = %#v, want requester + rewritten public URL", operations.External)
	}
}

func TestOperationsLetsTheUserPickAReleaseDuringADownload(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()
	svc := NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil)
	movie := &Movie{TmdbID: 46, Title: "Pick during download", Year: 2026, Monitored: true, QualityProfileID: 1}
	if err := svc.repo.Create(movie); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	repo := fulfillment.NewRepository(db.DB)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:46", Title: movie.Title, Year: movie.Year, Monitored: true, State: fulfillment.IntentAttempting, Reason: fulfillment.ReasonCandidateSelected, PolicyVersion: 3, CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	movie.FulfillmentIntentID = intent.ID
	if err := NewRepository(db).Update(movie); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []*fulfillment.CandidateReservoirEntry{
		{IntentID: intent.ID, InfoHash: "downloading", Title: "Downloading", Accepted: true, Rank: 1, PolicyVersion: 3, FirstSeenAt: now, LastSeenAt: now},
		{IntentID: intent.ID, InfoHash: "better", Title: "Better", Accepted: true, Rank: 2, PolicyVersion: 3, FirstSeenAt: now, LastSeenAt: now},
	} {
		if err := repo.UpsertReservoirEntry(entry); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.CreateAttempt(&fulfillment.DownloadAttempt{IntentID: intent.ID, AttemptNumber: 1, InfoHash: "downloading", State: fulfillment.AttemptActive, Reason: fulfillment.ReasonAttemptObservedActive}); err != nil {
		t.Fatal(err)
	}

	operations, err := svc.Operations(movie.ID, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !operations.Candidates[1].Selectable {
		t.Fatalf("candidates = %#v, want accepted releases selectable while a download runs", operations.Candidates)
	}
	if _, err := operations.Command("choose_candidate", 2); err != nil {
		t.Fatalf("choose a release during a download: %v", err)
	}
}

package movies

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

func newMovieControllerEntry(t *testing.T, evidence indexer.PolicyEvaluation) (*QualityController, *Movie, *fulfillment.CandidateReservoirEntry) {
	t.Helper()
	db := newTestDB(t)
	t.Cleanup(func() { db.Close() })
	movieRepo := NewRepository(db)
	qualitySvc := quality.NewService(quality.NewRepository(db))
	profile, err := qualitySvc.Get(1)
	if err != nil || profile == nil {
		t.Fatalf("load profile: %v", err)
	}
	for i := range profile.Items {
		if profile.Items[i].QualityID == 1 {
			profile.Items[i].Allowed = false
		}
	}
	if err := qualitySvc.Update(profile); err != nil {
		t.Fatal(err)
	}
	if profile, err = qualitySvc.Get(1); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	clock := removalClock{now: now}
	fulfillRepo := fulfillment.NewRepository(db.DB)
	movie := &Movie{TmdbID: 5150, Title: "Controller Matrix", Year: 2026, Monitored: true, QualityProfileID: profile.ID}
	if err := movieRepo.Create(movie); err != nil {
		t.Fatal(err)
	}
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:5150", Title: movie.Title, Year: movie.Year, Monitored: true, State: fulfillment.IntentWanted, PolicyVersion: profile.PolicyVersion, CreatedAt: now, UpdatedAt: now}
	if err := fulfillRepo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	movie.FulfillmentIntentID = intent.ID
	if err := movieRepo.Update(movie); err != nil {
		t.Fatal(err)
	}
	controller, err := NewQualityController(movieRepo, fulfillRepo, fulfillment.NewEngine(fulfillRepo, clock, nil), qualitySvc)
	if err != nil {
		t.Fatal(err)
	}
	hash := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	parsed, err := json.Marshal(struct {
		Release parser.ParsedRelease `json:"release"`
	}{parser.ParsedRelease{Title: "Controller Matrix", Source: "WEB-DL", Resolution: "1080p"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal([]indexer.Torrent{{Magnet: "magnet:?xt=urn:btih:" + hash}})
	if err != nil {
		t.Fatal(err)
	}
	evidence.Accepted = true
	evidenceJSON, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	entry := &fulfillment.CandidateReservoirEntry{IntentID: intent.ID, InfoHash: hash, Title: "Controller.Matrix.2026.1080p.WEB-DL", Accepted: true, Rank: 1, Parsed: parsed, Raw: string(raw), PolicyEvidence: evidenceJSON, PolicyVersion: profile.PolicyVersion, FirstSeenAt: now, LastSeenAt: now}
	if err := fulfillRepo.UpsertReservoirEntry(entry); err != nil {
		t.Fatal(err)
	}
	return controller, movie, entry
}

func TestQualityControllerUsesEvaluatedQualityNotParsedSource(t *testing.T) {
	controller, movie, entry := newMovieControllerEntry(t, indexer.PolicyEvaluation{QualityID: 1})

	attempt, decision, err := controller.Select(movie.ID, entry, "movie:controller", "evaluated-unknown")
	if err != nil {
		t.Fatal(err)
	}
	if attempt != nil || decision.Reason != "quality_not_allowed" {
		t.Fatalf("evaluated Unknown quality must be judged as Unknown, attempt=%v decision=%#v", attempt, decision)
	}
}

func TestQualityControllerAcceptsEvaluatedQuality(t *testing.T) {
	controller, movie, entry := newMovieControllerEntry(t, indexer.PolicyEvaluation{QualityID: 9})

	attempt, decision, err := controller.Select(movie.ID, entry, "movie:controller", "evaluated-webdl")
	if err != nil || attempt == nil {
		t.Fatalf("expected grab, attempt=%v decision=%#v err=%v", attempt, decision, err)
	}
}

func TestQualityControllerRequiresEvaluatedQuality(t *testing.T) {
	controller, movie, entry := newMovieControllerEntry(t, indexer.PolicyEvaluation{})

	attempt, decision, err := controller.Select(movie.ID, entry, "movie:controller", "no-quality")
	if err != nil {
		t.Fatal(err)
	}
	if attempt != nil || decision.Reason != "profile_recheck_required" {
		t.Fatalf("missing evaluated quality must force a recheck, attempt=%v decision=%#v", attempt, decision)
	}
}

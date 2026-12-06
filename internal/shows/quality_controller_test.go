package shows

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

type qualityControllerFixture struct {
	db         *database.DB
	shows      *Repository
	fulfill    *fulfillment.Repository
	engine     *fulfillment.Engine
	quality    *quality.Service
	controller *EpisodeQualityController
	show       *Show
	intent     *fulfillment.Intent
	clock      *lifecycleClock
}

func newQualityControllerFixture(t *testing.T) *qualityControllerFixture {
	t.Helper()
	db := newTestDB(t)
	t.Cleanup(func() { db.Close() })
	showsRepo := NewRepository(db)
	fulfillRepo := fulfillment.NewRepository(db.DB)
	clock := &lifecycleClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	engine := fulfillment.NewEngine(fulfillRepo, clock, nil)
	qualitySvc := quality.NewService(quality.NewRepository(db))
	controller, err := NewEpisodeQualityController(showsRepo, fulfillRepo, engine, qualitySvc, nil)
	if err != nil {
		t.Fatal(err)
	}
	show := &Show{TmdbID: 1396, Title: "Breaking Bad", Year: 2008, Monitored: true, QualityProfileID: 1, RootFolderPath: "/shows", MonitoringMode: MonitoringModeAll, WatchOrder: WatchOrderStandard, Status: "Ended"}
	if err := showsRepo.Create(show); err != nil {
		t.Fatal(err)
	}
	if err := showsRepo.ReplaceInventory(show.ID,
		[]Season{{SeasonNumber: 1, Monitored: true, AiredEpisodeCount: 2}},
		[]Episode{
			{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 1, Title: "Pilot", AirDate: "2008-01-20"},
			{ShowID: show.ID, SeasonNumber: 1, EpisodeNumber: 2, Title: "Cat's in the Bag", AirDate: "2008-01-27"},
		}); err != nil {
		t.Fatal(err)
	}
	eps, err := showsRepo.Episodes(show.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ep := range eps {
		if err := showsRepo.SetEpisodeMonitored(ep.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	intent := &fulfillment.Intent{
		MediaType: fulfillment.MediaTypeEpisode, ExternalKey: fmt.Sprintf("tmdb:%d:s1e1", show.TmdbID),
		Title: "Breaking Bad S01E01", Year: 2008, QualityProfileID: 1, RootFolderPath: "/shows",
		State: fulfillment.IntentWanted, PolicyVersion: 1, CreatedAt: clock.Now(), UpdatedAt: clock.Now(),
	}
	if err := fulfillRepo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	return &qualityControllerFixture{db: db, shows: showsRepo, fulfill: fulfillRepo, engine: engine, quality: qualitySvc, controller: controller, show: show, intent: intent, clock: clock}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func acceptedEpisodeEntry(t *testing.T, fx *qualityControllerFixture, parsed parser.ParsedRelease) *fulfillment.CandidateReservoirEntry {
	t.Helper()
	return reservoirEntry(t, fx, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", parsed)
}

// reservoirEntry seeds one accepted reservoir row for the fixture's intent at
// a given hash, so a test can populate more than one candidate (for example a
// per-episode release and a season pack) and exercise the coverage solver's
// choice between them.
func reservoirEntry(t *testing.T, fx *qualityControllerFixture, hash string, parsed parser.ParsedRelease) *fulfillment.CandidateReservoirEntry {
	t.Helper()
	profile, err := fx.quality.Get(fx.show.QualityProfileID)
	if err != nil {
		t.Fatal(err)
	}
	entry := &fulfillment.CandidateReservoirEntry{
		IntentID: fx.intent.ID, InfoHash: hash, Title: parsed.Title, Accepted: true,
		Parsed: mustJSON(t, struct {
			Release    parser.ParsedRelease `json:"release"`
			Warnings   []string             `json:"warnings"`
			Confidence float64              `json:"confidence"`
		}{Release: parsed, Confidence: 0.9}),
		Raw:            string(mustJSON(t, []indexer.Torrent{{Magnet: "magnet:?xt=urn:btih:" + hash}})),
		PolicyEvidence: mustJSON(t, indexer.PolicyEvaluation{Accepted: true, QualityID: indexer.QualityIDFor(&parsed)}), PolicyVersion: profile.PolicyVersion,
		FirstSeenAt: fx.clock.Now(), LastSeenAt: fx.clock.Now(),
	}
	if err := fx.fulfill.UpsertReservoirEntry(entry); err != nil {
		t.Fatal(err)
	}
	return entry
}

func TestEpisodeQualityControllerFirstGrabAccepted(t *testing.T) {
	fx := newQualityControllerFixture(t)
	entry := acceptedEpisodeEntry(t, fx, parser.ParsedRelease{Title: "Breaking.Bad.S01E01.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p", Confidence: 0.9})

	attempt, decision, err := fx.controller.Select(fx.show.TmdbID, 1, 1, entry, "episode:controller", "first-grab")
	if err != nil {
		t.Fatal(err)
	}
	if attempt == nil {
		t.Fatalf("expected accepted first grab, got decision %#v", decision)
	}
	if !decision.Wanted || decision.Reason != "initial_selection" {
		t.Fatalf("unexpected decision: %#v", decision)
	}
	intent, err := fx.fulfill.GetIntent(fx.intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if intent.State != fulfillment.IntentAttempting {
		t.Fatalf("intent state after first grab = %s, want attempting", intent.State)
	}
}

func TestEpisodeQualityControllerSelectsSourcelessReleaseUnderProfileWithoutUnknown(t *testing.T) {
	fx := newQualityControllerFixture(t)
	fx.show.QualityProfileID = 2
	if err := fx.shows.Update(fx.show); err != nil {
		t.Fatal(err)
	}
	entry := acceptedEpisodeEntry(t, fx, parser.ParsedRelease{Title: "Breaking Bad", Resolution: "1080p", EpisodeSet: []parser.EpisodeRef{{Season: 1, Episode: 1}}, Confidence: 0.9})

	attempt, decision, err := fx.controller.Select(fx.show.TmdbID, 1, 1, entry, "episode:controller", "sourceless")
	if err != nil {
		t.Fatal(err)
	}
	if attempt == nil {
		t.Fatalf("sourceless 1080p release refused: %#v", decision)
	}
}

func TestEpisodeQualityControllerRejectsStaleProfile(t *testing.T) {
	fx := newQualityControllerFixture(t)
	entry := acceptedEpisodeEntry(t, fx, parser.ParsedRelease{Title: "Breaking.Bad.S01E01.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p"})
	entry.PolicyVersion = 0

	attempt, decision, err := fx.controller.Select(fx.show.TmdbID, 1, 1, entry, "episode:controller", "stale")
	if err != nil {
		t.Fatal(err)
	}
	if attempt != nil || decision.Reason != "profile_recheck_required" {
		t.Fatalf("expected stale profile reject, attempt=%v decision=%#v", attempt, decision)
	}
	intent, _ := fx.fulfill.GetIntent(fx.intent.ID)
	if intent.State != fulfillment.IntentWanted {
		t.Fatalf("stale reject must not change intent state, got %s", intent.State)
	}
}

func TestEpisodeQualityControllerRejectsPackWithUnwantedEpisode(t *testing.T) {
	fx := newQualityControllerFixture(t)
	eps, err := fx.shows.Episodes(fx.show.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ep := range eps {
		if ep.EpisodeNumber == 2 {
			if err := fx.shows.SetEpisodeMonitored(ep.ID, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	entry := acceptedEpisodeEntry(t, fx, parser.ParsedRelease{Title: "Breaking.Bad.S01E01E02.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p", EpisodeSet: []parser.EpisodeRef{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}}})

	attempt, decision, err := fx.controller.Select(fx.show.TmdbID, 1, 1, entry, "episode:controller", "pack")
	if err != nil {
		t.Fatal(err)
	}
	if attempt != nil || decision.Reason != "pack_contains_unwanted" {
		t.Fatalf("expected pack reject, attempt=%v decision=%#v", attempt, decision)
	}
}

func withSwarmViability(t *testing.T, fx *qualityControllerFixture, entry *fulfillment.CandidateReservoirEntry, score float64) {
	t.Helper()
	withComponents(t, fx, entry, indexer.ScoreComponent{Name: "swarm_viability", Score: score, Detail: "fixture"})
}

func withComponents(t *testing.T, fx *qualityControllerFixture, entry *fulfillment.CandidateReservoirEntry, components ...indexer.ScoreComponent) {
	t.Helper()
	var evaluation indexer.PolicyEvaluation
	if err := json.Unmarshal(entry.PolicyEvidence, &evaluation); err != nil {
		t.Fatal(err)
	}
	evaluation.Components = components
	entry.PolicyEvidence = mustJSON(t, evaluation)
	if err := fx.fulfill.UpsertReservoirEntry(entry); err != nil {
		t.Fatal(err)
	}
}

func TestEpisodeQualityControllerReplacesSeedWithWiderCoverageInSameSwarmTier(t *testing.T) {
	fx := newQualityControllerFixture(t)
	singleHash := "cccccccccccccccccccccccccccccccccccccccc"
	packHash := "dddddddddddddddddddddddddddddddddddddddd"
	single := reservoirEntry(t, fx, singleHash, parser.ParsedRelease{
		Title: "Breaking.Bad.S01E01.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p", Confidence: 1,
	})
	pack := reservoirEntry(t, fx, packHash, parser.ParsedRelease{
		Title: "Breaking.Bad.S01.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p", MediaKind: parser.MediaKindSeasonPack,
		EpisodeSet: []parser.EpisodeRef{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}}, Confidence: 1,
	})
	withSwarmViability(t, fx, single, 200000)
	withSwarmViability(t, fx, pack, 200000)

	attempt, decision, err := fx.controller.Select(fx.show.TmdbID, 1, 1, single, "episode:controller", "coverage-pack-preferred")
	if err != nil {
		t.Fatal(err)
	}
	if attempt == nil || attempt.InfoHash != packHash {
		t.Fatalf("attempt = %+v decision = %#v, want the season pack", attempt, decision)
	}
}

func TestEpisodeQualityControllerKeepsSeedOverWiderLowerQualityRelease(t *testing.T) {
	for _, test := range []struct {
		name                     string
		seedQuality, wideQuality float64
		wantWide                 bool
	}{
		{"less preferred quality", 30000, 10000, false},
		{"same quality", 30000, 30000, true},
		{"more preferred quality", 10000, 30000, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fx := newQualityControllerFixture(t)
			singleHash := "cccccccccccccccccccccccccccccccccccccccc"
			wideHash := "dddddddddddddddddddddddddddddddddddddddd"
			single := reservoirEntry(t, fx, singleHash, parser.ParsedRelease{
				Title: "Breaking.Bad.S01E01.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p", Confidence: 1,
			})
			wide := reservoirEntry(t, fx, wideHash, parser.ParsedRelease{
				Title: "Breaking.Bad.S01E01-E02.HDTV.720p", Source: "HDTV", Resolution: "720p",
				EpisodeSet: []parser.EpisodeRef{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}}, Confidence: 1,
			})
			withComponents(t, fx, single, indexer.ScoreComponent{Name: "swarm_viability", Score: 200000}, indexer.ScoreComponent{Name: "quality", Score: test.seedQuality})
			withComponents(t, fx, wide, indexer.ScoreComponent{Name: "swarm_viability", Score: 200000}, indexer.ScoreComponent{Name: "quality", Score: test.wideQuality})

			attempt, decision, err := fx.controller.Select(fx.show.TmdbID, 1, 1, single, "episode:controller", "coverage-quality")
			if err != nil {
				t.Fatal(err)
			}
			want := singleHash
			if test.wantWide {
				want = wideHash
			}
			if attempt == nil || attempt.InfoHash != want {
				t.Fatalf("attempt = %+v decision = %#v, want %s", attempt, decision, want)
			}
		})
	}
}

func TestEpisodeQualityControllerKeepsSeedOverDeadWiderPack(t *testing.T) {
	fx := newQualityControllerFixture(t)
	singleHash := "cccccccccccccccccccccccccccccccccccccccc"
	packHash := "dddddddddddddddddddddddddddddddddddddddd"
	single := reservoirEntry(t, fx, singleHash, parser.ParsedRelease{
		Title: "Breaking.Bad.S01E01.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p", Confidence: 1,
	})
	pack := reservoirEntry(t, fx, packHash, parser.ParsedRelease{
		Title: "Breaking.Bad.S01.BluRay.1080p", Source: "BluRay", Resolution: "1080p", MediaKind: parser.MediaKindSeasonPack,
		EpisodeSet: []parser.EpisodeRef{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}}, Confidence: 1,
	})
	withSwarmViability(t, fx, single, 200000)
	withSwarmViability(t, fx, pack, 0)

	attempt, decision, err := fx.controller.Select(fx.show.TmdbID, 1, 1, single, "episode:controller", "dead-pack")
	if err != nil {
		t.Fatal(err)
	}
	if attempt == nil || attempt.InfoHash != singleHash {
		t.Fatalf("attempt = %+v decision = %#v, want the healthy single episode", attempt, decision)
	}
}

func TestEpisodeQualityControllerKeepsSeedOverEqualCoverageAlternative(t *testing.T) {
	fx := newQualityControllerFixture(t)
	lowHash := "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	highHash := "ffffffffffffffffffffffffffffffffffffffff"
	low := reservoirEntry(t, fx, lowHash, parser.ParsedRelease{
		Title: "Breaking.Bad.S01E01.HDTV.720p", Source: "TV", Resolution: "720p", Confidence: 1,
	})
	reservoirEntry(t, fx, highHash, parser.ParsedRelease{
		Title: "Breaking.Bad.S01E01.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p", Confidence: 1,
	})

	attempt, decision, err := fx.controller.Select(fx.show.TmdbID, 1, 1, low, "episode:controller", "reservoir-order")
	if err != nil {
		t.Fatal(err)
	}
	if attempt == nil || attempt.InfoHash != lowHash {
		t.Fatalf("attempt = %+v decision = %#v, want the seed", attempt, decision)
	}
}

func TestEpisodeQualityControllerUpgradeOpensFulfilledIntent(t *testing.T) {
	fx := newQualityControllerFixture(t)
	db := fx.db.DB
	if _, err := db.Exec(`UPDATE fulfillment_intents SET state='intent.fulfilled', reason='imported' WHERE id=?`, fx.intent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO fulfillment_download_attempts (intent_id,attempt_number,state,reason) VALUES (?,1,'attempt.imported','import_completed')`, fx.intent.ID); err != nil {
		t.Fatal(err)
	}
	now := fx.clock.Now().Format(time.RFC3339)
	if _, err := db.Exec(`INSERT INTO fulfillment_import_plans (intent_id,attempt_id,source_path,destination_path,requested_mode,size_bytes,state,created_at,updated_at) VALUES (?,1,'/dl/BB.mkv','/shows/BB/S01E01.mkv','copy',100,'committed',?,?)`, fx.intent.ID, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO fulfillment_imported_media_files (intent_id,attempt_id,import_plan_id,source_path,path,size_bytes,mode,imported_at) VALUES (?,1,1,'/dl/BB.mkv','/shows/BB/S01E01.mkv',100,'copy',?)`, fx.intent.ID, now); err != nil {
		t.Fatal(err)
	}
	evidence, _ := json.Marshal(parser.ParsedRelease{Title: "Breaking.Bad.S01E01.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p"})
	if _, err := db.Exec(`INSERT INTO episode_quality_versions (intent_id,attempt_id,imported_media_id,quality_id,parsed_evidence,profile_id,profile_version,is_current,created_at) VALUES (?,1,1,9,?,1,1,1,?)`, fx.intent.ID, string(evidence), fx.clock.Now().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}

	entry := acceptedEpisodeEntry(t, fx, parser.ParsedRelease{Title: "Breaking.Bad.S01E01.WEB-DL.2160p", Source: "WEB-DL", Resolution: "2160p"})
	attempt, decision, err := fx.controller.Select(fx.show.TmdbID, 1, 1, entry, "episode:controller", "upgrade")
	if err != nil {
		t.Fatal(err)
	}
	if attempt == nil {
		t.Fatalf("expected accepted upgrade, got decision %#v", decision)
	}
	if decision.Reason != "quality_upgrade" {
		t.Fatalf("unexpected decision: %#v", decision)
	}
	intent, err := fx.fulfill.GetIntent(fx.intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if intent.State != fulfillment.IntentAttempting {
		t.Fatalf("upgrade must reopen intent to attempting, got %s", intent.State)
	}
	if attempt.AttemptNumber != 2 {
		t.Fatalf("upgrade successor attempt number = %d, want 2", attempt.AttemptNumber)
	}
}

func TestDispatchCandidateSelectorRoutesByMediaType(t *testing.T) {
	fx := newQualityControllerFixture(t)
	dispatch := fulfillment.NewDispatchCandidateSelector(fx.fulfill, nil, fx.controller)

	entry := acceptedEpisodeEntry(t, fx, parser.ParsedRelease{Title: "Breaking.Bad.S01E01.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p"})
	attempt, err := dispatch.SelectCandidate(fx.intent.ID, entry, "dispatch", "routed")
	if err != nil {
		t.Fatal(err)
	}
	if attempt == nil || attempt.IntentID != fx.intent.ID {
		t.Fatalf("dispatch did not route to episode controller: %#v", attempt)
	}

	movieIntent := &fulfillment.Intent{
		MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:movie",
		Title: "Movie", Year: 2026, QualityProfileID: 1, RootFolderPath: "/movies",
		State: fulfillment.IntentWanted, PolicyVersion: 1, CreatedAt: fx.clock.Now(), UpdatedAt: fx.clock.Now(),
	}
	if err := fx.fulfill.CreateIntent(movieIntent); err != nil {
		t.Fatal(err)
	}
	if _, err := dispatch.SelectCandidate(movieIntent.ID, entry, "dispatch", "unrouted"); err == nil {
		t.Fatal("movie media type with nil movie selector must error")
	}
}

func TestEpisodeQualityControllerUsesEvaluatedQualityNotParsedSource(t *testing.T) {
	fx := newQualityControllerFixture(t)
	rec := &recordingNotifier{}
	fx.controller.notifier = rec
	entry := acceptedEpisodeEntry(t, fx, parser.ParsedRelease{Title: "Breaking.Bad.S01E01.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p"})
	entry.PolicyEvidence = mustJSON(t, indexer.PolicyEvaluation{Accepted: true, QualityID: 1})

	attempt, _, err := fx.controller.Select(fx.show.TmdbID, 1, 1, entry, "episode:controller", "evaluated-unknown")
	if err != nil || attempt == nil {
		t.Fatalf("expected grab, attempt=%v err=%v", attempt, err)
	}
	if got := rec.events[len(rec.events)-1].payload.Quality; got != "Unknown" {
		t.Fatalf("grab reported quality %q, want the evaluated Unknown", got)
	}
}

func TestEpisodeQualityControllerRequiresEvaluatedQuality(t *testing.T) {
	fx := newQualityControllerFixture(t)
	entry := acceptedEpisodeEntry(t, fx, parser.ParsedRelease{Title: "Breaking.Bad.S01E01.WEB-DL.1080p", Source: "WEB-DL", Resolution: "1080p"})
	entry.PolicyEvidence = []byte(`{}`)

	attempt, decision, err := fx.controller.Select(fx.show.TmdbID, 1, 1, entry, "episode:controller", "no-quality")
	if err != nil {
		t.Fatal(err)
	}
	if attempt != nil || decision.Reason != "profile_recheck_required" {
		t.Fatalf("missing evaluated quality must force a recheck, attempt=%v decision=%#v", attempt, decision)
	}
}

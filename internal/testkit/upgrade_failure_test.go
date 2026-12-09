package testkit

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

const worseThanCurrentHash = "1111111111111111111111111111111111111111"

// A failed upgrade keeps the movie's current file: the intent returns to fulfilled
// instead of searching as if nothing were imported, and no release that is not
// better than the current file is grabbed in its place.
func TestFailedUpgradeReturnsToTheCurrentFile(t *testing.T) {
	app := NewApp(t, "upgrade-failure-returns")
	wireUpgrades(t, app)
	intent := fulfilledBelowCutoff(t, app, 991902)
	app.Indexer.SetResults("Upgrade Movie 2026", []indexer.Torrent{
		{Name: "Upgrade.Movie.2026.1080p.BluRay.x264-GRP", Magnet: "magnet:?xt=urn:btih:" + upgradeHash + "&dn=a", SizeBytes: 8 << 30, Seeds: 20, Leeches: 2},
		{Name: "Upgrade.Movie.2026.720p.WEB-DL.x264-GRP", Magnet: "magnet:?xt=urn:btih:" + worseThanCurrentHash + "&dn=b", SizeBytes: 2 << 30, Seeds: 50, Leeches: 2},
	})
	sweepAfter(t, app, 0)
	sweepAfter(t, app, 24*time.Hour)
	if !addedUpgrade(app) {
		t.Fatalf("upgrade not grabbed: %v", app.QBit.Adds())
	}

	app.QBit.RemoveTorrent(upgradeHash)
	for i := 0; i < 10; i++ {
		if err := app.Reconciler.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
		app.Clock.Advance(time.Hour)
		if _, err := app.Work.ProcessDue(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	for _, magnet := range app.QBit.Adds() {
		if strings.Contains(strings.ToLower(magnet), worseThanCurrentHash) {
			t.Fatalf("grabbed a release no better than the current file after the upgrade failed: %s", magnet)
		}
	}
	repo := fulfillment.NewRepository(app.DB.DB)
	got, err := repo.GetIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != fulfillment.IntentFulfilled || got.Reason != fulfillment.ReasonQualityUpgradeAbandoned {
		t.Fatalf("intent = %s (%s), want fulfilled (%s)", got.State, got.Reason, fulfillment.ReasonQualityUpgradeAbandoned)
	}
}

// The engine refuses the abandon path for an intent that never left fulfilled for an upgrade.
func TestUpgradeAbandonedIsRefusedWithoutAnUpgrade(t *testing.T) {
	app := NewApp(t, "upgrade-abandon-refused")
	repo := fulfillment.NewRepository(app.DB.DB)
	engine := fulfillment.NewEngine(repo, app.Clock, nil)
	intent, _, err := engine.CreateIntent(fulfillment.CreateIntentCommand{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:991903", Title: "Never Imported", Year: 2026, Monitored: true, QualityProfileID: 1, RootFolderPath: app.Media.MoviesPath(), Actor: fulfillment.ActorSystem, IdempotencyKey: "never-imported"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := engine.ApplyIntentTransition(fulfillment.TransitionCommand{EntityID: intent.ID, To: fulfillment.IntentFulfilled.State(), Reason: fulfillment.ReasonQualityUpgradeAbandoned, Actor: fulfillment.ActorSystem, IdempotencyKey: "bypass"}); err == nil {
		t.Fatal("a never-imported intent reached fulfilled without verification")
	}
}

// A poorly seeded release is never worth an upgrade, however good its quality.
func TestUpgradeSkipsPenalisedReleases(t *testing.T) {
	app := NewApp(t, "upgrade-skips-penalised")
	wireUpgrades(t, app)
	fulfilledBelowCutoff(t, app, 991904)
	oneSeeder := 1
	app.Indexer.SetResults("Upgrade Movie 2026", []indexer.Torrent{
		{Name: "Upgrade.Movie.2026.1080p.BluRay.x264-GRP", Magnet: "magnet:?xt=urn:btih:" + upgradeHash + "&dn=a", SizeBytes: 8 << 30, Seeds: oneSeeder, ReportedSeeds: &oneSeeder},
	})
	sweepAfter(t, app, 0)
	sweepAfter(t, app, 24*time.Hour)
	if addedUpgrade(app) {
		t.Fatal("grabbed a one-seeder as a quality upgrade")
	}
}

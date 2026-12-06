package testkit

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

// movieCutoffPolicy is a test-only stand-in for the movie domain's policy:
// upgrade while the current version is below the profile cutoff.
type movieCutoffPolicy struct{ app *App }

func (p movieCutoffPolicy) WantsUpgrade(intentID int64) (bool, error) {
	repo := movies.NewRepository(p.app.DB)
	movie, err := repo.GetByFulfillmentIntentID(intentID)
	if err != nil || movie == nil {
		return false, err
	}
	profile, err := quality.NewService(quality.NewRepository(p.app.DB)).Get(movie.QualityProfileID)
	if err != nil {
		return false, err
	}
	current, err := repo.CurrentQualityVersion(movie.ID)
	if err != nil || current == nil {
		return false, err
	}
	return quality.CutoffUnmet(profile, &quality.InstalledVersion{QualityID: current.QualityID, ParsedEvidence: current.ParsedEvidence}), nil
}

const upgradeHash = "abcdefabcdefabcdefabcdefabcdefabcdefabcd"

// fulfilledBelowCutoff imports a WEB-DL 1080p version (below the default
// profile's Bluray-1080p cutoff) so the movie intent is fulfilled.
func fulfilledBelowCutoff(t *testing.T, app *App, tmdbID int) *fulfillment.Intent {
	t.Helper()
	repo := fulfillment.NewRepository(app.DB.DB)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:" + strconv.Itoa(tmdbID), Title: "Upgrade Movie", Year: 2026, RootFolderPath: app.Media.MoviesPath(), State: fulfillment.IntentVerifying, Reason: fulfillment.ReasonAttemptObservedComplete, PolicyVersion: 1, QualityProfileID: 1, CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now()}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	movie := &movies.Movie{TmdbID: tmdbID, Title: intent.Title, Year: intent.Year, Monitored: true, QualityProfileID: 1, RootFolderPath: intent.RootFolderPath, FulfillmentIntentID: intent.ID}
	if err := movies.NewRepository(app.DB).Create(movie); err != nil {
		t.Fatal(err)
	}
	initial := createQualityImportAttempt(t, app, repo, intent, "initial.mkv", parser.ParsedRelease{Source: "WEB-DL", Resolution: "1080p"})
	if _, err := app.Importer.Import(context.Background(), initial.ID); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetIntent(intent.ID)
	if err != nil || got.State != fulfillment.IntentFulfilled {
		t.Fatalf("intent after initial import = %+v, %v", got, err)
	}
	return got
}

func offerRelease(app *App, name string) {
	app.Indexer.SetResults("Upgrade Movie 2026", []indexer.Torrent{{
		Name: name, Magnet: "magnet:?xt=urn:btih:" + upgradeHash + "&dn=" + name, SizeBytes: 8 << 30, Seeds: 20, Leeches: 2,
	}})
}

func sweepAfter(t *testing.T, app *App, d time.Duration) {
	t.Helper()
	app.Clock.Advance(d)
	if _, err := app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func upgradeSchedule(t *testing.T, upgrades *fulfillment.UpgradeController, intentID int64) (fulfillment.UpgradeSchedule, bool) {
	t.Helper()
	got, err := upgrades.Schedule([]int64{intentID})
	if err != nil {
		t.Fatal(err)
	}
	s, ok := got[intentID]
	return s, ok
}

func addedUpgrade(app *App) bool {
	for _, magnet := range app.QBit.Adds() {
		if strings.Contains(strings.ToLower(magnet), upgradeHash) {
			return true
		}
	}
	return false
}

func TestUpgradeSweepGrabsBetterRelease(t *testing.T) {
	app := NewApp(t, "upgrade-grab-key")
	upgrades := wireUpgrades(t, app)
	intent := fulfilledBelowCutoff(t, app, 991001)
	offerRelease(app, "Upgrade.Movie.2026.1080p.BluRay.x264-GRP")

	sweepAfter(t, app, 0)
	if s, ok := upgradeSchedule(t, upgrades, intent.ID); !ok || s.Searches != 0 {
		t.Fatalf("discovery = %+v, %v", s, ok)
	}
	if addedUpgrade(app) {
		t.Fatal("upgrade grabbed before the first interval")
	}
	sweepAfter(t, app, 24*time.Hour)

	if !addedUpgrade(app) {
		t.Fatalf("better release was not added to qBittorrent: %v", app.QBit.Adds())
	}
	repo := fulfillment.NewRepository(app.DB.DB)
	got, err := repo.GetIntent(intent.ID)
	if err != nil || got.State == fulfillment.IntentFulfilled {
		t.Fatalf("intent after upgrade grab = %+v, %v", got, err)
	}
	attempts, err := repo.ListAttemptsByIntent(intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	live := 0
	for _, a := range attempts {
		if a.InfoHash == upgradeHash && a.State == fulfillment.AttemptQueued {
			live++
		}
	}
	if live != 1 {
		t.Fatalf("want one queued upgrade attempt, got %+v", attempts)
	}
	current, err := movies.NewRepository(app.DB).CurrentQualityVersion(mustMovie(t, app, intent.ID).ID)
	if err != nil || current == nil || current.QualityID != 9 {
		t.Fatalf("old version must stay current until the upgrade imports: %+v, %v", current, err)
	}
}

func TestUpgradeSweepIgnoresNotBetterReleaseAndBacksOff(t *testing.T) {
	app := NewApp(t, "upgrade-not-better-key")
	upgrades := wireUpgrades(t, app)
	intent := fulfilledBelowCutoff(t, app, 991002)
	offerRelease(app, "Upgrade.Movie.2026.720p.WEB-DL.x264-GRP")

	sweepAfter(t, app, 0)
	sweepAfter(t, app, 24*time.Hour)

	if addedUpgrade(app) {
		t.Fatal("a release that is not better was grabbed")
	}
	got, err := fulfillment.NewRepository(app.DB.DB).GetIntent(intent.ID)
	if err != nil || got.State != fulfillment.IntentFulfilled {
		t.Fatalf("intent = %+v, %v; want fulfilled", got, err)
	}
	s, _ := upgradeSchedule(t, upgrades, intent.ID)
	if s.Searches != 1 || !s.NextSearchAt.Equal(app.Clock.Now().Add(48*time.Hour)) {
		t.Fatalf("back-off after a fruitless search = %+v", s)
	}
}

func TestUpgradeScheduleSurvivesRestart(t *testing.T) {
	app := NewApp(t, "upgrade-restart-key")
	upgrades := wireUpgrades(t, app)
	intent := fulfilledBelowCutoff(t, app, 991003)
	offerRelease(app, "Upgrade.Movie.2026.1080p.BluRay.x264-GRP")
	sweepAfter(t, app, 0)
	before, ok := upgradeSchedule(t, upgrades, intent.ID)
	if !ok {
		t.Fatal("no schedule before restart")
	}

	app.Restart(t)
	upgrades = wireUpgrades(t, app)
	after, ok := upgradeSchedule(t, upgrades, intent.ID)
	if !ok || after != before {
		t.Fatalf("schedule after restart = %+v, want %+v", after, before)
	}
	sweepAfter(t, app, 24*time.Hour)
	if !addedUpgrade(app) {
		t.Fatal("sweep did not continue from the persisted schedule after restart")
	}
}

// wireUpgrades registers the upgrade sweep on the app's scheduler as main does.
// It is opt-in so other scenarios keep their exact work-item counts; call it
// again after Restart.
func wireUpgrades(t *testing.T, app *App) *fulfillment.UpgradeController {
	t.Helper()
	upgrades, err := fulfillment.NewUpgradeController(fulfillment.NewRepository(app.DB.DB), app.Retry, app.Clock)
	if err != nil {
		t.Fatal(err)
	}
	upgrades.SetPolicy(fulfillment.MediaTypeMovie, movieCutoffPolicy{app})
	upgrades.Register(app.Work)
	return upgrades
}

func mustMovie(t *testing.T, app *App, intentID int64) *movies.Movie {
	t.Helper()
	movie, err := movies.NewRepository(app.DB).GetByFulfillmentIntentID(intentID)
	if err != nil || movie == nil {
		t.Fatalf("movie for intent %d: %v", intentID, err)
	}
	return movie
}

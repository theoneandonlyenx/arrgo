package library

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

type testClock struct{ now time.Time }

func (c *testClock) Now() time.Time { return c.now }

func TestScanContainedAndExplicitAdoptionDoesNotFabricateAvailability(t *testing.T) {
	db := testDB(t)
	root, outside := t.TempDir(), t.TempDir()
	writeMovie(t, filepath.Join(root, "Safe Movie (2026).mkv"))
	writeMovie(t, filepath.Join(outside, "Escapes Root (2026).mkv"))
	if err := os.Symlink(filepath.Join(outside, "Escapes Root (2026).mkv"), filepath.Join(root, "escape.mkv")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	clock := &testClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	intent := createMovieIntent(t, db, root, "Safe Movie", 2026)
	service, err := New(db, root, []string{".mkv"}, time.Hour, false, clock)
	if err != nil {
		t.Fatal(err)
	}
	scan, err := service.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	items, err := service.Observations(scan.ID)
	if err != nil || len(items) != 1 {
		t.Fatalf("observations = %#v, err = %v", items, err)
	}
	if items[0].State != StateMatched || items[0].IntentID != intent.ID {
		t.Fatalf("observation = %#v", items[0])
	}
	adopted, err := service.Adopt(items[0].ID, "adopt-safe-movie")
	if err != nil || !adopted.Adopted {
		t.Fatalf("adopt = %#v, err = %v", adopted, err)
	}
	if _, err := service.Adopt(items[0].ID, "adopt-safe-movie"); err != nil {
		t.Fatalf("idempotent adoption: %v", err)
	}
	if records, err := fulfillment.NewRepository(db.DB).ListVerifiedMediaFiles(); err != nil || len(records) != 0 {
		t.Fatalf("adoption created verified records: %#v, %v", records, err)
	}
	if got, err := fulfillment.NewRepository(db.DB).GetIntent(intent.ID); err != nil || got.State != fulfillment.IntentWanted {
		t.Fatalf("adoption changed intent: %#v, %v", got, err)
	}
}

func TestScanPersistsImportedPresenceAndMissingEvidenceAcrossRestart(t *testing.T) {
	db := testDB(t)
	root := t.TempDir()
	path := filepath.Join(root, "Imported Movie (2026).mkv")
	writeMovie(t, path)
	writeMovie(t, filepath.Join(root, "notes.txt"))
	clock := &testClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	intent := createMovieIntent(t, db, root, "Imported Movie", 2026)
	insertImported(t, db, intent.ID, path)
	service, err := New(db, root, []string{".mkv"}, time.Hour, false, clock)
	if err != nil {
		t.Fatal(err)
	}
	first, err := service.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	items, err := service.Observations(first.ID)
	if err != nil || len(items) != 1 || items[0].State != StateImported {
		t.Fatalf("first observations = %#v, err = %v", items, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	clock.now = clock.now.Add(time.Hour)
	restarted, err := New(db, root, []string{".mkv"}, time.Hour, false, clock)
	if err != nil {
		t.Fatal(err)
	}
	second, err := restarted.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	items, err = restarted.Observations(second.ID)
	if err != nil || len(items) != 1 || items[0].State != StateMissing || items[0].Reason != "imported_path_not_found" {
		t.Fatalf("missing evidence = %#v, err = %v", items, err)
	}
	if health, err := restarted.Health(); err != nil || health.Latest == nil || health.Latest.ID != second.ID || health.Counts[StateMissing] != 1 {
		t.Fatalf("restart health = %#v, err = %v", health, err)
	}
}

func TestScanDeliversOnlyPersistedMissingEvidenceToRecovery(t *testing.T) {
	db := testDB(t)
	root := t.TempDir()
	path := filepath.Join(root, "Missing Movie (2026).mkv")
	writeMovie(t, path)
	writeMovie(t, filepath.Join(root, "notes.txt"))
	clock := &testClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	intent := createMovieIntent(t, db, root, "Missing Movie", 2026)
	insertImported(t, db, intent.ID, path)
	service, err := New(db, root, []string{".mkv"}, time.Hour, false, clock)
	if err != nil {
		t.Fatal(err)
	}
	recovery := &recordingRecovery{}
	service.SetMissingFileRecovery(recovery)
	if _, err := service.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	if recovery.calls != 0 {
		t.Fatalf("present import invoked recovery %d times", recovery.calls)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	if recovery.calls != 0 {
		t.Fatalf("one missing sighting invoked recovery %d times", recovery.calls)
	}
	restarted, err := New(db, root, []string{".mkv"}, time.Hour, false, clock)
	if err != nil {
		t.Fatal(err)
	}
	restarted.SetMissingFileRecovery(recovery)
	if _, err := restarted.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	if recovery.calls != 1 || recovery.intentID != intent.ID || recovery.importedMediaID == 0 {
		t.Fatalf("missing recovery = %#v", recovery)
	}
}

func TestEmptyRootIsDegradedAndNeverReportsMissing(t *testing.T) {
	db := testDB(t)
	root := t.TempDir()
	clock := &testClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	for _, title := range []string{"A", "B", "C"} {
		dir := filepath.Join(root, title+" (2020)")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, title+" (2020).mkv")
		writeMovie(t, p)
		insertImported(t, db, createMovieIntent(t, db, root, title, 2020).ID, p)
	}
	service, err := New(db, root, []string{".mkv"}, time.Hour, false, clock)
	if err != nil {
		t.Fatal(err)
	}
	recovery := &recordingRecovery{}
	service.SetMissingFileRecovery(recovery)
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil { // the mount is gone, an empty folder remains
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		scan, err := service.Scan(context.Background())
		if err != nil || scan.State != "degraded" || scan.Reason != "root_empty" {
			t.Fatalf("scan = %#v, %v", scan, err)
		}
		if items, _ := service.Observations(scan.ID); len(items) != 0 {
			t.Fatalf("degraded scan recorded %#v", items)
		}
	}
	if recovery.calls != 0 {
		t.Fatalf("empty root sent %d files to recovery", recovery.calls)
	}
}

func TestMassDisappearanceIsDegradedButAFewDeletionsAreNot(t *testing.T) {
	db := testDB(t)
	root := t.TempDir()
	clock := &testClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	var paths []string
	for _, title := range []string{"A", "B", "C", "D", "E", "F", "G", "H"} {
		p := filepath.Join(root, title+" (2020).mkv")
		writeMovie(t, p)
		insertImported(t, db, createMovieIntent(t, db, root, title, 2020).ID, p)
		paths = append(paths, p)
	}
	service, err := New(db, root, []string{".mkv"}, time.Hour, false, clock)
	if err != nil {
		t.Fatal(err)
	}
	recovery := &recordingRecovery{}
	service.SetMissingFileRecovery(recovery)
	for _, p := range paths[:5] {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if scan, err := service.Scan(context.Background()); err != nil || scan.State != "degraded" || scan.Reason != "mass_missing" {
			t.Fatalf("scan = %#v, %v", scan, err)
		}
	}
	if recovery.calls != 0 {
		t.Fatalf("mass loss sent %d files to recovery", recovery.calls)
	}
	for _, p := range paths[:3] {
		writeMovie(t, p)
	}
	for i := 0; i < 2; i++ {
		if scan, err := service.Scan(context.Background()); err != nil || scan.State != "completed" {
			t.Fatalf("scan = %#v, %v", scan, err)
		}
	}
	if recovery.calls != 2 {
		t.Fatalf("two confirmed deletions gave %d recovery calls", recovery.calls)
	}
}

func TestScanFlagsAmbiguousMovedAndProbeFailureWithoutChangingFiles(t *testing.T) {
	db := testDB(t)
	root := t.TempDir()
	clock := &testClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	first := createMovieIntent(t, db, root, "Same Name", 2026)
	// Create a second projection for the same title so matching remains ambiguous.
	_ = createMovieIntent(t, db, root, "Another Name", 2026)
	second, err := movies.NewRepository(db).GetByTmdbID(102)
	if err != nil || second == nil {
		t.Fatalf("get second movie: %#v, %v", second, err)
	}
	second.Title = "Same Name"
	if err := movies.NewRepository(db).Update(second); err != nil {
		t.Fatal(err)
	}
	writeMovie(t, filepath.Join(root, "Same Name (2026).mkv"))
	oldPath := filepath.Join(root, "Old Name (2026).mkv")
	if err := os.Mkdir(filepath.Join(root, "moved"), 0700); err != nil {
		t.Fatal(err)
	}
	newPath := filepath.Join(root, "moved", "Old Name (2026).mkv")
	writeMovie(t, newPath)
	insertImported(t, db, first.ID, oldPath)
	service, err := New(db, root, []string{".mkv"}, time.Hour, false, clock)
	if err != nil {
		t.Fatal(err)
	}
	scan, err := service.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	items, err := service.Observations(scan.ID)
	if err != nil {
		t.Fatal(err)
	}
	states := map[State]int{}
	for _, item := range items {
		states[item.State]++
	}
	if states[StateAmbiguous] != 1 || states[StateMoved] != 1 {
		t.Fatalf("states = %#v, want ambiguous and moved evidence", states)
	}
	probed, err := New(db, root, []string{".mkv"}, time.Hour, true, clock)
	if err != nil {
		t.Fatal(err)
	}
	probed.SetProbe(failingProbe{})
	scan, err = probed.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	items, err = probed.Observations(scan.ID)
	if err != nil {
		t.Fatal(err)
	}
	states = map[State]int{}
	for _, item := range items {
		states[item.State]++
	}
	if states[StateRejected] != 2 || states[StateMissing] != 1 {
		t.Fatalf("probed states = %#v", states)
	}
}

func TestRecurringScanUsesAllowlistedGlobalWorkAndResumesAfterRestart(t *testing.T) {
	db := testDB(t)
	root := t.TempDir()
	writeMovie(t, filepath.Join(root, "Unmatched (2026).mkv"))
	clock := &testClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	service, err := New(db, root, []string{".mkv"}, time.Hour, false, clock)
	if err != nil {
		t.Fatal(err)
	}
	scheduler := fulfillment.NewScheduler(fulfillment.NewRepository(db.DB), clock)
	if err := service.Register(scheduler); err != nil {
		t.Fatal(err)
	}
	if processed, err := scheduler.ProcessDue(context.Background()); err != nil || processed != 1 {
		t.Fatalf("process scan = %d, %v", processed, err)
	}
	health, err := service.Health()
	if err != nil || health.Latest == nil || health.Latest.State != "completed" || !health.NextActionAt.After(clock.now) {
		t.Fatalf("health = %#v, err = %v", health, err)
	}
	restarted, err := New(db, root, []string{".mkv"}, time.Hour, false, clock)
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.Register(fulfillment.NewScheduler(fulfillment.NewRepository(db.DB), clock)); err != nil {
		t.Fatal(err)
	}
}

func TestRecurringScanFailurePersistsEvidenceAndReschedulesAtConfiguredCadence(t *testing.T) {
	db := testDB(t)
	root := t.TempDir()
	clock := &testClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	service, err := New(db, root, []string{".mkv"}, time.Hour, false, clock)
	if err != nil {
		t.Fatal(err)
	}
	scheduler := fulfillment.NewScheduler(fulfillment.NewRepository(db.DB), clock)
	if err := service.Register(scheduler); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if processed, err := scheduler.ProcessDue(context.Background()); err != nil || processed != 1 {
		t.Fatalf("process failed scan = %d, %v", processed, err)
	}
	health, err := service.Health()
	if err != nil || health.Latest == nil || health.Latest.State != "failed" || health.Latest.Reason != "root_unavailable" {
		t.Fatalf("failed scan evidence = %#v, err = %v", health, err)
	}
	if !health.NextActionAt.Equal(clock.now.Add(time.Hour)) {
		t.Fatalf("next scan = %s, want configured cadence %s", health.NextActionAt, clock.now.Add(time.Hour))
	}
}

func TestScanRejectsWhenConfiguredProbeIsUnavailableAndCanonicalMatchAvoidsSubstrings(t *testing.T) {
	db := testDB(t)
	root := t.TempDir()
	clock := &testClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	createMovieIntent(t, db, root, "Up", 2026)
	writeMovie(t, filepath.Join(root, "Setup (2026).mkv"))
	service, err := New(db, root, []string{".mkv"}, time.Hour, true, clock)
	if err != nil {
		t.Fatal(err)
	}
	scan, err := service.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	items, err := service.Observations(scan.ID)
	if err != nil || len(items) != 1 || items[0].State != StateRejected || items[0].Reason != "media_probe_unavailable" {
		t.Fatalf("probe-degraded observation = %#v, err = %v", items, err)
	}

	service, err = New(db, root, []string{".mkv"}, time.Hour, false, clock)
	if err != nil {
		t.Fatal(err)
	}
	scan, err = service.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	items, err = service.Observations(scan.ID)
	if err != nil || len(items) != 1 || items[0].State != StateUnmatched {
		t.Fatalf("substring match = %#v, err = %v", items, err)
	}
}

func TestAdoptionRevalidatesResolvedFileAndMovieMetadata(t *testing.T) {
	db := testDB(t)
	root, outside := t.TempDir(), t.TempDir()
	path := filepath.Join(root, "Safe Movie (2026).mkv")
	writeMovie(t, path)
	clock := &testClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	intent := createMovieIntent(t, db, root, "Safe Movie", 2026)
	service, err := New(db, root, []string{".mkv"}, time.Hour, false, clock)
	if err != nil {
		t.Fatal(err)
	}
	scan, err := service.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	items, err := service.Observations(scan.ID)
	if err != nil || len(items) != 1 {
		t.Fatalf("observations = %#v, err = %v", items, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	outsidePath := filepath.Join(outside, "Safe Movie (2026).mkv")
	writeMovie(t, outsidePath)
	if err := os.Symlink(outsidePath, path); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := service.Adopt(items[0].ID, "adopt-escaped-file"); err == nil {
		t.Fatal("adoption accepted a path that escaped after scanning")
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	writeMovie(t, path)
	movie, err := movies.NewRepository(db).GetByTmdbID(int(intent.ID) + 100)
	if err != nil || movie == nil {
		t.Fatalf("movie = %#v, err = %v", movie, err)
	}
	movie.Title = "Other Movie"
	if err := movies.NewRepository(db).Update(movie); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Adopt(items[0].ID, "adopt-stale-metadata"); err == nil {
		t.Fatal("adoption accepted stale movie metadata")
	}
}

func TestAdoptionRejectsFileReplacedDuringValidation(t *testing.T) {
	db := testDB(t)
	root, outside := t.TempDir(), t.TempDir()
	path := filepath.Join(root, "Safe Movie (2026).mkv")
	writeMovie(t, path)
	outsidePath := filepath.Join(outside, "Safe Movie (2026).mkv")
	writeMovie(t, outsidePath)
	clock := &testClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	createMovieIntent(t, db, root, "Safe Movie", 2026)
	service, err := New(db, root, []string{".mkv"}, time.Hour, false, clock)
	if err != nil {
		t.Fatal(err)
	}
	scan, err := service.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	items, err := service.Observations(scan.ID)
	if err != nil || len(items) != 1 {
		t.Fatalf("observations = %#v, err = %v", items, err)
	}
	service.probeOn = true
	service.SetProbe(replacingProbe{path: path, replacement: outsidePath})

	if _, err := service.Adopt(items[0].ID, "adopt-replaced-during-validation"); err == nil {
		t.Fatal("adoption accepted a file replaced during validation")
	}
	if adopted, err := service.observation(items[0].ID); err != nil || adopted.Adopted {
		t.Fatalf("replacement created adoption: %#v, %v", adopted, err)
	}
}

type failingProbe struct{}

type recordingRecovery struct {
	calls           int
	intentID        int64
	importedMediaID int64
}

func (r *recordingRecovery) RecoverMissingImportedFile(_ context.Context, intentID, importedMediaID int64) error {
	r.calls++
	r.intentID, r.importedMediaID = intentID, importedMediaID
	return nil
}

func (failingProbe) Probe(context.Context, string) error { return os.ErrInvalid }

type replacingProbe struct {
	path        string
	replacement string
}

func (p replacingProbe) Probe(context.Context, string) error {
	if err := os.Remove(p.path); err != nil {
		return err
	}
	return os.Symlink(p.replacement, p.path)
}

func testDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}
func writeMovie(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("movie bytes"), 0600); err != nil {
		t.Fatal(err)
	}
}

func createMovieIntent(t *testing.T, db *database.DB, root, title string, year int) *fulfillment.Intent {
	t.Helper()
	clock := &testClock{now: time.Date(2026, 8, 24, 11, 0, 0, 0, time.UTC)}
	engine := fulfillment.NewEngine(fulfillment.NewRepository(db.DB), clock, nil)
	intent, _, err := engine.CreateIntent(fulfillment.CreateIntentCommand{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "tmdb:" + title, Title: title, Year: year, Monitored: true, RootFolderPath: root, Actor: fulfillment.ActorSystem, IdempotencyKey: "create-" + title})
	if err != nil {
		t.Fatal(err)
	}
	movie := &movies.Movie{TmdbID: int(intent.ID) + 100, Title: title, Year: year, Monitored: true, RootFolderPath: root, FulfillmentIntentID: intent.ID}
	if err := movies.NewRepository(db).Create(movie); err != nil {
		t.Fatal(err)
	}
	return intent
}

func insertImported(t *testing.T, db *database.DB, intentID int64, path string) {
	t.Helper()
	repo := fulfillment.NewRepository(db.DB)
	now := time.Date(2026, 8, 24, 11, 0, 0, 0, time.UTC)
	attempt := &fulfillment.DownloadAttempt{IntentID: intentID, AttemptNumber: 1, State: fulfillment.AttemptImported, PolicyVersion: 1}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	plan := &fulfillment.ImportPlan{IntentID: intentID, AttemptID: attempt.ID, SourcePath: path, DestinationPath: path, RequestedMode: "copy", EffectiveMode: "copy", SizeBytes: 11, State: "committed", CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateImportedMediaFile(&fulfillment.ImportedMediaFile{IntentID: intentID, AttemptID: attempt.ID, ImportPlanID: plan.ID, SourcePath: path, Path: path, SizeBytes: 11, Mode: "copy", ImportedAt: now}); err != nil {
		t.Fatal(err)
	}
}

func TestSetRootMovesLaterScansWithoutMarkingOldRootMissing(t *testing.T) {
	db := testDB(t)
	oldRoot, newRoot := t.TempDir(), t.TempDir()
	path := filepath.Join(oldRoot, "Kept Movie (2026).mkv")
	writeMovie(t, path)
	clock := &testClock{now: time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)}
	intent := createMovieIntent(t, db, oldRoot, "Kept Movie", 2026)
	insertImported(t, db, intent.ID, path)

	service, err := New(db, "", []string{".mkv"}, time.Hour, false, clock)
	if err != nil {
		t.Fatalf("an empty root must not stop startup: %v", err)
	}
	if scan, _ := service.Scan(context.Background()); scan == nil || scan.State != "failed" || scan.Reason != "root_unavailable" {
		t.Fatalf("scan without a root = %#v", scan)
	}

	if err := service.SetRoot(newRoot); err != nil {
		t.Fatal(err)
	}
	scan, err := service.Scan(context.Background())
	if err != nil || scan.State != "completed" || scan.RootPath != newRoot {
		t.Fatalf("scan after SetRoot = %#v, %v", scan, err)
	}
	items, err := service.Observations(scan.ID)
	if err != nil || len(items) != 0 {
		t.Fatalf("file under the old root must not be judged: %#v, %v", items, err)
	}
}

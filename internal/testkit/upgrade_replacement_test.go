package testkit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/library"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

var (
	upgrade1080 = parser.ParsedRelease{Source: "WEB-DL", Resolution: "1080p"}
	upgrade2160 = parser.ParsedRelease{Source: "WEB-DL", Resolution: "2160p"}
)

type upgradeFixture struct {
	app     *App
	repo    *fulfillment.Repository
	intent  *fulfillment.Intent
	movie   *movies.Movie
	initial *fulfillment.DownloadAttempt
	dir     string
}

// newUpgradeFixture imports an initial 1080p "Upgrade Movie (2026).mkv" and
// reopens the intent for an upgrade import.
func newUpgradeFixture(t *testing.T, key string, tmdbID int) *upgradeFixture {
	t.Helper()
	app := NewApp(t, key)
	repo := fulfillment.NewRepository(app.DB.DB)
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: fmt.Sprintf("tmdb:%d", tmdbID), Title: "Upgrade Movie", Year: 2026, RootFolderPath: app.Media.MoviesPath(), State: fulfillment.IntentVerifying, Reason: fulfillment.ReasonAttemptObservedComplete, PolicyVersion: 1, CreatedAt: app.Clock.Now(), UpdatedAt: app.Clock.Now()}
	if err := repo.CreateIntent(intent); err != nil {
		t.Fatal(err)
	}
	movie := &movies.Movie{TmdbID: tmdbID, Title: intent.Title, Year: intent.Year, Monitored: true, QualityProfileID: 1, RootFolderPath: intent.RootFolderPath, FulfillmentIntentID: intent.ID}
	if err := movies.NewRepository(app.DB).Create(movie); err != nil {
		t.Fatal(err)
	}
	initial := createQualityImportAttemptWithContent(t, app, repo, intent, "initial.mkv", upgrade1080, "old version")
	if _, err := app.Importer.Import(context.Background(), initial.ID); err != nil {
		t.Fatal(err)
	}
	resetQualityIntent(t, app, intent.ID)
	return &upgradeFixture{app: app, repo: repo, intent: intent, movie: movie, initial: initial, dir: filepath.Join(intent.RootFolderPath, "Upgrade Movie (2026)")}
}

func (f *upgradeFixture) path(ext string) string {
	return filepath.Join(f.dir, "Upgrade Movie (2026)"+ext)
}

func (f *upgradeFixture) currentAttempt(t *testing.T) int64 {
	t.Helper()
	current, err := movies.NewRepository(f.app.DB).CurrentQualityVersion(f.movie.ID)
	if err != nil || current == nil {
		t.Fatalf("current version = %#v, %v", current, err)
	}
	return current.AttemptID
}

func (f *upgradeFixture) processDue(t *testing.T) {
	t.Helper()
	if _, err := f.app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (f *upgradeFixture) dirEntries(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func (f *upgradeFixture) pendingCleanups(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.app.DB.QueryRow(`SELECT COUNT(*) FROM fulfillment_imported_media_files WHERE superseded_path IS NOT NULL AND superseded_cleaned_at IS NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUpgradeWithSameExtensionReplacesCurrentFile(t *testing.T) {
	f := newUpgradeFixture(t, "upgrade-same-ext", 999201)
	upgrade := createQualityImportAttemptWithContent(t, f.app, f.repo, f.intent, "upgrade.mkv", upgrade2160, "new upgraded version")
	if _, err := f.app.Importer.Import(context.Background(), upgrade.ID); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, f.path(".mkv")); got != "new upgraded version" {
		t.Fatalf("destination = %q, want the upgrade", got)
	}
	if got := f.currentAttempt(t); got != upgrade.ID {
		t.Fatalf("current attempt = %d, want %d", got, upgrade.ID)
	}
	file, err := f.app.MovieSvc.ImportedFile(f.movie.ID)
	if err != nil || file == nil || file.AttemptID != upgrade.ID {
		t.Fatalf("imported file = %#v, %v", file, err)
	}

	f.processDue(t)
	if names := f.dirEntries(t); len(names) != 1 || names[0] != "Upgrade Movie (2026).mkv" {
		t.Fatalf("title folder after cleanup = %v", names)
	}
	if got := readFile(t, f.path(".mkv")); got != "new upgraded version" {
		t.Fatalf("cleanup touched the new file: %q", got)
	}
	if n := f.pendingCleanups(t); n != 0 {
		t.Fatalf("pending cleanups = %d", n)
	}
}

func TestUpgradeWithDifferentExtensionDeletesOldFileAfterCommit(t *testing.T) {
	f := newUpgradeFixture(t, "upgrade-diff-ext", 999202)
	upgrade := createQualityImportAttemptWithContent(t, f.app, f.repo, f.intent, "upgrade.mp4", upgrade2160, "new upgraded version")
	if _, err := f.app.Importer.Import(context.Background(), upgrade.ID); err != nil {
		t.Fatal(err)
	}
	scan := func() {
		t.Helper()
		svc, err := library.New(f.app.DB, f.app.Media.MoviesPath(), []string{".mkv", ".mp4"}, time.Hour, false, f.app.Clock)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Scan(context.Background()); err != nil {
			t.Fatal(err)
		}
		health, err := svc.Health()
		if err != nil {
			t.Fatal(err)
		}
		if health.Counts[library.StateMissing] != 0 {
			t.Fatalf("library scan reported missing files: %#v", health.Counts)
		}
	}
	scan()
	f.processDue(t)
	if _, err := os.Stat(f.path(".mkv")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old file still present: %v", err)
	}
	if got := readFile(t, f.path(".mp4")); got != "new upgraded version" {
		t.Fatalf("new file = %q", got)
	}
	scan()
	intent, err := f.repo.GetIntent(f.intent.ID)
	if err != nil || intent.State != fulfillment.IntentFulfilled {
		t.Fatalf("intent after cleanup and scan = %#v, %v", intent, err)
	}
}

func TestUpgradeCollisionWithChangedCurrentFileFailsClosed(t *testing.T) {
	f := newUpgradeFixture(t, "upgrade-size-mismatch", 999203)
	if err := os.WriteFile(f.path(".mkv"), []byte("user edited the file"), 0o644); err != nil {
		t.Fatal(err)
	}
	upgrade := createQualityImportAttemptWithContent(t, f.app, f.repo, f.intent, "upgrade.mkv", upgrade2160, "new upgraded version")
	if _, err := f.app.Importer.Import(context.Background(), upgrade.ID); err == nil || !strings.Contains(err.Error(), "collision") {
		t.Fatalf("import err = %v, want destination collision", err)
	}
	if got := readFile(t, f.path(".mkv")); got != "user edited the file" {
		t.Fatalf("collision changed the file: %q", got)
	}
	if names := f.dirEntries(t); len(names) != 1 {
		t.Fatalf("title folder = %v", names)
	}
	if got := f.currentAttempt(t); got != f.initial.ID {
		t.Fatalf("current attempt = %d, want initial", got)
	}
}

func TestUpgradeCollisionWithForeignFileFailsClosed(t *testing.T) {
	f := newUpgradeFixture(t, "upgrade-foreign", 999204)
	foreign := f.path(".mp4")
	if err := os.WriteFile(foreign, []byte("not ours"), 0o644); err != nil {
		t.Fatal(err)
	}
	upgrade := createQualityImportAttemptWithContent(t, f.app, f.repo, f.intent, "upgrade.mp4", upgrade2160, "new upgraded version")
	if _, err := f.app.Importer.Import(context.Background(), upgrade.ID); err == nil {
		t.Fatal("import over a foreign file succeeded")
	}
	if readFile(t, foreign) != "not ours" || readFile(t, f.path(".mkv")) != "old version" {
		t.Fatal("foreign collision changed library files")
	}
	if names := f.dirEntries(t); len(names) != 2 {
		t.Fatalf("title folder = %v", names)
	}
	if got := f.currentAttempt(t); got != f.initial.ID {
		t.Fatalf("current attempt = %d, want initial", got)
	}
}

// linkFaultFS is the real filesystem with Link into dest replaced by fault;
// restoring from an aside file is never faulted.
type linkFaultFS struct {
	dest  string
	fault func() error
}

func (linkFaultFS) Stat(p string) (os.FileInfo, error)      { return os.Stat(p) }
func (linkFaultFS) Lstat(p string) (os.FileInfo, error)     { return os.Lstat(p) }
func (linkFaultFS) ReadDir(p string) ([]os.DirEntry, error) { return os.ReadDir(p) }
func (linkFaultFS) MkdirAll(p string, m os.FileMode) error  { return os.MkdirAll(p, m) }
func (linkFaultFS) Open(p string) (*os.File, error)         { return os.Open(p) }
func (linkFaultFS) OpenFile(p string, f int, m os.FileMode) (*os.File, error) {
	return os.OpenFile(p, f, m)
}
func (linkFaultFS) Rename(a, b string) error             { return os.Rename(a, b) }
func (linkFaultFS) Remove(p string) error                { return os.Remove(p) }
func (linkFaultFS) SameDevice(a, b string) (bool, error) { return true, nil }
func (fs linkFaultFS) Link(oldname, newname string) error {
	if newname == fs.dest && !strings.Contains(oldname, ".arrgo-superseded-") {
		if err := fs.fault(); err != nil {
			return err
		}
	}
	return os.Link(oldname, newname)
}

type crash struct{}

func TestUpgradeCrashAfterDisplacementCompletesOnRestart(t *testing.T) {
	f := newUpgradeFixture(t, "upgrade-crash", 999205)
	upgrade := createQualityImportAttemptWithContent(t, f.app, f.repo, f.intent, "upgrade.mkv", upgrade2160, "new upgraded version")
	f.app.Importer.SetFileSystem(linkFaultFS{dest: f.path(".mkv"), fault: func() error { panic(crash{}) }})
	func() {
		defer func() {
			if _, ok := recover().(crash); !ok {
				t.Fatal("import did not reach publication")
			}
		}()
		_, _ = f.app.Importer.Import(context.Background(), upgrade.ID)
	}()
	if _, err := os.Stat(f.path(".mkv")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("current file not displaced before the crash: %v", err)
	}
	if got := f.currentAttempt(t); got != f.initial.ID {
		t.Fatalf("current attempt before commit = %d, want initial", got)
	}

	f.app.Restart(t)
	f.processDue(t)
	f.processDue(t)
	if got := readFile(t, f.path(".mkv")); got != "new upgraded version" {
		t.Fatalf("destination after restart = %q", got)
	}
	if got := f.currentAttempt(t); got != upgrade.ID {
		t.Fatalf("current attempt after restart = %d, want upgrade", got)
	}
	if names := f.dirEntries(t); len(names) != 1 {
		t.Fatalf("title folder after restart = %v", names)
	}
}

func TestUpgradeFailureAfterDisplacementRestoresCurrentFile(t *testing.T) {
	f := newUpgradeFixture(t, "upgrade-restore", 999206)
	upgrade := createQualityImportAttemptWithContent(t, f.app, f.repo, f.intent, "upgrade.mkv", upgrade2160, "new upgraded version")
	f.app.Importer.SetFileSystem(linkFaultFS{dest: f.path(".mkv"), fault: func() error { return errors.New("disk failure") }})
	if _, err := f.app.Importer.Import(context.Background(), upgrade.ID); err == nil {
		t.Fatal("faulted import succeeded")
	}
	if got := readFile(t, f.path(".mkv")); got != "old version" {
		t.Fatalf("current file not restored: %q", got)
	}
	if names := f.dirEntries(t); len(names) != 1 && !(len(names) == 2 && strings.HasSuffix(names[1], ".partial")) {
		t.Fatalf("title folder = %v", names)
	}
	if got := f.currentAttempt(t); got != f.initial.ID {
		t.Fatalf("current attempt = %d, want initial", got)
	}
	movie, err := movies.NewRepository(f.app.DB).Get(f.movie.ID)
	if err != nil || movie == nil || !movie.HasFile {
		t.Fatalf("movie lost availability: %#v, %v", movie, err)
	}
}

func TestUpgradeCleanupSurvivesRestartAndIsIdempotent(t *testing.T) {
	f := newUpgradeFixture(t, "upgrade-cleanup-restart", 999207)
	upgrade := createQualityImportAttemptWithContent(t, f.app, f.repo, f.intent, "upgrade.mp4", upgrade2160, "new upgraded version")
	if _, err := f.app.Importer.Import(context.Background(), upgrade.ID); err != nil {
		t.Fatal(err)
	}
	f.app.Restart(t)
	if n := f.pendingCleanups(t); n != 1 {
		t.Fatalf("pending cleanups after restart = %d, want 1", n)
	}
	f.processDue(t)
	if _, err := os.Stat(f.path(".mkv")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old file still present: %v", err)
	}
	if _, err := f.app.Work.Enqueue(fulfillment.WorkKindSupersededImportCleanup, f.intent.ID, nil, time.Time{}, 0); err != nil {
		t.Fatal(err)
	}
	f.processDue(t)
	if got := readFile(t, f.path(".mp4")); got != "new upgraded version" {
		t.Fatalf("second cleanup touched the new file: %q", got)
	}
	items, err := fulfillment.NewRepository(f.app.DB.DB).ListWorkItems()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Kind == fulfillment.WorkKindSupersededImportCleanup && item.State != fulfillment.WorkDone {
			t.Fatalf("cleanup item = %#v", item)
		}
	}
}

const oldTorrentHash = "1111111111111111111111111111111111111111"

// withOldTorrent gives the initial attempt a downloader torrent whose content
// path is its verified source file.
func (f *upgradeFixture) withOldTorrent(t *testing.T) string {
	t.Helper()
	f.initial.DownloaderHash = oldTorrentHash
	attempt, err := f.repo.GetAttempt(f.initial.ID)
	if err != nil {
		t.Fatal(err)
	}
	attempt.DownloaderHash = oldTorrentHash
	if err := f.repo.UpdateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	content := filepath.Join(f.app.Media.Root(), "downloads", "initial.mkv")
	f.app.QBit.AddTorrent(oldTorrentHash, "initial", filepath.Dir(content), "movies")
	f.app.QBit.SetComplete(oldTorrentHash)
	f.app.QBit.SetContentPath(oldTorrentHash, content)
	return content
}

func TestUpgradeCleanupRemovesOldTorrentWithDataWhenSafe(t *testing.T) {
	f := newUpgradeFixture(t, "upgrade-torrent-safe", 999208)
	f.withOldTorrent(t)
	upgrade := createQualityImportAttemptWithContent(t, f.app, f.repo, f.intent, "upgrade.mkv", upgrade2160, "new upgraded version")
	if _, err := f.app.Importer.Import(context.Background(), upgrade.ID); err != nil {
		t.Fatal(err)
	}
	f.processDue(t)
	var removed bool
	for _, d := range f.app.QBit.Deletes() {
		if d.Hash == oldTorrentHash && d.DeleteFiles {
			removed = true
		}
	}
	if !removed {
		t.Fatalf("old torrent not removed with data: %#v", f.app.QBit.Deletes())
	}
	if n := f.pendingCleanups(t); n != 0 {
		t.Fatalf("pending cleanups = %d", n)
	}
}

func TestUpgradeCleanupKeepsOldTorrentSharedWithOtherVerifiedMedia(t *testing.T) {
	f := newUpgradeFixture(t, "upgrade-torrent-shared", 999209)
	content := f.withOldTorrent(t)
	other := &fulfillment.Intent{MediaType: fulfillment.MediaTypeMovie, ExternalKey: "upgrade-torrent-other", Title: "Other", Year: 2026, RootFolderPath: f.app.Media.MoviesPath(), State: fulfillment.IntentVerifying, Reason: fulfillment.ReasonAttemptObservedComplete, PolicyVersion: 1, CreatedAt: f.app.Clock.Now(), UpdatedAt: f.app.Clock.Now()}
	if err := f.repo.CreateIntent(other); err != nil {
		t.Fatal(err)
	}
	otherAttempt := &fulfillment.DownloadAttempt{IntentID: other.ID, AttemptNumber: 1, State: fulfillment.AttemptVerified, Reason: fulfillment.ReasonAttemptVerificationPassed, PolicyVersion: 1}
	if err := f.repo.CreateAttempt(otherAttempt); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.CreateVerifiedMediaFile(&fulfillment.VerifiedMediaFile{IntentID: other.ID, AttemptID: otherAttempt.ID, Path: content, SizeBytes: 11, Kind: "movie", VerifiedAt: f.app.Clock.Now()}); err != nil {
		t.Fatal(err)
	}
	upgrade := createQualityImportAttemptWithContent(t, f.app, f.repo, f.intent, "upgrade.mp4", upgrade2160, "new upgraded version")
	if _, err := f.app.Importer.Import(context.Background(), upgrade.ID); err != nil {
		t.Fatal(err)
	}
	f.processDue(t)
	for _, d := range f.app.QBit.Deletes() {
		if d.Hash == oldTorrentHash {
			t.Fatalf("shared old torrent was removed: %#v", d)
		}
	}
	if _, err := os.Stat(f.path(".mkv")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old library file still present: %v", err)
	}
	if n := f.pendingCleanups(t); n != 0 {
		t.Fatalf("pending cleanups = %d", n)
	}
}

func TestEpisodeUpgradeWithSameExtensionReplacesCurrentFile(t *testing.T) {
	app, repo, showsRepo, intent, _ := episodeQualityImportApp(t, "episode-upgrade-same-ext")
	initial := createQualityImportAttemptWithContent(t, app, repo, intent, "initial.mkv", upgrade1080, "old version")
	if _, err := app.Importer.Import(context.Background(), initial.ID); err != nil {
		t.Fatal(err)
	}
	resetQualityIntent(t, app, intent.ID)
	upgrade := createQualityImportAttemptWithContent(t, app, repo, intent, "upgrade.mkv", upgrade2160, "new upgraded version")
	if _, err := app.Importer.Import(context.Background(), upgrade.ID); err != nil {
		t.Fatal(err)
	}
	current, err := showsRepo.CurrentEpisodeQualityVersion(intent.ID)
	if err != nil || current == nil || current.AttemptID != upgrade.ID {
		t.Fatalf("current version = %#v, %v", current, err)
	}
	if _, err := app.Work.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(intent.RootFolderPath, "Quality Episode", "Season 1")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("season folder = %v, %v", entries, err)
	}
	if got := readFile(t, filepath.Join(dir, entries[0].Name())); got != "new upgraded version" {
		t.Fatalf("episode file = %q", got)
	}
}

package rename

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/naming/resolver"
	"github.com/theoneandonlyenx/arrgo/internal/rootfolders"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
)

type fixture struct {
	t                                    *testing.T
	db                                   *database.DB
	svc                                  *Service
	movies, movies2, tv, downloads, base string
	download, oldFile, oldSub, oldNfo    string
}

func write(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	base := t.TempDir()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(base, "arrgo.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &fixture{t: t, db: db, base: base, movies: filepath.Join(base, "movies"), movies2: filepath.Join(base, "movies2"),
		tv: filepath.Join(base, "tv"), downloads: filepath.Join(base, "dl")}
	for _, d := range []string{f.movies, f.movies2, f.tv, f.downloads} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	media := config.MediaConfig{MoviesPath: f.movies, ShowsPath: f.tv}
	roots := rootfolders.New(db, func() config.MediaConfig { return media })
	if err := roots.SyncDefaults(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := roots.Create(context.Background(), rootfolders.Movie, f.movies2); err != nil {
		t.Fatal(err)
	}
	f.svc = New(db, resolver.New(db, settings.NewService(db.DB).Get), roots)

	f.download = write(t, filepath.Join(f.downloads, "matrix.mkv"), "movie-bytes")
	f.oldFile = filepath.Join(f.movies, "Old Folder", "old name.mkv")
	if err := os.MkdirAll(filepath.Dir(f.oldFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(f.download, f.oldFile); err != nil {
		t.Fatal(err)
	}
	f.oldSub = write(t, filepath.Join(f.movies, "Old Folder", "old name.en.srt"), "subs")
	f.oldNfo = write(t, filepath.Join(f.movies, "Old Folder", "old name.nfo"), "nfo")

	f.exec(`INSERT INTO fulfillment_intents (id, media_type, external_key, title, year, root_folder_path, state, created_at, updated_at) VALUES (1,'movie','tmdb:603','The Matrix',1999,?,'fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, f.movies)
	f.exec(`INSERT INTO fulfillment_search_runs (id, intent_id, trigger, query, state, started_at) VALUES (1,1,'t','q','done','2026-01-01T00:00:00Z')`)
	f.exec(`INSERT INTO fulfillment_release_candidates (id, search_run_id, info_hash, indexer, title) VALUES (1,1,'h','i','2026-01-01T00:00:00Z')`)
	f.exec(`INSERT INTO fulfillment_download_attempts (id, intent_id, candidate_id, attempt_number, state) VALUES (1,1,1,1,'attempt.imported')`)
	f.exec(`INSERT INTO fulfillment_import_plans (id, intent_id, attempt_id, source_path, destination_path, requested_mode, size_bytes, state, created_at, updated_at) VALUES (1,1,1,?,?,'hardlink',11,'committed','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, f.download, f.oldFile)
	f.exec(`INSERT INTO fulfillment_imported_media_files (id, intent_id, attempt_id, import_plan_id, source_path, path, size_bytes, mode, imported_at) VALUES (1,1,1,1,?,?,11,'hardlink','2026-01-01T00:00:00Z')`, f.download, f.oldFile)
	f.exec(`INSERT INTO movies (id, tmdb_id, title, year, root_folder_path, fulfillment_intent_id) VALUES (1,603,'The Matrix',1999,?,1)`, f.movies)
	f.exec(`INSERT INTO fulfillment_verified_media_files (id, intent_id, attempt_id, path, size_bytes, verified_at) VALUES (1,1,1,?,11,'2026-01-01T00:00:00Z')`, f.download)
	f.exec(`INSERT INTO subtitle_files (id, verified_media_file_id, language, kind, path, digest, format, source) VALUES (1,1,'en','full',?,'d','srt','adopted')`, f.oldSub)
	f.exec(`INSERT INTO subtitle_publications (verified_media_file_id, language, kind, final_path, digest, state, staged_path) VALUES (1,'en','full',?,'d','published',?)`, f.oldSub, f.oldSub+".staged")
	return f
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

func (f *fixture) str(q string, args ...any) string {
	f.t.Helper()
	var s string
	if err := f.db.QueryRow(q, args...).Scan(&s); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	return s
}

func (f *fixture) newMain() string {
	return filepath.Join(f.movies, "The Matrix (1999)", "The Matrix (1999).mkv")
}

func nlink(t *testing.T, path string) uint64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Sys().(*syscall.Stat_t).Nlink
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

func (f *fixture) resume() {
	f.t.Helper()
	if err := f.svc.Resume(context.Background()); err != nil {
		f.t.Fatal(err)
	}
}

func TestPreviewListsOnlyChangedFilesWithoutTouchingDisk(t *testing.T) {
	f := newFixture(t)
	items, err := f.svc.Preview(context.Background(), MediaMovie, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].OldPath != f.oldFile || items[0].NewPath != f.newMain() || items[0].Conflict != "" || items[0].Title != "The Matrix" {
		t.Fatalf("preview = %+v", items)
	}
	if len(items[0].Subtitles) != 2 {
		t.Fatalf("sidecars = %+v", items[0].Subtitles)
	}
	if !exists(f.oldFile) || exists(f.newMain()) {
		t.Fatal("preview touched the disk")
	}
}

func TestRenameKeepsInodeSidecarsAndDatabaseInStep(t *testing.T) {
	f := newFixture(t)
	job, err := f.svc.Apply(context.Background(), MediaMovie, 1)
	if err != nil || job.State != "pending" || job.Total != 1 {
		t.Fatalf("job = %+v err %v", job, err)
	}
	f.resume()
	job, _ = f.svc.Job(context.Background(), job.ID)
	if job.State != "done" || job.Done != 1 || job.Items[0].State != "done" {
		t.Fatalf("job = %+v", job)
	}
	newMain := f.newMain()
	if exists(f.oldFile) || !exists(newMain) {
		t.Fatal("file not moved")
	}
	di, _ := os.Stat(f.download)
	ni, _ := os.Stat(newMain)
	if !os.SameFile(di, ni) || nlink(t, newMain) != 2 {
		t.Fatalf("hardlink to the download lost (links %d)", nlink(t, newMain))
	}
	newBase := strings.TrimSuffix(newMain, ".mkv")
	for _, p := range []string{newBase + ".en.srt", newBase + ".nfo"} {
		if !exists(p) {
			t.Fatalf("sidecar %s missing", p)
		}
	}
	if exists(f.oldSub) || exists(f.oldNfo) || exists(filepath.Dir(f.oldFile)) {
		t.Fatal("old files or the empty old folder remain")
	}
	if _, err := os.Stat(f.movies); err != nil {
		t.Fatal("root removed")
	}
	if got := f.str(`SELECT path FROM fulfillment_imported_media_files WHERE id=1`); got != newMain {
		t.Fatalf("imported path %q", got)
	}
	if got := f.str(`SELECT path FROM subtitle_files WHERE id=1`); got != newBase+".en.srt" {
		t.Fatalf("subtitle path %q", got)
	}
	if got := f.str(`SELECT final_path || '|' || staged_path FROM subtitle_publications`); got != newBase+".en.srt|"+newBase+".en.srt.staged" {
		t.Fatalf("publication %q", got)
	}
	if items, _ := f.svc.Preview(context.Background(), MediaMovie, 0); len(items) != 0 {
		t.Fatalf("still listed after rename: %+v", items)
	}
}

func TestApplyIsIdempotent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, err := f.svc.Apply(ctx, MediaMovie, 1)
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.svc.Apply(ctx, MediaMovie, 1)
	if err != nil || b.ID != a.ID {
		t.Fatalf("second apply = %+v %v, want job %d", b, err, a.ID)
	}
	if _, err := f.svc.Apply(ctx, MediaMovie, 0); !errors.Is(err, ErrConflict) {
		t.Fatalf("overlapping job err = %v", err)
	}
	f.resume()
	f.resume()
	c, err := f.svc.Apply(ctx, MediaMovie, 1)
	if err != nil || c.ID == a.ID || c.State != "done" || c.Total != 0 {
		t.Fatalf("apply after completion = %+v %v", c, err)
	}
	if !exists(f.newMain()) || nlink(t, f.newMain()) != 2 {
		t.Fatal("file damaged by repeat runs")
	}
}

func TestResumeAfterCrashBetweenLinkAndRemove(t *testing.T) {
	f := newFixture(t)
	job, _ := f.svc.Apply(context.Background(), MediaMovie, 1)
	if err := os.MkdirAll(filepath.Dir(f.newMain()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(f.oldFile, f.newMain()); err != nil {
		t.Fatal(err)
	}
	f.resume()
	if job, _ = f.svc.Job(context.Background(), job.ID); job.State != "done" || exists(f.oldFile) || nlink(t, f.newMain()) != 2 {
		t.Fatalf("not recovered: %+v", job)
	}
	if got := f.str(`SELECT path FROM fulfillment_imported_media_files WHERE id=1`); got != f.newMain() {
		t.Fatalf("imported path %q", got)
	}
}

func TestResumeAfterCrashBeforeDatabaseUpdate(t *testing.T) {
	f := newFixture(t)
	job, _ := f.svc.Apply(context.Background(), MediaMovie, 1)
	if err := os.MkdirAll(filepath.Dir(f.newMain()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.oldFile, f.newMain()); err != nil {
		t.Fatal(err)
	}
	f.resume()
	job, _ = f.svc.Job(context.Background(), job.ID)
	newBase := strings.TrimSuffix(f.newMain(), ".mkv")
	if job.State != "done" || !exists(newBase+".en.srt") || exists(f.oldSub) {
		t.Fatalf("not recovered: %+v", job)
	}
	if got := f.str(`SELECT path FROM subtitle_files WHERE id=1`); got != newBase+".en.srt" {
		t.Fatalf("subtitle path %q", got)
	}
}

func TestConflictingTargetIsRefusedAndOldFileUntouched(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	write(t, f.newMain(), "someone else's file")
	items, _ := f.svc.Preview(ctx, MediaMovie, 1)
	if len(items) != 1 || items[0].Conflict == "" {
		t.Fatalf("preview = %+v", items)
	}
	job, err := f.svc.Apply(ctx, MediaMovie, 1)
	if err != nil || job.State != "failed" || job.Items[0].State != "failed" || job.Items[0].Error == "" {
		t.Fatalf("job = %+v %v", job, err)
	}
	f.resume()
	if !exists(f.oldFile) || !exists(f.oldSub) || nlink(t, f.oldFile) != 2 {
		t.Fatal("old file touched")
	}
	if b, _ := os.ReadFile(f.newMain()); string(b) != "someone else's file" {
		t.Fatal("conflicting file overwritten")
	}
	if got := f.str(`SELECT path FROM fulfillment_imported_media_files WHERE id=1`); got != f.oldFile {
		t.Fatalf("imported path changed to %q", got)
	}
}

func TestTargetAppearingAfterJobCreationFailsTheItem(t *testing.T) {
	f := newFixture(t)
	job, _ := f.svc.Apply(context.Background(), MediaMovie, 1)
	write(t, f.newMain(), "late arrival")
	f.resume()
	job, _ = f.svc.Job(context.Background(), job.ID)
	if job.State != "failed" || job.Items[0].State != "failed" || !exists(f.oldFile) || !exists(f.oldSub) {
		t.Fatalf("job = %+v", job)
	}
}

func TestBothPathsMissingFailsTheItem(t *testing.T) {
	f := newFixture(t)
	job, _ := f.svc.Apply(context.Background(), MediaMovie, 1)
	if err := os.Remove(f.oldFile); err != nil {
		t.Fatal(err)
	}
	f.resume()
	job, _ = f.svc.Job(context.Background(), job.ID)
	if job.State != "failed" || !strings.Contains(job.Items[0].Error, "neither") {
		t.Fatalf("job = %+v", job)
	}
	if got := f.str(`SELECT path FROM fulfillment_imported_media_files WHERE id=1`); got != f.oldFile {
		t.Fatalf("imported path changed to %q", got)
	}
}

func TestCancelledRunLeavesTheJobResumable(t *testing.T) {
	f := newFixture(t)
	job, _ := f.svc.Apply(context.Background(), MediaMovie, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.svc.Resume(ctx); err == nil {
		t.Fatal("cancelled run reported success")
	}
	if got, _ := f.svc.ActiveJobs(context.Background()); len(got) != 1 {
		t.Fatalf("active = %+v", got)
	}
	f.resume()
	if job, _ = f.svc.Job(context.Background(), job.ID); job.State != "done" {
		t.Fatalf("job = %+v", job)
	}
}

func TestMoveSameDeviceRepointsTitleAndKeepsHardlink(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	job, err := f.svc.Move(ctx, MediaMovie, 1, f.movies2)
	if err != nil || job.Kind != KindMove || job.TargetRoot != f.movies2 {
		t.Fatalf("job = %+v %v", job, err)
	}
	if f.str(`SELECT root_folder_path FROM movies WHERE id=1`) != f.movies2 || f.str(`SELECT root_folder_path FROM fulfillment_intents WHERE id=1`) != f.movies2 {
		t.Fatal("roots not updated at job creation")
	}
	f.resume()
	want := filepath.Join(f.movies2, "The Matrix (1999)", "The Matrix (1999).mkv")
	if got := f.str(`SELECT path FROM fulfillment_imported_media_files WHERE id=1`); got != want {
		t.Fatalf("imported path %q", got)
	}
	if !exists(want) || exists(f.oldFile) || nlink(t, want) != 2 || !exists(strings.TrimSuffix(want, ".mkv")+".en.srt") {
		t.Fatal("files not moved as expected")
	}
	if exists(filepath.Dir(f.oldFile)) {
		t.Fatal("empty old folder remains")
	}
	if _, err := os.Stat(f.movies); err != nil {
		t.Fatal("old root removed")
	}
}

func TestMoveAcrossDevicesCopiesVerifiesAndLeavesTheDownload(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	copies := 0
	f.svc.SetOps(Ops{SameDevice: func(string, string) bool { return false }, Copy: func(ctx context.Context, src, dst string) error {
		copies++
		return copyFile(ctx, src, dst)
	}})
	job, err := f.svc.Move(ctx, MediaMovie, 1, f.movies2)
	if err != nil {
		t.Fatal(err)
	}
	f.resume()
	job, _ = f.svc.Job(ctx, job.ID)
	want := filepath.Join(f.movies2, "The Matrix (1999)", "The Matrix (1999).mkv")
	if job.State != "done" || copies != 3 || !strings.Contains(job.Items[0].Note, "no longer a hardlink") {
		t.Fatalf("job = %+v copies %d", job, copies)
	}
	if b, _ := os.ReadFile(want); string(b) != "movie-bytes" || exists(f.oldFile) || nlink(t, want) != 1 {
		t.Fatal("copy wrong")
	}
	if b, _ := os.ReadFile(f.download); string(b) != "movie-bytes" || nlink(t, f.download) != 1 {
		t.Fatal("download touched")
	}
	if exists(want + partialSuffix) {
		t.Fatal("partial file left behind")
	}
}

func TestFailedCopyLeavesOldFileAndNoPartial(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.svc.SetOps(Ops{SameDevice: func(string, string) bool { return false }, Copy: func(_ context.Context, _, dst string) error {
		write(t, dst, "trunc")
		return errors.New("disk full")
	}})
	job, _ := f.svc.Move(ctx, MediaMovie, 1, f.movies2)
	f.resume()
	job, _ = f.svc.Job(ctx, job.ID)
	want := filepath.Join(f.movies2, "The Matrix (1999)", "The Matrix (1999).mkv")
	if job.State != "failed" || !exists(f.oldFile) || exists(want) || exists(want+partialSuffix) {
		t.Fatalf("job = %+v", job)
	}
}

func TestShortCopyIsRejected(t *testing.T) {
	f := newFixture(t)
	f.svc.SetOps(Ops{SameDevice: func(string, string) bool { return false }, Copy: func(_ context.Context, _, dst string) error {
		write(t, dst, "x")
		return nil
	}})
	job, _ := f.svc.Move(context.Background(), MediaMovie, 1, f.movies2)
	f.resume()
	job, _ = f.svc.Job(context.Background(), job.ID)
	if job.State != "failed" || !exists(f.oldFile) || nlink(t, f.oldFile) != 2 {
		t.Fatalf("job = %+v", job)
	}
}

func TestMoveRefusesFullTargetBadRootsAndBusyTitle(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Move(ctx, MediaMovie, 1, f.movies); !errors.Is(err, ErrInvalid) {
		t.Fatalf("same root err = %v", err)
	}
	if _, err := f.svc.Move(ctx, MediaMovie, 1, f.tv); !errors.Is(err, ErrInvalid) || !errors.Is(err, rootfolders.ErrUnknown) {
		t.Fatalf("wrong-type root err = %v", err)
	}
	if _, err := f.svc.Move(ctx, MediaMovie, 99, f.movies2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown title err = %v", err)
	}
	f.svc.SetOps(Ops{SameDevice: func(string, string) bool { return false }, FreeSpace: func(string) int64 { return 3 }})
	if _, err := f.svc.Move(ctx, MediaMovie, 1, f.movies2); !errors.Is(err, ErrConflict) {
		t.Fatalf("no space err = %v", err)
	}
	if f.str(`SELECT root_folder_path FROM movies WHERE id=1`) != f.movies {
		t.Fatal("refused move changed the root")
	}
	f.svc.SetOps(Ops{SameDevice: func(string, string) bool { return true }, FreeSpace: func(string) int64 { return 1 << 40 }})
	if _, err := f.svc.Apply(ctx, MediaMovie, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Move(ctx, MediaMovie, 1, f.movies2); !errors.Is(err, ErrConflict) {
		t.Fatalf("busy title err = %v", err)
	}
}

func TestMoveRefusesAConflictBeforeChangingAnything(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.movies2, "The Matrix (1999)", "The Matrix (1999).mkv"), "other")
	if _, err := f.svc.Move(context.Background(), MediaMovie, 1, f.movies2); !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v", err)
	}
	if f.str(`SELECT root_folder_path FROM movies WHERE id=1`) != f.movies || !exists(f.oldFile) {
		t.Fatal("state changed by a refused move")
	}
}

func TestShowEpisodesAreFoundAndMovedWithTheirShow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	dl := write(t, filepath.Join(f.downloads, "show.s01e02.mkv"), "ep")
	old := filepath.Join(f.tv, "weird", "ep.mkv")
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(dl, old); err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO fulfillment_intents (id, media_type, external_key, title, year, root_folder_path, state, created_at, updated_at) VALUES (2,'episode','tmdb:100:s01e02','Show S01E02',2020,?,'fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, f.tv)
	f.exec(`INSERT INTO fulfillment_intents (id, media_type, external_key, title, year, root_folder_path, state, created_at, updated_at) VALUES (3,'show','tmdb:100','Show',2020,?,'fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, f.tv)
	f.exec(`INSERT INTO fulfillment_download_attempts (id, intent_id, attempt_number, state) VALUES (2,2,1,'attempt.imported')`)
	f.exec(`INSERT INTO fulfillment_import_plans (id, intent_id, attempt_id, source_path, destination_path, requested_mode, size_bytes, state, created_at, updated_at) VALUES (2,2,2,?,?,'hardlink',2,'committed','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, dl, old)
	f.exec(`INSERT INTO fulfillment_imported_media_files (id, intent_id, attempt_id, import_plan_id, source_path, path, size_bytes, mode, imported_at, episodes, show_tmdb_id) VALUES (2,2,2,2,?,?,2,'hardlink','2026-01-01T00:00:00Z','[{"Season":1,"Episode":2}]',100)`, dl, old)
	f.exec(`INSERT INTO shows (id, tmdb_id, title, year, root_folder_path, fulfillment_intent_id) VALUES (1,100,'Show',2020,?,3)`, f.tv)
	items, err := f.svc.Preview(ctx, MediaShow, 1)
	if err != nil || len(items) != 1 || items[0].OldPath != old || !strings.HasPrefix(items[0].NewPath, f.tv+"/") || items[0].Title != "Show S01E02" {
		t.Fatalf("preview = %+v %v", items, err)
	}
	if all, _ := f.svc.Preview(ctx, MediaShow, 0); len(all) != 1 {
		t.Fatalf("all shows = %+v", all)
	}
	if movies, _ := f.svc.Preview(ctx, MediaMovie, 0); len(movies) != 1 {
		t.Fatalf("movies leaked the show: %+v", movies)
	}
	tv2 := filepath.Join(f.base, "tv2")
	if err := os.MkdirAll(tv2, 0o755); err != nil {
		t.Fatal(err)
	}
	roots := rootfolders.New(f.db, func() config.MediaConfig { return config.MediaConfig{MoviesPath: f.movies, ShowsPath: f.tv} })
	if _, err := roots.Create(ctx, rootfolders.Show, tv2); err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO fulfillment_download_attempts (id, intent_id, attempt_number, state) VALUES (6,2,2,'attempt.active')`)
	if _, err := f.svc.Move(ctx, MediaShow, 1, tv2); !errors.Is(err, ErrConflict) {
		t.Fatalf("episode download in flight err = %v", err)
	}
	f.exec(`UPDATE fulfillment_download_attempts SET state='attempt.cancelled' WHERE id=6`)
	if _, err := f.svc.Move(ctx, MediaShow, 1, tv2); err != nil {
		t.Fatal(err)
	}
	f.resume()
	for _, id := range []string{"2", "3"} {
		if got := f.str(`SELECT root_folder_path FROM fulfillment_intents WHERE id=` + id); got != tv2 {
			t.Fatalf("intent %s root %q", id, got)
		}
	}
	if got := f.str(`SELECT path FROM fulfillment_imported_media_files WHERE id=2`); !strings.HasPrefix(got, tv2+"/") || !exists(got) || nlink(t, got) != 2 || exists(old) {
		t.Fatalf("episode path %q", got)
	}
}

func TestTransferCaseOnlyRenameKeepsTheFile(t *testing.T) {
	dir := t.TempDir()
	oldPath, newPath := filepath.Join(dir, "foo.mkv"), filepath.Join(dir, "Foo.mkv")
	if err := os.WriteFile(oldPath, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Service{ops: Ops{SameDevice: func(string, string) bool { return true }}}
	if _, err := s.transfer(context.Background(), oldPath, newPath); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(newPath); err != nil || string(b) != "media" {
		t.Fatalf("file lost: %v", err)
	}
	if hasEntry(dir, "foo.mkv") {
		t.Fatal("old name still listed")
	}
}

func TestShowNeverClaimsTheMovieWithTheSameTMDbNumber(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// The fixture's movie is tmdb:603; TMDb numbers TV ids separately, so a show can also be 603.
	f.exec(`INSERT INTO fulfillment_intents (id, media_type, external_key, title, year, root_folder_path, state, created_at, updated_at) VALUES (3,'show','tmdb:603','Other Show',2020,?,'wanted','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, f.tv)
	f.exec(`INSERT INTO shows (id, tmdb_id, title, year, root_folder_path, fulfillment_intent_id) VALUES (1,603,'Other Show',2020,?,3)`, f.tv)
	for _, id := range []int64{1, 0} {
		items, err := f.svc.Preview(ctx, MediaShow, id)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 0 {
			t.Fatalf("show preview (title %d) claimed movie files: %+v", id, items)
		}
	}
}

func TestResumeAfterCrossDeviceCopyBeforeSourceRemoval(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.svc.SetOps(Ops{SameDevice: func(string, string) bool { return false }})
	job, err := f.svc.Move(ctx, MediaMovie, 1, f.movies2)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(f.movies2, "The Matrix (1999)", "The Matrix (1999).mkv")
	wantBase := strings.TrimSuffix(want, ".mkv")
	// The crash: the main file was copied into place but its source not yet
	// removed, and the subtitle copy too.
	if err := os.MkdirAll(filepath.Dir(want), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(ctx, f.oldFile, want); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(ctx, f.oldSub, wantBase+".en.srt"); err != nil {
		t.Fatal(err)
	}
	f.resume()
	job, _ = f.svc.Job(ctx, job.ID)
	if job.State != "done" {
		t.Fatalf("job = %+v", job)
	}
	if exists(f.oldFile) || exists(f.oldSub) || exists(f.oldNfo) || !exists(wantBase+".nfo") {
		t.Fatal("sources not cleaned up")
	}
	if b, _ := os.ReadFile(want); string(b) != "movie-bytes" {
		t.Fatal("movie lost")
	}
	if b, _ := os.ReadFile(f.download); string(b) != "movie-bytes" {
		t.Fatal("download touched")
	}
	if got := f.str(`SELECT path FROM fulfillment_imported_media_files WHERE id=1`); got != want {
		t.Fatalf("imported path %q", got)
	}
	if got := f.str(`SELECT path FROM subtitle_files WHERE id=1`); got != wantBase+".en.srt" {
		t.Fatalf("subtitle path %q", got)
	}
}

func TestResumeKeepsSourceWhenTheDestinationDiffersAtTheSameSize(t *testing.T) {
	f := newFixture(t)
	job, _ := f.svc.Apply(context.Background(), MediaMovie, 1)
	write(t, f.newMain(), "MOVIE-BYTES")
	f.resume()
	job, _ = f.svc.Job(context.Background(), job.ID)
	if job.State != "failed" || !exists(f.oldFile) || nlink(t, f.oldFile) != 2 {
		t.Fatalf("job = %+v", job)
	}
	if b, _ := os.ReadFile(f.newMain()); string(b) != "MOVIE-BYTES" {
		t.Fatal("destination overwritten")
	}
}

func TestCopyWithWrongBytesIsRejected(t *testing.T) {
	f := newFixture(t)
	f.svc.SetOps(Ops{SameDevice: func(string, string) bool { return false }, Copy: func(_ context.Context, _, dst string) error {
		write(t, dst, "MOVIE-BYTES")
		return nil
	}})
	job, _ := f.svc.Move(context.Background(), MediaMovie, 1, f.movies2)
	f.resume()
	job, _ = f.svc.Job(context.Background(), job.ID)
	if job.State != "failed" || !exists(f.oldFile) || nlink(t, f.oldFile) != 2 {
		t.Fatalf("job = %+v", job)
	}
}

func TestMoveRefusesWhileADownloadOrImportIsInFlight(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.exec(`INSERT INTO fulfillment_download_attempts (id, intent_id, attempt_number, state) VALUES (5,1,2,'attempt.verified')`)
	if _, err := f.svc.Move(ctx, MediaMovie, 1, f.movies2); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "in progress") {
		t.Fatalf("live attempt err = %v", err)
	}
	f.exec(`UPDATE fulfillment_download_attempts SET state='attempt.imported' WHERE id=5`)
	f.exec(`INSERT INTO fulfillment_import_plans (id, intent_id, attempt_id, source_path, destination_path, requested_mode, size_bytes, state, created_at, updated_at) VALUES (5,1,5,'/dl/x.mkv','/movies/x.mkv','hardlink',1,'planned','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
	if _, err := f.svc.Move(ctx, MediaMovie, 1, f.movies2); !errors.Is(err, ErrConflict) {
		t.Fatalf("open import plan err = %v", err)
	}
	if f.str(`SELECT root_folder_path FROM movies WHERE id=1`) != f.movies || !exists(f.oldFile) {
		t.Fatal("refused move changed state")
	}
	f.exec(`UPDATE fulfillment_import_plans SET state='committed' WHERE id=5`)
	if _, err := f.svc.Move(ctx, MediaMovie, 1, f.movies2); err != nil {
		t.Fatalf("move after the import finished: %v", err)
	}
}

func TestMoveRefusesAMissingUnwritableOrUnmountedTargetRoot(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	refused := func(what string) {
		t.Helper()
		if _, err := f.svc.Move(ctx, MediaMovie, 1, f.movies2); !errors.Is(err, ErrConflict) {
			t.Fatalf("%s: err = %v", what, err)
		}
		if f.str(`SELECT root_folder_path FROM movies WHERE id=1`) != f.movies || !exists(f.oldFile) {
			t.Fatalf("%s: refused move changed state", what)
		}
	}
	// An unmounted share: the bare mount point is empty, yet the library has a file there.
	f.exec(`INSERT INTO fulfillment_intents (id, media_type, external_key, title, year, root_folder_path, state, created_at, updated_at) VALUES (9,'movie','tmdb:9','Other',2001,?,'fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, f.movies2)
	f.exec(`INSERT INTO fulfillment_import_plans (id, intent_id, attempt_id, source_path, destination_path, requested_mode, size_bytes, state, created_at, updated_at) VALUES (7,9,1,'/dl/o.mkv',?,'copy',1,'committed','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, filepath.Join(f.movies2, "Other (2001)", "Other (2001).mkv"))
	f.exec(`INSERT INTO fulfillment_imported_media_files (id, intent_id, attempt_id, import_plan_id, source_path, path, size_bytes, mode, imported_at) VALUES (7,9,1,7,'/dl/o.mkv',?,1,'copy','2026-01-01T00:00:00Z')`, filepath.Join(f.movies2, "Other (2001)", "Other (2001).mkv"))
	refused("empty mount point")
	if entries, _ := os.ReadDir(f.movies2); len(entries) != 0 {
		t.Fatal("the write check left a file behind")
	}
	if err := os.Chmod(f.movies2, 0o555); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 { // root ignores the permission bits
		refused("read-only root")
	}
	if err := os.Chmod(f.movies2, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(f.movies2); err != nil {
		t.Fatal(err)
	}
	refused("missing root")
	write(t, filepath.Join(f.movies2, "Other (2001)", "Other (2001).mkv"), "o")
	if _, err := f.svc.Move(ctx, MediaMovie, 1, f.movies2); err != nil {
		t.Fatalf("move to a mounted root: %v", err)
	}
}

func TestRenameKeepsEachFileUnderItsCurrentRoot(t *testing.T) {
	f := newFixture(t)
	inOther := write(t, filepath.Join(f.movies2, "Matrix", "matrix.mkv"), "movie-bytes")
	f.exec(`UPDATE fulfillment_imported_media_files SET path=? WHERE id=1`, inOther)
	want := filepath.Join(f.movies2, "The Matrix (1999)", "The Matrix (1999).mkv")
	items, err := f.svc.Preview(context.Background(), MediaMovie, 1)
	if err != nil || len(items) != 1 || items[0].NewPath != want {
		t.Fatalf("preview = %+v %v", items, err)
	}
	if _, err := f.svc.Apply(context.Background(), MediaMovie, 1); err != nil {
		t.Fatal(err)
	}
	f.resume()
	if got := f.str(`SELECT path FROM fulfillment_imported_media_files WHERE id=1`); got != want || !exists(want) || exists(f.newMain()) {
		t.Fatalf("imported path %q", got)
	}
}

func TestRenameTakesOnlyItsOwnSidecars(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Dir(f.oldFile)
	forced := write(t, filepath.Join(dir, "old name.pt-BR.forced.srt"), "forced")
	// Another title whose name extends ours, with and without its video beside it.
	write(t, filepath.Join(dir, "old name.II.mkv"), "sequel")
	sequelSub := write(t, filepath.Join(dir, "old name.II.srt"), "sequel subs")
	otherSub := write(t, filepath.Join(dir, "old name.Reloaded.2003.en.srt"), "other subs")
	otherNfo := write(t, filepath.Join(dir, "old name.Reloaded.2003.nfo"), "other nfo")
	f.exec(`INSERT INTO subtitle_files (id, verified_media_file_id, language, kind, path, digest, format, source) VALUES (2,1,'en','full',?,'d2','srt','adopted')`, otherSub)
	f.exec(`INSERT INTO subtitle_files (id, verified_media_file_id, language, kind, path, digest, format, source) VALUES (3,1,'en','full',?,'d3','srt','adopted')`, sequelSub)
	items, err := f.svc.Preview(context.Background(), MediaMovie, 1)
	if err != nil || len(items) != 1 || len(items[0].Subtitles) != 3 {
		t.Fatalf("preview = %+v %v", items, err)
	}
	if _, err := f.svc.Apply(context.Background(), MediaMovie, 1); err != nil {
		t.Fatal(err)
	}
	f.resume()
	newBase := strings.TrimSuffix(f.newMain(), ".mkv")
	if exists(forced) || !exists(newBase+".pt-BR.forced.srt") || !exists(newBase+".en.srt") {
		t.Fatal("own sidecars not moved")
	}
	for _, p := range []string{sequelSub, otherSub, otherNfo} {
		if !exists(p) {
			t.Fatalf("%s was taken", p)
		}
	}
	if got := f.str(`SELECT path FROM subtitle_files WHERE id=2`); got != otherSub {
		t.Fatalf("other title's subtitle row rewritten to %q", got)
	}
	if got := f.str(`SELECT path FROM subtitle_files WHERE id=3`); got != sequelSub {
		t.Fatalf("sequel's subtitle row rewritten to %q", got)
	}
	if got := f.str(`SELECT path FROM subtitle_files WHERE id=1`); got != newBase+".en.srt" {
		t.Fatalf("own subtitle row %q", got)
	}
}

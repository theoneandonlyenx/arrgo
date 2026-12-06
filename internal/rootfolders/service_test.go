package rootfolders

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

type fixture struct {
	svc            *Service
	db             *database.DB
	media          *config.MediaConfig
	dir            string
	movies, series string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	dir := t.TempDir()
	f := &fixture{db: db, dir: dir, movies: mkdir(t, dir, "movies"), series: mkdir(t, dir, "tv")}
	f.media = &config.MediaConfig{MoviesPath: f.movies, ShowsPath: f.series}
	f.svc = New(db, func() config.MediaConfig { return *f.media })
	if err := f.svc.SyncDefaults(context.Background()); err != nil {
		t.Fatal(err)
	}
	return f
}

func mkdir(t *testing.T, parts ...string) string {
	t.Helper()
	path := filepath.Join(parts...)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDefaultsAreListedWithSpaceAndCounts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.db.Exec(`INSERT INTO movies (tmdb_id, title, root_folder_path) VALUES (1, 'a', ?), (2, 'b', ?)`, f.movies, f.movies); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`UPDATE movies SET removed_at = '2026-01-01T00:00:00Z' WHERE tmdb_id = 2`); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.List(ctx, Movie)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != f.movies || !got[0].IsDefault || !got[0].Accessible || got[0].TotalSpace == 0 || got[0].TitleCount != 1 {
		t.Fatalf("movie roots = %+v", got)
	}
	all, err := f.svc.ListAll(ctx)
	if err != nil || len(all) != 2 || all[1].MediaType != Show {
		t.Fatalf("all roots = %+v, %v", all, err)
	}
	if _, err := f.svc.List(ctx, "music"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad type err = %v", err)
	}
}

func TestCreateValidatesAndIsIdempotent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	second := mkdir(t, f.dir, "movies2")
	file := filepath.Join(f.dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		mediaType, path string
		want            error
	}{
		{"music", second, ErrInvalid},
		{Movie, "relative/dir", ErrInvalid},
		{Movie, "", ErrInvalid},
		{Movie, filepath.Join(f.dir, "missing"), ErrInvalid},
		{Movie, file, ErrInvalid},
		{Movie, f.series, ErrConflict},
		{Show, mkdir(t, f.movies, "inner"), ErrConflict},
		{Movie, f.dir, ErrConflict},
	} {
		if _, err := f.svc.Create(ctx, tc.mediaType, tc.path); !errors.Is(err, tc.want) {
			t.Errorf("Create(%q, %q) err = %v, want %v", tc.mediaType, tc.path, err, tc.want)
		}
	}
	if _, err := os.Stat(filepath.Join(f.dir, "missing")); !os.IsNotExist(err) {
		t.Fatal("Create must not create folders")
	}

	created, err := f.svc.Create(ctx, Movie, " "+second+"/ ")
	if err != nil || created.Path != second || created.MediaType != Movie || created.IsDefault {
		t.Fatalf("created = %+v, %v", created, err)
	}
	again, err := f.svc.Create(ctx, Movie, second)
	if err != nil || again.ID != created.ID {
		t.Fatalf("repeat = %+v, %v", again, err)
	}
	if roots, _ := f.svc.List(ctx, Movie); len(roots) != 2 {
		t.Fatalf("roots after repeat = %+v", roots)
	}
}

func TestDeleteRefusesDefaultAndUsedRoots(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	movies, _ := f.svc.List(ctx, Movie)
	if err := f.svc.Delete(ctx, movies[0].ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete default err = %v", err)
	}
	if err := f.svc.Delete(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete unknown err = %v", err)
	}

	extra, err := f.svc.Create(ctx, Show, mkdir(t, f.dir, "tv2"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO shows (tmdb_id, title, root_folder_path) VALUES (5, 's', ?)`, extra.Path); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(ctx, extra.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete used err = %v", err)
	}
	if _, err := f.db.Exec(`DELETE FROM shows`); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(ctx, extra.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(extra.Path); err != nil {
		t.Fatalf("delete touched disk: %v", err)
	}
	if _, err := f.svc.Get(ctx, extra.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted root still there: %v", err)
	}
}

func TestResolve(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	second := mkdir(t, f.dir, "movies2")
	if _, err := f.svc.Create(ctx, Movie, second); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mediaType, path, want string
		err                   error
	}{
		{Movie, "", f.movies, nil},
		{Movie, f.movies + "/", f.movies, nil},
		{Movie, second, second, nil},
		{Show, "", f.series, nil},
		{Show, second, "", ErrUnknown},
		{Movie, f.dir, "", ErrUnknown},
		{"music", "", "", ErrInvalid},
	} {
		got, err := f.svc.Resolve(ctx, tc.mediaType, tc.path)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("Resolve(%q, %q) = %q, %v; want %q, %v", tc.mediaType, tc.path, got, err, tc.want, tc.err)
		}
	}
}

func TestSyncDefaultsKeepsReplacedDefault(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	old := f.movies
	f.media.MoviesPath = mkdir(t, f.dir, "films") + "/"
	if err := f.svc.SyncDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SyncDefaults(ctx); err != nil {
		t.Fatalf("repeat sync: %v", err)
	}
	roots, err := f.svc.List(ctx, Movie)
	if err != nil || len(roots) != 2 || roots[0].Path != old || roots[0].IsDefault || !roots[1].IsDefault {
		t.Fatalf("roots = %+v, %v", roots, err)
	}

	f.media.ShowsPath = old
	if err := f.svc.SyncDefaults(ctx); !errors.Is(err, ErrConflict) {
		t.Fatalf("type clash err = %v", err)
	}
}

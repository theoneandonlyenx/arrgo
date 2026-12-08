package migration

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/libraryimport"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

type migrationTestEnv struct {
	db        *database.DB
	clock     *migrationTestClock
	quality   *quality.Service
	movies    *movies.Service
	shows     *shows.Service
	registrar *libraryimport.Service
	svc       *Service
	moviesDir string
	showsDir  string
}

type migrationFakeResolver struct {
	tvdbToTmdb map[int]int
}

func (r migrationFakeResolver) FindTVByTVDBID(id int) (*tmdb.TVShowResult, error) {
	if tmdbID, ok := r.tvdbToTmdb[id]; ok {
		return &tmdb.TVShowResult{ID: tmdbID, Name: fmt.Sprintf("TVDB %d", id)}, nil
	}
	return nil, fmt.Errorf("tvdb id %d not found", id)
}

func newMigrationTestEnv(t *testing.T) *migrationTestEnv {
	t.Helper()
	dir := t.TempDir()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(dir, "arrgo.db")})
	if err != nil {
		t.Fatalf("open migrated test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	clock := newMigrationTestClock(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	qualitySvc := quality.NewService(quality.NewRepository(db))
	env := &migrationTestEnv{
		db:        db,
		clock:     clock,
		quality:   qualitySvc,
		moviesDir: filepath.Join(dir, "movies"),
		showsDir:  filepath.Join(dir, "shows"),
	}
	if err := os.MkdirAll(env.moviesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(env.showsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Media: config.MediaConfig{MoviesPath: env.moviesDir, ShowsPath: env.showsDir}}
	env.movies = movies.NewService(db, cfg, nil, nil, qualitySvc, nil, nil, nil)
	env.shows = shows.NewService(db, cfg, nil, qualitySvc, nil, nil, nil)
	fulfill := fulfillment.NewRepository(db.DB)
	scheduler := fulfillment.NewScheduler(fulfill, clock)
	registrar, err := libraryimport.New(libraryimport.Deps{
		DB:         db,
		Movies:     env.movies,
		Shows:      env.shows,
		Quality:    qualitySvc,
		Scheduler:  scheduler,
		Clock:      clock,
		Extensions: []string{".mkv"},
		Roots: func() libraryimport.Roots {
			return libraryimport.Roots{Movies: []string{env.moviesDir}, Shows: []string{env.showsDir}}
		},
	})
	if err != nil {
		t.Fatalf("library import service: %v", err)
	}
	env.registrar = registrar
	env.svc = NewService(ServiceDeps{
		DB:            db.DB,
		Repository:    NewRepository(db.DB),
		LibraryImport: registrar,
		Fulfillment:   fulfill,
		Movies:        env.movies,
		Shows:         env.shows,
		TMDb:          migrationFakeResolver{tvdbToTmdb: map[int]int{328724: 999001}},
		TempBaseDir:   filepath.Join(dir, "tmp"),
		Clock:         clock,
	})
	return env
}

func captureFixtureArchive(t *testing.T, env *migrationTestEnv, app SourceApp, filename string, files map[string][]byte) *Snapshot {
	t.Helper()
	zipBytes := radarrTestZipFiles(t, files)
	snapshot, err := env.svc.CaptureArchiveSnapshot(context.Background(), app, filename, bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("capture %s archive: %v", app, err)
	}
	return snapshot
}

func captureAllFixtures(t *testing.T, env *migrationTestEnv) []int64 {
	t.Helper()
	radarrSQL, err := os.ReadFile(filepath.Join("testdata", "radarr_v5.sql"))
	if err != nil {
		t.Fatal(err)
	}
	radarrDB := filepath.Join(t.TempDir(), "radarr.db")
	radarrTestBuildSQLiteFromSQL(t, radarrDB, string(radarrSQL))
	radarrDBBytes, err := os.ReadFile(radarrDB)
	if err != nil {
		t.Fatal(err)
	}
	radarr := captureFixtureArchive(t, env, SourceRadarr, "radarr.zip", map[string][]byte{
		"radarr.db": radarrDBBytes,
	})

	sonarrSQL, err := os.ReadFile(filepath.Join("testdata", "sonarr_v4.sql"))
	if err != nil {
		t.Fatal(err)
	}
	sonarrDB := filepath.Join(t.TempDir(), "sonarr.db")
	sonarrTestBuildSQLiteFromSQL(t, sonarrDB, string(sonarrSQL))
	sonarrDBBytes, err := os.ReadFile(sonarrDB)
	if err != nil {
		t.Fatal(err)
	}
	sonarr := captureFixtureArchive(t, env, SourceSonarr, "sonarr.zip", map[string][]byte{
		"sonarr.db": sonarrDBBytes,
	})

	prowlarrDB := filepath.Join(t.TempDir(), "prowlarr.db")
	prowlarrTestBuildDB(t, prowlarrDB, "SENTINEL_PARITY_PROWLARR_KEY", "SENTINEL_PARITY_PROWLARR_QBIT", "SENTINEL_PARITY_PROWLARR_TG")
	prowlarr := captureFixtureArchive(t, env, SourceProwlarr, "prowlarr.zip", map[string][]byte{
		"prowlarr.db": prowlarrTestMustReadFile(t, prowlarrDB),
	})

	bazarrDB := filepath.Join(t.TempDir(), "bazarr.db")
	bazarrTestBuildDB(t, bazarrDB)
	bazarrHandle, err := sql.Open("sqlite3", bazarrDB)
	if err != nil {
		t.Fatal(err)
	}
	// Point the fixture assignments at titles this migration fixture imports.
	if _, err := bazarrHandle.Exec(`UPDATE table_movies SET profileId = 1 WHERE tmdbId = '157336'`); err != nil {
		t.Fatal(err)
	}
	if _, err := bazarrHandle.Exec(`INSERT INTO table_shows (sonarrSeriesId, tvdbId, title, profileId) VALUES (2, 328724, 'TVDB Only Anime', 2)`); err != nil {
		t.Fatal(err)
	}
	_ = bazarrHandle.Close()
	bazarr := captureFixtureArchive(t, env, SourceBazarr, "bazarr.zip", map[string][]byte{
		"bazarr.db": bazarrTestMustReadFile(t, bazarrDB),
	})

	qbitConf := `
[LegalNotice]
Accepted=true

[Preferences]
Downloads\SavePath=/mnt/downloads
WebUI\Address=qbit.internal
WebUI\Port=8443
WebUI\HTTPS\Enabled=true
WebUI\Username=qbitadmin
WebUI\Password_PBKDF2="@ByteArray(SENTINEL_PARITY_QBIT:SENTINEL_PARITY_QBIT_HASH)"
WebUI\Cookie=SENTINEL_PARITY_QBIT_COOKIE
`
	qbit := captureFixtureArchive(t, env, SourceQBittorrent, "qBittorrent.zip", map[string][]byte{
		"qBittorrent/qBittorrent.conf": []byte(qbitConf),
	})

	return []int64{radarr.ID, sonarr.ID, prowlarr.ID, bazarr.ID, qbit.ID}
}

func writeFixtureMedia(t *testing.T, env *migrationTestEnv) map[string]string {
	t.Helper()
	files := map[string]string{
		filepath.Join(env.moviesDir, "The Matrix (1999)", "The.Matrix.1999.1080p.Remux.mkv"):                      "matrix-bytes",
		filepath.Join(env.moviesDir, "Interstellar (2014)", "Interstellar.2014.IMAX.2160p.Remux.mkv"):             "interstellar-bytes",
		filepath.Join(env.showsDir, "Breaking Bad (2008)", "Season 01", "Breaking.Bad.S01E01E02.1080p.Remux.mkv"): "bb-multi",
		filepath.Join(env.showsDir, "Breaking Bad (2008)", "Season 01", "Breaking.Bad.S01E03.2160p.Remux.mkv"):    "bb-e03",
		filepath.Join(env.showsDir, "TVDB Only Anime (2021)", "Season 01", "Anime.S01E01.1080p.WEB-DL.mkv"):       "anime",
	}
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func fullSelection(env *migrationTestEnv, snapshotIDs []int64, mappings []RootPathMapping, clientKey string) Selection {
	return Selection{
		SnapshotIDs:               snapshotIDs,
		RootMappings:              mappings,
		IncludeCustomFormats:      true,
		IncludeQualityProfiles:    true,
		IncludeRootFolders:        true,
		IncludeNaming:             true,
		IncludeExclusions:         true,
		IncludeBlocklist:          true,
		IncludeImportLists:        true,
		IncludeIndexers:           true,
		IncludeRemotePathMappings: true,
		IncludeNotifications:      true,
		IncludeSubtitleProfiles:   true,
		IncludeMovies:             true,
		IncludeShows:              true,
		SelectedDownloadClientKey: clientKey,
	}
}

func standardMappings(env *migrationTestEnv) []RootPathMapping {
	return []RootPathMapping{
		{OldRoot: "/media/movies", NewRoot: env.moviesDir},
		{OldRoot: "/media/tv", NewRoot: env.showsDir},
	}
}

func firstDownloadClientKey(t *testing.T, preview *Preview) string {
	t.Helper()
	if preview == nil || len(preview.DownloadClients.Candidates) == 0 {
		t.Fatal("preview has no download client candidate")
	}
	return preview.DownloadClients.Candidates[0].Key
}

func scalarInt(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return n
}

func familyCounts(t *testing.T, db *sql.DB) map[string]int {
	t.Helper()
	tables := []string{
		"custom_formats", "quality_profiles", "root_folders", "import_exclusions", "import_lists",
		"indexer_configurations", "qbittorrent_connection", "remote_path_mappings", "notifications",
		"subtitle_profiles", "subtitle_profile_assignments", "movies", "shows", "seasons", "episodes",
		"fulfillment_intents", "fulfillment_imported_media_files", "fulfillment_verified_media_files",
		"fulfillment_release_blacklists", "movie_quality_versions", "episode_quality_versions",
	}
	out := map[string]int{}
	for _, table := range tables {
		out[table] = scalarInt(t, db, "SELECT COUNT(*) FROM "+table)
	}
	return out
}

func assertNoSentinelSecrets(t *testing.T, db *sql.DB) {
	t.Helper()
	checks := []struct {
		query string
		args  []any
	}{
		{`SELECT COUNT(*) FROM migration_snapshots WHERE payload LIKE ? OR summary LIKE ? OR source_label LIKE ?`, []any{"%SENTINEL%", "%SENTINEL%", "%SENTINEL%"}},
		{`SELECT COUNT(*) FROM migration_batches WHERE selection LIKE ? OR summary LIKE ? OR error LIKE ?`, []any{"%SENTINEL%", "%SENTINEL%", "%SENTINEL%"}},
		{`SELECT COUNT(*) FROM migration_batch_rows WHERE previous_state LIKE ? OR created_fingerprint LIKE ?`, []any{"%SENTINEL%", "%SENTINEL%"}},
		{`SELECT COUNT(*) FROM migration_batch_items WHERE payload LIKE ? OR reason LIKE ?`, []any{"%SENTINEL%", "%SENTINEL%"}},
	}
	for _, check := range checks {
		if n := scalarInt(t, db, check.query, check.args...); n != 0 {
			t.Fatalf("sentinel secret found in migration storage: %s", check.query)
		}
	}
}

func TestMigrationEndToEndCapturePreviewApplyIdempotent(t *testing.T) {
	ctx := context.Background()
	env := newMigrationTestEnv(t)
	snapshotIDs := captureAllFixtures(t, env)

	preview, err := env.svc.Preview(ctx, snapshotIDs, standardMappings(env))
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(preview.Indexers) == 0 {
		t.Fatal("preview has no indexers")
	}
	seenKeys := map[string]bool{}
	for _, indexer := range preview.Indexers {
		if seenKeys[indexer.Key] {
			t.Fatalf("preview duplicated indexer key %q", indexer.Key)
		}
		seenKeys[indexer.Key] = true
	}
	if len(preview.OmittedItems) == 0 {
		t.Fatal("preview must disclose omitted items")
	}
	if len(preview.NeedsSecrets) == 0 {
		t.Fatal("preview must disclose secrets needing re-entry")
	}
	foundMappedRoot := false
	for _, root := range preview.RootFolders {
		if root.TargetPath == env.moviesDir || root.TargetPath == env.showsDir {
			if !root.Exists {
				t.Fatalf("mapped root %q must exist", root.TargetPath)
			}
			foundMappedRoot = true
		}
	}
	if !foundMappedRoot {
		t.Fatal("preview did not apply root path remapping")
	}

	media := writeFixtureMedia(t, env)

	selection := fullSelection(env, snapshotIDs, standardMappings(env), firstDownloadClientKey(t, preview))
	batch, err := env.svc.Apply(ctx, selection)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if batch.State != BatchStateApplying {
		t.Fatalf("batch state after Phase 2A = %q, want applying", batch.State)
	}
	if err := env.svc.ProcessPendingBatchItems(ctx, batch.ID); err != nil {
		t.Fatalf("process pending items: %v", err)
	}
	finished, err := env.svc.GetBatch(ctx, batch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.State != BatchStateCompleted {
		t.Fatalf("batch state = %q, want completed (summary %+v)", finished.State, finished.Summary)
	}
	if len(finished.Items) != 5 {
		t.Fatalf("batch items = %d, want 5", len(finished.Items))
	}
	// A restart rebuilds the movie and show services, which scan every migrated
	// row. NULL nullable text columns would make that fail; keep this assertion
	// next to the import so the regression cannot return.
	if _, err := env.movies.List(); err != nil {
		t.Fatalf("list migrated movies: %v", err)
	}
	if _, err := env.shows.List(); err != nil {
		t.Fatalf("list migrated shows: %v", err)
	}

	// Files were adopted in place, never moved.
	for path, content := range media {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != content {
			t.Fatalf("media file %s changed or moved: %v", path, err)
		}
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM movies WHERE has_file = 1`); n != 2 {
		t.Fatalf("movies with verified file = %d, want 2", n)
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM movies WHERE tmdb_id = 693134 AND has_file = 0`); n != 1 {
		t.Fatalf("Dune must be imported without a file")
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM movie_quality_versions`); n != 2 {
		t.Fatalf("movie quality versions = %d, want 2", n)
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM movie_quality_versions WHERE quality_id IN (11, 15) AND parsed_evidence LIKE '%FraMeSToR%'`); n < 1 {
		t.Fatalf("movie quality/release group evidence was not persisted")
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM episode_quality_versions`); n != 4 {
		t.Fatalf("episode quality versions = %d, want 4", n)
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM fulfillment_release_blacklists WHERE originating_attempt_id IS NULL`); n != 2 {
		t.Fatalf("migrated blocklist rows with NULL attempt = %d, want 2", n)
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM indexer_configurations WHERE enabled = 0 AND api_key = '' AND cookie = ''`); n != 5 {
		t.Fatalf("paused credential-free indexers = %d, want 5", n)
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM notifications WHERE enabled = 0`); n < 1 {
		t.Fatal("migrated notifications must be added disabled")
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM notifications WHERE enabled = 0 AND on_grab = 1 AND on_import = 1`); n < 1 {
		t.Fatal("notification event toggles were not preserved")
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM subtitle_profile_assignments`); n < 1 {
		t.Fatal("Bazarr subtitle profile assignments were not attached")
	}
	assertNoSentinelSecrets(t, env.db.DB)

	// Re-applying the same snapshot changes no persistent counts except new batch rows.
	afterFirst := familyCounts(t, env.db.DB)
	second, err := env.svc.Apply(ctx, selection)
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if err := env.svc.ProcessPendingBatchItems(ctx, second.ID); err != nil {
		t.Fatalf("second process: %v", err)
	}
	afterSecond := familyCounts(t, env.db.DB)
	for table, want := range afterFirst {
		if afterSecond[table] != want {
			t.Fatalf("second apply changed %s: got %d want %d", table, afterSecond[table], want)
		}
	}

	// Re-capturing the same fixtures and applying again is still idempotent.
	freshIDs := captureAllFixtures(t, env)
	freshPreview, err := env.svc.Preview(ctx, freshIDs, standardMappings(env))
	if err != nil {
		t.Fatalf("fresh preview: %v", err)
	}
	freshSelection := fullSelection(env, freshIDs, standardMappings(env), firstDownloadClientKey(t, freshPreview))
	third, err := env.svc.Apply(ctx, freshSelection)
	if err != nil {
		t.Fatalf("third apply: %v", err)
	}
	if err := env.svc.ProcessPendingBatchItems(ctx, third.ID); err != nil {
		t.Fatalf("third process: %v", err)
	}
	afterThird := familyCounts(t, env.db.DB)
	for table, want := range afterSecond {
		if afterThird[table] != want {
			t.Fatalf("fresh re-capture changed %s: got %d want %d", table, afterThird[table], want)
		}
	}
}

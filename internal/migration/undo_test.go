package migration

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

func applyFixtures(t *testing.T, env *migrationTestEnv, selection func(preview *Preview, snapshotIDs []int64) Selection) (*Batch, *Preview) {
	t.Helper()
	snapshotIDs := captureAllFixtures(t, env)
	preview, err := env.svc.Preview(context.Background(), snapshotIDs, standardMappings(env))
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	sel := selection(preview, snapshotIDs)
	batch, err := env.svc.Apply(context.Background(), sel)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if err := env.svc.ProcessPendingBatchItems(context.Background(), batch.ID); err != nil {
		t.Fatalf("process pending items: %v", err)
	}
	finished, err := env.svc.GetBatch(context.Background(), batch.ID)
	if err != nil {
		t.Fatalf("reload batch: %v", err)
	}
	return finished, preview
}

func TestUndoCleanRestoresPreImportState(t *testing.T) {
	ctx := context.Background()
	env := newMigrationTestEnv(t)
	baseline := familyCounts(t, env.db.DB)

	batch, _ := applyFixtures(t, env, func(preview *Preview, ids []int64) Selection {
		return fullSelection(env, ids, standardMappings(env), firstDownloadClientKey(t, preview))
	})
	if batch.State != BatchStateCompleted {
		items, _ := env.svc.repo.ListBatchItems(ctx, batch.ID)
		t.Fatalf("batch state = %q, want completed (items %d, summary %+v)", batch.State, len(items), batch.Summary)
	}
	afterImport := familyCounts(t, env.db.DB)
	if afterImport["movies"] != 3 || afterImport["shows"] != 2 {
		t.Fatalf("unexpected imported titles: movies=%d shows=%d", afterImport["movies"], afterImport["shows"])
	}

	report, err := env.svc.UndoBatch(ctx, batch.ID)
	if err != nil {
		t.Fatalf("undo: %v", err)
	}
	if report.TotalRemoved == 0 || report.TotalKeptProtected != 0 || report.TotalKeptModified != 0 {
		t.Fatalf("unexpected undo report: %+v", report)
	}
	afterUndo := familyCounts(t, env.db.DB)
	for _, table := range []string{"movies", "shows", "seasons", "episodes", "import_exclusions", "import_lists", "indexer_configurations", "qbittorrent_connection", "remote_path_mappings", "notifications", "subtitle_profiles", "subtitle_profile_assignments", "fulfillment_release_blacklists", "movie_quality_versions", "episode_quality_versions"} {
		if afterUndo[table] != 0 {
			t.Fatalf("clean undo left %d rows in %s", afterUndo[table], table)
		}
	}
	if afterUndo["custom_formats"] != baseline["custom_formats"] {
		t.Fatalf("custom formats after undo = %d, want %d", afterUndo["custom_formats"], baseline["custom_formats"])
	}
	if afterUndo["quality_profiles"] != baseline["quality_profiles"] {
		t.Fatalf("quality profiles after undo = %d, want %d", afterUndo["quality_profiles"], baseline["quality_profiles"])
	}
	if afterUndo["root_folders"] != baseline["root_folders"] {
		t.Fatalf("root folders after undo = %d, want %d", afterUndo["root_folders"], baseline["root_folders"])
	}
	loaded, err := env.svc.GetBatch(ctx, batch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.State != BatchStateUndone || loaded.CanUndo {
		t.Fatalf("undone batch state = %q canUndo=%v", loaded.State, loaded.CanUndo)
	}
}

func TestUndoKeepsUserModifiedProfileAndIndexer(t *testing.T) {
	ctx := context.Background()
	env := newMigrationTestEnv(t)
	baseline := familyCounts(t, env.db.DB)

	batch, _ := applyFixtures(t, env, func(_ *Preview, ids []int64) Selection {
		return Selection{
			SnapshotIDs:            ids,
			IncludeCustomFormats:   true,
			IncludeQualityProfiles: true,
			IncludeRootFolders:     true,
			IncludeIndexers:        true,
		}
	})

	var profileName string
	if err := env.db.DB.QueryRow(`SELECT name FROM quality_profiles WHERE name = 'Remux-2160p'`).Scan(&profileName); err != nil {
		t.Fatalf("find migrated profile: %v", err)
	}
	if _, err := env.db.DB.Exec(`UPDATE quality_profiles SET min_format_score = 999 WHERE name = ?`, profileName); err != nil {
		t.Fatal(err)
	}
	var indexerName string
	if err := env.db.DB.QueryRow(`SELECT name FROM indexer_configurations ORDER BY id LIMIT 1`).Scan(&indexerName); err != nil {
		t.Fatalf("find migrated indexer: %v", err)
	}
	if _, err := env.db.DB.Exec(`UPDATE indexer_configurations SET base_url = 'https://edited.example' WHERE name = ?`, indexerName); err != nil {
		t.Fatal(err)
	}

	report, err := env.svc.UndoBatch(ctx, batch.ID)
	if err != nil {
		t.Fatalf("undo: %v", err)
	}
	if report.TotalKeptModified < 2 {
		t.Fatalf("keptModified = %d, want at least 2 (%+v)", report.TotalKeptModified, report.ByEntity)
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM quality_profiles WHERE name = ? AND min_format_score = 999`, profileName); n != 1 {
		t.Fatal("user-modified quality profile was removed by undo")
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM indexer_configurations WHERE name = ? AND base_url = 'https://edited.example'`, indexerName); n != 1 {
		t.Fatal("user-modified indexer was removed by undo")
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM quality_profiles`); n != baseline["quality_profiles"]+1 {
		t.Fatalf("untouched quality profiles were not removed: got %d want %d", n, baseline["quality_profiles"]+1)
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM indexer_configurations`); n != 1 {
		t.Fatalf("untouched indexers were not removed: got %d want 1", n)
	}
}

func TestUndoProtectsTitlesWithVerifiedMediaAndFiles(t *testing.T) {
	ctx := context.Background()
	env := newMigrationTestEnv(t)
	media := writeFixtureMedia(t, env)

	batch, _ := applyFixtures(t, env, func(preview *Preview, ids []int64) Selection {
		return fullSelection(env, ids, standardMappings(env), firstDownloadClientKey(t, preview))
	})
	verifiedBefore := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM fulfillment_verified_media_files`)
	importedBefore := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM fulfillment_imported_media_files`)
	movieBefore := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM movies`)
	showBefore := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM shows`)

	report, err := env.svc.UndoBatch(ctx, batch.ID)
	if err != nil {
		t.Fatalf("undo: %v", err)
	}
	if report.TotalKeptProtected < 4 {
		t.Fatalf("keptProtectedMedia = %d, want at least 4 (%+v)", report.TotalKeptProtected, report.ByEntity)
	}
	if report.TotalKeptInUse == 0 {
		t.Fatal("profiles/root folders still referenced by kept titles must be kept in use")
	}
	for _, kind := range []EntityKind{EntityQualityProfile, EntityRootFolder, EntityCustomFormat} {
		if report.ByEntity[string(kind)].KeptInUse == 0 {
			t.Fatalf("%s referenced by kept titles must be kept in use: %+v", kind, report.ByEntity)
		}
	}
	if got := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM fulfillment_verified_media_files`); got != verifiedBefore {
		t.Fatalf("verified media changed: got %d want %d", got, verifiedBefore)
	}
	if got := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM fulfillment_imported_media_files`); got != importedBefore {
		t.Fatalf("imported media changed: got %d want %d", got, importedBefore)
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM movies WHERE tmdb_id IN (603, 157336)`); n != 2 {
		t.Fatal("movies owning verified media were removed by undo")
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM shows WHERE tmdb_id IN (1396, 999001)`); n != 2 {
		t.Fatal("shows owning verified media were removed by undo")
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM movies`); n > movieBefore {
		t.Fatalf("movie count grew during undo: %d > %d", n, movieBefore)
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM shows`); n > showBefore {
		t.Fatalf("show count grew during undo: %d > %d", n, showBefore)
	}
	for path, content := range media {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != content {
			t.Fatalf("undo touched media file %s: %v", path, err)
		}
	}
}

func TestUndoRestoresUpdatedNamingAndDownloadClient(t *testing.T) {
	ctx := context.Background()
	env := newMigrationTestEnv(t)
	originalNaming := `{"movieFolder":"{Movie Title}","movieFile":"{Movie Title}","seriesFolder":"{Series Title}","seasonFolder":"Season {season:0}","standardEpisode":"{Series Title} - S{season:00}E{episode:00}","dailyEpisode":"{Series Title} - {Air-Date}","animeEpisode":"{Series Title} - S{season:00}E{episode:00}"}`
	if _, err := env.db.DB.Exec(`INSERT INTO settings (key, value) VALUES ('media_naming', ?)`, originalNaming); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.DB.Exec(`INSERT INTO qbittorrent_connection (id, client_type, host, username, api_key, enabled, revision, updated_at) VALUES (1, 'qbittorrent', 'old-qbit.lan:8080', 'olduser', '', 1, 1, ?)`, env.clock.Now().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}

	snapshotIDs := captureAllFixtures(t, env)
	preview, err := env.svc.Preview(ctx, snapshotIDs, standardMappings(env))
	if err != nil {
		t.Fatal(err)
	}
	sel := Selection{
		SnapshotIDs:               snapshotIDs,
		IncludeNaming:             true,
		SelectedDownloadClientKey: firstDownloadClientKey(t, preview),
		OverwriteExistingClient:   true,
	}
	batch, err := env.svc.Apply(ctx, sel)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if batch.State != BatchStateCompleted {
		t.Fatalf("batch state = %q, want completed", batch.State)
	}
	var currentNaming, currentHost string
	if err := env.db.DB.QueryRow(`SELECT value FROM settings WHERE key = 'media_naming'`).Scan(&currentNaming); err != nil {
		t.Fatal(err)
	}
	if currentNaming == originalNaming {
		t.Fatal("apply did not update naming")
	}
	if err := env.db.DB.QueryRow(`SELECT host FROM qbittorrent_connection WHERE id = 1`).Scan(&currentHost); err != nil {
		t.Fatal(err)
	}
	if currentHost == "old-qbit.lan:8080" {
		t.Fatal("apply did not update the download client")
	}

	report, err := env.svc.UndoBatch(ctx, batch.ID)
	if err != nil {
		t.Fatalf("undo: %v", err)
	}
	if report.TotalRestored < 2 {
		t.Fatalf("restored singletons = %d, want at least 2 (%+v)", report.TotalRestored, report.ByEntity)
	}
	var restoredNaming string
	if err := env.db.DB.QueryRow(`SELECT value FROM settings WHERE key = 'media_naming'`).Scan(&restoredNaming); err != nil {
		t.Fatal(err)
	}
	if restoredNaming != originalNaming {
		t.Fatalf("naming was not restored: got %s want %s", restoredNaming, originalNaming)
	}
	var restoredHost, restoredUser string
	var restoredEnabled bool
	if err := env.db.DB.QueryRow(`SELECT host, username, enabled FROM qbittorrent_connection WHERE id = 1`).Scan(&restoredHost, &restoredUser, &restoredEnabled); err != nil {
		t.Fatal(err)
	}
	if restoredHost != "old-qbit.lan:8080" || restoredUser != "olduser" {
		t.Fatalf("download client was not restored: %s %s", restoredHost, restoredUser)
	}
	if restoredEnabled {
		t.Fatal("undo re-enabled a download client with no stored credential")
	}
	if len(report.Warnings) == 0 || !strings.Contains(strings.ToLower(strings.Join(report.Warnings, " ")), "re-enter") {
		t.Fatalf("undo report does not explain credential re-entry: %+v", report.Warnings)
	}
}

func TestUndoRestoresOverwrittenDownloadClientCredential(t *testing.T) {
	ctx := context.Background()
	env := newMigrationTestEnv(t)
	const existingSecret = "EXISTING_SECRET"
	if _, err := env.db.DB.Exec(`INSERT INTO qbittorrent_connection (id, client_type, host, username, api_key, enabled, revision, updated_at) VALUES (1, 'transmission', 'old-client.lan:9091', 'olduser', ?, 1, 1, ?)`, existingSecret, env.clock.Now().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}

	snapshotIDs := captureAllFixtures(t, env)
	preview, err := env.svc.Preview(ctx, snapshotIDs, standardMappings(env))
	if err != nil {
		t.Fatal(err)
	}
	batch, err := env.svc.Apply(ctx, Selection{
		SnapshotIDs:               snapshotIDs,
		SelectedDownloadClientKey: firstDownloadClientKey(t, preview),
		OverwriteExistingClient:   true,
	})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if batch.State != BatchStateCompleted {
		t.Fatalf("batch state = %q, want completed", batch.State)
	}

	var appliedAPIKey string
	var appliedEnabled bool
	if err := env.db.DB.QueryRow(`SELECT api_key, enabled FROM qbittorrent_connection WHERE id = 1`).Scan(&appliedAPIKey, &appliedEnabled); err != nil {
		t.Fatal(err)
	}
	if appliedAPIKey != existingSecret {
		t.Fatalf("overwrite destroyed the stored credential: got %q", appliedAPIKey)
	}
	if appliedEnabled {
		t.Fatal("overwritten client must stay paused")
	}

	var previousState string
	if err := env.db.DB.QueryRow(`SELECT previous_state FROM migration_batch_rows WHERE entity_kind = 'download_client' AND action = 'updated'`).Scan(&previousState); err != nil {
		t.Fatal(err)
	}
	if err := AssertNoSecrets(previousState, existingSecret); err != nil {
		t.Fatalf("previous_state leaked the prior credential: %v", err)
	}

	report, err := env.svc.UndoBatch(ctx, batch.ID)
	if err != nil {
		t.Fatalf("undo: %v", err)
	}
	var clientType, host, username, apiKey string
	var enabled bool
	if err := env.db.DB.QueryRow(`SELECT client_type, host, username, api_key, enabled FROM qbittorrent_connection WHERE id = 1`).Scan(&clientType, &host, &username, &apiKey, &enabled); err != nil {
		t.Fatal(err)
	}
	if clientType != "transmission" || host != "old-client.lan:9091" || username != "olduser" || apiKey != existingSecret || !enabled {
		t.Fatalf("download client not fully restored: type=%q host=%q user=%q key=%q enabled=%v", clientType, host, username, apiKey, enabled)
	}
	if strings.Contains(strings.ToLower(strings.Join(report.Warnings, " ")), "re-enter") {
		t.Fatalf("undo warned about a credential it preserved: %+v", report.Warnings)
	}
}

func TestPhase2ARollbackLeavesNoPartialProfilesOrFormats(t *testing.T) {
	ctx := context.Background()
	env := newMigrationTestEnv(t)
	baseline := familyCounts(t, env.db.DB)
	snapshotIDs := captureAllFixtures(t, env)
	preview, err := env.svc.Preview(ctx, snapshotIDs, standardMappings(env))
	if err != nil {
		t.Fatal(err)
	}
	env.svc.applyFailure = func() error { return errors.New("injected Phase 2A failure") }
	_, err = env.svc.Apply(ctx, fullSelection(env, snapshotIDs, standardMappings(env), firstDownloadClientKey(t, preview)))
	if err == nil {
		t.Fatal("expected injected failure")
	}
	env.svc.applyFailure = nil
	after := familyCounts(t, env.db.DB)
	for table, want := range baseline {
		if after[table] != want {
			t.Fatalf("failed Phase 2A left %d rows in %s, want %d", after[table], table, want)
		}
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM migration_batches`); n != 0 {
		t.Fatalf("failed Phase 2A left %d batches", n)
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM migration_batch_rows`); n != 0 {
		t.Fatalf("failed Phase 2A left %d batch rows", n)
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM fulfillment_work_items WHERE kind = 'migration.apply'`); n != 0 {
		t.Fatalf("failed Phase 2A left %d migration work items", n)
	}
}

func TestPhase2BRestartFinishesWithoutDuplicates(t *testing.T) {
	ctx := context.Background()
	env := newMigrationTestEnv(t)
	writeFixtureMedia(t, env)
	snapshotIDs := captureAllFixtures(t, env)
	preview, err := env.svc.Preview(ctx, snapshotIDs, standardMappings(env))
	if err != nil {
		t.Fatal(err)
	}
	batch, err := env.svc.Apply(ctx, fullSelection(env, snapshotIDs, standardMappings(env), firstDownloadClientKey(t, preview)))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	snaps, err := env.svc.repo.GetSnapshotsByIDs(ctx, batch.SnapshotIDs)
	if err != nil {
		t.Fatal(err)
	}
	blocklist := collectBlocklist(snaps)
	pending, err := env.svc.repo.ListPendingBatchItems(ctx, batch.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range pending {
		state, reason, entityID, processErr := env.svc.processBatchItem(ctx, batch, blocklist, item)
		if processErr != nil {
			t.Fatalf("partial process: %v", processErr)
		}
		if err := env.svc.repo.UpdateBatchItemState(ctx, item.ID, state, reason, entityID); err != nil {
			t.Fatal(err)
		}
	}

	restarted := NewService(ServiceDeps{
		DB:            env.db.DB,
		Repository:    NewRepository(env.db.DB),
		LibraryImport: env.registrar,
		Fulfillment:   fulfillment.NewRepository(env.db.DB),
		Movies:        env.movies,
		Shows:         env.shows,
		TMDb:          migrationFakeResolver{tvdbToTmdb: map[int]int{328724: 999001}},
		TempBaseDir:   filepath.Join(t.TempDir(), "tmp"),
		Clock:         env.clock,
	})
	if err := restarted.ProcessPendingBatchItems(ctx, batch.ID); err != nil {
		t.Fatalf("restarted process: %v", err)
	}
	finished, err := restarted.GetBatch(ctx, batch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.State != BatchStateCompleted {
		t.Fatalf("batch state = %q, want completed", finished.State)
	}
	remaining, err := restarted.repo.ListPendingBatchItems(ctx, batch.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 0 {
		t.Fatalf("%d items still pending after restart", len(remaining))
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM movies`); n != 3 {
		t.Fatalf("movies = %d, want 3", n)
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM shows`); n != 2 {
		t.Fatalf("shows = %d, want 2", n)
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM movies`) - scalarInt(t, env.db.DB, `SELECT COUNT(DISTINCT tmdb_id) FROM movies`); n != 0 {
		t.Fatalf("restart duplicated movies by %d", n)
	}
	if n := scalarInt(t, env.db.DB, `SELECT COUNT(*) FROM shows`) - scalarInt(t, env.db.DB, `SELECT COUNT(DISTINCT tmdb_id) FROM shows`); n != 0 {
		t.Fatalf("restart duplicated shows by %d", n)
	}
}

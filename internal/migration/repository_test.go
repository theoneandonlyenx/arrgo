package migration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

func repoTestOpenDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{
		Path: filepath.Join(t.TempDir(), "migration-test.db"),
	})
	if err != nil {
		t.Fatalf("open migrated test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func repoTestExec(t *testing.T, db *sql.DB, query string, args ...any) int64 {
	t.Helper()
	res, err := db.Exec(query, args...)
	if err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func fpTestAssertHashChanged(t *testing.T, ctx context.Context, q DBTX, kind EntityKind, entityID, before, mutation string) string {
	t.Helper()
	after, exists, err := FingerprintEntity(ctx, q, kind, entityID)
	if err != nil {
		t.Fatalf("FingerprintEntity(%s, %s) after %s: %v", kind, entityID, mutation, err)
	}
	if !exists {
		t.Fatalf("FingerprintEntity(%s, %s) after %s: exists=false, want true", kind, entityID, mutation)
	}
	if len(after) != 64 {
		t.Fatalf("FingerprintEntity(%s, %s) len=%d, want 64 hex chars", kind, entityID, len(after))
	}
	if after == before {
		t.Fatalf("FingerprintEntity(%s, %s) did not change after %s (hash=%s)", kind, entityID, mutation, after)
	}
	return after
}

func fpTestAssertHashStable(t *testing.T, ctx context.Context, q DBTX, kind EntityKind, entityID, expected string) {
	t.Helper()
	got, exists, err := FingerprintEntity(ctx, q, kind, entityID)
	if err != nil {
		t.Fatalf("FingerprintEntity(%s, %s) repeat: %v", kind, entityID, err)
	}
	if !exists {
		t.Fatalf("FingerprintEntity(%s, %s) repeat: exists=false, want true", kind, entityID)
	}
	if got != expected {
		t.Fatalf("FingerprintEntity(%s, %s) not deterministic: got %s, want %s", kind, entityID, got, expected)
	}
}

func TestRepositorySnapshotsCRUDAndSummaryListing(t *testing.T) {
	ctx := context.Background()
	db := repoTestOpenDB(t)
	repo := NewRepository(db.DB)

	t0 := time.Date(2026, 8, 20, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)

	snap1, err := repo.CreateSnapshot(ctx, &Snapshot{
		SourceApp:     SourceRadarr,
		SourceMode:    SourceModeArchive,
		SourceLabel:   "radarr-backup.zip",
		SourceVersion: "5.14.0",
		Payload: &SnapshotPayload{
			SourceApp:     SourceRadarr,
			SourceVersion: "5.14.0",
			Movies: []MovieRecord{
				{TmdbID: 550, Title: "Fight Club", Year: 1999, Monitored: true, MovieFile: &MovieFileRecord{Path: "/movies/Fight Club.mkv"}},
				{TmdbID: 603, Title: "The Matrix", Year: 1999, Monitored: true},
			},
			Warnings: []Warning{{Category: "naming", Code: "token_dropped", Message: "dropped {Original Title}"}},
		},
		CreatedAt: t0,
	})
	if err != nil {
		t.Fatalf("CreateSnapshot 1: %v", err)
	}
	if snap1.ID <= 0 {
		t.Fatalf("snap1.ID = %d, want > 0", snap1.ID)
	}
	if snap1.Summary.Movies != 2 || snap1.Summary.MovieFiles != 1 || snap1.Summary.WarningCount != 1 {
		t.Fatalf("auto-computed summary = %+v", snap1.Summary)
	}

	snap2, err := repo.CreateSnapshot(ctx, &Snapshot{
		SourceApp:     SourceSonarr,
		SourceMode:    SourceModeAPI,
		SourceLabel:   "http://sonarr.local:8989",
		SourceVersion: "4.0.9",
		Payload: &SnapshotPayload{
			SourceApp: SourceSonarr,
			Shows:     []ShowRecord{{TmdbID: 1396, TvdbID: 81189, Title: "Breaking Bad", Monitored: true}},
		},
		CreatedAt: t1,
	})
	if err != nil {
		t.Fatalf("CreateSnapshot 2: %v", err)
	}

	// GetSnapshot returns full payload.
	got1, err := repo.GetSnapshot(ctx, snap1.ID)
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}
	if got1.Payload == nil || len(got1.Payload.Movies) != 2 || got1.Payload.Movies[0].Title != "Fight Club" {
		t.Fatalf("GetSnapshot payload mismatch: %+v", got1.Payload)
	}
	if got1.SourceLabel != "radarr-backup.zip" || got1.SourceVersion != "5.14.0" {
		t.Fatalf("GetSnapshot metadata mismatch: %+v", got1)
	}

	// Missing snapshot returns ErrNotFound.
	if _, err := repo.GetSnapshot(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetSnapshot missing err = %v, want ErrNotFound", err)
	}

	// GetSnapshotsByIDs deduplicates IDs and returns full payloads ordered by ID ASC.
	byIDs, err := repo.GetSnapshotsByIDs(ctx, []int64{snap2.ID, snap1.ID, snap2.ID})
	if err != nil {
		t.Fatalf("GetSnapshotsByIDs: %v", err)
	}
	if len(byIDs) != 2 || byIDs[0].ID != snap1.ID || byIDs[1].ID != snap2.ID {
		t.Fatalf("GetSnapshotsByIDs = %+v", byIDs)
	}
	if byIDs[0].Payload == nil || byIDs[1].Payload == nil {
		t.Fatalf("GetSnapshotsByIDs omitted payload")
	}

	emptyByIDs, err := repo.GetSnapshotsByIDs(ctx, nil)
	if err != nil || len(emptyByIDs) != 0 {
		t.Fatalf("GetSnapshotsByIDs(nil) = %v, %v", emptyByIDs, err)
	}

	// ListSnapshots returns newest first and MUST omit full Payload.
	listed, err := repo.ListSnapshots(ctx)
	if err != nil {
		t.Fatalf("ListSnapshots: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("ListSnapshots len = %d, want 2", len(listed))
	}
	if listed[0].ID != snap2.ID || listed[1].ID != snap1.ID {
		t.Fatalf("ListSnapshots order = [%d, %d], want [%d, %d]", listed[0].ID, listed[1].ID, snap2.ID, snap1.ID)
	}
	for i, s := range listed {
		if s.Payload != nil {
			t.Fatalf("ListSnapshots[%d].Payload != nil, want nil (payload omitted)", i)
		}
	}
	if listed[1].Summary.Movies != 2 || listed[0].Summary.Shows != 1 {
		t.Fatalf("ListSnapshots summaries mismatch: %+v", listed)
	}

	// DeleteSnapshot removes row and returns ErrNotFound on repeat.
	if err := repo.DeleteSnapshot(ctx, snap1.ID); err != nil {
		t.Fatalf("DeleteSnapshot: %v", err)
	}
	if err := repo.DeleteSnapshot(ctx, snap1.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteSnapshot repeat err = %v, want ErrNotFound", err)
	}
	remaining, err := repo.ListSnapshots(ctx)
	if err != nil || len(remaining) != 1 || remaining[0].ID != snap2.ID {
		t.Fatalf("ListSnapshots after delete = %+v, err=%v", remaining, err)
	}
}

func TestRepositoryBatchesItemsAndAtomicRollback(t *testing.T) {
	ctx := context.Background()
	db := repoTestOpenDB(t)
	repo := NewRepository(db.DB)

	// Verify rollback of CreateBatchTx + InsertBatchItemsTx + InsertBatchRowTx leaves zero rows.
	txRollback, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin rollback tx: %v", err)
	}
	rolledBatch, err := repo.CreateBatchTx(ctx, txRollback, &Batch{
		State:       BatchStateApplying,
		SnapshotIDs: []int64{1},
		Selection:   Selection{SnapshotIDs: []int64{1}, IncludeMovies: true},
	})
	if err != nil {
		t.Fatalf("CreateBatchTx rollback: %v", err)
	}
	if err := repo.InsertBatchItemsTx(ctx, txRollback, rolledBatch.ID, []BatchItem{
		{ItemKind: BatchItemKindMovie, ItemKey: "tmdb:550", Payload: json.RawMessage(`{"tmdbId":550}`)},
	}); err != nil {
		t.Fatalf("InsertBatchItemsTx rollback: %v", err)
	}
	if err := repo.InsertBatchRowTx(ctx, txRollback, BatchRow{
		BatchID:            rolledBatch.ID,
		EntityKind:         EntityMovie,
		EntityID:           "1",
		Action:             BatchRowActionCreated,
		CreatedFingerprint: "abc",
	}); err != nil {
		t.Fatalf("InsertBatchRowTx rollback: %v", err)
	}
	if err := txRollback.Rollback(); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if batches, err := repo.ListBatches(ctx); err != nil || len(batches) != 0 {
		t.Fatalf("batches after rollback = %+v, err=%v", batches, err)
	}

	// Commit a real batch inside a transaction.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	t0 := time.Date(2026, 8, 21, 12, 0, 0, 0, time.UTC)
	batch, err := repo.CreateBatchTx(ctx, tx, &Batch{
		State:       BatchStateApplying,
		SnapshotIDs: []int64{10, 20},
		Selection:   Selection{SnapshotIDs: []int64{10, 20}, IncludeMovies: true, IncludeShows: true},
		Summary:     BatchSummary{PendingTitles: 3},
		CreatedAt:   t0,
	})
	if err != nil {
		t.Fatalf("CreateBatchTx: %v", err)
	}
	if batch.CanUndo {
		t.Fatalf("applying batch CanUndo = true, want false")
	}

	items := []BatchItem{
		{ItemKind: BatchItemKindMovie, ItemKey: "tmdb:550", Payload: json.RawMessage(`{"title":"Fight Club"}`)},
		{ItemKind: BatchItemKindMovie, ItemKey: "tmdb:603", Payload: json.RawMessage(`{"title":"The Matrix"}`)},
		{ItemKind: BatchItemKindShow, ItemKey: "tvdb:81189", Payload: json.RawMessage(`{"title":"Breaking Bad"}`)},
		// Duplicate key should be ignored idempotently.
		{ItemKind: BatchItemKindMovie, ItemKey: "tmdb:550", Payload: json.RawMessage(`{"title":"Duplicate"}`)},
	}
	if err := repo.InsertBatchItemsTx(ctx, tx, batch.ID, items); err != nil {
		t.Fatalf("InsertBatchItemsTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	applying, err := repo.HasApplyingBatch(ctx)
	if err != nil || !applying {
		t.Fatalf("HasApplyingBatch = %v, %v; want true, nil", applying, err)
	}

	allItems, err := repo.ListBatchItems(ctx, batch.ID)
	if err != nil {
		t.Fatalf("ListBatchItems: %v", err)
	}
	if len(allItems) != 3 {
		t.Fatalf("ListBatchItems len = %d, want 3", len(allItems))
	}
	if string(allItems[0].Payload) != `{"title":"Fight Club"}` {
		t.Fatalf("duplicate InsertBatchItemsTx overwrote payload: %s", allItems[0].Payload)
	}

	pendingTwo, err := repo.ListPendingBatchItems(ctx, batch.ID, 2)
	if err != nil || len(pendingTwo) != 2 {
		t.Fatalf("ListPendingBatchItems(limit=2) len=%d err=%v, want 2", len(pendingTwo), err)
	}
	pendingAll, err := repo.ListPendingBatchItems(ctx, batch.ID, 0)
	if err != nil || len(pendingAll) != 3 {
		t.Fatalf("ListPendingBatchItems(limit=0) len=%d err=%v, want 3", len(pendingAll), err)
	}

	// Update item states and check counts.
	if err := repo.UpdateBatchItemState(ctx, allItems[0].ID, BatchItemStateImported, "", 101); err != nil {
		t.Fatalf("UpdateBatchItemState 0: %v", err)
	}
	if err := repo.UpdateBatchItemState(ctx, allItems[1].ID, BatchItemStateExisting, "already in library", 102); err != nil {
		t.Fatalf("UpdateBatchItemState 1: %v", err)
	}
	if err := repo.UpdateBatchItemState(ctx, allItems[2].ID, BatchItemStateSkipped, "tmdb_unresolved", 0); err != nil {
		t.Fatalf("UpdateBatchItemState 2: %v", err)
	}
	if err := repo.UpdateBatchItemState(ctx, 999999, BatchItemStateFailed, "missing", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateBatchItemState missing err = %v, want ErrNotFound", err)
	}

	counts, err := repo.CountBatchItemsByState(ctx, batch.ID)
	if err != nil {
		t.Fatalf("CountBatchItemsByState: %v", err)
	}
	if counts[BatchItemStateImported] != 1 || counts[BatchItemStateExisting] != 1 || counts[BatchItemStateSkipped] != 1 || counts[BatchItemStatePending] != 0 {
		t.Fatalf("CountBatchItemsByState = %+v", counts)
	}

	// UpdateBatchSummary.
	updatedSummary := BatchSummary{
		TotalCreated:    1,
		TotalExisting:   1,
		TotalSkipped:    1,
		CompletedTitles: 3,
		ByCategory:      map[string]CategoryCounts{"movies": {Created: 1, Existing: 1}},
	}
	if err := repo.UpdateBatchSummary(ctx, batch.ID, updatedSummary); err != nil {
		t.Fatalf("UpdateBatchSummary: %v", err)
	}

	// Transition applying -> completed.
	completedAt := t0.Add(5 * time.Minute)
	if err := repo.UpdateBatchStateTx(ctx, nil, batch.ID, BatchStateCompleted, &updatedSummary, "", &completedAt, nil); err != nil {
		t.Fatalf("UpdateBatchStateTx completed: %v", err)
	}
	applying, err = repo.HasApplyingBatch(ctx)
	if err != nil || applying {
		t.Fatalf("HasApplyingBatch after completion = %v, %v; want false, nil", applying, err)
	}
	gotCompleted, err := repo.GetBatch(ctx, batch.ID)
	if err != nil {
		t.Fatalf("GetBatch completed: %v", err)
	}
	if gotCompleted.State != BatchStateCompleted || !gotCompleted.CanUndo || gotCompleted.CompletedAt == nil || !gotCompleted.CompletedAt.Equal(completedAt) {
		t.Fatalf("completed batch mismatch: %+v", gotCompleted)
	}

	// Transition completed -> undone with nil summary & nil completedAt must preserve both!
	undoneAt := completedAt.Add(2 * time.Minute)
	if err := repo.UpdateBatchStateTx(ctx, nil, batch.ID, BatchStateUndone, nil, "", nil, &undoneAt); err != nil {
		t.Fatalf("UpdateBatchStateTx undone: %v", err)
	}
	gotUndone, err := repo.GetBatch(ctx, batch.ID)
	if err != nil {
		t.Fatalf("GetBatch undone: %v", err)
	}
	if gotUndone.State != BatchStateUndone || gotUndone.CanUndo {
		t.Fatalf("undone batch state/canUndo mismatch: %+v", gotUndone)
	}
	if gotUndone.CompletedAt == nil || !gotUndone.CompletedAt.Equal(completedAt) {
		t.Fatalf("undone batch lost CompletedAt: %+v", gotUndone.CompletedAt)
	}
	if gotUndone.UndoneAt == nil || !gotUndone.UndoneAt.Equal(undoneAt) {
		t.Fatalf("undone batch UndoneAt mismatch: %+v", gotUndone.UndoneAt)
	}
	if gotUndone.Summary.TotalCreated != 1 || gotUndone.Summary.ByCategory["movies"].Created != 1 {
		t.Fatalf("undone batch lost Summary: %+v", gotUndone.Summary)
	}

	// ListBatches returns the batch.
	listedBatches, err := repo.ListBatches(ctx)
	if err != nil || len(listedBatches) != 1 || listedBatches[0].ID != batch.ID {
		t.Fatalf("ListBatches = %+v, err=%v", listedBatches, err)
	}
}

func TestRepositoryBatchRowsIdempotentAndReverseOrder(t *testing.T) {
	ctx := context.Background()
	db := repoTestOpenDB(t)
	repo := NewRepository(db.DB)

	batch, err := repo.CreateBatchTx(ctx, nil, &Batch{
		State:       BatchStateApplying,
		SnapshotIDs: []int64{1},
	})
	if err != nil {
		t.Fatalf("CreateBatchTx: %v", err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}

	// Insert rows in forward dependency order (reverse of UndoReverseOrder) plus two rows per kind.
	for i := len(UndoReverseOrder) - 1; i >= 0; i-- {
		kind := UndoReverseOrder[i]
		for seq := 1; seq <= 2; seq++ {
			entityID := fmt.Sprintf("%d", seq)
			if kind == EntityNaming {
				entityID = fmt.Sprintf("media_naming_%d", seq)
			}
			err := repo.InsertBatchRowTx(ctx, tx, BatchRow{
				BatchID:            batch.ID,
				EntityKind:         kind,
				EntityID:           entityID,
				Action:             BatchRowActionCreated,
				CreatedFingerprint: fmt.Sprintf("fp-%s-%d", kind, seq),
				PreviousState:      fmt.Sprintf(`{"prev":%d}`, seq),
			})
			if err != nil {
				t.Fatalf("InsertBatchRowTx(%s, %s): %v", kind, entityID, err)
			}
		}
	}

	// Re-inserting an existing (batch_id, entity_kind, entity_id) must be a no-op and keep original fingerprint/previous_state.
	if err := repo.InsertBatchRowTx(ctx, tx, BatchRow{
		BatchID:            batch.ID,
		EntityKind:         EntityNaming,
		EntityID:           "media_naming_1",
		Action:             BatchRowActionUpdated,
		CreatedFingerprint: "OVERWRITTEN_BAD",
		PreviousState:      "OVERWRITTEN_BAD",
	}); err != nil {
		t.Fatalf("duplicate InsertBatchRowTx: %v", err)
	}

	rows, err := repo.ListBatchRowsTx(ctx, tx, batch.ID)
	if err != nil {
		t.Fatalf("ListBatchRowsTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	wantCount := len(UndoReverseOrder) * 2
	if len(rows) != wantCount {
		t.Fatalf("ListBatchRowsTx len = %d, want %d", len(rows), wantCount)
	}

	// Verify exact UndoReverseOrder grouping and id DESC within each entity kind.
	idx := 0
	for _, wantKind := range UndoReverseOrder {
		first := rows[idx]
		second := rows[idx+1]
		idx += 2
		if first.EntityKind != wantKind || second.EntityKind != wantKind {
			t.Fatalf("order mismatch at %s: got %s, %s", wantKind, first.EntityKind, second.EntityKind)
		}
		if first.ID <= second.ID {
			t.Fatalf("within kind %s expected id DESC, got %d then %d", wantKind, first.ID, second.ID)
		}
		if wantKind == EntityNaming && second.EntityID == "media_naming_1" {
			if second.CreatedFingerprint != "fp-naming-1" || second.PreviousState != `{"prev":1}` {
				t.Fatalf("duplicate InsertBatchRowTx overwrote original row: %+v", second)
			}
		}
	}
}

func TestFingerprintAllEntityKindsAndMutations(t *testing.T) {
	ctx := context.Background()
	db := repoTestOpenDB(t)
	raw := db.DB
	now := "2026-08-23T12:00:00Z"

	// Unsupported kind & invalid ID checks.
	if _, _, err := FingerprintEntity(ctx, raw, EntityKind("unknown_kind"), "1"); err == nil {
		t.Fatal("expected error for unsupported entity kind")
	}
	if _, _, err := FingerprintEntity(ctx, raw, EntityMovie, "not-an-int"); err == nil {
		t.Fatal("expected error for non-numeric movie id")
	}

	// Missing rows return ("", false, nil).
	for _, kind := range UndoReverseOrder {
		missingID := "999999"
		if kind == EntityNaming {
			missingID = "nonexistent_naming_key"
		}
		h, exists, err := FingerprintEntity(ctx, raw, kind, missingID)
		if err != nil || exists || h != "" {
			t.Fatalf("missing FingerprintEntity(%s): h=%q exists=%v err=%v", kind, h, exists, err)
		}
	}

	// 1. custom_format (no updated_at)
	t.Run("custom_format", func(t *testing.T) {
		id := repoTestExec(t, raw, `INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('HDR10+', 0, '[{"name":"HDR","value":"hdr10plus"}]')`)
		eid := strconv.FormatInt(id, 10)
		h0, exists, err := FingerprintEntity(ctx, raw, EntityCustomFormat, eid)
		if err != nil || !exists {
			t.Fatalf("initial fingerprint: exists=%v err=%v", exists, err)
		}
		fpTestAssertHashStable(t, ctx, raw, EntityCustomFormat, eid, h0)

		// Reordered JSON keys / whitespace should produce the exact same canonical hash.
		repoTestExec(t, raw, `UPDATE custom_formats SET specifications = '[ { "value" : "hdr10plus" , "name" : "HDR" } ]' WHERE id = ?`, id)
		fpTestAssertHashStable(t, ctx, raw, EntityCustomFormat, eid, h0)

		// Any user edit must change the hash.
		repoTestExec(t, raw, `UPDATE custom_formats SET include_when_renaming = 1 WHERE id = ?`, id)
		h1 := fpTestAssertHashChanged(t, ctx, raw, EntityCustomFormat, eid, h0, "toggle include_when_renaming")
		repoTestExec(t, raw, `UPDATE custom_formats SET specifications = '[{"name":"HDR","value":"dv"}]' WHERE id = ?`, id)
		fpTestAssertHashChanged(t, ctx, raw, EntityCustomFormat, eid, h1, "edit specifications")
	})

	// 2. quality_profile (no updated_at)
	t.Run("quality_profile", func(t *testing.T) {
		id := repoTestExec(t, raw, `INSERT INTO quality_profiles (name, upgrade_allowed, cutoff, items, policy, policy_version, format_items, min_format_score, cutoff_format_score) VALUES ('Migrated-1080p', 1, 10, '[{"qualityId":9,"allowed":true},{"qualityId":10,"allowed":true}]', '{"allowMultiLanguage":true}', 1, '[]', 0, 100)`)
		eid := strconv.FormatInt(id, 10)
		h0, exists, err := FingerprintEntity(ctx, raw, EntityQualityProfile, eid)
		if err != nil || !exists {
			t.Fatalf("initial fingerprint: exists=%v err=%v", exists, err)
		}
		fpTestAssertHashStable(t, ctx, raw, EntityQualityProfile, eid, h0)
		repoTestExec(t, raw, `UPDATE quality_profiles SET cutoff = 11 WHERE id = ?`, id)
		h1 := fpTestAssertHashChanged(t, ctx, raw, EntityQualityProfile, eid, h0, "change cutoff")
		repoTestExec(t, raw, `UPDATE quality_profiles SET min_format_score = 50 WHERE id = ?`, id)
		fpTestAssertHashChanged(t, ctx, raw, EntityQualityProfile, eid, h1, "change min_format_score")
	})

	// 3. root_folder (no updated_at)
	t.Run("root_folder", func(t *testing.T) {
		id := repoTestExec(t, raw, `INSERT INTO root_folders (media_type, path) VALUES ('movie', '/media/movies-migrated')`)
		eid := strconv.FormatInt(id, 10)
		h0, exists, err := FingerprintEntity(ctx, raw, EntityRootFolder, eid)
		if err != nil || !exists {
			t.Fatalf("initial fingerprint: exists=%v err=%v", exists, err)
		}
		fpTestAssertHashStable(t, ctx, raw, EntityRootFolder, eid, h0)
		repoTestExec(t, raw, `UPDATE root_folders SET path = '/media/movies-renamed' WHERE id = ?`, id)
		fpTestAssertHashChanged(t, ctx, raw, EntityRootFolder, eid, h0, "change path")
	})

	// 4. naming (settings key 'media_naming')
	t.Run("naming", func(t *testing.T) {
		repoTestExec(t, raw, `INSERT OR REPLACE INTO settings (key, value) VALUES ('media_naming', '{"movieFolder":"{Movie Title} ({Release Year})","movieFile":"{Movie Title}"}')`)
		h0, exists, err := FingerprintEntity(ctx, raw, EntityNaming, "media_naming")
		if err != nil || !exists {
			t.Fatalf("initial fingerprint: exists=%v err=%v", exists, err)
		}
		fpTestAssertHashStable(t, ctx, raw, EntityNaming, "media_naming", h0)
		repoTestExec(t, raw, `UPDATE settings SET value = '{"movieFolder":"{Movie Title}","movieFile":"{Movie Title}"}' WHERE key = 'media_naming'`)
		fpTestAssertHashChanged(t, ctx, raw, EntityNaming, "media_naming", h0, "edit media_naming")
	})

	// 5. exclusion (no updated_at)
	t.Run("exclusion", func(t *testing.T) {
		id := repoTestExec(t, raw, `INSERT INTO import_exclusions (media_type, tmdb_id, tvdb_id, title, year, created_at) VALUES ('movie', 777, 0, 'Excluded Film', 2020, ?)`, now)
		eid := strconv.FormatInt(id, 10)
		h0, exists, err := FingerprintEntity(ctx, raw, EntityExclusion, eid)
		if err != nil || !exists {
			t.Fatalf("initial fingerprint: exists=%v err=%v", exists, err)
		}
		fpTestAssertHashStable(t, ctx, raw, EntityExclusion, eid, h0)
		repoTestExec(t, raw, `UPDATE import_exclusions SET title = 'Edited Film' WHERE id = ?`, id)
		fpTestAssertHashChanged(t, ctx, raw, EntityExclusion, eid, h0, "edit title")
	})

	// 6. import_list
	t.Run("import_list", func(t *testing.T) {
		id := repoTestExec(t, raw, `INSERT INTO import_lists (name, kind, source, media_type, enabled, quality_profile_id, root_folder_path, monitor, search_on_add, sync_interval_minutes, next_sync_at, created_at, updated_at) VALUES ('Trakt Watchlist', 'trakt_watchlist', 'watchlist', 'movie', 0, 1, '/movies', 'all', 0, 360, ?, ?, ?)`, now, now, now)
		eid := strconv.FormatInt(id, 10)
		h0, exists, err := FingerprintEntity(ctx, raw, EntityImportList, eid)
		if err != nil || !exists {
			t.Fatalf("initial fingerprint: exists=%v err=%v", exists, err)
		}
		// Background sync status updates must not break fingerprint stability.
		repoTestExec(t, raw, `UPDATE import_lists SET last_sync_at = ?, last_status = 'ok', last_found = 5 WHERE id = ?`, now, id)
		fpTestAssertHashStable(t, ctx, raw, EntityImportList, eid, h0)
		// User edit changes fingerprint.
		repoTestExec(t, raw, `UPDATE import_lists SET enabled = 1 WHERE id = ?`, id)
		fpTestAssertHashChanged(t, ctx, raw, EntityImportList, eid, h0, "enable import_list")
	})

	// 7. indexer
	t.Run("indexer", func(t *testing.T) {
		id := repoTestExec(t, raw, `INSERT INTO indexer_configurations (kind, name, base_url, api_key, cookie, enabled, categories, rate_limit_ms, timeout_ms, updated_at) VALUES ('torznab', 'Migrated Torznab', 'https://idx.example/api', '', '', 0, '["2000"]', 1000, 15000, ?)`, now)
		eid := strconv.FormatInt(id, 10)
		h0, exists, err := FingerprintEntity(ctx, raw, EntityIndexer, eid)
		if err != nil || !exists {
			t.Fatalf("initial fingerprint: exists=%v err=%v", exists, err)
		}
		// Runtime health update must not alter fingerprint.
		repoTestExec(t, raw, `UPDATE indexer_configurations SET health = 'degraded', reason = 'timeout' WHERE id = ?`, id)
		fpTestAssertHashStable(t, ctx, raw, EntityIndexer, eid, h0)
		// User entering api_key or enabling indexer must change fingerprint!
		repoTestExec(t, raw, `UPDATE indexer_configurations SET api_key = 'user-entered-key' WHERE id = ?`, id)
		h1 := fpTestAssertHashChanged(t, ctx, raw, EntityIndexer, eid, h0, "enter api_key")
		repoTestExec(t, raw, `UPDATE indexer_configurations SET enabled = 1 WHERE id = ?`, id)
		fpTestAssertHashChanged(t, ctx, raw, EntityIndexer, eid, h1, "enable indexer")
	})

	// 8. download_client (qbittorrent_connection id=1)
	t.Run("download_client", func(t *testing.T) {
		repoTestExec(t, raw, `INSERT OR REPLACE INTO qbittorrent_connection (id, client_type, host, username, api_key, enabled, revision, updated_at) VALUES (1, 'qbittorrent', 'http://qbt:8080', 'admin', '', 0, 1, ?)`, now)
		h0, exists, err := FingerprintEntity(ctx, raw, EntityDownloadClient, "1")
		if err != nil || !exists {
			t.Fatalf("initial fingerprint: exists=%v err=%v", exists, err)
		}
		repoTestExec(t, raw, `UPDATE qbittorrent_connection SET last_sync_status = 'ok' WHERE id = 1`)
		fpTestAssertHashStable(t, ctx, raw, EntityDownloadClient, "1", h0)
		repoTestExec(t, raw, `UPDATE qbittorrent_connection SET api_key = 'secret-pass', enabled = 1 WHERE id = 1`)
		fpTestAssertHashChanged(t, ctx, raw, EntityDownloadClient, "1", h0, "set credentials and enable")
	})

	// 9. remote_path_mapping (no updated_at)
	t.Run("remote_path_mapping", func(t *testing.T) {
		id := repoTestExec(t, raw, `INSERT INTO remote_path_mappings (host, remote_path, local_path) VALUES ('qbt.local', '/downloads/', '/mnt/downloads/')`)
		eid := strconv.FormatInt(id, 10)
		h0, exists, err := FingerprintEntity(ctx, raw, EntityRemotePathMapping, eid)
		if err != nil || !exists {
			t.Fatalf("initial fingerprint: exists=%v err=%v", exists, err)
		}
		fpTestAssertHashStable(t, ctx, raw, EntityRemotePathMapping, eid, h0)
		repoTestExec(t, raw, `UPDATE remote_path_mappings SET local_path = '/data/downloads/' WHERE id = ?`, id)
		fpTestAssertHashChanged(t, ctx, raw, EntityRemotePathMapping, eid, h0, "edit local_path")
	})

	// 10. notification (no updated_at; MUST detect enabled toggle!)
	t.Run("notification", func(t *testing.T) {
		id := repoTestExec(t, raw, `INSERT INTO notifications (name, implementation, config, enabled, on_grab, on_import) VALUES ('Discord Migrated', 'Discord', '{"username":"ArrGo"}', 0, 1, 1)`)
		eid := strconv.FormatInt(id, 10)
		h0, exists, err := FingerprintEntity(ctx, raw, EntityNotification, eid)
		if err != nil || !exists {
			t.Fatalf("initial fingerprint: exists=%v err=%v", exists, err)
		}
		fpTestAssertHashStable(t, ctx, raw, EntityNotification, eid, h0)
		repoTestExec(t, raw, `UPDATE notifications SET enabled = 1 WHERE id = ?`, id)
		h1 := fpTestAssertHashChanged(t, ctx, raw, EntityNotification, eid, h0, "toggle enabled")
		repoTestExec(t, raw, `UPDATE notifications SET on_download_failure = 1 WHERE id = ?`, id)
		fpTestAssertHashChanged(t, ctx, raw, EntityNotification, eid, h1, "toggle on_download_failure")
	})

	// 11. subtitle_profile
	t.Run("subtitle_profile", func(t *testing.T) {
		id := repoTestExec(t, raw, `INSERT INTO subtitle_profiles (name, enabled, languages, kinds, hearing_impaired, original_audio_aware, allow_fallback, cutoff_language, embedded_policy, monitored, is_default) VALUES ('English Migrated', 1, '["en"]', '["full"]', 0, 1, 0, 'en', 'allowed', 1, 0)`)
		eid := strconv.FormatInt(id, 10)
		h0, exists, err := FingerprintEntity(ctx, raw, EntitySubtitleProfile, eid)
		if err != nil || !exists {
			t.Fatalf("initial fingerprint: exists=%v err=%v", exists, err)
		}
		fpTestAssertHashStable(t, ctx, raw, EntitySubtitleProfile, eid, h0)
		repoTestExec(t, raw, `UPDATE subtitle_profiles SET languages = '["en","es"]' WHERE id = ?`, id)
		fpTestAssertHashChanged(t, ctx, raw, EntitySubtitleProfile, eid, h0, "add language")
	})

	// 12. subtitle_assignment
	t.Run("subtitle_assignment", func(t *testing.T) {
		profID := repoTestExec(t, raw, `INSERT INTO subtitle_profiles (name, languages, kinds) VALUES ('SubAssignProfile', '["en"]', '["full"]')`)
		id := repoTestExec(t, raw, `INSERT INTO subtitle_profile_assignments (owner_kind, owner_id, profile_id, monitored, profile_revision) VALUES ('movie', 1, ?, 1, 1)`, profID)
		eid := strconv.FormatInt(id, 10)
		h0, exists, err := FingerprintEntity(ctx, raw, EntitySubtitleAssignment, eid)
		if err != nil || !exists {
			t.Fatalf("initial fingerprint: exists=%v err=%v", exists, err)
		}
		fpTestAssertHashStable(t, ctx, raw, EntitySubtitleAssignment, eid, h0)
		repoTestExec(t, raw, `UPDATE subtitle_profile_assignments SET monitored = 0 WHERE id = ?`, id)
		fpTestAssertHashChanged(t, ctx, raw, EntitySubtitleAssignment, eid, h0, "toggle monitored")
	})

	// 13. movie (no updated_at)
	t.Run("movie", func(t *testing.T) {
		id := repoTestExec(t, raw, `INSERT INTO movies (tmdb_id, title, year, monitored, quality_profile_id, root_folder_path, minimum_availability, has_file) VALUES (550, 'Fight Club', 1999, 1, 1, '/movies', 'released', 0)`)
		eid := strconv.FormatInt(id, 10)
		h0, exists, err := FingerprintEntity(ctx, raw, EntityMovie, eid)
		if err != nil || !exists {
			t.Fatalf("initial fingerprint: exists=%v err=%v", exists, err)
		}
		fpTestAssertHashStable(t, ctx, raw, EntityMovie, eid, h0)
		repoTestExec(t, raw, `UPDATE movies SET monitored = 0 WHERE id = ?`, id)
		h1 := fpTestAssertHashChanged(t, ctx, raw, EntityMovie, eid, h0, "toggle monitored")
		repoTestExec(t, raw, `UPDATE movies SET minimum_availability = 'inCinemas' WHERE id = ?`, id)
		fpTestAssertHashChanged(t, ctx, raw, EntityMovie, eid, h1, "change minimum_availability")
	})

	// 14. show (includes seasons & episodes monitored state!)
	t.Run("show", func(t *testing.T) {
		showID := repoTestExec(t, raw, `INSERT INTO shows (tmdb_id, tvdb_id, title, year, monitored, quality_profile_id, root_folder_path, monitoring_mode, series_type) VALUES (1396, 81189, 'Breaking Bad', 2008, 1, 1, '/shows', 'picked', 'standard')`)
		seasonID := repoTestExec(t, raw, `INSERT INTO seasons (show_id, season_number, monitored) VALUES (?, 1, 1)`, showID)
		epID := repoTestExec(t, raw, `INSERT INTO episodes (show_id, season_id, season_number, episode_number, title, monitored) VALUES (?, ?, 1, 1, 'Pilot', 1)`, showID, seasonID)
		eid := strconv.FormatInt(showID, 10)

		h0, exists, err := FingerprintEntity(ctx, raw, EntityShow, eid)
		if err != nil || !exists {
			t.Fatalf("initial fingerprint: exists=%v err=%v", exists, err)
		}
		fpTestAssertHashStable(t, ctx, raw, EntityShow, eid, h0)

		// Toggle a single episode's monitored flag -> show fingerprint MUST change.
		repoTestExec(t, raw, `UPDATE episodes SET monitored = 0 WHERE id = ?`, epID)
		h1 := fpTestAssertHashChanged(t, ctx, raw, EntityShow, eid, h0, "toggle episode monitored")

		// Toggle a season's monitored flag -> show fingerprint MUST change.
		repoTestExec(t, raw, `UPDATE seasons SET monitored = 0 WHERE id = ?`, seasonID)
		h2 := fpTestAssertHashChanged(t, ctx, raw, EntityShow, eid, h1, "toggle season monitored")

		// Change show series_type -> show fingerprint MUST change.
		repoTestExec(t, raw, `UPDATE shows SET series_type = 'anime' WHERE id = ?`, showID)
		fpTestAssertHashChanged(t, ctx, raw, EntityShow, eid, h2, "change series_type")
	})

	// 15. blocklist (no updated_at)
	t.Run("blocklist", func(t *testing.T) {
		intentID := repoTestExec(t, raw, `INSERT INTO fulfillment_intents (media_type, external_key, title, state, created_at, updated_at) VALUES ('movie', 'tmdb:9001', 'Blocklist Test', 'intent.wanted', ?, ?)`, now, now)
		id := repoTestExec(t, raw, `INSERT INTO fulfillment_release_blacklists (intent_id, canonical_hash, originating_attempt_id, classification_reason, actor, created_at) VALUES (?, 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', NULL, 'migrated_radarr', 'migration', ?)`, intentID, now)
		eid := strconv.FormatInt(id, 10)
		h0, exists, err := FingerprintEntity(ctx, raw, EntityBlocklist, eid)
		if err != nil || !exists {
			t.Fatalf("initial fingerprint: exists=%v err=%v", exists, err)
		}
		fpTestAssertHashStable(t, ctx, raw, EntityBlocklist, eid, h0)
		repoTestExec(t, raw, `UPDATE fulfillment_release_blacklists SET classification_reason = 'user_edited' WHERE id = ?`, id)
		fpTestAssertHashChanged(t, ctx, raw, EntityBlocklist, eid, h0, "edit classification_reason")
	})

	// Verify FingerprintEntity works inside a transaction before commit.
	t.Run("inside_tx", func(t *testing.T) {
		tx, err := raw.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		res, err := tx.ExecContext(ctx, `INSERT INTO remote_path_mappings (host, remote_path, local_path) VALUES ('tx-host', '/r', '/l')`)
		if err != nil {
			t.Fatalf("insert in tx: %v", err)
		}
		id, _ := res.LastInsertId()
		h, exists, err := FingerprintEntity(ctx, tx, EntityRemotePathMapping, strconv.FormatInt(id, 10))
		if err != nil || !exists || len(h) != 64 {
			t.Fatalf("FingerprintEntity in tx: h=%q exists=%v err=%v", h, exists, err)
		}
	})
}

func TestProtectedMediaMovieAndShow(t *testing.T) {
	ctx := context.Background()
	db := repoTestOpenDB(t)
	raw := db.DB
	now := "2026-08-23T12:00:00Z"

	// Non-media entity kinds are never protected media.
	if protected, err := HasProtectedMediaTx(ctx, raw, EntityQualityProfile, "1"); err != nil || protected {
		t.Fatalf("HasProtectedMediaTx(quality_profile) = %v, %v; want false, nil", protected, err)
	}

	// Missing movie/show returns false, nil.
	if protected, err := HasProtectedMediaTx(ctx, raw, EntityMovie, "99999"); err != nil || protected {
		t.Fatalf("HasProtectedMediaTx(missing movie) = %v, %v; want false, nil", protected, err)
	}
	if protected, err := HasProtectedMediaTx(ctx, raw, EntityShow, "99999"); err != nil || protected {
		t.Fatalf("HasProtectedMediaTx(missing show) = %v, %v; want false, nil", protected, err)
	}

	// Movie 1: intent with NO verified or imported media -> unprotected.
	mIntent1 := repoTestExec(t, raw, `INSERT INTO fulfillment_intents (media_type, external_key, title, state, created_at, updated_at) VALUES ('movie', 'tmdb:1001', 'Clean Movie', 'intent.wanted', ?, ?)`, now, now)
	movie1 := repoTestExec(t, raw, `INSERT INTO movies (tmdb_id, title, fulfillment_intent_id) VALUES (1001, 'Clean Movie', ?)`, mIntent1)
	if protected, err := HasProtectedMediaTx(ctx, raw, EntityMovie, strconv.FormatInt(movie1, 10)); err != nil || protected {
		t.Fatalf("movie without media: protected=%v err=%v, want false, nil", protected, err)
	}

	// Add a verified media file -> movie1 becomes protected.
	repoTestExec(t, raw, `INSERT INTO fulfillment_verified_media_files (intent_id, path, size_bytes, kind, verified_at) VALUES (?, '/movies/Clean.mkv', 1000, 'video', ?)`, mIntent1, now)
	if protected, err := HasProtectedMediaTx(ctx, raw, EntityMovie, strconv.FormatInt(movie1, 10)); err != nil || !protected {
		t.Fatalf("movie with verified media: protected=%v err=%v, want true, nil", protected, err)
	}

	// Movie 2: protected via fulfillment_imported_media_files only (no verified row).
	mIntent2 := repoTestExec(t, raw, `INSERT INTO fulfillment_intents (media_type, external_key, title, state, created_at, updated_at) VALUES ('movie', 'tmdb:1002', 'Imported Movie', 'intent.fulfilled', ?, ?)`, now, now)
	movie2 := repoTestExec(t, raw, `INSERT INTO movies (tmdb_id, title, fulfillment_intent_id) VALUES (1002, 'Imported Movie', ?)`, mIntent2)
	attempt2 := repoTestExec(t, raw, `INSERT INTO fulfillment_download_attempts (intent_id, attempt_number, info_hash, state) VALUES (?, 1, '1111111111111111111111111111111111111111', 'attempt.complete')`, mIntent2)
	plan2 := repoTestExec(t, raw, `INSERT INTO fulfillment_import_plans (intent_id, attempt_id, source_path, destination_path, requested_mode, size_bytes, state, created_at, updated_at) VALUES (?, ?, '/movies/Imp.mkv', '/movies/Imp.mkv', 'existing', 2000, 'plan.imported', ?, ?)`, mIntent2, attempt2, now, now)
	repoTestExec(t, raw, `INSERT INTO fulfillment_imported_media_files (intent_id, attempt_id, import_plan_id, source_path, path, size_bytes, mode, imported_at) VALUES (?, ?, ?, '/movies/Imp.mkv', '/movies/Imp.mkv', 2000, 'existing', ?)`, mIntent2, attempt2, plan2, now)
	if protected, err := HasProtectedMediaTx(ctx, raw, EntityMovie, strconv.FormatInt(movie2, 10)); err != nil || !protected {
		t.Fatalf("movie with imported media: protected=%v err=%v, want true, nil", protected, err)
	}

	// Show prefix isolation: showA (tmdb=12) has NO media, showB (tmdb=123) HAS verified media.
	showA := repoTestExec(t, raw, `INSERT INTO shows (tmdb_id, title) VALUES (12, 'Short ID Show')`)
	showB := repoTestExec(t, raw, `INSERT INTO shows (tmdb_id, title) VALUES (123, 'Prefix Collision Show')`)
	epIntentB := repoTestExec(t, raw, `INSERT INTO fulfillment_intents (media_type, external_key, title, state, created_at, updated_at) VALUES ('episode', 'tmdb:123:s1e1', 'Prefix Collision S01E01', 'intent.fulfilled', ?, ?)`, now, now)
	repoTestExec(t, raw, `INSERT INTO fulfillment_verified_media_files (intent_id, path, size_bytes, kind, verified_at) VALUES (?, '/shows/B/S01E01.mkv', 3000, 'video', ?)`, epIntentB, now)

	if protected, err := HasProtectedMediaTx(ctx, raw, EntityShow, strconv.FormatInt(showA, 10)); err != nil || protected {
		t.Fatalf("showA (tmdb=12) falsely matched showB (tmdb=123): protected=%v err=%v", protected, err)
	}
	if protected, err := HasProtectedMediaTx(ctx, raw, EntityShow, strconv.FormatInt(showB, 10)); err != nil || !protected {
		t.Fatalf("showB with verified episode media: protected=%v err=%v, want true, nil", protected, err)
	}

	// Show C: protected via episode fulfillment_imported_media_files only.
	showC := repoTestExec(t, raw, `INSERT INTO shows (tmdb_id, title) VALUES (456, 'Imported Episode Show')`)
	epIntentC := repoTestExec(t, raw, `INSERT INTO fulfillment_intents (media_type, external_key, title, state, created_at, updated_at) VALUES ('episode', 'tmdb:456:s2e3', 'Show C S02E03', 'intent.fulfilled', ?, ?)`, now, now)
	attemptC := repoTestExec(t, raw, `INSERT INTO fulfillment_download_attempts (intent_id, attempt_number, info_hash, state) VALUES (?, 1, '2222222222222222222222222222222222222222', 'attempt.complete')`, epIntentC)
	planC := repoTestExec(t, raw, `INSERT INTO fulfillment_import_plans (intent_id, attempt_id, source_path, destination_path, requested_mode, size_bytes, state, created_at, updated_at) VALUES (?, ?, '/shows/C/S02E03.mkv', '/shows/C/S02E03.mkv', 'existing', 4000, 'plan.imported', ?, ?)`, epIntentC, attemptC, now, now)
	repoTestExec(t, raw, `INSERT INTO fulfillment_imported_media_files (intent_id, attempt_id, import_plan_id, source_path, path, size_bytes, mode, imported_at) VALUES (?, ?, ?, '/shows/C/S02E03.mkv', '/shows/C/S02E03.mkv', 4000, 'existing', ?)`, epIntentC, attemptC, planC, now)
	if protected, err := HasProtectedMediaTx(ctx, raw, EntityShow, strconv.FormatInt(showC, 10)); err != nil || !protected {
		t.Fatalf("showC with imported episode media: protected=%v err=%v, want true, nil", protected, err)
	}
}

func TestEntityInUseChecks(t *testing.T) {
	ctx := context.Background()
	db := repoTestOpenDB(t)
	raw := db.DB
	now := "2026-08-23T12:00:00Z"

	// Other entity kinds return false, nil.
	if inUse, err := IsEntityInUseTx(ctx, raw, EntityExclusion, "1"); err != nil || inUse {
		t.Fatalf("IsEntityInUseTx(exclusion) = %v, %v; want false, nil", inUse, err)
	}

	// 1. quality_profile
	t.Run("quality_profile", func(t *testing.T) {
		qpID := repoTestExec(t, raw, `INSERT INTO quality_profiles (name, upgrade_allowed, cutoff, items) VALUES ('UndoCheck-QP', 1, 10, '[{"qualityId":10,"allowed":true}]')`)
		eid := strconv.FormatInt(qpID, 10)

		if inUse, err := IsEntityInUseTx(ctx, raw, EntityQualityProfile, eid); err != nil || inUse {
			t.Fatalf("unused quality_profile: inUse=%v err=%v", inUse, err)
		}

		// Soft-removed movie must NOT mark profile in use.
		repoTestExec(t, raw, `INSERT INTO movies (tmdb_id, title, quality_profile_id, removed_at) VALUES (2001, 'Removed Movie', ?, ?)`, qpID, now)
		if inUse, err := IsEntityInUseTx(ctx, raw, EntityQualityProfile, eid); err != nil || inUse {
			t.Fatalf("quality_profile referenced only by removed movie: inUse=%v err=%v", inUse, err)
		}

		// Active movie marks it in use.
		activeMovie := repoTestExec(t, raw, `INSERT INTO movies (tmdb_id, title, quality_profile_id) VALUES (2002, 'Active Movie', ?)`, qpID)
		if inUse, err := IsEntityInUseTx(ctx, raw, EntityQualityProfile, eid); err != nil || !inUse {
			t.Fatalf("quality_profile referenced by active movie: inUse=%v err=%v", inUse, err)
		}
		repoTestExec(t, raw, `DELETE FROM movies WHERE id = ?`, activeMovie)

		// Show marks it in use.
		showID := repoTestExec(t, raw, `INSERT INTO shows (tmdb_id, title, quality_profile_id) VALUES (2003, 'Active Show', ?)`, qpID)
		if inUse, err := IsEntityInUseTx(ctx, raw, EntityQualityProfile, eid); err != nil || !inUse {
			t.Fatalf("quality_profile referenced by show: inUse=%v err=%v", inUse, err)
		}
		repoTestExec(t, raw, `DELETE FROM shows WHERE id = ?`, showID)

		// Import list marks it in use.
		listID := repoTestExec(t, raw, `INSERT INTO import_lists (name, kind, media_type, quality_profile_id, next_sync_at, created_at, updated_at) VALUES ('QP List', 'imdb_list', 'movie', ?, ?, ?, ?)`, qpID, now, now, now)
		if inUse, err := IsEntityInUseTx(ctx, raw, EntityQualityProfile, eid); err != nil || !inUse {
			t.Fatalf("quality_profile referenced by import_list: inUse=%v err=%v", inUse, err)
		}
		repoTestExec(t, raw, `DELETE FROM import_lists WHERE id = ?`, listID)
		if inUse, err := IsEntityInUseTx(ctx, raw, EntityQualityProfile, eid); err != nil || inUse {
			t.Fatalf("quality_profile after refs deleted: inUse=%v err=%v", inUse, err)
		}
	})

	// 2. root_folder
	t.Run("root_folder", func(t *testing.T) {
		rfID := repoTestExec(t, raw, `INSERT INTO root_folders (media_type, path) VALUES ('movie', '/media/in-use-root')`)
		eid := strconv.FormatInt(rfID, 10)

		if inUse, err := IsEntityInUseTx(ctx, raw, EntityRootFolder, eid); err != nil || inUse {
			t.Fatalf("unused root_folder: inUse=%v err=%v", inUse, err)
		}

		// Soft-removed movie must NOT mark root_folder in use.
		repoTestExec(t, raw, `INSERT INTO movies (tmdb_id, title, root_folder_path, removed_at) VALUES (3001, 'Removed Root Movie', '/media/in-use-root', ?)`, now)
		if inUse, err := IsEntityInUseTx(ctx, raw, EntityRootFolder, eid); err != nil || inUse {
			t.Fatalf("root_folder referenced only by removed movie: inUse=%v err=%v", inUse, err)
		}

		// Active movie (even with trailing slash) marks root_folder in use.
		movieID := repoTestExec(t, raw, `INSERT INTO movies (tmdb_id, title, root_folder_path) VALUES (3002, 'Active Root Movie', '/media/in-use-root/')`)
		if inUse, err := IsEntityInUseTx(ctx, raw, EntityRootFolder, eid); err != nil || !inUse {
			t.Fatalf("root_folder referenced by active movie: inUse=%v err=%v", inUse, err)
		}
		repoTestExec(t, raw, `DELETE FROM movies WHERE id = ?`, movieID)

		// Show marks it in use.
		showID := repoTestExec(t, raw, `INSERT INTO shows (tmdb_id, title, root_folder_path) VALUES (3003, 'Root Show', '/media/in-use-root')`)
		if inUse, err := IsEntityInUseTx(ctx, raw, EntityRootFolder, eid); err != nil || !inUse {
			t.Fatalf("root_folder referenced by show: inUse=%v err=%v", inUse, err)
		}
		repoTestExec(t, raw, `DELETE FROM shows WHERE id = ?`, showID)

		// Import list marks it in use.
		listID := repoTestExec(t, raw, `INSERT INTO import_lists (name, kind, media_type, root_folder_path, next_sync_at, created_at, updated_at) VALUES ('RF List', 'imdb_list', 'movie', '/media/in-use-root', ?, ?, ?)`, now, now, now)
		if inUse, err := IsEntityInUseTx(ctx, raw, EntityRootFolder, eid); err != nil || !inUse {
			t.Fatalf("root_folder referenced by import_list: inUse=%v err=%v", inUse, err)
		}
		repoTestExec(t, raw, `DELETE FROM import_lists WHERE id = ?`, listID)
		if inUse, err := IsEntityInUseTx(ctx, raw, EntityRootFolder, eid); err != nil || inUse {
			t.Fatalf("root_folder after refs deleted: inUse=%v err=%v", inUse, err)
		}
	})

	// 3. custom_format
	t.Run("custom_format", func(t *testing.T) {
		cfID := repoTestExec(t, raw, `INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES ('InUse-CF', 0, '[]')`)
		eid := strconv.FormatInt(cfID, 10)

		if inUse, err := IsEntityInUseTx(ctx, raw, EntityCustomFormat, eid); err != nil || inUse {
			t.Fatalf("unused custom_format: inUse=%v err=%v", inUse, err)
		}

		qpID := repoTestExec(t, raw, `INSERT INTO quality_profiles (name, upgrade_allowed, cutoff, items, format_items) VALUES ('CF-Referencing-Profile', 1, 10, '[]', ?)`,
			fmt.Sprintf(`[{"format":%d,"score":250}]`, cfID))
		if inUse, err := IsEntityInUseTx(ctx, raw, EntityCustomFormat, eid); err != nil || !inUse {
			t.Fatalf("custom_format referenced in format_items: inUse=%v err=%v", inUse, err)
		}

		repoTestExec(t, raw, `DELETE FROM quality_profiles WHERE id = ?`, qpID)
		if inUse, err := IsEntityInUseTx(ctx, raw, EntityCustomFormat, eid); err != nil || inUse {
			t.Fatalf("custom_format after profile deleted: inUse=%v err=%v", inUse, err)
		}
	})

	// 4. subtitle_profile
	t.Run("subtitle_profile", func(t *testing.T) {
		spID := repoTestExec(t, raw, `INSERT INTO subtitle_profiles (name, languages, kinds) VALUES ('InUse-SubProfile', '["en"]', '["full"]')`)
		eid := strconv.FormatInt(spID, 10)

		if inUse, err := IsEntityInUseTx(ctx, raw, EntitySubtitleProfile, eid); err != nil || inUse {
			t.Fatalf("unused subtitle_profile: inUse=%v err=%v", inUse, err)
		}

		assignID := repoTestExec(t, raw, `INSERT INTO subtitle_profile_assignments (owner_kind, owner_id, profile_id, monitored, profile_revision) VALUES ('movie', 42, ?, 1, 1)`, spID)
		if inUse, err := IsEntityInUseTx(ctx, raw, EntitySubtitleProfile, eid); err != nil || !inUse {
			t.Fatalf("subtitle_profile referenced by assignment: inUse=%v err=%v", inUse, err)
		}

		repoTestExec(t, raw, `DELETE FROM subtitle_profile_assignments WHERE id = ?`, assignID)
		if inUse, err := IsEntityInUseTx(ctx, raw, EntitySubtitleProfile, eid); err != nil || inUse {
			t.Fatalf("subtitle_profile after assignment deleted: inUse=%v err=%v", inUse, err)
		}
	})
}

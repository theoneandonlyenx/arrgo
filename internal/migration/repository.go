package migration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ErrNotFound is returned when a requested migration snapshot, batch, or batch item does not exist.
var ErrNotFound = errors.New("migration record not found")

// DBTX is the minimal query/exec contract satisfied by both *sql.DB and *sql.Tx
// so callers can execute repository and fingerprinting operations atomically
// inside a single BEGIN IMMEDIATE transaction.
type DBTX interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

var (
	_ DBTX = (*sql.DB)(nil)
	_ DBTX = (*sql.Tx)(nil)
)

// Repository persists migration snapshots, batches, durable per-title items,
// and undo provenance rows in SQLite.
type Repository struct {
	db *sql.DB
}

// NewRepository constructs a migration repository backed by db.
func NewRepository(db *sql.DB) *Repository {
	return &Repository{db: db}
}

type repoRowScanner interface {
	Scan(dest ...any) error
}

const (
	repoSnapshotColumns        = `id, source_app, source_mode, source_label, source_version, payload, summary, created_at`
	repoSnapshotSummaryColumns = `id, source_app, source_mode, source_label, source_version, summary, created_at`
	repoBatchColumns           = `id, state, snapshot_ids, selection, summary, error, created_at, updated_at, completed_at, undone_at`
	repoBatchItemColumns       = `id, batch_id, item_kind, item_key, payload, state, reason, entity_id, updated_at`
	repoBatchRowColumns        = `id, batch_id, entity_kind, entity_id, action, created_fingerprint, previous_state, created_at`
)

func repoExec(db *sql.DB, tx DBTX) DBTX {
	if tx != nil {
		return tx
	}
	return db
}

func repoFormatTime(t time.Time) string {
	if t.IsZero() {
		t = time.Now()
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func repoFormatNullTime(t *time.Time) sql.NullString {
	if t == nil || t.IsZero() {
		return sql.NullString{}
	}
	return sql.NullString{String: t.UTC().Format(time.RFC3339Nano), Valid: true}
}

func repoParseTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse("2006-01-02 15:04:05", raw); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("parse timestamp %q: invalid format", raw)
}

func repoParseNullTime(ns sql.NullString) (*time.Time, error) {
	if !ns.Valid || strings.TrimSpace(ns.String) == "" {
		return nil, nil
	}
	t, err := repoParseTime(ns.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func repoIsZeroSnapshotSummary(s SnapshotSummary) bool {
	return s.Movies == 0 &&
		s.MovieFiles == 0 &&
		s.Shows == 0 &&
		s.Episodes == 0 &&
		s.EpisodeFiles == 0 &&
		s.CustomFormats == 0 &&
		s.QualityProfiles == 0 &&
		s.RootFolders == 0 &&
		!s.HasNaming &&
		s.Exclusions == 0 &&
		s.Blocklist == 0 &&
		s.ImportLists == 0 &&
		s.Indexers == 0 &&
		s.DownloadClients == 0 &&
		s.RemotePathMappings == 0 &&
		s.Notifications == 0 &&
		s.SubtitleProfiles == 0 &&
		s.SubtitleAssignments == 0 &&
		s.SubtitleProviderHints == 0 &&
		s.WarningCount == 0 &&
		s.OmittedCount == 0 &&
		s.NeedsSecretsCount == 0 &&
		len(s.Warnings) == 0 &&
		len(s.OmittedItems) == 0 &&
		len(s.NeedsSecrets) == 0
}

func repoBatchCanUndo(state BatchState) bool {
	switch state {
	case BatchStateCompleted, BatchStateCompletedWithErrors, BatchStateFailed:
		return true
	default:
		return false
	}
}

func repoUndoRank(kind EntityKind) int {
	for i, k := range UndoReverseOrder {
		if k == kind {
			return i
		}
	}
	return len(UndoReverseOrder)
}

// CreateSnapshot persists one read-only Phase 1 snapshot and returns the stored record.
func (r *Repository) CreateSnapshot(ctx context.Context, snap *Snapshot) (*Snapshot, error) {
	if snap == nil {
		return nil, fmt.Errorf("create snapshot: snapshot is nil")
	}
	if !snap.SourceApp.Valid() {
		return nil, fmt.Errorf("create snapshot: invalid source app %q", snap.SourceApp)
	}
	if !snap.SourceMode.Valid() {
		return nil, fmt.Errorf("create snapshot: invalid source mode %q", snap.SourceMode)
	}

	payload := snap.Payload
	if payload == nil {
		payload = &SnapshotPayload{
			SourceApp:     snap.SourceApp,
			SourceVersion: snap.SourceVersion,
		}
	}
	summary := snap.Summary
	if repoIsZeroSnapshotSummary(summary) {
		summary = payload.Summarize()
	}

	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("create snapshot: encode payload: %w", err)
	}
	summaryJSON, err := json.Marshal(summary)
	if err != nil {
		return nil, fmt.Errorf("create snapshot: encode summary: %w", err)
	}

	createdAt := snap.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	} else {
		createdAt = createdAt.UTC()
	}

	res, err := r.db.ExecContext(ctx,
		`INSERT INTO migration_snapshots (source_app, source_mode, source_label, source_version, payload, summary, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		string(snap.SourceApp),
		string(snap.SourceMode),
		snap.SourceLabel,
		snap.SourceVersion,
		string(payloadJSON),
		string(summaryJSON),
		repoFormatTime(createdAt),
	)
	if err != nil {
		return nil, fmt.Errorf("create snapshot: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create snapshot: last insert id: %w", err)
	}

	snap.ID = id
	snap.Payload = payload
	snap.Summary = summary
	snap.CreatedAt = createdAt

	out := *snap
	return &out, nil
}

func repoScanSnapshot(row repoRowScanner, includePayload bool) (*Snapshot, error) {
	var (
		s           Snapshot
		app         string
		mode        string
		payloadRaw  string
		summaryRaw  string
		createdRaw  string
		scanTargets []any
	)
	if includePayload {
		scanTargets = []any{&s.ID, &app, &mode, &s.SourceLabel, &s.SourceVersion, &payloadRaw, &summaryRaw, &createdRaw}
	} else {
		scanTargets = []any{&s.ID, &app, &mode, &s.SourceLabel, &s.SourceVersion, &summaryRaw, &createdRaw}
	}
	if err := row.Scan(scanTargets...); err != nil {
		return nil, err
	}
	s.SourceApp = SourceApp(app)
	s.SourceMode = SourceMode(mode)
	if includePayload && strings.TrimSpace(payloadRaw) != "" {
		var p SnapshotPayload
		if err := json.Unmarshal([]byte(payloadRaw), &p); err != nil {
			return nil, fmt.Errorf("decode snapshot %d payload: %w", s.ID, err)
		}
		s.Payload = &p
	}
	if strings.TrimSpace(summaryRaw) != "" {
		if err := json.Unmarshal([]byte(summaryRaw), &s.Summary); err != nil {
			return nil, fmt.Errorf("decode snapshot %d summary: %w", s.ID, err)
		}
	}
	createdAt, err := repoParseTime(createdRaw)
	if err != nil {
		return nil, fmt.Errorf("decode snapshot %d created_at: %w", s.ID, err)
	}
	s.CreatedAt = createdAt
	return &s, nil
}

// GetSnapshot loads one snapshot including its full secret-free payload.
func (r *Repository) GetSnapshot(ctx context.Context, id int64) (*Snapshot, error) {
	s, err := repoScanSnapshot(
		r.db.QueryRowContext(ctx, `SELECT `+repoSnapshotColumns+` FROM migration_snapshots WHERE id = ?`, id),
		true,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get snapshot %d: %w", id, err)
	}
	return s, nil
}

// GetSnapshotsByIDs loads all matching snapshots (with full payloads) ordered by ID ascending.
func (r *Repository) GetSnapshotsByIDs(ctx context.Context, ids []int64) ([]Snapshot, error) {
	if len(ids) == 0 {
		return []Snapshot{}, nil
	}
	seen := make(map[int64]struct{}, len(ids))
	args := make([]any, 0, len(ids))
	placeholders := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		args = append(args, id)
		placeholders = append(placeholders, "?")
	}

	query := `SELECT ` + repoSnapshotColumns + ` FROM migration_snapshots WHERE id IN (` + strings.Join(placeholders, ",") + `) ORDER BY id ASC`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("get snapshots by ids: %w", err)
	}
	defer rows.Close()

	out := make([]Snapshot, 0, len(args))
	for rows.Next() {
		s, err := repoScanSnapshot(rows, true)
		if err != nil {
			return nil, fmt.Errorf("scan snapshot: %w", err)
		}
		out = append(out, *s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate snapshots: %w", err)
	}
	return out, nil
}

// ListSnapshots returns snapshot summaries newest-first, omitting the full payload JSON column.
func (r *Repository) ListSnapshots(ctx context.Context) ([]Snapshot, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+repoSnapshotSummaryColumns+` FROM migration_snapshots ORDER BY created_at DESC, id DESC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list snapshots: %w", err)
	}
	defer rows.Close()

	out := []Snapshot{}
	for rows.Next() {
		s, err := repoScanSnapshot(rows, false)
		if err != nil {
			return nil, fmt.Errorf("scan snapshot summary: %w", err)
		}
		out = append(out, *s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate snapshots: %w", err)
	}
	return out, nil
}

// DeleteSnapshot removes a stored snapshot without affecting any already-imported data.
func (r *Repository) DeleteSnapshot(ctx context.Context, id int64) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM migration_snapshots WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete snapshot %d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete snapshot %d rows affected: %w", id, err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// CreateBatchTx inserts a new migration batch inside tx (or the repository DB if tx is nil).
func (r *Repository) CreateBatchTx(ctx context.Context, tx DBTX, batch *Batch) (*Batch, error) {
	if batch == nil {
		return nil, fmt.Errorf("create batch: batch is nil")
	}
	state := batch.State
	if state == "" {
		state = BatchStatePending
	}
	snapshotIDs := batch.SnapshotIDs
	if snapshotIDs == nil {
		snapshotIDs = []int64{}
	}
	snapshotIDsJSON, err := json.Marshal(snapshotIDs)
	if err != nil {
		return nil, fmt.Errorf("create batch: encode snapshot ids: %w", err)
	}
	selectionJSON, err := json.Marshal(batch.Selection)
	if err != nil {
		return nil, fmt.Errorf("create batch: encode selection: %w", err)
	}
	summaryJSON, err := json.Marshal(batch.Summary)
	if err != nil {
		return nil, fmt.Errorf("create batch: encode summary: %w", err)
	}

	now := time.Now().UTC()
	createdAt := batch.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	} else {
		createdAt = createdAt.UTC()
	}
	updatedAt := batch.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = createdAt
	} else {
		updatedAt = updatedAt.UTC()
	}

	q := repoExec(r.db, tx)
	res, err := q.ExecContext(ctx,
		`INSERT INTO migration_batches (state, snapshot_ids, selection, summary, error, created_at, updated_at, completed_at, undone_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(state),
		string(snapshotIDsJSON),
		string(selectionJSON),
		string(summaryJSON),
		batch.Error,
		repoFormatTime(createdAt),
		repoFormatTime(updatedAt),
		repoFormatNullTime(batch.CompletedAt),
		repoFormatNullTime(batch.UndoneAt),
	)
	if err != nil {
		return nil, fmt.Errorf("create batch: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("create batch: last insert id: %w", err)
	}

	batch.ID = id
	batch.State = state
	batch.SnapshotIDs = snapshotIDs
	batch.CanUndo = repoBatchCanUndo(state)
	batch.CreatedAt = createdAt
	batch.UpdatedAt = updatedAt

	out := *batch
	return &out, nil
}

func repoScanBatch(row repoRowScanner) (*Batch, error) {
	var (
		b              Batch
		stateRaw       string
		snapshotIDsRaw string
		selectionRaw   string
		summaryRaw     string
		createdRaw     string
		updatedRaw     string
		completedRaw   sql.NullString
		undoneRaw      sql.NullString
	)
	if err := row.Scan(
		&b.ID,
		&stateRaw,
		&snapshotIDsRaw,
		&selectionRaw,
		&summaryRaw,
		&b.Error,
		&createdRaw,
		&updatedRaw,
		&completedRaw,
		&undoneRaw,
	); err != nil {
		return nil, err
	}
	b.State = BatchState(stateRaw)
	b.CanUndo = repoBatchCanUndo(b.State)

	if strings.TrimSpace(snapshotIDsRaw) != "" {
		if err := json.Unmarshal([]byte(snapshotIDsRaw), &b.SnapshotIDs); err != nil {
			return nil, fmt.Errorf("decode batch %d snapshot_ids: %w", b.ID, err)
		}
	}
	if b.SnapshotIDs == nil {
		b.SnapshotIDs = []int64{}
	}
	if strings.TrimSpace(selectionRaw) != "" {
		if err := json.Unmarshal([]byte(selectionRaw), &b.Selection); err != nil {
			return nil, fmt.Errorf("decode batch %d selection: %w", b.ID, err)
		}
	}
	if strings.TrimSpace(summaryRaw) != "" {
		if err := json.Unmarshal([]byte(summaryRaw), &b.Summary); err != nil {
			return nil, fmt.Errorf("decode batch %d summary: %w", b.ID, err)
		}
	}

	var err error
	if b.CreatedAt, err = repoParseTime(createdRaw); err != nil {
		return nil, fmt.Errorf("decode batch %d created_at: %w", b.ID, err)
	}
	if b.UpdatedAt, err = repoParseTime(updatedRaw); err != nil {
		return nil, fmt.Errorf("decode batch %d updated_at: %w", b.ID, err)
	}
	if b.CompletedAt, err = repoParseNullTime(completedRaw); err != nil {
		return nil, fmt.Errorf("decode batch %d completed_at: %w", b.ID, err)
	}
	if b.UndoneAt, err = repoParseNullTime(undoneRaw); err != nil {
		return nil, fmt.Errorf("decode batch %d undone_at: %w", b.ID, err)
	}
	return &b, nil
}

// GetBatch loads one migration batch by ID.
func (r *Repository) GetBatch(ctx context.Context, id int64) (*Batch, error) {
	return r.GetBatchTx(ctx, r.db, id)
}

// GetBatchTx loads one migration batch by ID using tx (or the repository DB if tx is nil).
func (r *Repository) GetBatchTx(ctx context.Context, tx DBTX, id int64) (*Batch, error) {
	q := repoExec(r.db, tx)
	b, err := repoScanBatch(q.QueryRowContext(ctx, `SELECT `+repoBatchColumns+` FROM migration_batches WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get batch %d: %w", id, err)
	}
	return b, nil
}

// ListBatches returns all migration batches newest-first.
func (r *Repository) ListBatches(ctx context.Context) ([]Batch, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+repoBatchColumns+` FROM migration_batches ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("list batches: %w", err)
	}
	defer rows.Close()

	out := []Batch{}
	for rows.Next() {
		b, err := repoScanBatch(rows)
		if err != nil {
			return nil, fmt.Errorf("scan batch: %w", err)
		}
		out = append(out, *b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate batches: %w", err)
	}
	return out, nil
}

// UpdateBatchStateTx transitions a batch's state inside tx (or the repository DB if tx is nil).
// A nil summary, completedAt, or undoneAt leaves the existing column value intact so undo does
// not erase prior completion metadata.
func (r *Repository) UpdateBatchStateTx(
	ctx context.Context,
	tx DBTX,
	id int64,
	state BatchState,
	summary *BatchSummary,
	errMsg string,
	completedAt *time.Time,
	undoneAt *time.Time,
) error {
	var summaryArg sql.NullString
	if summary != nil {
		encoded, err := json.Marshal(summary)
		if err != nil {
			return fmt.Errorf("update batch %d state: encode summary: %w", id, err)
		}
		summaryArg = sql.NullString{String: string(encoded), Valid: true}
	}

	q := repoExec(r.db, tx)
	res, err := q.ExecContext(ctx,
		`UPDATE migration_batches
		 SET state = ?,
		     summary = COALESCE(?, summary),
		     error = ?,
		     updated_at = ?,
		     completed_at = COALESCE(?, completed_at),
		     undone_at = COALESCE(?, undone_at)
		 WHERE id = ?`,
		string(state),
		summaryArg,
		errMsg,
		repoFormatTime(time.Now().UTC()),
		repoFormatNullTime(completedAt),
		repoFormatNullTime(undoneAt),
		id,
	)
	if err != nil {
		return fmt.Errorf("update batch %d state: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update batch %d state rows affected: %w", id, err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateBatchSummary persists an updated BatchSummary for an existing batch.
func (r *Repository) UpdateBatchSummary(ctx context.Context, id int64, summary BatchSummary) error {
	return r.UpdateBatchSummaryTx(ctx, r.db, id, summary)
}

// UpdateBatchSummaryTx persists an updated BatchSummary inside tx (or the repository DB if tx is nil).
func (r *Repository) UpdateBatchSummaryTx(ctx context.Context, tx DBTX, id int64, summary BatchSummary) error {
	encoded, err := json.Marshal(summary)
	if err != nil {
		return fmt.Errorf("update batch %d summary: encode: %w", id, err)
	}
	q := repoExec(r.db, tx)
	res, err := q.ExecContext(ctx,
		`UPDATE migration_batches SET summary = ?, updated_at = ? WHERE id = ?`,
		string(encoded),
		repoFormatTime(time.Now().UTC()),
		id,
	)
	if err != nil {
		return fmt.Errorf("update batch %d summary: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update batch %d summary rows affected: %w", id, err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// HasApplyingBatch reports whether any migration batch is currently in the applying state.
func (r *Repository) HasApplyingBatch(ctx context.Context) (bool, error) {
	return r.HasApplyingBatchTx(ctx, r.db)
}

// HasApplyingBatchTx reports whether any migration batch is currently in the applying state
// using tx (or the repository DB if tx is nil).
func (r *Repository) HasApplyingBatchTx(ctx context.Context, tx DBTX) (bool, error) {
	q := repoExec(r.db, tx)
	var exists bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM migration_batches WHERE state = ?)`, string(BatchStateApplying)).Scan(&exists); err != nil {
		return false, fmt.Errorf("check applying batch: %w", err)
	}
	return exists, nil
}

// InsertBatchItemsTx inserts per-title Phase 2B work items idempotently on (batch_id, item_kind, item_key).
func (r *Repository) InsertBatchItemsTx(ctx context.Context, tx DBTX, batchID int64, items []BatchItem) error {
	if len(items) == 0 {
		return nil
	}
	q := repoExec(r.db, tx)
	now := time.Now().UTC()
	for i := range items {
		it := items[i]
		state := it.State
		if state == "" {
			state = BatchItemStatePending
		}
		payload := strings.TrimSpace(string(it.Payload))
		if payload == "" {
			payload = "{}"
		}
		updatedAt := it.UpdatedAt
		if updatedAt.IsZero() {
			updatedAt = now
		}
		if _, err := q.ExecContext(ctx,
			`INSERT OR IGNORE INTO migration_batch_items (batch_id, item_kind, item_key, payload, state, reason, entity_id, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			batchID,
			string(it.ItemKind),
			it.ItemKey,
			payload,
			string(state),
			it.Reason,
			it.EntityID,
			repoFormatTime(updatedAt),
		); err != nil {
			return fmt.Errorf("insert batch item %s/%s: %w", it.ItemKind, it.ItemKey, err)
		}
	}
	return nil
}

func repoScanBatchItem(row repoRowScanner) (BatchItem, error) {
	var (
		it         BatchItem
		kindRaw    string
		payloadRaw string
		stateRaw   string
		updatedRaw string
	)
	if err := row.Scan(
		&it.ID,
		&it.BatchID,
		&kindRaw,
		&it.ItemKey,
		&payloadRaw,
		&stateRaw,
		&it.Reason,
		&it.EntityID,
		&updatedRaw,
	); err != nil {
		return BatchItem{}, err
	}
	it.ItemKind = BatchItemKind(kindRaw)
	it.State = BatchItemState(stateRaw)
	it.Payload = json.RawMessage(payloadRaw)
	updatedAt, err := repoParseTime(updatedRaw)
	if err != nil {
		return BatchItem{}, fmt.Errorf("decode batch item %d updated_at: %w", it.ID, err)
	}
	it.UpdatedAt = updatedAt
	return it, nil
}

// ListBatchItems returns all per-title work items for batchID ordered by ID ascending.
func (r *Repository) ListBatchItems(ctx context.Context, batchID int64) ([]BatchItem, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+repoBatchItemColumns+` FROM migration_batch_items WHERE batch_id = ? ORDER BY id ASC`,
		batchID,
	)
	if err != nil {
		return nil, fmt.Errorf("list batch %d items: %w", batchID, err)
	}
	defer rows.Close()

	out := []BatchItem{}
	for rows.Next() {
		it, err := repoScanBatchItem(rows)
		if err != nil {
			return nil, fmt.Errorf("scan batch item: %w", err)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate batch items: %w", err)
	}
	return out, nil
}

// ListPendingBatchItems returns pending per-title items for batchID ordered by ID ascending.
// A limit <= 0 returns all pending items.
func (r *Repository) ListPendingBatchItems(ctx context.Context, batchID int64, limit int) ([]BatchItem, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if limit > 0 {
		rows, err = r.db.QueryContext(ctx,
			`SELECT `+repoBatchItemColumns+` FROM migration_batch_items WHERE batch_id = ? AND state = ? ORDER BY id ASC LIMIT ?`,
			batchID, string(BatchItemStatePending), limit,
		)
	} else {
		rows, err = r.db.QueryContext(ctx,
			`SELECT `+repoBatchItemColumns+` FROM migration_batch_items WHERE batch_id = ? AND state = ? ORDER BY id ASC`,
			batchID, string(BatchItemStatePending),
		)
	}
	if err != nil {
		return nil, fmt.Errorf("list pending batch %d items: %w", batchID, err)
	}
	defer rows.Close()

	out := []BatchItem{}
	for rows.Next() {
		it, err := repoScanBatchItem(rows)
		if err != nil {
			return nil, fmt.Errorf("scan pending batch item: %w", err)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending batch items: %w", err)
	}
	return out, nil
}

// UpdateBatchItemState records the outcome of one Phase 2B title item.
func (r *Repository) UpdateBatchItemState(ctx context.Context, id int64, state BatchItemState, reason string, entityID int64) error {
	return r.UpdateBatchItemStateTx(ctx, r.db, id, state, reason, entityID)
}

// UpdateBatchItemStateTx records the outcome of one Phase 2B title item inside tx (or the repository DB if tx is nil).
func (r *Repository) UpdateBatchItemStateTx(ctx context.Context, tx DBTX, id int64, state BatchItemState, reason string, entityID int64) error {
	q := repoExec(r.db, tx)
	res, err := q.ExecContext(ctx,
		`UPDATE migration_batch_items SET state = ?, reason = ?, entity_id = ?, updated_at = ? WHERE id = ?`,
		string(state),
		reason,
		entityID,
		repoFormatTime(time.Now().UTC()),
		id,
	)
	if err != nil {
		return fmt.Errorf("update batch item %d state: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update batch item %d rows affected: %w", id, err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// CountBatchItemsByState aggregates per-state item counts for batchID.
func (r *Repository) CountBatchItemsByState(ctx context.Context, batchID int64) (map[BatchItemState]int, error) {
	return r.CountBatchItemsByStateTx(ctx, r.db, batchID)
}

// CountBatchItemsByStateTx aggregates per-state item counts for batchID inside tx (or the repository DB if tx is nil).
func (r *Repository) CountBatchItemsByStateTx(ctx context.Context, tx DBTX, batchID int64) (map[BatchItemState]int, error) {
	q := repoExec(r.db, tx)
	rows, err := q.QueryContext(ctx,
		`SELECT state, COUNT(*) FROM migration_batch_items WHERE batch_id = ? GROUP BY state`,
		batchID,
	)
	if err != nil {
		return nil, fmt.Errorf("count batch %d items by state: %w", batchID, err)
	}
	defer rows.Close()

	counts := make(map[BatchItemState]int)
	for rows.Next() {
		var stateRaw string
		var n int
		if err := rows.Scan(&stateRaw, &n); err != nil {
			return nil, fmt.Errorf("scan batch %d item count: %w", batchID, err)
		}
		counts[BatchItemState(stateRaw)] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate batch %d item counts: %w", batchID, err)
	}
	return counts, nil
}

// InsertBatchRowTx records one created or updated entity in the undo ledger.
// Duplicate inserts for the same (batch_id, entity_kind, entity_id) are ignored
// so restart replays never overwrite the original creation fingerprint or prior singleton state.
func (r *Repository) InsertBatchRowTx(ctx context.Context, tx DBTX, row BatchRow) error {
	createdAt := row.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	q := repoExec(r.db, tx)
	if _, err := q.ExecContext(ctx,
		`INSERT OR IGNORE INTO migration_batch_rows
		 (batch_id, entity_kind, entity_id, action, created_fingerprint, previous_state, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		row.BatchID,
		string(row.EntityKind),
		row.EntityID,
		string(row.Action),
		row.CreatedFingerprint,
		row.PreviousState,
		repoFormatTime(createdAt),
	); err != nil {
		return fmt.Errorf("insert batch row %s/%s: %w", row.EntityKind, row.EntityID, err)
	}
	return nil
}

func repoScanBatchRow(row repoRowScanner) (BatchRow, error) {
	var (
		br         BatchRow
		kindRaw    string
		actionRaw  string
		createdRaw string
	)
	if err := row.Scan(
		&br.ID,
		&br.BatchID,
		&kindRaw,
		&br.EntityID,
		&actionRaw,
		&br.CreatedFingerprint,
		&br.PreviousState,
		&createdRaw,
	); err != nil {
		return BatchRow{}, err
	}
	br.EntityKind = EntityKind(kindRaw)
	br.Action = BatchRowAction(actionRaw)
	createdAt, err := repoParseTime(createdRaw)
	if err != nil {
		return BatchRow{}, fmt.Errorf("decode batch row %d created_at: %w", br.ID, err)
	}
	br.CreatedAt = createdAt
	return br, nil
}

// ListBatchRowsTx returns all undo ledger rows for batchID in strict reverse-dependency
// order matching UndoReverseOrder, breaking ties within each entity kind by id DESC.
func (r *Repository) ListBatchRowsTx(ctx context.Context, tx DBTX, batchID int64) ([]BatchRow, error) {
	q := repoExec(r.db, tx)
	rows, err := q.QueryContext(ctx,
		`SELECT `+repoBatchRowColumns+` FROM migration_batch_rows WHERE batch_id = ? ORDER BY id DESC`,
		batchID,
	)
	if err != nil {
		return nil, fmt.Errorf("list batch %d rows: %w", batchID, err)
	}
	defer rows.Close()

	out := []BatchRow{}
	for rows.Next() {
		br, err := repoScanBatchRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan batch row: %w", err)
		}
		out = append(out, br)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate batch rows: %w", err)
	}

	slices.SortStableFunc(out, func(a, b BatchRow) int {
		ra, rb := repoUndoRank(a.EntityKind), repoUndoRank(b.EntityKind)
		if ra != rb {
			if ra < rb {
				return -1
			}
			return 1
		}
		if a.EntityKind != b.EntityKind {
			return strings.Compare(string(a.EntityKind), string(b.EntityKind))
		}
		if a.ID > b.ID {
			return -1
		}
		if a.ID < b.ID {
			return 1
		}
		return 0
	})
	return out, nil
}

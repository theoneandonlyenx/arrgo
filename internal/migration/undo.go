package migration

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// undoBatch reverses untouched rows recorded in migration_batch_rows inside one
// BEGIN IMMEDIATE transaction. Files, verified media, imported media, and titles
// that own verified media are never removed.
func (s *Service) undoBatch(ctx context.Context, id int64) (*UndoReport, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("undo batch %d: begin transaction: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()

	// Read and validate state inside the transaction: BEGIN IMMEDIATE holds the
	// write lock, so a concurrent Apply cannot flip the batch to applying between
	// this check and the undo writes.
	batch, err := s.repo.GetBatchTx(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	switch batch.State {
	case BatchStateApplying:
		return nil, fmt.Errorf("undo batch %d: batch is still applying", id)
	case BatchStateUndone:
		return nil, fmt.Errorf("undo batch %d: batch is already undone", id)
	}

	rows, err := s.repo.ListBatchRowsTx(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	report := &UndoReport{
		BatchID:  id,
		UndoneAt: s.now().UTC(),
		ByEntity: map[string]UndoEntityCounts{},
	}
	for _, row := range rows {
		if err := s.undoRow(ctx, tx, report, row); err != nil {
			return nil, err
		}
	}

	undoneAt := report.UndoneAt
	if err := s.repo.UpdateBatchStateTx(ctx, tx, id, BatchStateUndone, nil, "", nil, &undoneAt); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("undo batch %d: commit: %w", id, err)
	}
	s.postCommit(ctx)
	return report, nil
}

func (s *Service) undoRow(ctx context.Context, tx *sql.Tx, report *UndoReport, row BatchRow) error {
	counts := report.ByEntity[string(row.EntityKind)]
	keep := func(kind string, mutate func(*UndoEntityCounts)) {
		mutate(&counts)
		report.ByEntity[kind] = counts
	}

	// Titles that own verified media are never removed, whatever the fingerprint says.
	if row.EntityKind == EntityMovie || row.EntityKind == EntityShow {
		protected, err := HasProtectedMediaTx(ctx, tx, row.EntityKind, row.EntityID)
		if err != nil {
			return err
		}
		if protected {
			keep(string(row.EntityKind), func(c *UndoEntityCounts) { c.KeptProtectedMedia++ })
			report.TotalKeptProtected++
			return nil
		}
	}

	// Restoring an updated row never deletes a referenced entity, so only a
	// created row needs the in-use guard.
	if row.Action == BatchRowActionCreated &&
		(row.EntityKind == EntityQualityProfile || row.EntityKind == EntityRootFolder ||
			row.EntityKind == EntityCustomFormat || row.EntityKind == EntitySubtitleProfile) {
		inUse, err := IsEntityInUseTx(ctx, tx, row.EntityKind, row.EntityID)
		if err != nil {
			return err
		}
		if inUse {
			keep(string(row.EntityKind), func(c *UndoEntityCounts) { c.KeptInUse++ })
			report.TotalKeptInUse++
			return nil
		}
	}

	fingerprint, exists, err := FingerprintEntity(ctx, tx, row.EntityKind, row.EntityID)
	if err != nil {
		return err
	}
	if !exists {
		keep(string(row.EntityKind), func(c *UndoEntityCounts) { c.AlreadyDeleted++ })
		report.TotalAlreadyGone++
		return nil
	}
	if fingerprint != row.CreatedFingerprint {
		keep(string(row.EntityKind), func(c *UndoEntityCounts) { c.KeptModified++ })
		report.TotalKeptModified++
		return nil
	}

	switch row.Action {
	case BatchRowActionUpdated:
		if err := s.restorePreviousState(ctx, tx, report, row); err != nil {
			return err
		}
		keep(string(row.EntityKind), func(c *UndoEntityCounts) { c.Restored++ })
		report.TotalRestored++
	case BatchRowActionCreated:
		if err := deleteEntity(ctx, tx, row.EntityKind, row.EntityID); err != nil {
			return err
		}
		keep(string(row.EntityKind), func(c *UndoEntityCounts) { c.Removed++ })
		report.TotalRemoved++
	default:
		return fmt.Errorf("undo batch %d: unknown action %q", report.BatchID, row.Action)
	}
	return nil
}

func (s *Service) restorePreviousState(ctx context.Context, tx *sql.Tx, report *UndoReport, row BatchRow) error {
	switch row.EntityKind {
	case EntityNaming:
		value := row.PreviousState
		if stringsTrimmed(value) == "" {
			return nil
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE settings SET value = ?, updated_at = ? WHERE key = ?`,
			value, s.now().Format(time.RFC3339Nano), row.EntityID); err != nil {
			return fmt.Errorf("undo naming: restore: %w", err)
		}
		return nil
	case EntityDownloadClient:
		var previous struct {
			ClientType string `json:"clientType"`
			Host       string `json:"host"`
			Username   string `json:"username"`
			Enabled    bool   `json:"enabled"`
		}
		if stringsTrimmed(row.PreviousState) != "" {
			if err := json.Unmarshal([]byte(row.PreviousState), &previous); err != nil {
				return fmt.Errorf("undo download client: decode previous state: %w", err)
			}
		}
		// Overwrite keeps the stored credential, so the prior client can be
		// re-enabled. Without a credential the client stays paused.
		var storedAPIKey string
		if err := tx.QueryRowContext(ctx,
			`SELECT api_key FROM qbittorrent_connection WHERE id = 1`).Scan(&storedAPIKey); err != nil {
			return fmt.Errorf("undo download client: read stored credential: %w", err)
		}
		enabled := previous.Enabled
		if stringsTrimmed(storedAPIKey) == "" {
			enabled = false
			report.Warnings = append(report.Warnings,
				"The previous download client had no stored credential; it was restored paused. Re-enter its API key or password and enable it again.")
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE qbittorrent_connection SET client_type = ?, host = ?, username = ?, enabled = ?,
			 revision = revision + 1, updated_at = ? WHERE id = 1`,
			previous.ClientType, previous.Host, previous.Username, enabled,
			s.now().Format(time.RFC3339Nano)); err != nil {
			return fmt.Errorf("undo download client: restore: %w", err)
		}
		return nil
	case EntitySubtitleProfile:
		var previous struct {
			IsDefault bool `json:"isDefault"`
		}
		if stringsTrimmed(row.PreviousState) == "" {
			return nil
		}
		if err := json.Unmarshal([]byte(row.PreviousState), &previous); err != nil {
			return fmt.Errorf("undo subtitle profile: decode previous state: %w", err)
		}
		if previous.IsDefault {
			// Only one profile may be the default.
			if _, err := tx.ExecContext(ctx,
				`UPDATE subtitle_profiles SET is_default = 0 WHERE is_default = 1 AND id <> ?`,
				row.EntityID); err != nil {
				return fmt.Errorf("undo subtitle profile: clear newer default: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE subtitle_profiles SET is_default = ? WHERE id = ?`,
			previous.IsDefault, row.EntityID); err != nil {
			return fmt.Errorf("undo subtitle profile: restore default: %w", err)
		}
		return nil
	default:
		return fmt.Errorf("undo: cannot restore previous state for %s", row.EntityKind)
	}
}

func stringsTrimmed(value string) string {
	if len(value) == 0 {
		return ""
	}
	start, end := 0, len(value)
	for start < end && (value[start] == ' ' || value[start] == '\t' || value[start] == '\n' || value[start] == '\r') {
		start++
	}
	for end > start && (value[end-1] == ' ' || value[end-1] == '\t' || value[end-1] == '\n' || value[end-1] == '\r') {
		end--
	}
	return value[start:end]
}

func deleteEntity(ctx context.Context, tx *sql.Tx, kind EntityKind, entityID string) error {
	switch kind {
	case EntityNaming:
		_, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, entityID)
		return wrapUndoDelete(kind, err)
	case EntityDownloadClient:
		_, err := tx.ExecContext(ctx, `DELETE FROM qbittorrent_connection WHERE id = ?`, entityID)
		return wrapUndoDelete(kind, err)
	case EntityMovie:
		_, err := tx.ExecContext(ctx, `DELETE FROM movies WHERE id = ?`, entityID)
		return wrapUndoDelete(kind, err)
	case EntityShow:
		if _, err := tx.ExecContext(ctx, `DELETE FROM episodes WHERE show_id = ?`, entityID); err != nil {
			return wrapUndoDelete(kind, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM seasons WHERE show_id = ?`, entityID); err != nil {
			return wrapUndoDelete(kind, err)
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM shows WHERE id = ?`, entityID)
		return wrapUndoDelete(kind, err)
	}
	table, column, ok := undoTableFor(kind)
	if !ok {
		return fmt.Errorf("undo: cannot delete %s", kind)
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE `+column+` = ?`, entityID)
	return wrapUndoDelete(kind, err)
}

func wrapUndoDelete(kind EntityKind, err error) error {
	if err != nil {
		return fmt.Errorf("undo: delete %s: %w", kind, err)
	}
	return nil
}

func undoTableFor(kind EntityKind) (table, column string, ok bool) {
	switch kind {
	case EntityCustomFormat:
		return "custom_formats", "id", true
	case EntityQualityProfile:
		return "quality_profiles", "id", true
	case EntityRootFolder:
		return "root_folders", "id", true
	case EntityExclusion:
		return "import_exclusions", "id", true
	case EntityImportList:
		return "import_lists", "id", true
	case EntityIndexer:
		return "indexer_configurations", "id", true
	case EntityRemotePathMapping:
		return "remote_path_mappings", "id", true
	case EntityNotification:
		return "notifications", "id", true
	case EntitySubtitleProfile:
		return "subtitle_profiles", "id", true
	case EntitySubtitleAssignment:
		return "subtitle_profile_assignments", "id", true
	case EntityBlocklist:
		return "fulfillment_release_blacklists", "id", true
	}
	return "", "", false
}

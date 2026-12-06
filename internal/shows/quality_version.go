package shows

import (
	"database/sql"
	"fmt"
	"time"
)

// EpisodeQualityVersion is immutable evidence for an imported episode version.
// Exactly one version is current per episode intent; earlier versions remain
// recorded so a failed upgrade never discards the last known-good file and a
// pack-coverage row never masquerades as a real import.
type EpisodeQualityVersion struct {
	ID              int64
	IntentID        int64
	AttemptID       int64
	ImportedMediaID int64
	QualityID       int
	ParsedEvidence  []byte
	ProfileID       int
	ProfileVersion  int
	Current         bool
	CreatedAt       time.Time
}

const episodeQualityVersionColumns = `id, intent_id, attempt_id, imported_media_id, quality_id, parsed_evidence, profile_id, profile_version, is_current, created_at`

const episodeQualityVersionColumnsQualified = `eqv.id, eqv.intent_id, eqv.attempt_id, eqv.imported_media_id, eqv.quality_id, eqv.parsed_evidence, eqv.profile_id, eqv.profile_version, eqv.is_current, eqv.created_at`

// CurrentEpisodeQualityVersion returns the current version row for an episode
// intent, or nil when the intent has no fulfilled version.
func (r *Repository) CurrentEpisodeQualityVersion(intentID int64) (*EpisodeQualityVersion, error) {
	row := r.db.QueryRow(`SELECT `+episodeQualityVersionColumns+` FROM episode_quality_versions WHERE intent_id=? AND is_current=1`, intentID)
	return scanEpisodeQualityVersion(row)
}

// ListCurrentEpisodeQualityVersions returns every intent's current version
// row, for startup recovery scans that must check them all.
func (r *Repository) ListCurrentEpisodeQualityVersions() ([]*EpisodeQualityVersion, error) {
	rows, err := r.db.Query(`SELECT ` + episodeQualityVersionColumns + ` FROM episode_quality_versions WHERE is_current=1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var versions []*EpisodeQualityVersion
	for rows.Next() {
		v, err := scanEpisodeQualityVersion(rows)
		if err != nil {
			return nil, err
		}
		versions = append(versions, v)
	}
	return versions, rows.Err()
}

// ClearCurrentEpisodeQualityVersion unmarks one version row as current
// without deleting its history, guarded by the version's own id so a
// concurrent legitimate upgrade is never clobbered.
func (r *Repository) ClearCurrentEpisodeQualityVersion(versionID int64) error {
	_, err := r.db.Exec(`UPDATE episode_quality_versions SET is_current=0 WHERE id=? AND is_current=1`, versionID)
	return err
}

// RecordEpisodeQualityVersionTx records a version row inside the caller's
// transaction, atomically swapping the intent's current pointer. A replay of
// an already-recorded (intent, imported file) pair returns the existing row
// unchanged so a committed import is never double-recorded.
func (r *Repository) RecordEpisodeQualityVersionTx(tx *sql.Tx, version *EpisodeQualityVersion) error {
	existing, err := scanEpisodeQualityVersion(tx.QueryRow(`SELECT `+episodeQualityVersionColumns+` FROM episode_quality_versions WHERE intent_id=? AND imported_media_id=?`, version.IntentID, version.ImportedMediaID))
	if err != nil {
		return fmt.Errorf("get existing episode quality version: %w", err)
	}
	if existing != nil {
		*version = *existing
		return nil
	}
	if _, err := tx.Exec(`UPDATE episode_quality_versions SET is_current=0 WHERE intent_id=? AND is_current=1`, version.IntentID); err != nil {
		return err
	}
	result, err := tx.Exec(`INSERT INTO episode_quality_versions (intent_id, attempt_id, imported_media_id, quality_id, parsed_evidence, profile_id, profile_version, is_current, created_at) VALUES (?,?,?,?,?,?,?,?,?)`,
		version.IntentID, version.AttemptID, version.ImportedMediaID, version.QualityID, string(version.ParsedEvidence), version.ProfileID, version.ProfileVersion, true, version.CreatedAt.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("insert episode quality version: %w", err)
	}
	version.ID, err = result.LastInsertId()
	if err != nil {
		return err
	}
	version.Current = true
	return nil
}

// InsertEpisodeQualityVersionTx records a version row without swapping the
// intent's current pointer. Coverage sync uses it for a sibling whose own
// current row (an independent file) must stay current while the pack's
// coverage is preserved as history. A replay of an already-recorded
// (intent, imported file) pair returns the existing row unchanged.
func (r *Repository) InsertEpisodeQualityVersionTx(tx *sql.Tx, version *EpisodeQualityVersion) error {
	existing, err := scanEpisodeQualityVersion(tx.QueryRow(`SELECT `+episodeQualityVersionColumns+` FROM episode_quality_versions WHERE intent_id=? AND imported_media_id=?`, version.IntentID, version.ImportedMediaID))
	if err != nil {
		return fmt.Errorf("get existing episode quality version: %w", err)
	}
	if existing != nil {
		*version = *existing
		return nil
	}
	result, err := tx.Exec(`INSERT INTO episode_quality_versions (intent_id, attempt_id, imported_media_id, quality_id, parsed_evidence, profile_id, profile_version, is_current, created_at) VALUES (?,?,?,?,?,?,?,?,?)`,
		version.IntentID, version.AttemptID, version.ImportedMediaID, version.QualityID, string(version.ParsedEvidence), version.ProfileID, version.ProfileVersion, version.Current, version.CreatedAt.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("insert episode quality version: %w", err)
	}
	version.ID, err = result.LastInsertId()
	return err
}

// ListEpisodeQualityVersions returns the full version history for an episode
// intent, oldest first, for the upgrade timeline.
func (r *Repository) ListEpisodeQualityVersions(intentID int64) ([]*EpisodeQualityVersion, error) {
	rows, err := r.db.Query(`SELECT `+episodeQualityVersionColumns+` FROM episode_quality_versions WHERE intent_id=? ORDER BY id`, intentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var versions []*EpisodeQualityVersion
	for rows.Next() {
		v, err := scanEpisodeQualityVersion(rows)
		if err != nil {
			return nil, err
		}
		versions = append(versions, v)
	}
	return versions, rows.Err()
}

// ListShowEpisodeQualityVersions returns every version row for a show's
// episode intents (matched by the external-key prefix tmdb:<showID>:), oldest
// first, for coverage sync and the show timeline.
func (r *Repository) ListShowEpisodeQualityVersions(showID int) ([]*EpisodeQualityVersion, error) {
	// The intent external key embeds the TMDb ID (tmdb:<tmdbid>:sSeE), not the
	// internal show ID, so the filter prefix is the show's TMDb ID.
	rows, err := r.db.Query(`SELECT `+episodeQualityVersionColumnsQualified+` FROM episode_quality_versions eqv JOIN fulfillment_intents fi ON fi.id = eqv.intent_id WHERE fi.external_key LIKE 'tmdb:' || ? || ':%' ORDER BY eqv.id`, showID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var versions []*EpisodeQualityVersion
	for rows.Next() {
		v, err := scanEpisodeQualityVersion(rows)
		if err != nil {
			return nil, err
		}
		versions = append(versions, v)
	}
	return versions, rows.Err()
}

func scanEpisodeQualityVersion(row interface{ Scan(...any) error }) (*EpisodeQualityVersion, error) {
	var version EpisodeQualityVersion
	var evidence, created string
	if err := row.Scan(&version.ID, &version.IntentID, &version.AttemptID, &version.ImportedMediaID, &version.QualityID, &evidence, &version.ProfileID, &version.ProfileVersion, &version.Current, &created); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	version.ParsedEvidence = []byte(evidence)
	var err error
	version.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return nil, err
	}
	return &version, nil
}

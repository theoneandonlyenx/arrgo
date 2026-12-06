package libraryimport

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

// Errors the admin API maps to HTTP statuses; wrap them with detail.
var (
	ErrNotFound        = errors.New("library import item not found")
	ErrItemBusy        = errors.New("library import item is queued or imported")
	ErrTMDbUnavailable = errors.New("TMDb is not configured or unreachable")
	ErrInvalidRequest  = errors.New("invalid library import request")
	ErrNothingToImport = errors.New("no selected item can be imported")
)

// Repository stores library import items.
type Repository struct {
	db *sql.DB
}

func NewRepository(db *sql.DB) *Repository { return &Repository{db: db} }

const itemColumns = `id, media_type, root_path, path, files, state, match_tmdb_id, match_title, match_year, match_poster,
	match_source, confidence, alternatives, quality_profile_id, monitored, monitoring_mode, intent_id, reason,
	imported_files, created_at, updated_at`

// Upsert inserts a new item or, for a known path, saves every column. It sets ID on insert.
func (r *Repository) Upsert(item *Item) error {
	files, err := json.Marshal(nonNilFiles(item.Files))
	if err != nil {
		return fmt.Errorf("encode files: %w", err)
	}
	alternatives, err := json.Marshal(nonNilCandidates(item.Alternatives))
	if err != nil {
		return fmt.Errorf("encode alternatives: %w", err)
	}
	var match Candidate
	if item.Match != nil {
		match = *item.Match
	}
	err = r.db.QueryRow(`INSERT INTO library_import_items (media_type, root_path, path, files, state, match_tmdb_id, match_title,
			match_year, match_poster, match_source, confidence, alternatives, quality_profile_id, monitored, monitoring_mode,
			intent_id, reason, imported_files, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(path) DO UPDATE SET media_type=excluded.media_type, root_path=excluded.root_path, files=excluded.files,
			state=excluded.state, match_tmdb_id=excluded.match_tmdb_id, match_title=excluded.match_title,
			match_year=excluded.match_year, match_poster=excluded.match_poster, match_source=excluded.match_source,
			confidence=excluded.confidence, alternatives=excluded.alternatives, quality_profile_id=excluded.quality_profile_id,
			monitored=excluded.monitored, monitoring_mode=excluded.monitoring_mode, intent_id=excluded.intent_id,
			reason=excluded.reason, imported_files=excluded.imported_files, updated_at=excluded.updated_at
		RETURNING id`,
		item.MediaType, item.RootPath, item.Path, string(files), item.State, match.TmdbID, match.Title, match.Year,
		match.PosterPath, item.MatchSource, item.Confidence, string(alternatives), item.QualityProfileID, item.Monitored,
		item.MonitoringMode, item.IntentID, item.Reason, item.ImportedFiles, fmtTime(item.CreatedAt), fmtTime(item.UpdatedAt),
	).Scan(&item.ID)
	if err != nil {
		return fmt.Errorf("save library import item %s: %w", item.Path, err)
	}
	fillDerived(item)
	return nil
}

func (r *Repository) Get(id int64) (*Item, error) {
	item, err := scanItem(r.db.QueryRow(`SELECT `+itemColumns+` FROM library_import_items WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return item, err
}

// GetByPath returns nil, nil when no item has the path.
func (r *Repository) GetByPath(path string) (*Item, error) {
	item, err := scanItem(r.db.QueryRow(`SELECT `+itemColumns+` FROM library_import_items WHERE path = ?`, path))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return item, err
}

// List returns items ordered by media type and name; an empty state lists all.
func (r *Repository) List(state State) ([]*Item, error) {
	query := `SELECT ` + itemColumns + ` FROM library_import_items`
	args := []any{}
	if state != "" {
		query += ` WHERE state = ?`
		args = append(args, state)
	}
	rows, err := r.db.Query(query+` ORDER BY media_type, path`, args...)
	if err != nil {
		return nil, fmt.Errorf("list library import items: %w", err)
	}
	defer rows.Close()
	out := []*Item{}
	for rows.Next() {
		item, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *Repository) Delete(id int64) error {
	if _, err := r.db.Exec(`DELETE FROM library_import_items WHERE id = ?`, id); err != nil {
		return fmt.Errorf("delete library import item %d: %w", id, err)
	}
	return nil
}

func (r *Repository) Summary() (map[State]int, error) {
	out := map[State]int{StateUnmatched: 0, StateMatched: 0, StateSkipped: 0, StateQueued: 0, StateImported: 0, StateFailed: 0}
	rows, err := r.db.Query(`SELECT state, COUNT(*) FROM library_import_items GROUP BY state`)
	if err != nil {
		return nil, fmt.Errorf("summarize library import items: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var state State
		var n int
		if err := rows.Scan(&state, &n); err != nil {
			return nil, err
		}
		out[state] = n
	}
	return out, rows.Err()
}

// ActiveImportedPaths returns every path registered as imported media that has not been removed.
func (r *Repository) ActiveImportedPaths() (map[string]bool, error) {
	rows, err := r.db.Query(`SELECT path FROM fulfillment_imported_media_files WHERE removed_at IS NULL`)
	if err != nil {
		return nil, fmt.Errorf("list imported media paths: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		out[filepath.Clean(path)] = true
	}
	return out, rows.Err()
}

type rowScanner interface{ Scan(...any) error }

func scanItem(row rowScanner) (*Item, error) {
	var item Item
	var files, alternatives, created, updated string
	var match Candidate
	if err := row.Scan(&item.ID, &item.MediaType, &item.RootPath, &item.Path, &files, &item.State, &match.TmdbID,
		&match.Title, &match.Year, &match.PosterPath, &item.MatchSource, &item.Confidence, &alternatives,
		&item.QualityProfileID, &item.Monitored, &item.MonitoringMode, &item.IntentID, &item.Reason, &item.ImportedFiles,
		&created, &updated); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(files), &item.Files); err != nil {
		return nil, fmt.Errorf("decode files of item %d: %w", item.ID, err)
	}
	if err := json.Unmarshal([]byte(alternatives), &item.Alternatives); err != nil {
		return nil, fmt.Errorf("decode alternatives of item %d: %w", item.ID, err)
	}
	if match.TmdbID != 0 {
		item.Match = &match
	}
	item.CreatedAt, _ = time.Parse(time.RFC3339, created)
	item.UpdatedAt, _ = time.Parse(time.RFC3339, updated)
	fillDerived(&item)
	return &item, nil
}

func fillDerived(item *Item) {
	item.Name = filepath.Base(item.Path)
	item.FileCount = len(item.Files)
	item.SizeBytes = 0
	for _, f := range item.Files {
		item.SizeBytes += f.SizeBytes
	}
	item.Alternatives = nonNilCandidates(item.Alternatives)
}

func nonNilFiles(files []ScannedFile) []ScannedFile {
	if files == nil {
		return []ScannedFile{}
	}
	return files
}

func nonNilCandidates(c []Candidate) []Candidate {
	if c == nil {
		return []Candidate{}
	}
	return c
}

func fmtTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

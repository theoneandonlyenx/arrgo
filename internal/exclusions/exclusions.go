// Package exclusions stores titles that import lists must never add. Radarr's /api/v3/exclusions
// edits the movie entries; ArrGo's own import lists read the same table.
package exclusions

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var ErrNotFound = errors.New("exclusion not found")

type MediaType string

const (
	Movie MediaType = "movie"
	Show  MediaType = "show"
)

type Exclusion struct {
	ID        int
	MediaType MediaType
	TmdbID    int
	TvdbID    int
	Title     string
	Year      int
	CreatedAt time.Time
}

type Store struct{ db *sql.DB }

func NewStore(db *sql.DB) *Store { return &Store{db: db} }

func (s *Store) List(mediaType MediaType) ([]Exclusion, error) {
	rows, err := s.db.Query(`SELECT id, media_type, tmdb_id, tvdb_id, title, year, created_at FROM import_exclusions WHERE media_type = ? ORDER BY id`, mediaType)
	if err != nil {
		return nil, fmt.Errorf("listing exclusions: %w", err)
	}
	defer rows.Close()
	out := []Exclusion{}
	for rows.Next() {
		e, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

func (s *Store) Get(id int) (*Exclusion, error) {
	e, err := scan(s.db.QueryRow(`SELECT id, media_type, tmdb_id, tvdb_id, title, year, created_at FROM import_exclusions WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return e, err
}

// Add is idempotent: excluding the same title again returns the existing entry.
func (s *Store) Add(e Exclusion) (*Exclusion, error) {
	if e.MediaType != Movie && e.MediaType != Show {
		return nil, fmt.Errorf("invalid media type %q", e.MediaType)
	}
	if e.TmdbID <= 0 && e.TvdbID <= 0 {
		return nil, errors.New("an exclusion needs a TMDb or TVDB ID")
	}
	_, err := s.db.Exec(`INSERT INTO import_exclusions(media_type, tmdb_id, tvdb_id, title, year, created_at) VALUES (?,?,?,?,?,?)
		ON CONFLICT(media_type, tmdb_id, tvdb_id) DO UPDATE SET title = excluded.title, year = excluded.year`,
		e.MediaType, e.TmdbID, e.TvdbID, e.Title, e.Year, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return nil, fmt.Errorf("adding exclusion: %w", err)
	}
	return scan(s.db.QueryRow(`SELECT id, media_type, tmdb_id, tvdb_id, title, year, created_at FROM import_exclusions WHERE media_type = ? AND tmdb_id = ? AND tvdb_id = ?`, e.MediaType, e.TmdbID, e.TvdbID))
}

func (s *Store) Delete(id int) error {
	res, err := s.db.Exec(`DELETE FROM import_exclusions WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("deleting exclusion %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Excluded reports whether a title is excluded by TMDb ID (or TVDB ID for shows).
func (s *Store) Excluded(mediaType MediaType, tmdbID, tvdbID int) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM import_exclusions WHERE media_type = ? AND ((tmdb_id > 0 AND tmdb_id = ?) OR (tvdb_id > 0 AND tvdb_id = ?))`, mediaType, tmdbID, tvdbID).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("checking exclusion: %w", err)
	}
	return n > 0, nil
}

type scanner interface{ Scan(...any) error }

func scan(row scanner) (*Exclusion, error) {
	var e Exclusion
	var created string
	if err := row.Scan(&e.ID, &e.MediaType, &e.TmdbID, &e.TvdbID, &e.Title, &e.Year, &created); err != nil {
		return nil, err
	}
	e.CreatedAt, _ = time.Parse(time.RFC3339, created)
	return &e, nil
}

// Package tags stores the Radarr/Sonarr-style tags that external tools (Seerr, Kometa) attach to
// movies and shows through the compatibility APIs. Tags are labels only; ArrGo policy ignores them.
package tags

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

var (
	ErrNotFound     = errors.New("tag not found")
	ErrInvalidLabel = errors.New("tag label is required")
)

type Tag struct {
	ID    int    `json:"id"`
	Label string `json:"label"`
}

// Detail is a tag with the titles that carry it, as Radarr's and Sonarr's /tag/detail return it.
type Detail struct {
	Tag
	MovieIDs  []int
	SeriesIDs []int
}

type Store struct{ db *sql.DB }

func NewStore(db *sql.DB) *Store { return &Store{db: db} }

func (s *Store) List() ([]Tag, error) {
	rows, err := s.db.Query(`SELECT id, label FROM arr_tags ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("listing tags: %w", err)
	}
	defer rows.Close()
	out := []Tag{}
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.ID, &t.Label); err != nil {
			return nil, fmt.Errorf("scanning tag: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) Get(id int) (*Tag, error) {
	var t Tag
	err := s.db.QueryRow(`SELECT id, label FROM arr_tags WHERE id = ?`, id).Scan(&t.ID, &t.Label)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("getting tag %d: %w", id, err)
	}
	return &t, nil
}

// Create is idempotent by label (case-insensitive), like Radarr's tag service.
func (s *Store) Create(label string) (*Tag, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return nil, ErrInvalidLabel
	}
	if _, err := s.db.Exec(`INSERT INTO arr_tags(label) VALUES (?) ON CONFLICT(label) DO NOTHING`, label); err != nil {
		return nil, fmt.Errorf("creating tag: %w", err)
	}
	var t Tag
	if err := s.db.QueryRow(`SELECT id, label FROM arr_tags WHERE label = ?`, label).Scan(&t.ID, &t.Label); err != nil {
		return nil, fmt.Errorf("reading created tag: %w", err)
	}
	return &t, nil
}

func (s *Store) Rename(id int, label string) (*Tag, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return nil, ErrInvalidLabel
	}
	res, err := s.db.Exec(`UPDATE arr_tags SET label = ? WHERE id = ?`, label, id)
	if err != nil {
		return nil, fmt.Errorf("renaming tag %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return &Tag{ID: id, Label: label}, nil
}

func (s *Store) Delete(id int) error {
	res, err := s.db.Exec(`DELETE FROM arr_tags WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("deleting tag %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) Details() ([]Detail, error) {
	list, err := s.List()
	if err != nil {
		return nil, err
	}
	out := make([]Detail, len(list))
	for i, t := range list {
		out[i] = Detail{Tag: t, MovieIDs: []int{}, SeriesIDs: []int{}}
		if out[i].MovieIDs, err = s.ids(`SELECT movie_id FROM arr_movie_tags WHERE tag_id = ? ORDER BY movie_id`, t.ID); err != nil {
			return nil, err
		}
		if out[i].SeriesIDs, err = s.ids(`SELECT show_id FROM arr_show_tags WHERE tag_id = ? ORDER BY show_id`, t.ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) MovieTags(movieID int) ([]int, error) {
	return s.ids(`SELECT tag_id FROM arr_movie_tags WHERE movie_id = ? ORDER BY tag_id`, movieID)
}

func (s *Store) ShowTags(showID int) ([]int, error) {
	return s.ids(`SELECT tag_id FROM arr_show_tags WHERE show_id = ? ORDER BY tag_id`, showID)
}

// SetMovieTags replaces a movie's tags. Unknown tag IDs are ignored, as Radarr does.
func (s *Store) SetMovieTags(movieID int, tagIDs []int) error {
	return s.replace(`arr_movie_tags`, `movie_id`, movieID, tagIDs)
}

// SetShowTags replaces a show's tags. Unknown tag IDs are ignored, as Sonarr does.
func (s *Store) SetShowTags(showID int, tagIDs []int) error {
	return s.replace(`arr_show_tags`, `show_id`, showID, tagIDs)
}

func (s *Store) replace(table, column string, ownerID int, tagIDs []int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("setting tags: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM `+table+` WHERE `+column+` = ?`, ownerID); err != nil {
		return fmt.Errorf("clearing tags: %w", err)
	}
	for _, id := range tagIDs {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO `+table+`(`+column+`, tag_id) SELECT ?, id FROM arr_tags WHERE id = ?`, ownerID, id); err != nil {
			return fmt.Errorf("adding tag %d: %w", id, err)
		}
	}
	return tx.Commit()
}

func (s *Store) ids(query string, arg int) ([]int, error) {
	rows, err := s.db.Query(query, arg)
	if err != nil {
		return nil, fmt.Errorf("listing tag links: %w", err)
	}
	defer rows.Close()
	out := []int{}
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scanning tag link: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

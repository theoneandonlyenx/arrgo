// Package rootfolders keeps the library root folders: the directories movies
// and shows are filed under. It only manages the list; it never creates,
// moves or deletes anything on disk.
package rootfolders

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

const (
	Movie = "movie"
	Show  = "show"
)

var (
	// ErrInvalid marks input that can never be accepted (bad type, relative or missing path).
	ErrInvalid = errors.New("invalid root folder")
	// ErrUnknown is returned by Resolve for a path that is not a root of that type.
	ErrUnknown  = errors.New("unknown root folder")
	ErrNotFound = errors.New("root folder not found")
	// ErrConflict marks a refusal caused by other state: an overlapping root,
	// a default root, or a root titles still use.
	ErrConflict = errors.New("root folder conflict")
)

type Folder struct {
	ID         int64  `json:"id"`
	MediaType  string `json:"mediaType"`
	Path       string `json:"path"`
	Accessible bool   `json:"accessible"`
	FreeSpace  int64  `json:"freeSpace"`
	TotalSpace int64  `json:"totalSpace"`
	IsDefault  bool   `json:"isDefault"`
	TitleCount int    `json:"titleCount"`
}

type Service struct {
	db       *database.DB
	defaults func() config.MediaConfig
}

// New reads the default roots through defaults on every call, so a folder
// changed in Settings applies at once (pass cfg.MediaPaths).
func New(db *database.DB, defaults func() config.MediaConfig) *Service {
	return &Service{db: db, defaults: defaults}
}

func (s *Service) defaultPath(mediaType string) string {
	media := s.defaults()
	path := media.MoviesPath
	if mediaType == Show {
		path = media.ShowsPath
	}
	if path == "" {
		return ""
	}
	return filepath.Clean(path)
}

func validType(mediaType string) error {
	if mediaType != Movie && mediaType != Show {
		return fmt.Errorf("%w: media type must be %q or %q", ErrInvalid, Movie, Show)
	}
	return nil
}

// Movies are soft-deleted (removed_at); shows are deleted outright.
const listQuery = `
	SELECT r.id, r.media_type, r.path,
	       CASE r.media_type
	         WHEN 'movie' THEN (SELECT COUNT(*) FROM movies m WHERE m.removed_at IS NULL AND m.root_folder_path = r.path)
	         ELSE (SELECT COUNT(*) FROM shows s WHERE s.root_folder_path = r.path)
	       END
	FROM root_folders r`

// List returns the roots of one media type, oldest first.
func (s *Service) List(ctx context.Context, mediaType string) ([]Folder, error) {
	if err := validType(mediaType); err != nil {
		return nil, err
	}
	return s.query(ctx, listQuery+` WHERE r.media_type = ? ORDER BY r.id`, mediaType)
}

func (s *Service) ListAll(ctx context.Context) ([]Folder, error) {
	return s.query(ctx, listQuery+` ORDER BY r.id`)
}

// Get returns ErrNotFound for an unknown id.
func (s *Service) Get(ctx context.Context, id int64) (Folder, error) {
	folders, err := s.query(ctx, listQuery+` WHERE r.id = ?`, id)
	if err != nil {
		return Folder{}, err
	}
	if len(folders) == 0 {
		return Folder{}, fmt.Errorf("%w: id %d", ErrNotFound, id)
	}
	return folders[0], nil
}

func (s *Service) query(ctx context.Context, query string, args ...any) ([]Folder, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("listing root folders: %w", err)
	}
	defer rows.Close()
	folders := []Folder{}
	for rows.Next() {
		var f Folder
		if err := rows.Scan(&f.ID, &f.MediaType, &f.Path, &f.TitleCount); err != nil {
			return nil, fmt.Errorf("reading root folder: %w", err)
		}
		folders = append(folders, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing root folders: %w", err)
	}
	for i := range folders {
		f := &folders[i]
		f.IsDefault = f.Path == s.defaultPath(f.MediaType)
		if info, err := os.Stat(f.Path); err == nil && info.IsDir() {
			f.Accessible = true
			f.FreeSpace, f.TotalSpace = DiskSpace(f.Path)
		}
	}
	return folders, nil
}

// Create adds an existing directory as a root. Repeating an identical create
// returns the existing root.
func (s *Service) Create(ctx context.Context, mediaType, path string) (Folder, error) {
	if err := validType(mediaType); err != nil {
		return Folder{}, err
	}
	path = strings.TrimSpace(path)
	if !filepath.IsAbs(path) {
		return Folder{}, fmt.Errorf("%w: the folder must be a full path, starting with /", ErrInvalid)
	}
	path = filepath.Clean(path)
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return Folder{}, fmt.Errorf("%w: %s is not an existing folder", ErrInvalid, path)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Folder{}, fmt.Errorf("creating root folder: %w", err)
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id, media_type, path FROM root_folders`)
	if err != nil {
		return Folder{}, fmt.Errorf("creating root folder: %w", err)
	}
	var existingID int64
	for rows.Next() {
		var id int64
		var otherType, other string
		if err := rows.Scan(&id, &otherType, &other); err != nil {
			rows.Close()
			return Folder{}, fmt.Errorf("creating root folder: %w", err)
		}
		var refusal error
		switch {
		case other == path && otherType == mediaType:
			existingID = id
		case other == path:
			refusal = fmt.Errorf("%w: %s is already a %s root folder", ErrConflict, path, otherType)
		case within(other, path):
			refusal = fmt.Errorf("%w: %s is inside the root folder %s", ErrConflict, path, other)
		case within(path, other):
			refusal = fmt.Errorf("%w: %s contains the root folder %s", ErrConflict, path, other)
		}
		if refusal != nil {
			rows.Close()
			return Folder{}, refusal
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Folder{}, fmt.Errorf("creating root folder: %w", err)
	}
	if existingID == 0 {
		res, err := tx.ExecContext(ctx, `INSERT INTO root_folders (media_type, path) VALUES (?, ?)`, mediaType, path)
		if err != nil {
			return Folder{}, fmt.Errorf("creating root folder: %w", err)
		}
		if existingID, err = res.LastInsertId(); err != nil {
			return Folder{}, fmt.Errorf("creating root folder: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return Folder{}, fmt.Errorf("creating root folder: %w", err)
	}
	return s.Get(ctx, existingID)
}

// within reports whether child sits strictly inside parent.
func within(parent, child string) bool {
	return parent != child && strings.HasPrefix(child, strings.TrimSuffix(parent, "/")+"/")
}

// Delete forgets a root. Files under it are left alone.
func (s *Service) Delete(ctx context.Context, id int64) error {
	folder, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if folder.IsDefault {
		return fmt.Errorf("%w: %s is the default %s root folder; change the default in Settings first", ErrConflict, folder.Path, folder.MediaType)
	}
	if folder.TitleCount > 0 {
		return fmt.Errorf("%w: %d titles still use %s", ErrConflict, folder.TitleCount, folder.Path)
	}
	// The NOT EXISTS guards re-check usage atomically with the delete.
	res, err := s.db.ExecContext(ctx, `
		DELETE FROM root_folders WHERE id = ?
		  AND NOT EXISTS (SELECT 1 FROM movies WHERE removed_at IS NULL AND root_folder_path = root_folders.path)
		  AND NOT EXISTS (SELECT 1 FROM shows WHERE root_folder_path = root_folders.path)`, id)
	if err != nil {
		return fmt.Errorf("deleting root folder: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("deleting root folder: %w", err)
	} else if n == 0 {
		return fmt.Errorf("%w: titles still use %s", ErrConflict, folder.Path)
	}
	return nil
}

// Resolve maps a requested root to a known root of mediaType: "" means the
// default root, anything else must name a root of that type.
func (s *Service) Resolve(ctx context.Context, mediaType, path string) (string, error) {
	if err := validType(mediaType); err != nil {
		return "", err
	}
	path = strings.TrimSpace(path)
	def := s.defaultPath(mediaType)
	if path == "" {
		return def, nil
	}
	path = filepath.Clean(path)
	if path == def {
		return path, nil
	}
	var found string
	err := s.db.QueryRowContext(ctx, `SELECT path FROM root_folders WHERE media_type = ? AND path = ?`, mediaType, path).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: %s", ErrUnknown, path)
	}
	if err != nil {
		return "", fmt.Errorf("resolving root folder: %w", err)
	}
	return found, nil
}

// SyncDefaults adds the current default roots to the list. A replaced default
// stays listed, since titles may still live there.
func (s *Service) SyncDefaults(ctx context.Context) error {
	var errs []error
	for _, mediaType := range []string{Movie, Show} {
		path := s.defaultPath(mediaType)
		if path == "" {
			continue
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO root_folders (media_type, path) VALUES (?, ?) ON CONFLICT(path) DO NOTHING`, mediaType, path); err != nil {
			errs = append(errs, fmt.Errorf("adding default %s root %s: %w", mediaType, path, err))
			continue
		}
		var stored string
		if err := s.db.QueryRowContext(ctx, `SELECT media_type FROM root_folders WHERE path = ?`, path).Scan(&stored); err != nil {
			errs = append(errs, fmt.Errorf("reading default %s root %s: %w", mediaType, path, err))
		} else if stored != mediaType {
			errs = append(errs, fmt.Errorf("%w: default %s root %s is already a %s root folder", ErrConflict, mediaType, path, stored))
		}
	}
	return errors.Join(errs...)
}

// DiskSpace reports free and total bytes on the filesystem holding path, or
// its parent when path does not exist yet; 0, 0 when unknown.
func DiskSpace(path string) (free, total int64) {
	if path == "" {
		return 0, 0
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		path = filepath.Dir(path)
	}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, 0
	}
	return int64(stat.Bavail) * int64(stat.Bsize), int64(stat.Blocks) * int64(stat.Bsize)
}

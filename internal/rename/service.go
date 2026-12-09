// Package rename re-files imported library files after a naming change and
// moves a title between root folders. Every run is a durable job: the old and
// new paths are frozen when it is created and every step is safe to repeat, so
// a crash resumes where it stopped. Files are linked or verified-copied into
// place and never overwritten.
package rename

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/rootfolders"
)

const (
	KindRename = "rename"
	KindMove   = "move"
	MediaMovie = rootfolders.Movie
	MediaShow  = rootfolders.Show
)

var (
	ErrNotFound = errors.New("not found")
	// ErrConflict marks a refusal caused by existing state: an occupied target,
	// another job in flight, too little free space.
	ErrConflict = errors.New("rename conflict")
	ErrInvalid  = errors.New("invalid request")
	ErrMissing  = errors.New("library file is missing")
)

type Namer interface {
	Destination(ctx context.Context, intent *fulfillment.Intent, attemptID int64, source string, eps []parser.EpisodeRef, root string) (string, error)
}

type Roots interface {
	Resolve(ctx context.Context, mediaType, path string) (string, error)
}

type SubtitleMove struct {
	Old string `json:"old"`
	New string `json:"new"`
}

type PreviewItem struct {
	ImportedFileID int64          `json:"importedFileId"`
	Title          string         `json:"title"`
	OldPath        string         `json:"oldPath"`
	NewPath        string         `json:"newPath"`
	Conflict       string         `json:"conflict"`
	Subtitles      []SubtitleMove `json:"subtitles"`
}

type Item struct {
	ID             int64  `json:"id"`
	ImportedFileID int64  `json:"importedFileId"`
	OldPath        string `json:"oldPath"`
	NewPath        string `json:"newPath"`
	State          string `json:"state"`
	Error          string `json:"error,omitempty"`
	// Note explains a finished item, such as a copy that ended the hardlink to the download.
	Note string `json:"note,omitempty"`
}

type Job struct {
	ID         int64  `json:"id"`
	Kind       string `json:"kind"`
	MediaType  string `json:"mediaType"`
	TitleID    int64  `json:"titleId"`
	TargetRoot string `json:"targetRoot"`
	State      string `json:"state"`
	Error      string `json:"error,omitempty"`
	Total      int    `json:"total"`
	Done       int    `json:"done"`
	Failed     int    `json:"failed"`
	CreatedAt  string `json:"createdAt"`
	UpdatedAt  string `json:"updatedAt"`
	Items      []Item `json:"items,omitempty"`
}

type Service struct {
	db    *database.DB
	repo  *fulfillment.Repository
	namer Namer
	roots Roots
	ops   Ops
	now   func() time.Time
	wake  chan struct{}
	mu    sync.Mutex // one job at a time
}

func New(db *database.DB, namer Namer, roots Roots) *Service {
	return &Service{db: db, repo: fulfillment.NewRepository(db.DB), namer: namer, roots: roots, ops: defaultOps(),
		now: func() time.Time { return time.Now().UTC() }, wake: make(chan struct{}, 1)}
}

// SetOps replaces the filesystem decisions; unset fields keep their defaults.
func (s *Service) SetOps(o Ops) {
	if o.SameDevice != nil {
		s.ops.SameDevice = o.SameDevice
	}
	if o.Copy != nil {
		s.ops.Copy = o.Copy
	}
	if o.FreeSpace != nil {
		s.ops.FreeSpace = o.FreeSpace
	}
}

func (s *Service) stamp() string { return s.now().Format(time.RFC3339) }

type titleRef struct {
	id     int64
	name   string
	root   string
	intent int64
	tmdb   int
}

type importedFile struct {
	id, intentID, attemptID, size int64
	path                          string
	eps                           []parser.EpisodeRef
}

type planned struct {
	PreviewItem
	size   int64
	target string
}

func (s *Service) titles(ctx context.Context, mediaType string, id int64) ([]titleRef, error) {
	var query string
	switch mediaType {
	case MediaMovie:
		query = `SELECT id, title, COALESCE(root_folder_path,''), COALESCE(fulfillment_intent_id,0), 0 FROM movies WHERE removed_at IS NULL`
	case MediaShow:
		query = `SELECT id, title, COALESCE(root_folder_path,''), COALESCE(fulfillment_intent_id,0), tmdb_id FROM shows WHERE 1=1`
	default:
		return nil, fmt.Errorf("%w: media type must be %q or %q", ErrInvalid, MediaMovie, MediaShow)
	}
	args := []any{}
	if id > 0 {
		query += ` AND id = ?`
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY id`, args...)
	if err != nil {
		return nil, fmt.Errorf("listing titles: %w", err)
	}
	defer rows.Close()
	var out []titleRef
	for rows.Next() {
		var t titleRef
		if err := rows.Scan(&t.id, &t.name, &t.root, &t.intent, &t.tmdb); err != nil {
			return nil, fmt.Errorf("reading title: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("listing titles: %w", err)
	}
	if id > 0 && len(out) == 0 {
		return nil, fmt.Errorf("%w: %s %d", ErrNotFound, mediaType, id)
	}
	return out, nil
}

func (s *Service) files(ctx context.Context, mediaType string, t titleRef) ([]importedFile, error) {
	query := `SELECT f.id, f.intent_id, f.attempt_id, f.size_bytes, f.path, f.episodes
		FROM fulfillment_imported_media_files f JOIN fulfillment_intents i ON i.id = f.intent_id
		WHERE f.removed_at IS NULL AND `
	var args []any
	if mediaType == MediaMovie {
		if t.intent == 0 {
			return nil, nil
		}
		query += `f.intent_id = ?`
		args = []any{t.intent}
	} else {
		// TMDb numbers TV and movie ids separately, so a show's tmdb key also names an unrelated movie.
		query += `(f.intent_id = ? OR (? > 0 AND i.media_type IN ('show','episode') AND (i.external_key = ? OR i.external_key LIKE ? OR f.show_tmdb_id = ?)))`
		key := fmt.Sprintf("tmdb:%d", t.tmdb)
		args = []any{t.intent, t.tmdb, key, key + ":%", t.tmdb}
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY f.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("listing library files: %w", err)
	}
	defer rows.Close()
	var out []importedFile
	for rows.Next() {
		var f importedFile
		var eps string
		if err := rows.Scan(&f.id, &f.intentID, &f.attemptID, &f.size, &f.path, &eps); err != nil {
			return nil, fmt.Errorf("reading library file: %w", err)
		}
		if err := json.Unmarshal([]byte(eps), &f.eps); err != nil {
			return nil, fmt.Errorf("reading episodes of file %d: %w", f.id, err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Service) trackedElsewhere(ctx context.Context, path string) bool {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM fulfillment_imported_media_files WHERE path = ? AND removed_at IS NULL`, path).Scan(&one)
	return err == nil
}

func trimExt(path string) string { return strings.TrimSuffix(path, filepath.Ext(path)) }

// sidecars lists the subtitle and .nfo files of the main file, as moves from
// old to new. Another library file is never a sidecar.
func (s *Service) sidecars(ctx context.Context, oldMain, newMain string) []SubtitleMove {
	oldBase, newBase := trimExt(oldMain), trimExt(newMain)
	entries, err := os.ReadDir(filepath.Dir(oldMain))
	if err != nil {
		return nil
	}
	others := videoBases(entries, filepath.Base(oldMain))
	var out []SubtitleMove
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !isSidecar(filepath.Base(oldBase), name, others) {
			continue
		}
		oldPath := filepath.Join(filepath.Dir(oldMain), name)
		if s.trackedElsewhere(ctx, oldPath) {
			continue
		}
		out = append(out, SubtitleMove{Old: oldPath, New: newBase + strings.TrimPrefix(oldPath, oldBase)})
	}
	return out
}

// A video next to the main file is another file, never a sidecar.
var videoExt = map[string]bool{".mkv": true, ".mp4": true, ".m4v": true, ".avi": true, ".mov": true, ".wmv": true, ".ts": true, ".m2ts": true, ".webm": true}

var (
	sidecarExt   = map[string]bool{".srt": true, ".ass": true, ".ssa": true, ".vtt": true, ".sub": true, ".idx": true, ".sup": true, ".smi": true, ".nfo": true}
	subtitleFlag = map[string]bool{"forced": true, "sdh": true, "cc": true, "hi": true, "full": true, "default": true}
	languageTag  = regexp.MustCompile(`^[a-z]{2,3}(-[a-z0-9]{2,8})?$`)
)

// videoBases lists the names, without extension, of the videos in entries other than main.
func videoBases(entries []os.DirEntry, main string) []string {
	var out []string
	for _, e := range entries {
		if name := e.Name(); name != main && videoExt[strings.ToLower(filepath.Ext(name))] {
			out = append(out, trimExt(name))
		}
	}
	return out
}

// isSidecar reports whether name is a sidecar of the video named base (without
// extension): base.nfo, base.<sub>, base.<lang>.<sub> or base.<lang>.<flag>.<sub>.
// Only these shapes count, and never a file that belongs to another video
// whose name extends base, so "Title.mkv" does not take "Title.Reloaded.2003.en.srt".
func isSidecar(base, name string, otherVideos []string) bool {
	rest, ok := strings.CutPrefix(name, base+".")
	if !ok {
		return false
	}
	for _, other := range otherVideos {
		if len(other) > len(base) && strings.HasPrefix(name, other+".") {
			return false
		}
	}
	parts := strings.Split(strings.ToLower(rest), ".")
	ext, tags := "."+parts[len(parts)-1], parts[:len(parts)-1]
	switch {
	case !sidecarExt[ext]:
		return false
	case len(tags) == 0:
		return true
	case ext == ".nfo" || len(tags) > 3 || !languageTag.MatchString(tags[0]):
		return false
	}
	for _, flag := range tags[1:] {
		if !subtitleFlag[flag] {
			return false
		}
	}
	return true
}

func (s *Service) defaultRoot(ctx context.Context, mediaType string) string {
	root, err := s.roots.Resolve(ctx, mediaType, "")
	if err != nil {
		return ""
	}
	return root
}

func fileLabel(t titleRef, mediaType string, f importedFile) string {
	if mediaType != MediaShow || len(f.eps) == 0 {
		return t.name
	}
	label := fmt.Sprintf("%s S%02d", t.name, f.eps[0].Season)
	for _, e := range f.eps {
		label += fmt.Sprintf("E%02d", e.Episode)
	}
	return label
}

// plan computes what the current naming gives each live file under targetRoot.
// When targetRoot is empty (a rename) each file stays under the root folder it
// is in now, so a rename never becomes an unchecked move to another disk; the
// title's own root only applies to a file outside every known root. Files
// already named correctly are omitted.
func (s *Service) plan(ctx context.Context, mediaType string, titleID int64, targetRoot string) ([]planned, error) {
	titles, err := s.titles(ctx, mediaType, titleID)
	if err != nil {
		return nil, err
	}
	var known []string
	if targetRoot == "" {
		known = s.knownRoots(ctx)
	}
	var out []planned
	for _, t := range titles {
		files, err := s.files(ctx, mediaType, t)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			intent, err := s.repo.GetIntent(f.intentID)
			if err != nil {
				return nil, fmt.Errorf("reading intent %d: %w", f.intentID, err)
			}
			root := targetRoot
			for _, r := range []string{containingRoot(f.path, known), t.root, intent.RootFolderPath} {
				if root == "" {
					root = r
				}
			}
			if root == "" {
				root = s.defaultRoot(ctx, mediaType)
			}
			if root == "" {
				return nil, fmt.Errorf("%w: no root folder for %s", ErrInvalid, t.name)
			}
			newPath, err := s.namer.Destination(ctx, intent, f.attemptID, f.path, f.eps, root)
			if err != nil {
				return nil, fmt.Errorf("naming %s: %w", f.path, err)
			}
			if newPath == f.path {
				continue
			}
			p := planned{PreviewItem: PreviewItem{ImportedFileID: f.id, Title: fileLabel(t, mediaType, f), OldPath: f.path, NewPath: newPath, Subtitles: []SubtitleMove{}}, size: f.size, target: root}
			p.Subtitles = append(p.Subtitles, s.sidecars(ctx, f.path, newPath)...)
			out = append(out, p)
		}
	}
	markConflicts(ctx, out)
	return out, nil
}

// occupied reports whether newPath holds a file that is not oldPath's: neither
// the same inode nor a byte-identical copy left by an interrupted move.
func occupied(ctx context.Context, oldPath, newPath string, oi, ni os.FileInfo) bool {
	if os.SameFile(oi, ni) {
		return false
	}
	same, err := sameContent(ctx, oldPath, newPath)
	return err != nil || !same
}

func markConflicts(ctx context.Context, items []planned) {
	targets := map[string]int{}
	for _, p := range items {
		targets[p.NewPath]++
	}
	for i := range items {
		p := &items[i]
		oi, oerr := os.Lstat(p.OldPath)
		ni, nerr := os.Lstat(p.NewPath)
		switch {
		case targets[p.NewPath] > 1:
			p.Conflict = "another file would get the same name"
		case oerr != nil && nerr != nil:
			p.Conflict = "the library file is missing on disk"
		case oerr == nil && nerr == nil && occupied(ctx, p.OldPath, p.NewPath, oi, ni):
			p.Conflict = "a different file already exists at the new path"
		}
		if p.Conflict != "" {
			continue
		}
		for _, sub := range p.Subtitles {
			so, e1 := os.Lstat(sub.Old)
			sn, e2 := os.Lstat(sub.New)
			if e1 == nil && e2 == nil && occupied(ctx, sub.Old, sub.New, so, sn) {
				p.Conflict = "a different file already exists at " + sub.New
				break
			}
		}
	}
}

// Preview lists what Apply would rename, without touching anything. titleID 0
// covers every title of the media type.
func (s *Service) Preview(ctx context.Context, mediaType string, titleID int64) ([]PreviewItem, error) {
	items, err := s.plan(ctx, mediaType, titleID, "")
	if err != nil {
		return nil, err
	}
	out := make([]PreviewItem, len(items))
	for i, p := range items {
		out[i] = p.PreviewItem
	}
	return out, nil
}

// Apply creates a rename job, or returns the one already in flight for the same title.
func (s *Service) Apply(ctx context.Context, mediaType string, titleID int64) (*Job, error) {
	return s.create(ctx, KindRename, mediaType, titleID, "")
}

// Move files one title under another root folder and points the title, and
// the imports still to come, at it.
func (s *Service) Move(ctx context.Context, mediaType string, titleID int64, rootFolderPath string) (*Job, error) {
	if titleID <= 0 || strings.TrimSpace(rootFolderPath) == "" {
		return nil, fmt.Errorf("%w: a title and a target root folder are required", ErrInvalid)
	}
	return s.create(ctx, KindMove, mediaType, titleID, rootFolderPath)
}

// inFlight returns the id of an equal job, or ErrConflict for an overlapping different one.
func inFlight(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, kind, mediaType string, titleID int64, target string) (int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, kind, title_id, target_root FROM rename_jobs
		WHERE media_type = ? AND state IN ('pending','running') AND (title_id = ? OR title_id = 0 OR ? = 0) ORDER BY id`, mediaType, titleID, titleID)
	if err != nil {
		return 0, fmt.Errorf("checking running jobs: %w", err)
	}
	defer rows.Close()
	var same int64
	for rows.Next() {
		var id, tid int64
		var k, root string
		if err := rows.Scan(&id, &k, &tid, &root); err != nil {
			return 0, err
		}
		if k == kind && tid == titleID && root == target {
			same = id
			continue
		}
		return 0, fmt.Errorf("%w: job %d is already %sing files of this title", ErrConflict, id, strings.TrimSuffix(k, "e"))
	}
	return same, rows.Err()
}

func (s *Service) create(ctx context.Context, kind, mediaType string, titleID int64, rootFolderPath string) (*Job, error) {
	var target string
	if kind == KindMove {
		titles, err := s.titles(ctx, mediaType, titleID)
		if err != nil {
			return nil, err
		}
		if target, err = s.roots.Resolve(ctx, mediaType, rootFolderPath); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		current := titles[0].root
		if current == "" {
			current = s.defaultRoot(ctx, mediaType)
		}
		if filepath.Clean(current) == target {
			return nil, fmt.Errorf("%w: the title is already in %s", ErrInvalid, target)
		}
		if err := s.checkTargetRoot(ctx, target); err != nil {
			return nil, err
		}
	}
	if id, err := inFlight(ctx, s.db, kind, mediaType, titleID, target); err != nil || id > 0 {
		if err != nil {
			return nil, err
		}
		return s.Job(ctx, id)
	}
	if kind == KindMove {
		if err := s.checkNoImportInFlight(ctx, mediaType, titleID); err != nil {
			return nil, err
		}
	}
	items, err := s.plan(ctx, mediaType, titleID, target)
	if err != nil {
		return nil, err
	}
	if kind == KindMove {
		if err := s.checkMove(items, target); err != nil {
			return nil, err
		}
	}
	id, err := s.insert(ctx, kind, mediaType, titleID, target, items)
	if err != nil {
		return nil, err
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return s.Job(ctx, id)
}

// checkTargetRoot refuses a move into a root folder that is missing, not a
// directory, not writable, or empty although the library has files under it.
// The last is how an unmounted share looks: the bare mount point, which sits
// on another disk, so the copies would fill it and the originals be deleted.
func (s *Service) checkTargetRoot(ctx context.Context, root string) error {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("%w: the root folder %s is not an accessible folder", ErrConflict, root)
	}
	probe, err := os.CreateTemp(root, ".arrgo-write-check-*")
	if err != nil {
		return fmt.Errorf("%w: the root folder %s is not writable: %v", ErrConflict, root, err)
	}
	_ = probe.Close()
	_ = os.Remove(probe.Name())
	entries, err := os.ReadDir(root)
	if err != nil {
		return fmt.Errorf("%w: the root folder %s cannot be read: %v", ErrConflict, root, err)
	}
	if len(entries) > 0 {
		return nil
	}
	prefix := root + string(filepath.Separator)
	var known int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fulfillment_imported_media_files WHERE removed_at IS NULL AND substr(path, 1, ?) = ?`,
		utf8.RuneCountInString(prefix), prefix).Scan(&known); err != nil {
		return fmt.Errorf("checking root folder %s: %w", root, err)
	}
	if known > 0 {
		return fmt.Errorf("%w: the root folder %s is empty but the library has %d files in it; is the drive or share mounted?", ErrConflict, root, known)
	}
	return nil
}

// checkNoImportInFlight refuses a move while a download or import of the
// title is still running: its destination was fixed under the old root, so it
// would land there after the move, or race the move for the same files.
// Terminal states mirror the fulfillment repository's.
func (s *Service) checkNoImportInFlight(ctx context.Context, mediaType string, titleID int64) error {
	intents := `intent_id = (SELECT fulfillment_intent_id FROM movies WHERE id = ?)`
	args := []any{titleID}
	if mediaType == MediaShow {
		intents = `intent_id IN (SELECT id FROM fulfillment_intents WHERE id = (SELECT fulfillment_intent_id FROM shows WHERE id = ?)
			OR (media_type IN ('show','episode') AND (external_key = 'tmdb:' || (SELECT tmdb_id FROM shows WHERE id = ?)
				OR external_key LIKE 'tmdb:' || (SELECT tmdb_id FROM shows WHERE id = ?) || ':%')))`
		args = []any{titleID, titleID, titleID}
	}
	var plans, attempts int
	err := s.db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM fulfillment_import_plans WHERE state NOT IN ('committed','failed') AND `+intents+`),
		(SELECT COUNT(*) FROM fulfillment_download_attempts WHERE state NOT IN ('attempt.failed','attempt.cancelled','attempt.superseded','attempt.imported') AND `+intents+`)`,
		append(args, args...)...).Scan(&plans, &attempts)
	if err != nil {
		return fmt.Errorf("checking imports in flight: %w", err)
	}
	if plans+attempts > 0 {
		return fmt.Errorf("%w: a download or import of this title is still in progress; move it once that has finished", ErrConflict)
	}
	return nil
}

func (s *Service) checkMove(items []planned, target string) error {
	var need int64
	for _, p := range items {
		if p.Conflict != "" {
			return fmt.Errorf("%w: %s: %s", ErrConflict, p.OldPath, p.Conflict)
		}
		if !s.ops.SameDevice(p.OldPath, filepath.Dir(p.NewPath)) {
			need += p.size
		}
	}
	if free := s.ops.FreeSpace(target); need > 0 && free > 0 && free < need {
		return fmt.Errorf("%w: moving needs %d bytes but %s has %d free", ErrConflict, need, target, free)
	}
	return nil
}

func (s *Service) insert(ctx context.Context, kind, mediaType string, titleID int64, target string, items []planned) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("creating job: %w", err)
	}
	defer tx.Rollback()
	if id, err := inFlight(ctx, tx, kind, mediaType, titleID, target); err != nil || id > 0 {
		return id, err
	}
	if kind == KindMove {
		if err := repoint(ctx, tx, mediaType, titleID, target); err != nil {
			return 0, err
		}
	}
	pending := 0
	for _, p := range items {
		if p.Conflict == "" {
			pending++
		}
	}
	state := "pending"
	if pending == 0 {
		state = "done"
		if len(items) > 0 {
			state = "failed"
		}
	}
	now := s.stamp()
	res, err := tx.ExecContext(ctx, `INSERT INTO rename_jobs (kind, media_type, title_id, target_root, state, error, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?)`,
		kind, mediaType, titleID, target, state, jobError(state, len(items), len(items)), now, now)
	if err != nil {
		return 0, fmt.Errorf("creating job: %w", err)
	}
	id, _ := res.LastInsertId()
	for _, p := range items {
		itemState, msg := "pending", ""
		if p.Conflict != "" {
			itemState, msg = "failed", p.Conflict
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO rename_job_items (job_id, imported_file_id, old_path, new_path, state, error, updated_at) VALUES (?,?,?,?,?,?,?)`,
			id, p.ImportedFileID, p.OldPath, p.NewPath, itemState, msg, now); err != nil {
			return 0, fmt.Errorf("creating job item: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("creating job: %w", err)
	}
	return id, nil
}

func jobError(state string, failed, total int) string {
	if state != "failed" {
		return ""
	}
	return fmt.Sprintf("%d of %d files were not renamed; see the items for the reasons", failed, total)
}

// repoint makes the title and all its intents use root, so new imports land there.
func repoint(ctx context.Context, tx *sql.Tx, mediaType string, titleID int64, root string) error {
	if mediaType == MediaMovie {
		if _, err := tx.ExecContext(ctx, `UPDATE fulfillment_intents SET root_folder_path = ? WHERE id = (SELECT fulfillment_intent_id FROM movies WHERE id = ?)`, root, titleID); err != nil {
			return fmt.Errorf("updating intent root: %w", err)
		}
		_, err := tx.ExecContext(ctx, `UPDATE movies SET root_folder_path = ? WHERE id = ?`, root, titleID)
		return wrap(err, "updating movie root")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE fulfillment_intents SET root_folder_path = ?
		WHERE id = (SELECT fulfillment_intent_id FROM shows WHERE id = ?)
		   OR (media_type IN ('show','episode') AND (external_key = 'tmdb:' || (SELECT tmdb_id FROM shows WHERE id = ?)
		        OR external_key LIKE 'tmdb:' || (SELECT tmdb_id FROM shows WHERE id = ?) || ':%'))`, root, titleID, titleID, titleID); err != nil {
		return fmt.Errorf("updating intent roots: %w", err)
	}
	_, err := tx.ExecContext(ctx, `UPDATE shows SET root_folder_path = ? WHERE id = ?`, root, titleID)
	return wrap(err, "updating show root")
}

func wrap(err error, what string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

const jobColumns = `j.id, j.kind, j.media_type, j.title_id, j.target_root, j.state, j.error, j.created_at, j.updated_at,
	(SELECT COUNT(*) FROM rename_job_items WHERE job_id = j.id),
	(SELECT COUNT(*) FROM rename_job_items WHERE job_id = j.id AND state = 'done'),
	(SELECT COUNT(*) FROM rename_job_items WHERE job_id = j.id AND state = 'failed')`

func scanJob(row interface{ Scan(...any) error }) (Job, error) {
	var j Job
	err := row.Scan(&j.ID, &j.Kind, &j.MediaType, &j.TitleID, &j.TargetRoot, &j.State, &j.Error, &j.CreatedAt, &j.UpdatedAt, &j.Total, &j.Done, &j.Failed)
	return j, err
}

// Job returns one job with its items.
func (s *Service) Job(ctx context.Context, id int64) (*Job, error) {
	j, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM rename_jobs j WHERE j.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: job %d", ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("reading job: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, imported_file_id, old_path, new_path, state, error FROM rename_job_items WHERE job_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, fmt.Errorf("reading job items: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var it Item
		var msg string
		if err := rows.Scan(&it.ID, &it.ImportedFileID, &it.OldPath, &it.NewPath, &it.State, &msg); err != nil {
			return nil, fmt.Errorf("reading job item: %w", err)
		}
		if it.State == "done" {
			it.Note = msg
		} else {
			it.Error = msg
		}
		j.Items = append(j.Items, it)
	}
	return &j, rows.Err()
}

// ActiveJobs lists the pending and running jobs, without items.
func (s *Service) ActiveJobs(ctx context.Context) ([]Job, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+jobColumns+` FROM rename_jobs j WHERE j.state IN ('pending','running') ORDER BY j.id`)
	if err != nil {
		return nil, fmt.Errorf("listing jobs: %w", err)
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("reading job: %w", err)
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Service) knownRoots(ctx context.Context) []string {
	rows, err := s.db.QueryContext(ctx, `SELECT path FROM root_folders`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var roots []string
	for rows.Next() {
		var p string
		if rows.Scan(&p) == nil {
			roots = append(roots, filepath.Clean(p))
		}
	}
	sort.Strings(roots)
	return roots
}

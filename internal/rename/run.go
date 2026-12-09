package rename

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Start resumes unfinished jobs, then runs new ones as they are created,
// until ctx is cancelled. It returns at once; the work runs in the background.
func (s *Service) Start(ctx context.Context) {
	go func() {
		for {
			_ = s.Resume(ctx) // failures are stored on the items; a cancelled run restarts on the next start
			select {
			case <-ctx.Done():
				return
			case <-s.wake:
			}
		}
	}()
}

// Resume runs every pending or running job to completion, one at a time. It
// returns early only when ctx is cancelled, leaving the rest durable.
func (s *Service) Resume(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM rename_jobs WHERE state IN ('pending','running') ORDER BY id`)
	if err != nil {
		return fmt.Errorf("listing jobs: %w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("reading job: %w", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if err := s.runJob(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) runJob(ctx context.Context, id int64) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE rename_jobs SET state='running', updated_at=? WHERE id=? AND state IN ('pending','running')`, s.stamp(), id); err != nil {
		return fmt.Errorf("starting job %d: %w", id, err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, imported_file_id, old_path, new_path FROM rename_job_items WHERE job_id = ? AND state = 'pending' ORDER BY id`, id)
	if err != nil {
		return fmt.Errorf("reading job %d: %w", id, err)
	}
	var items []Item
	for rows.Next() {
		var it Item
		if err := rows.Scan(&it.ID, &it.ImportedFileID, &it.OldPath, &it.NewPath); err != nil {
			rows.Close()
			return fmt.Errorf("reading job %d: %w", id, err)
		}
		items = append(items, it)
	}
	rows.Close()
	for _, it := range items {
		if err := s.runItem(ctx, it); err != nil {
			return err
		}
	}
	return s.finish(ctx, id)
}

func (s *Service) finish(ctx context.Context, id int64) error {
	j, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM rename_jobs j WHERE j.id = ?`, id))
	if err != nil {
		return fmt.Errorf("finishing job %d: %w", id, err)
	}
	state := "done"
	if j.Failed > 0 {
		state = "failed"
	}
	_, err = s.db.ExecContext(ctx, `UPDATE rename_jobs SET state=?, error=?, updated_at=? WHERE id=?`, state, jobError(state, j.Failed, j.Total), s.stamp(), id)
	return wrap(err, "finishing job")
}

func (s *Service) setItem(ctx context.Context, id int64, state, msg string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE rename_job_items SET state=?, error=?, updated_at=? WHERE id=?`, state, msg, s.stamp(), id)
	return wrap(err, "updating job item")
}

// runItem returns an error only when the run must stop (cancellation or an
// unwritable database); a file that cannot be renamed fails its own item.
func (s *Service) runItem(ctx context.Context, it Item) error {
	var path string
	var removed sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT path, removed_at FROM fulfillment_imported_media_files WHERE id = ?`, it.ImportedFileID).Scan(&path, &removed)
	switch {
	case errors.Is(err, sql.ErrNoRows) || (err == nil && removed.Valid):
		return s.setItem(ctx, it.ID, "skipped", "the file is no longer in the library")
	case err != nil:
		return fmt.Errorf("reading library file %d: %w", it.ImportedFileID, err)
	case path == it.NewPath:
		return s.setItem(ctx, it.ID, "done", "")
	case path != it.OldPath:
		return s.setItem(ctx, it.ID, "skipped", "the library path changed after this job was created")
	}
	note, err := s.moveFiles(ctx, it)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return s.setItem(ctx, it.ID, "failed", err.Error())
	}
	if err := s.commitItem(ctx, it, note); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return s.setItem(ctx, it.ID, "failed", fmt.Sprintf("files moved but the database update failed: %v", err))
	}
	pruneEmptyDirs(filepath.Dir(it.OldPath), s.knownRoots(ctx))
	return nil
}

func (s *Service) moveFiles(ctx context.Context, it Item) (note string, err error) {
	subs := s.sidecars(ctx, it.OldPath, it.NewPath)
	preview := []planned{{PreviewItem: PreviewItem{OldPath: it.OldPath, NewPath: it.NewPath, Subtitles: subs}}}
	markConflicts(ctx, preview)
	// Only a clash is refused up front: a missing main file is the recovery case.
	if c := preview[0].Conflict; c != "" && c != "the library file is missing on disk" {
		return "", fmt.Errorf("%w: %s", ErrConflict, c)
	}
	copied, err := s.transfer(ctx, it.OldPath, it.NewPath)
	if err != nil {
		return "", err
	}
	for _, sub := range subs {
		c, err := s.transfer(ctx, sub.Old, sub.New)
		if err != nil {
			return "", fmt.Errorf("moving %s: %w", sub.Old, err)
		}
		copied = copied || c
	}
	if copied {
		note = "copied to another filesystem; the library file is no longer a hardlink of the download"
	}
	return note, nil
}

// rewriteSidecarRows points the subtitle rows of the old main file's sidecars
// at their new names. Rows are chosen by sidecar shape like the files are, so
// another title's subtitles that merely share the name prefix stay put.
func rewriteSidecarRows(ctx context.Context, tx *sql.Tx, oldMain, newMain string) error {
	oldBase, newBase := trimExt(oldMain), trimExt(newMain)
	dir, base := filepath.Dir(oldMain), filepath.Base(oldBase)
	entries, _ := os.ReadDir(dir) // other videos that may share the prefix; none when the folder is gone
	others := videoBases(entries, filepath.Base(oldMain))
	moved := func(p string) (string, bool) {
		if filepath.Dir(p) != dir || !isSidecar(base, filepath.Base(p), others) {
			return "", false
		}
		return newBase + strings.TrimPrefix(p, oldBase), true
	}
	// SQLite's substr counts characters, not bytes.
	prefix := oldBase + "."
	n := utf8.RuneCountInString(prefix)
	type row struct {
		id            int64
		path, staged  string
		isPublication bool
	}
	var found []row
	for _, q := range []struct {
		publication bool
		query       string
	}{
		{false, `SELECT id, path, '' FROM subtitle_files WHERE substr(path, 1, ?) = ?`},
		{true, `SELECT id, final_path, staged_path FROM subtitle_publications WHERE substr(final_path, 1, ?) = ?`},
	} {
		rows, err := tx.QueryContext(ctx, q.query, n, prefix)
		if err != nil {
			return fmt.Errorf("reading subtitle rows: %w", err)
		}
		for rows.Next() {
			r := row{isPublication: q.publication}
			if err := rows.Scan(&r.id, &r.path, &r.staged); err != nil {
				rows.Close()
				return fmt.Errorf("reading subtitle row: %w", err)
			}
			found = append(found, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("reading subtitle rows: %w", err)
		}
	}
	for _, r := range found {
		newPath, ok := moved(r.path)
		if !ok {
			continue
		}
		var err error
		if r.isPublication {
			staged := r.staged
			if strings.HasPrefix(staged, r.path) {
				staged = newPath + strings.TrimPrefix(staged, r.path)
			}
			_, err = tx.ExecContext(ctx, `UPDATE subtitle_publications SET final_path = ?, staged_path = ? WHERE id = ?`, newPath, staged, r.id)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE subtitle_files SET path = ? WHERE id = ?`, newPath, r.id)
		}
		if err != nil {
			return fmt.Errorf("updating subtitle row: %w", err)
		}
	}
	return nil
}

func (s *Service) commitItem(ctx context.Context, it Item, note string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE fulfillment_imported_media_files SET path = ? WHERE id = ? AND path = ?`, it.NewPath, it.ImportedFileID, it.OldPath)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("library file %d changed while it was being renamed", it.ImportedFileID)
	}
	if err := rewriteSidecarRows(ctx, tx, it.OldPath, it.NewPath); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE rename_job_items SET state='done', error=?, updated_at=? WHERE id=?`, note, s.stamp(), it.ID); err != nil {
		return err
	}
	return tx.Commit()
}

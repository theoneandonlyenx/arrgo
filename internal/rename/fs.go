package rename

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/theoneandonlyenx/arrgo/internal/rootfolders"
)

// Ops are the filesystem decisions tests replace.
type Ops struct {
	// SameDevice reports whether a hardlink from src into dstDir can work.
	SameDevice func(src, dstDir string) bool
	// Copy writes a new file at dst (which must not exist) with src's content.
	Copy func(ctx context.Context, src, dst string) error
	// FreeSpace returns the free bytes on the filesystem holding path, 0 when unknown.
	FreeSpace func(path string) int64
}

func defaultOps() Ops {
	return Ops{
		SameDevice: sameDevice,
		Copy:       copyFile,
		FreeSpace:  func(p string) int64 { free, _ := rootfolders.DiskSpace(p); return free },
	}
}

const partialSuffix = ".arrgo-move.partial"

func device(path string) (uint64, bool) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return uint64(st.Dev), ok
}

// sameDevice compares src with the nearest existing ancestor of dstDir.
func sameDevice(src, dstDir string) bool {
	for {
		if _, err := os.Lstat(dstDir); err == nil {
			break
		}
		parent := filepath.Dir(dstDir)
		if parent == dstDir {
			return false
		}
		dstDir = parent
	}
	a, okA := device(src)
	b, okB := device(dstDir)
	return okA && okB && a == b
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func copyFile(ctx context.Context, src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, ctxReader{ctx, in}); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chtimes(dst, info.ModTime(), info.ModTime())
}

func missing(err error) bool { return errors.Is(err, fs.ErrNotExist) }

// transfer moves one file without ever overwriting: link then unlink on one
// filesystem (the inode, and so any hardlink to the download, survives), a
// verified copy across filesystems. It is safe to call again after a crash at
// any point. copied reports that the inode changed.
func (s *Service) transfer(ctx context.Context, oldPath, newPath string) (copied bool, err error) {
	if oldPath == newPath {
		return false, nil
	}
	oi, oerr := os.Lstat(oldPath)
	ni, nerr := os.Lstat(newPath)
	if oerr != nil && !missing(oerr) {
		return false, fmt.Errorf("checking %s: %w", oldPath, oerr)
	}
	if nerr != nil && !missing(nerr) {
		return false, fmt.Errorf("checking %s: %w", newPath, nerr)
	}
	switch {
	case oerr != nil && nerr != nil:
		return false, fmt.Errorf("%w: neither %s nor %s exists", ErrMissing, oldPath, newPath)
	case oerr != nil:
		return false, nil
	case nerr == nil:
		if !os.SameFile(oi, ni) {
			// A verified copy renamed into place before a crash removed the source.
			same, err := sameContent(ctx, oldPath, newPath)
			if err != nil {
				return false, fmt.Errorf("comparing %s with %s: %w", oldPath, newPath, err)
			}
			if !same {
				return false, fmt.Errorf("%w: %s already exists and is a different file", ErrConflict, newPath)
			}
			return true, removeIfPresent(oldPath)
		}
		if filepath.Dir(oldPath) == filepath.Dir(newPath) && strings.EqualFold(filepath.Base(oldPath), filepath.Base(newPath)) {
			// A case-only change: on a case-insensitive filesystem both names are
			// one directory entry, so removing the old name would delete the file.
			if err := os.Rename(oldPath, newPath); err != nil {
				return false, fmt.Errorf("renaming %s: %w", oldPath, err)
			}
			if hasEntry(filepath.Dir(oldPath), filepath.Base(oldPath)) {
				return false, removeIfPresent(oldPath)
			}
			return false, nil
		}
		return false, removeIfPresent(oldPath)
	}
	if err := os.MkdirAll(filepath.Dir(newPath), 0o755); err != nil {
		return false, fmt.Errorf("creating folder for %s: %w", newPath, err)
	}
	if s.ops.SameDevice(oldPath, filepath.Dir(newPath)) {
		err := os.Link(oldPath, newPath)
		if err == nil {
			return false, removeIfPresent(oldPath)
		}
		if !errors.Is(err, syscall.EXDEV) {
			return false, fmt.Errorf("linking %s: %w", newPath, err)
		}
	}
	if err := s.copyAcross(ctx, oldPath, newPath, oi.Size()); err != nil {
		return false, err
	}
	return true, removeIfPresent(oldPath)
}

func (s *Service) copyAcross(ctx context.Context, oldPath, newPath string, size int64) error {
	partial := newPath + partialSuffix
	_ = os.Remove(partial) // ours, left by an interrupted copy
	if err := s.ops.Copy(ctx, oldPath, partial); err != nil {
		_ = os.Remove(partial)
		return fmt.Errorf("copying to %s: %w", newPath, err)
	}
	if same, err := sameContent(ctx, oldPath, partial); err != nil || !same {
		_ = os.Remove(partial)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("copy of %s does not match the original (want %d bytes)", oldPath, size)
	}
	// Rename would replace a file that appeared meanwhile.
	if _, err := os.Lstat(newPath); err == nil {
		_ = os.Remove(partial)
		return fmt.Errorf("%w: %s appeared during the copy", ErrConflict, newPath)
	}
	if err := os.Rename(partial, newPath); err != nil {
		_ = os.Remove(partial)
		return fmt.Errorf("moving copy into place at %s: %w", newPath, err)
	}
	return nil
}

// sameContent reports whether the regular files a and b hold the same bytes.
// The source of a move is only ever removed once this holds for its new path.
func sameContent(ctx context.Context, a, b string) (bool, error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer fb.Close()
	ia, err := fa.Stat()
	if err != nil {
		return false, err
	}
	ib, err := fb.Stat()
	if err != nil {
		return false, err
	}
	if !ia.Mode().IsRegular() || !ib.Mode().IsRegular() || ia.Size() != ib.Size() {
		return false, nil
	}
	bufA, bufB := make([]byte, 1<<20), make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		na, errA := io.ReadFull(fa, bufA)
		nb, errB := io.ReadFull(fb, bufB)
		if !bytes.Equal(bufA[:na], bufB[:nb]) {
			return false, nil
		}
		endA := errors.Is(errA, io.EOF) || errors.Is(errA, io.ErrUnexpectedEOF)
		endB := errors.Is(errB, io.EOF) || errors.Is(errB, io.ErrUnexpectedEOF)
		switch {
		case errA != nil && !endA:
			return false, errA
		case errB != nil && !endB:
			return false, errB
		case endA || endB:
			return endA && endB, nil
		}
	}
}

// hasEntry reports whether dir lists name exactly, which Lstat cannot tell on a
// case-insensitive filesystem.
func hasEntry(dir, name string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() == name {
			return true
		}
	}
	return false
}

func removeIfPresent(path string) error {
	if err := os.Remove(path); err != nil && !missing(err) {
		return fmt.Errorf("removing %s: %w", path, err)
	}
	return nil
}

// containingRoot returns the deepest of roots that path lies inside, or "".
func containingRoot(path string, roots []string) string {
	var root string
	for _, r := range roots {
		if strings.HasPrefix(path, r+string(filepath.Separator)) && len(r) > len(root) {
			root = r
		}
	}
	return root
}

// pruneEmptyDirs removes dir and its parents while they are empty, stopping
// before the root that contains them. os.Remove refuses a non-empty folder.
func pruneEmptyDirs(dir string, roots []string) {
	root := containingRoot(dir, roots)
	if root == "" {
		return
	}
	for dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

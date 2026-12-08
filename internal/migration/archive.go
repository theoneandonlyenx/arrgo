package migration

import (
	"archive/zip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	_ "github.com/mattn/go-sqlite3"
)

const (
	MaxArchiveBytes             int64 = 512 << 20 // 512 MiB
	MaxArchiveEntries                 = 256
	MaxUncompressedTotalBytes   int64 = 1 << 30 // 1 GiB
	MaxUncompressedEntryBytes   int64 = 1 << 30 // 1 GiB
	ZipBombMinUncompressedBytes int64 = 10 << 20
	ZipBombMaxRatio             int64 = 100

	ArchiveTempPrefix = ".arrgo-migrate-"
	sqliteMagicHeader = "SQLite format 3\x00"
)

var (
	ErrArchiveTooLarge         = errors.New("archive exceeds maximum size")
	ErrArchiveTooManyEntries   = errors.New("archive exceeds maximum entry count")
	ErrArchiveZipBomb          = errors.New("archive rejected by zip-bomb guard")
	ErrArchiveUnsafePath       = errors.New("archive contains unsafe entry path")
	ErrArchiveUnsupportedEntry = errors.New("archive contains unsupported entry type")
	ErrInvalidSQLite           = errors.New("invalid SQLite database")
)

// ArchiveLimits controls extraction ceilings. DefaultArchiveLimits returns the
// production security bounds.
type ArchiveLimits struct {
	MaxArchiveBytes             int64
	MaxEntries                  int
	MaxUncompressedTotalBytes   int64
	MaxUncompressedEntryBytes   int64
	ZipBombMinUncompressedBytes int64
	ZipBombMaxRatio             int64
}

// DefaultArchiveLimits returns the standard security bounds for backup archives.
func DefaultArchiveLimits() ArchiveLimits {
	return ArchiveLimits{
		MaxArchiveBytes:             MaxArchiveBytes,
		MaxEntries:                  MaxArchiveEntries,
		MaxUncompressedTotalBytes:   MaxUncompressedTotalBytes,
		MaxUncompressedEntryBytes:   MaxUncompressedEntryBytes,
		ZipBombMinUncompressedBytes: ZipBombMinUncompressedBytes,
		ZipBombMaxRatio:             ZipBombMaxRatio,
	}
}

// ExtractedArchive holds the temporary directory containing allowlisted files
// extracted from a validated backup zip. Callers must call Cleanup when done.
type ExtractedArchive struct {
	Dir     string
	Files   []string
	Skipped []string
}

// Cleanup removes the temporary extraction directory and all its contents.
func (a *ExtractedArchive) Cleanup() error {
	if a == nil || a.Dir == "" {
		return nil
	}
	return os.RemoveAll(a.Dir)
}

// ExtractSafeArchive reads a zip archive from r into a private (0700) temporary
// directory under parentDir, enforcing size, entry count, zip-bomb ratio, path
// containment, file mode, and filename allowlist guards.
func ExtractSafeArchive(parentDir string, r io.Reader) (*ExtractedArchive, error) {
	return ExtractSafeArchiveWithLimits(parentDir, r, DefaultArchiveLimits())
}

// ExtractSafeArchiveWithLimits behaves like ExtractSafeArchive with explicit limits.
func ExtractSafeArchiveWithLimits(parentDir string, r io.Reader, limits ArchiveLimits) (*ExtractedArchive, error) {
	if r == nil {
		return nil, fmt.Errorf("extracting archive: nil reader")
	}
	defaults := DefaultArchiveLimits()
	if limits.MaxArchiveBytes <= 0 {
		limits.MaxArchiveBytes = defaults.MaxArchiveBytes
	}
	if limits.MaxEntries <= 0 {
		limits.MaxEntries = defaults.MaxEntries
	}
	if limits.MaxUncompressedTotalBytes <= 0 {
		limits.MaxUncompressedTotalBytes = defaults.MaxUncompressedTotalBytes
	}
	if limits.MaxUncompressedEntryBytes <= 0 {
		limits.MaxUncompressedEntryBytes = defaults.MaxUncompressedEntryBytes
	}
	if limits.ZipBombMinUncompressedBytes <= 0 {
		limits.ZipBombMinUncompressedBytes = defaults.ZipBombMinUncompressedBytes
	}
	if limits.ZipBombMaxRatio <= 0 {
		limits.ZipBombMaxRatio = defaults.ZipBombMaxRatio
	}

	if parentDir == "" {
		parentDir = os.TempDir()
	}
	if err := os.MkdirAll(parentDir, 0o700); err != nil {
		return nil, fmt.Errorf("preparing archive parent dir: %w", err)
	}
	extractDir, err := os.MkdirTemp(parentDir, ArchiveTempPrefix+"*")
	if err != nil {
		return nil, fmt.Errorf("creating archive temp dir: %w", err)
	}
	if err := os.Chmod(extractDir, 0o700); err != nil {
		_ = os.RemoveAll(extractDir)
		return nil, fmt.Errorf("setting archive temp dir permissions: %w", err)
	}

	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			_ = os.RemoveAll(extractDir)
		}
	}()

	zipFile, err := os.CreateTemp(extractDir, ".upload-*.zip")
	if err != nil {
		return nil, fmt.Errorf("creating temporary zip file: %w", err)
	}
	zipPath := zipFile.Name()
	defer os.Remove(zipPath)

	written, copyErr := io.Copy(zipFile, io.LimitReader(r, limits.MaxArchiveBytes+1))
	closeErr := zipFile.Close()
	if copyErr != nil {
		return nil, fmt.Errorf("buffering archive upload: %w", copyErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("closing temporary zip file: %w", closeErr)
	}
	if written > limits.MaxArchiveBytes {
		return nil, fmt.Errorf("%w: exceeds %d bytes", ErrArchiveTooLarge, limits.MaxArchiveBytes)
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, fmt.Errorf("opening zip archive: %w", err)
	}
	defer zr.Close()

	if len(zr.File) > limits.MaxEntries {
		return nil, fmt.Errorf("%w: %d entries (max %d)", ErrArchiveTooManyEntries, len(zr.File), limits.MaxEntries)
	}

	result := &ExtractedArchive{Dir: extractDir}
	var totalUncompressed int64

	for _, f := range zr.File {
		relSlash, err := validateZipEntryPath(f.Name)
		if err != nil {
			return nil, err
		}

		mode := f.Mode()
		if mode&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: symlink %q is not allowed", ErrArchiveUnsupportedEntry, f.Name)
		}
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			if mode&^fs.ModePerm != fs.ModeDir && mode != 0 {
				return nil, fmt.Errorf("%w: directory %q has non-directory mode %v", ErrArchiveUnsupportedEntry, f.Name, mode)
			}
			continue
		}
		if !mode.IsRegular() {
			return nil, fmt.Errorf("%w: entry %q is not a regular file (mode %v)", ErrArchiveUnsupportedEntry, f.Name, mode)
		}

		if err := checkZipHeaderLimits(f, limits); err != nil {
			return nil, err
		}

		if isExplicitlySkippedArchiveFile(relSlash) || !isAllowlistedArchiveFile(relSlash) {
			result.Skipped = append(result.Skipped, relSlash)
			continue
		}

		dest, err := containedDestPath(extractDir, relSlash)
		if err != nil {
			return nil, err
		}

		n, err := extractRegularEntry(f, dest, limits, totalUncompressed)
		if err != nil {
			return nil, err
		}
		totalUncompressed += n
		result.Files = append(result.Files, relSlash)
	}

	cleanupOnErr = false
	return result, nil
}

func validateZipEntryPath(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty entry name", ErrArchiveUnsafePath)
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("%w: NUL byte in entry %q", ErrArchiveUnsafePath, raw)
	}
	if strings.ContainsRune(raw, '\\') {
		return "", fmt.Errorf("%w: backslash in entry %q", ErrArchiveUnsafePath, raw)
	}
	if strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("%w: absolute path %q", ErrArchiveUnsafePath, raw)
	}
	if len(raw) >= 2 && isASCIIAlpha(raw[0]) && raw[1] == ':' {
		return "", fmt.Errorf("%w: drive letter in entry %q", ErrArchiveUnsafePath, raw)
	}

	trimmed := strings.TrimSuffix(raw, "/")
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty path %q", ErrArchiveUnsafePath, raw)
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: parent traversal in entry %q", ErrArchiveUnsafePath, raw)
		}
		if len(seg) >= 2 && isASCIIAlpha(seg[0]) && seg[1] == ':' {
			return "", fmt.Errorf("%w: drive letter segment in entry %q", ErrArchiveUnsafePath, raw)
		}
	}

	cleaned := path.Clean(trimmed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("%w: invalid normalized path %q", ErrArchiveUnsafePath, raw)
	}
	return cleaned, nil
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func containedDestPath(extractDir, relSlash string) (string, error) {
	dest := filepath.Join(extractDir, filepath.FromSlash(relSlash))
	rel, err := filepath.Rel(extractDir, dest)
	if err != nil {
		return "", fmt.Errorf("%w: checking containment for %q: %v", ErrArchiveUnsafePath, relSlash, err)
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: entry %q escapes extraction directory", ErrArchiveUnsafePath, relSlash)
	}
	return dest, nil
}

func checkZipHeaderLimits(f *zip.File, limits ArchiveLimits) error {
	uncompressed := f.UncompressedSize64
	if uncompressed > uint64(limits.MaxUncompressedEntryBytes) {
		return fmt.Errorf("%w: entry %q declares %d uncompressed bytes (max %d)", ErrArchiveZipBomb, f.Name, uncompressed, limits.MaxUncompressedEntryBytes)
	}
	if uncompressed > uint64(limits.ZipBombMinUncompressedBytes) {
		compressed := f.CompressedSize64
		if compressed == 0 || uncompressed > compressed*uint64(limits.ZipBombMaxRatio) {
			return fmt.Errorf("%w: entry %q compression ratio exceeds %d:1", ErrArchiveZipBomb, f.Name, limits.ZipBombMaxRatio)
		}
	}
	return nil
}

func extractRegularEntry(f *zip.File, dest string, limits ArchiveLimits, totalSoFar int64) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return 0, fmt.Errorf("creating parent directory for %q: %w", f.Name, err)
	}
	rc, err := f.Open()
	if err != nil {
		return 0, fmt.Errorf("opening zip entry %q: %w", f.Name, err)
	}
	defer rc.Close()

	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, fmt.Errorf("creating extracted file %q: %w", f.Name, err)
	}

	remainingTotal := limits.MaxUncompressedTotalBytes - totalSoFar
	if remainingTotal < 0 {
		_ = out.Close()
		return 0, fmt.Errorf("%w: total uncompressed size exceeds %d bytes", ErrArchiveZipBomb, limits.MaxUncompressedTotalBytes)
	}
	entryCap := min(limits.MaxUncompressedEntryBytes, remainingTotal)

	written, copyErr := io.Copy(out, io.LimitReader(rc, entryCap+1))
	closeErr := out.Close()
	if copyErr != nil {
		return 0, fmt.Errorf("extracting entry %q: %w", f.Name, copyErr)
	}
	if closeErr != nil {
		return 0, fmt.Errorf("closing extracted file %q: %w", f.Name, closeErr)
	}
	if written > limits.MaxUncompressedEntryBytes {
		return 0, fmt.Errorf("%w: entry %q exceeded %d uncompressed bytes", ErrArchiveZipBomb, f.Name, limits.MaxUncompressedEntryBytes)
	}
	if totalSoFar+written > limits.MaxUncompressedTotalBytes {
		return 0, fmt.Errorf("%w: total uncompressed size exceeded %d bytes", ErrArchiveZipBomb, limits.MaxUncompressedTotalBytes)
	}
	if written > limits.ZipBombMinUncompressedBytes {
		compressed := f.CompressedSize64
		if compressed == 0 || uint64(written) > compressed*uint64(limits.ZipBombMaxRatio) {
			return 0, fmt.Errorf("%w: entry %q actual compression ratio exceeds %d:1", ErrArchiveZipBomb, f.Name, limits.ZipBombMaxRatio)
		}
	}
	return written, nil
}

func isExplicitlySkippedArchiveFile(relSlash string) bool {
	base := strings.ToLower(path.Base(relSlash))
	if base == "config.xml" {
		return true
	}
	if strings.HasSuffix(base, "-wal") || strings.HasSuffix(base, "-shm") {
		return true
	}
	return false
}

func isAllowlistedArchiveFile(relSlash string) bool {
	base := strings.ToLower(path.Base(relSlash))
	switch base {
	case "config.yaml", "qbittorrent.conf", "categories.json":
		return true
	}
	ext := strings.ToLower(path.Ext(base))
	return ext == ".db" || ext == ".sqlite" || ext == ".sqlite3"
}

// CleanupStaleTempDirs removes any leftover .arrgo-migrate-* directories under
// parentDir after an unclean shutdown or crash.
func CleanupStaleTempDirs(parentDir string) error {
	if parentDir == "" {
		return nil
	}
	entries, err := os.ReadDir(parentDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("listing stale migration temp dirs: %w", err)
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ArchiveTempPrefix) {
			continue
		}
		target := filepath.Join(parentDir, entry.Name())
		if err := os.RemoveAll(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("removing stale migration temp dir %q: %w", target, err)
		}
	}
	return nil
}

// OpenReadOnlySQLite validates the SQLite file header and opens dbPath in
// immutable read-only mode with PRAGMA query_only = ON and PRAGMA quick_check.
func OpenReadOnlySQLite(ctx context.Context, dbPath string) (*sql.DB, error) {
	info, err := os.Lstat(dbPath)
	if err != nil {
		return nil, fmt.Errorf("%w: stat %q: %v", ErrInvalidSQLite, dbPath, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %q is not a regular file", ErrInvalidSQLite, dbPath)
	}

	f, err := os.Open(dbPath)
	if err != nil {
		return nil, fmt.Errorf("%w: opening %q: %v", ErrInvalidSQLite, dbPath, err)
	}
	header := make([]byte, len(sqliteMagicHeader))
	_, readErr := io.ReadFull(f, header)
	_ = f.Close()
	if readErr != nil || string(header) != sqliteMagicHeader {
		return nil, fmt.Errorf("%w: %q does not have a valid SQLite 3 header", ErrInvalidSQLite, filepath.Base(dbPath))
	}

	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, fmt.Errorf("resolving sqlite path: %w", err)
	}

	dsn := "file:" + (&url.URL{Path: absPath}).EscapedPath() + "?mode=ro&immutable=1&_query_only=1"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("opening read-only sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)

	if _, err := db.ExecContext(ctx, "PRAGMA query_only = ON;"); err != nil {
		_ = db.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: enforcing query_only: %v", ErrInvalidSQLite, err)
	}

	var check string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check;").Scan(&check); err != nil {
		_ = db.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: quick_check failed: %v", ErrInvalidSQLite, err)
	}
	if check != "ok" {
		_ = db.Close()
		return nil, fmt.Errorf("%w: quick_check returned %q", ErrInvalidSQLite, check)
	}

	return db, nil
}

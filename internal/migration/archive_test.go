package migration

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

type zipEntrySpec struct {
	name  string
	data  []byte
	mode  fs.FileMode
	store bool
}

func buildTestZip(t *testing.T, entries []zipEntrySpec) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		method := zip.Deflate
		if e.store {
			method = zip.Store
		}
		hdr := &zip.FileHeader{
			Name:   e.name,
			Method: method,
		}
		if e.mode != 0 {
			hdr.SetMode(e.mode)
		} else {
			hdr.SetMode(0o644)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("create zip header %q: %v", e.name, err)
		}
		if _, err := w.Write(e.data); err != nil {
			t.Fatalf("write zip entry %q: %v", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func createValidSQLiteFile(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT); INSERT INTO items(name) VALUES ('ok');`); err != nil {
		t.Fatalf("seed sqlite: %v", err)
	}
}

func TestExtractSafeArchiveAllowlistAndSkips(t *testing.T) {
	parent := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "radarr.db")
	createValidSQLiteFile(t, dbPath)
	dbBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite fixture: %v", err)
	}

	rawZip := buildTestZip(t, []zipEntrySpec{
		{name: "radarr.db", data: dbBytes},
		{name: "sub/bazarr.sqlite3", data: dbBytes},
		{name: "config.yaml", data: []byte("general:\n  port: 6767\n")},
		{name: "qBittorrent.conf", data: []byte("[Preferences]\nWebUI\\Port=8080\n")},
		{name: "categories.json", data: []byte(`{"movies":{"save_path":"/downloads/movies"}}`)},
		{name: "config.xml", data: []byte("<Config><ApiKey>SUPER_SECRET_KEY</ApiKey></Config>")},
		{name: "radarr.db-wal", data: []byte("wal-data")},
		{name: "radarr.db-shm", data: []byte("shm-data")},
		{name: "notes.txt", data: []byte("ignored")},
	})

	extracted, err := ExtractSafeArchive(parent, bytes.NewReader(rawZip))
	if err != nil {
		t.Fatalf("ExtractSafeArchive failed: %v", err)
	}
	defer extracted.Cleanup()

	info, err := os.Stat(extracted.Dir)
	if err != nil {
		t.Fatalf("stat extract dir: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Fatalf("extract dir perm = %o, want 0700", perm)
	}

	for _, want := range []string{"radarr.db", "sub/bazarr.sqlite3", "config.yaml", "qBittorrent.conf", "categories.json"} {
		if !slices.Contains(extracted.Files, want) {
			t.Errorf("expected extracted file %q in %v", want, extracted.Files)
		}
		if _, err := os.Stat(filepath.Join(extracted.Dir, filepath.FromSlash(want))); err != nil {
			t.Errorf("expected file on disk %q: %v", want, err)
		}
	}

	for _, skipped := range []string{"config.xml", "radarr.db-wal", "radarr.db-shm", "notes.txt"} {
		if !slices.Contains(extracted.Skipped, skipped) {
			t.Errorf("expected skipped file %q in %v", skipped, extracted.Skipped)
		}
		if _, err := os.Stat(filepath.Join(extracted.Dir, filepath.FromSlash(skipped))); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("skipped file %q must not exist on disk", skipped)
		}
	}

	// Ensure temporary zip upload file was removed.
	entries, err := os.ReadDir(extracted.Dir)
	if err != nil {
		t.Fatalf("readdir extractDir: %v", err)
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".zip" {
			t.Errorf("temporary zip %q was not cleaned up", e.Name())
		}
	}
}

func TestExtractSafeArchiveRejectsUnsafePaths(t *testing.T) {
	cases := []struct {
		name  string
		entry string
	}{
		{"parent traversal", "../evil.db"},
		{"nested parent traversal", "a/../../evil.db"},
		{"absolute path", "/etc/evil.db"},
		{"backslash traversal", `..\evil.db`},
		{"windows drive letter", "C:/evil.db"},
		{"windows drive relative", "C:evil.db"},
		{"nul byte", "evil\x00.db"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			rawZip := buildTestZip(t, []zipEntrySpec{
				{name: tc.entry, data: []byte("bad")},
			})
			extracted, err := ExtractSafeArchive(parent, bytes.NewReader(rawZip))
			if !errors.Is(err, ErrArchiveUnsafePath) {
				if extracted != nil {
					_ = extracted.Cleanup()
				}
				t.Fatalf("entry %q: err = %v, want ErrArchiveUnsafePath", tc.entry, err)
			}
			// Temp dir must be cleaned up on failure.
			remaining, _ := os.ReadDir(parent)
			if len(remaining) != 0 {
				t.Fatalf("temp dir leaked after rejection: %v", remaining)
			}
		})
	}
}

func TestExtractSafeArchiveRejectsSymlinkAndNonRegular(t *testing.T) {
	t.Run("symlink", func(t *testing.T) {
		parent := t.TempDir()
		rawZip := buildTestZip(t, []zipEntrySpec{
			{name: "link.db", data: []byte("/etc/passwd"), mode: fs.ModeSymlink | 0o777},
		})
		extracted, err := ExtractSafeArchive(parent, bytes.NewReader(rawZip))
		if !errors.Is(err, ErrArchiveUnsupportedEntry) {
			if extracted != nil {
				_ = extracted.Cleanup()
			}
			t.Fatalf("err = %v, want ErrArchiveUnsupportedEntry", err)
		}
	})

	t.Run("symlink even when config.xml", func(t *testing.T) {
		parent := t.TempDir()
		rawZip := buildTestZip(t, []zipEntrySpec{
			{name: "config.xml", data: []byte("/etc/passwd"), mode: fs.ModeSymlink | 0o777},
		})
		extracted, err := ExtractSafeArchive(parent, bytes.NewReader(rawZip))
		if !errors.Is(err, ErrArchiveUnsupportedEntry) {
			if extracted != nil {
				_ = extracted.Cleanup()
			}
			t.Fatalf("err = %v, want ErrArchiveUnsupportedEntry", err)
		}
	})

	t.Run("named pipe", func(t *testing.T) {
		parent := t.TempDir()
		rawZip := buildTestZip(t, []zipEntrySpec{
			{name: "fifo.db", data: nil, mode: fs.ModeNamedPipe | 0o600},
		})
		extracted, err := ExtractSafeArchive(parent, bytes.NewReader(rawZip))
		if !errors.Is(err, ErrArchiveUnsupportedEntry) {
			if extracted != nil {
				_ = extracted.Cleanup()
			}
			t.Fatalf("err = %v, want ErrArchiveUnsupportedEntry", err)
		}
	})
}

func TestExtractSafeArchiveZipBombAndLimits(t *testing.T) {
	t.Run("ratio zip bomb with default limits", func(t *testing.T) {
		parent := t.TempDir()
		// 12 MiB of zeros compresses to ~12 KiB (~1000:1 > 100:1 and > 10 MiB).
		bomb := bytes.Repeat([]byte{0}, 12<<20)
		rawZip := buildTestZip(t, []zipEntrySpec{
			{name: "bomb.db", data: bomb},
		})
		extracted, err := ExtractSafeArchive(parent, bytes.NewReader(rawZip))
		if !errors.Is(err, ErrArchiveZipBomb) {
			if extracted != nil {
				_ = extracted.Cleanup()
			}
			t.Fatalf("err = %v, want ErrArchiveZipBomb", err)
		}
	})

	t.Run("total uncompressed size limit", func(t *testing.T) {
		parent := t.TempDir()
		// Two 64 KiB stored entries exceed a 100 KiB total uncompressed cap.
		payload := bytes.Repeat([]byte("A"), 64<<10)
		rawZip := buildTestZip(t, []zipEntrySpec{
			{name: "a.db", data: payload, store: true},
			{name: "b.db", data: payload, store: true},
		})
		limits := DefaultArchiveLimits()
		limits.MaxUncompressedTotalBytes = 100 << 10
		extracted, err := ExtractSafeArchiveWithLimits(parent, bytes.NewReader(rawZip), limits)
		if !errors.Is(err, ErrArchiveZipBomb) {
			if extracted != nil {
				_ = extracted.Cleanup()
			}
			t.Fatalf("err = %v, want ErrArchiveZipBomb", err)
		}
	})

	t.Run("archive upload size limit", func(t *testing.T) {
		parent := t.TempDir()
		rawZip := buildTestZip(t, []zipEntrySpec{
			{name: "a.db", data: bytes.Repeat([]byte("X"), 4096), store: true},
		})
		limits := DefaultArchiveLimits()
		limits.MaxArchiveBytes = 1024
		extracted, err := ExtractSafeArchiveWithLimits(parent, bytes.NewReader(rawZip), limits)
		if !errors.Is(err, ErrArchiveTooLarge) {
			if extracted != nil {
				_ = extracted.Cleanup()
			}
			t.Fatalf("err = %v, want ErrArchiveTooLarge", err)
		}
	})

	t.Run("exceeds 256 entries", func(t *testing.T) {
		parent := t.TempDir()
		entries := make([]zipEntrySpec, MaxArchiveEntries+1)
		for i := range entries {
			entries[i] = zipEntrySpec{name: fmt.Sprintf("f%03d.txt", i), data: []byte("x")}
		}
		rawZip := buildTestZip(t, entries)
		extracted, err := ExtractSafeArchive(parent, bytes.NewReader(rawZip))
		if !errors.Is(err, ErrArchiveTooManyEntries) {
			if extracted != nil {
				_ = extracted.Cleanup()
			}
			t.Fatalf("err = %v, want ErrArchiveTooManyEntries", err)
		}
	})
}

func TestCleanupStaleTempDirs(t *testing.T) {
	parent := t.TempDir()
	stale1 := filepath.Join(parent, ArchiveTempPrefix+"111")
	stale2 := filepath.Join(parent, ArchiveTempPrefix+"222")
	keep := filepath.Join(parent, "unrelated-dir")
	for _, d := range []string{stale1, stale2, keep} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %q: %v", d, err)
		}
	}

	if err := CleanupStaleTempDirs(parent); err != nil {
		t.Fatalf("CleanupStaleTempDirs: %v", err)
	}
	for _, d := range []string{stale1, stale2} {
		if _, err := os.Stat(d); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("expected stale dir %q removed", d)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("unrelated dir %q should remain: %v", keep, err)
	}
}

func TestOpenReadOnlySQLite(t *testing.T) {
	ctx := context.Background()

	t.Run("valid database is readable and strictly read-only", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "radarr.db")
		createValidSQLiteFile(t, dbPath)

		db, err := OpenReadOnlySQLite(ctx, dbPath)
		if err != nil {
			t.Fatalf("OpenReadOnlySQLite: %v", err)
		}
		defer db.Close()

		var name string
		if err := db.QueryRowContext(ctx, "SELECT name FROM items LIMIT 1").Scan(&name); err != nil {
			t.Fatalf("select: %v", err)
		}
		if name != "ok" {
			t.Fatalf("name = %q, want ok", name)
		}

		// Writes must fail because query_only=ON & mode=ro.
		if _, err := db.ExecContext(ctx, "INSERT INTO items(name) VALUES ('mutated')"); err == nil {
			t.Fatalf("expected write to fail on read-only sqlite connection")
		}
	})

	t.Run("non-sqlite file rejected", func(t *testing.T) {
		badPath := filepath.Join(t.TempDir(), "not-a-db.db")
		if err := os.WriteFile(badPath, []byte("not a sqlite file at all"), 0o600); err != nil {
			t.Fatal(err)
		}
		db, err := OpenReadOnlySQLite(ctx, badPath)
		if !errors.Is(err, ErrInvalidSQLite) {
			if db != nil {
				_ = db.Close()
			}
			t.Fatalf("err = %v, want ErrInvalidSQLite", err)
		}
	})

	t.Run("corrupt sqlite payload rejected by quick_check", func(t *testing.T) {
		corruptPath := filepath.Join(t.TempDir(), "corrupt.db")
		createValidSQLiteFile(t, corruptPath)
		data, err := os.ReadFile(corruptPath)
		if err != nil {
			t.Fatal(err)
		}
		// Keep the 16-byte header intact, corrupt the rest of the database pages.
		for i := 100; i < len(data); i++ {
			data[i] = 0xFF
		}
		if err := os.WriteFile(corruptPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		db, err := OpenReadOnlySQLite(ctx, corruptPath)
		if !errors.Is(err, ErrInvalidSQLite) {
			if db != nil {
				_ = db.Close()
			}
			t.Fatalf("err = %v, want ErrInvalidSQLite", err)
		}
	})

	t.Run("symlink rejected", func(t *testing.T) {
		dir := t.TempDir()
		realPath := filepath.Join(dir, "real.db")
		createValidSQLiteFile(t, realPath)
		linkPath := filepath.Join(dir, "link.db")
		if err := os.Symlink(realPath, linkPath); err != nil {
			t.Fatal(err)
		}
		db, err := OpenReadOnlySQLite(ctx, linkPath)
		if !errors.Is(err, ErrInvalidSQLite) {
			if db != nil {
				_ = db.Close()
			}
			t.Fatalf("err = %v, want ErrInvalidSQLite", err)
		}
	})
}

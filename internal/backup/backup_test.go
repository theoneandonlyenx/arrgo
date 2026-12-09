package backup_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/backup"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
	"github.com/theoneandonlyenx/arrgo/internal/testkit"
)

type env struct {
	dbPath   string
	db       *database.DB
	settings *settings.Service
	clock    *testkit.FakeClock
	svc      *backup.Service
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "arrgo.db")
	db, err := database.New(config.DatabaseConfig{Path: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	e := &env{dbPath: dbPath, db: db, settings: settings.NewService(db.DB), clock: testkit.NewFakeClock(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))}
	e.restart(t)
	return e
}

// restart builds a fresh Service over the same directory, as a process restart would.
func (e *env) restart(t *testing.T) {
	t.Helper()
	svc, err := backup.New(e.db.DB, e.dbPath, e.settings, e.clock)
	if err != nil {
		t.Fatal(err)
	}
	e.svc = svc
}

func (e *env) names(t *testing.T) []string {
	t.Helper()
	list, err := e.svc.List()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, b := range list {
		names = append(names, b.Name)
	}
	return names
}

func (e *env) set(t *testing.T, key, value string) {
	t.Helper()
	if err := e.settings.Set(key, value); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCreateListOpenDelete(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	first, err := e.svc.Create(ctx, backup.KindManual)
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.svc.Create(ctx, backup.KindManual)
	if err != nil {
		t.Fatal(err)
	}
	if first.Name != "arrgo-manual-20261206-120000.db" || second.Name != "arrgo-manual-20261206-120000-2.db" {
		t.Fatalf("names = %s, %s", first.Name, second.Name)
	}
	if first.Size == 0 || !first.CreatedAt.Equal(e.clock.Now()) {
		t.Fatalf("first = %+v", first)
	}
	e.clock.Advance(time.Minute)
	third, err := e.svc.Create(ctx, backup.KindScheduled)
	if err != nil {
		t.Fatal(err)
	}
	for _, unrelated := range []string{"notes.txt", "arrgo-manual-x.db", "arrgo-other-20261206-120000.db"} {
		if err := os.WriteFile(filepath.Join(e.svc.Dir(), unrelated), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(e.names(t), ","); got != third.Name+","+second.Name+","+first.Name {
		t.Fatalf("list = %s", got)
	}

	f, err := e.svc.Open(first.Name)
	if err != nil {
		t.Fatal(err)
	}
	header := make([]byte, 16)
	_, err = io.ReadFull(f, header)
	f.Close()
	if err != nil || string(header) != "SQLite format 3\x00" {
		t.Fatalf("header = %q, %v", header, err)
	}

	if err := e.svc.Delete(first.Name); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Open(first.Name); !errors.Is(err, backup.ErrNotFound) {
		t.Fatalf("open deleted = %v", err)
	}
	if err := e.svc.Delete(first.Name); !errors.Is(err, backup.ErrNotFound) {
		t.Fatalf("delete twice = %v", err)
	}
	if len(e.names(t)) != 2 {
		t.Fatalf("list after delete = %v", e.names(t))
	}
}

func TestNamesAreStrictlyValidated(t *testing.T) {
	e := newEnv(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(e.dbPath), "arrgo-manual-20261206-120000.db"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "arrgo.db", "../arrgo.db", "../arrgo-manual-20261206-120000.db", "arrgo-manual-20261206-120000.db/..", ".tmp-1.db", "arrgo-manual-20261206-120000-0.db"} {
		if _, err := e.svc.Open(name); !errors.Is(err, backup.ErrInvalidName) {
			t.Errorf("Open(%q) = %v", name, err)
		}
		if err := e.svc.Delete(name); !errors.Is(err, backup.ErrInvalidName) {
			t.Errorf("Delete(%q) = %v", name, err)
		}
	}
	if _, err := os.Stat(e.dbPath); err != nil {
		t.Fatalf("live database touched: %v", err)
	}
	if err := os.Mkdir(filepath.Join(e.svc.Dir(), "arrgo-manual-20261206-130000.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Open("arrgo-manual-20261206-130000.db"); !errors.Is(err, backup.ErrNotFound) {
		t.Fatalf("directory opened: %v", err)
	}
}

func TestStaleTempFilesAreRemovedOnStartup(t *testing.T) {
	e := newEnv(t)
	stale := filepath.Join(e.svc.Dir(), ".tmp-123.db")
	if err := os.WriteFile(stale, []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.restart(t)
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale temp file kept: %v", err)
	}
	if names := e.names(t); len(names) != 0 {
		t.Fatalf("list = %v", names)
	}
}

func TestSettingsDefaultsAndValidation(t *testing.T) {
	e := newEnv(t)
	got, err := e.svc.Settings()
	if err != nil || got != (backup.Settings{IntervalHours: 24, RetentionDays: 14}) {
		t.Fatalf("defaults = %+v, %v", got, err)
	}
	for _, bad := range []backup.Settings{{IntervalHours: -1, RetentionDays: 14}, {IntervalHours: 721, RetentionDays: 14}, {IntervalHours: 24, RetentionDays: 0}, {IntervalHours: 24, RetentionDays: 3651}} {
		var invalid *backup.ValidationError
		if err := e.svc.SetSettings(bad); !errors.As(err, &invalid) {
			t.Errorf("SetSettings(%+v) = %v", bad, err)
		}
	}
	if err := e.svc.SetSettings(backup.Settings{IntervalHours: 0, RetentionDays: 3}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.Settings(); got != (backup.Settings{IntervalHours: 0, RetentionDays: 3}) {
		t.Fatalf("saved = %+v", got)
	}
	e.set(t, backup.KeyIntervalHours, "garbage")
	if got, _ := e.svc.Settings(); got.IntervalHours != 24 {
		t.Fatalf("garbage interval = %+v", got)
	}
}

func TestTickIsIdempotentAcrossRestarts(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tick := func() {
		t.Helper()
		if err := e.svc.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	tick()
	e.restart(t)
	tick()
	if names := e.names(t); len(names) != 1 || names[0] != "arrgo-scheduled-20261206-120000.db" {
		t.Fatalf("after first ticks = %v", names)
	}
	e.clock.Advance(23 * time.Hour)
	e.restart(t)
	tick()
	if names := e.names(t); len(names) != 1 {
		t.Fatalf("before interval = %v", names)
	}
	e.clock.Advance(time.Hour)
	tick()
	tick()
	if names := e.names(t); len(names) != 2 || names[0] != "arrgo-scheduled-20261207-120000.db" {
		t.Fatalf("after interval = %v", names)
	}
}

func TestTickDisabledTakesNoBackup(t *testing.T) {
	e := newEnv(t)
	e.set(t, backup.KeyIntervalHours, "0")
	if err := e.svc.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if names := e.names(t); len(names) != 0 {
		t.Fatalf("list = %v", names)
	}
}

func TestRetentionKeepsNewestScheduledAndNeverPrunesManual(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.set(t, backup.KeyRetentionDays, "1")
	manual, err := e.svc.Create(ctx, backup.KindManual)
	if err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Second)
	preRestore, err := e.svc.Create(ctx, backup.KindPreRestore)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	oldScheduled := "arrgo-scheduled-20261206-120001.db"

	// With scheduling off, the only scheduled backup survives however old it is.
	e.set(t, backup.KeyIntervalHours, "0")
	e.clock.Advance(10 * 24 * time.Hour)
	if err := e.svc.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(e.names(t), ","); !strings.Contains(got, oldScheduled) {
		t.Fatalf("newest scheduled pruned: %s", got)
	}

	e.set(t, backup.KeyIntervalHours, "24")
	if err := e.svc.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	want := "arrgo-scheduled-20261216-120001.db," + preRestore.Name + "," + manual.Name
	if got := strings.Join(e.names(t), ","); got != want {
		t.Fatalf("after prune = %s, want %s", got, want)
	}
}

// snapshot takes a manual backup and returns its path.
func snapshot(t *testing.T, e *env) string {
	t.Helper()
	b, err := e.svc.Create(context.Background(), backup.KindManual)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(e.svc.Dir(), b.Name)
}

// mutated copies a backup and runs sql on the copy.
func mutated(t *testing.T, src, stmt string) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "copy.db")
	if err := os.WriteFile(path, readFile(t, src), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(stmt); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return readFile(t, path)
}

func TestStageRestoreRejectsInvalidUploads(t *testing.T) {
	e := newEnv(t)
	good := snapshot(t, e)
	data := readFile(t, good)
	corrupt := append([]byte(nil), data...)
	for i := 100; i < len(corrupt); i += 7 {
		corrupt[i] ^= 0xA5
	}
	latest, err := backup.LatestMigration()
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string][]byte{
		"empty":       nil,
		"garbage":     []byte("definitely not a database"),
		"truncated":   data[:len(data)/2],
		"corrupt":     corrupt,
		"dirty":       mutated(t, good, "UPDATE schema_migrations SET dirty = 1"),
		"too new":     mutated(t, good, "UPDATE schema_migrations SET version = "+strconv.Itoa(latest+1)),
		"version 0":   mutated(t, good, "UPDATE schema_migrations SET version = 0"),
		"no versions": mutated(t, good, "DROP TABLE schema_migrations"),
		"no users":    mutated(t, good, "PRAGMA foreign_keys = OFF; DROP TABLE users"),
	}
	before := e.names(t)
	for name, upload := range cases {
		err := e.svc.StageRestore(context.Background(), bytes.NewReader(upload))
		var invalid *backup.ValidationError
		if !errors.As(err, &invalid) {
			t.Errorf("%s: err = %v, want ValidationError", name, err)
		}
	}
	if _, err := os.Stat(e.dbPath + ".restore"); !os.IsNotExist(err) {
		t.Fatalf("restore staged: %v", err)
	}
	entries, _ := os.ReadDir(e.svc.Dir())
	if len(entries) != len(before) {
		t.Fatalf("rejected uploads or pre-restore backups left behind: %d entries, want %d", len(entries), len(before))
	}
}

func marker(t *testing.T, db *sql.DB) string {
	t.Helper()
	var v string
	if err := db.QueryRow(`SELECT value FROM settings WHERE key = 'restore_marker'`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// The required round trip: backup, change data, stage the backup, apply it at
// "startup" with the old WAL still on disk, and reopen through database.New.
func TestBackupRestoreRoundTrip(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.set(t, "restore_marker", "before")
	saved := snapshot(t, e)
	e.set(t, "restore_marker", "after")
	e.clock.Advance(time.Minute)

	upload, err := os.Open(saved)
	if err != nil {
		t.Fatal(err)
	}
	err = e.svc.StageRestore(ctx, upload)
	upload.Close()
	if err != nil {
		t.Fatal(err)
	}
	list, _ := e.svc.List()
	if len(list) != 2 || list[0].Kind != backup.KindPreRestore {
		t.Fatalf("list = %+v", list)
	}
	preRestore := filepath.Join(e.svc.Dir(), list[0].Name)

	// Writes after staging live only in the WAL; keep a copy so it is still on
	// disk at "startup" as after an unclean stop.
	e.set(t, "restore_marker", "after-staging")
	wal := readFile(t, e.dbPath+"-wal")
	if len(wal) == 0 {
		t.Fatal("expected a non-empty WAL")
	}
	if err := e.db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.dbPath+"-wal", wal, 0o600); err != nil {
		t.Fatal(err)
	}

	applied, err := backup.ApplyPendingRestore(e.dbPath)
	if err != nil || !applied {
		t.Fatalf("apply = %v, %v", applied, err)
	}
	if _, err := os.Stat(e.dbPath + "-wal"); !os.IsNotExist(err) {
		t.Fatalf("old WAL kept: %v", err)
	}
	if applied, err := backup.ApplyPendingRestore(e.dbPath); err != nil || applied {
		t.Fatalf("second apply = %v, %v", applied, err)
	}

	db, err := database.New(config.DatabaseConfig{Path: e.dbPath})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := marker(t, db.DB); got != "before" {
		t.Fatalf("restored marker = %q", got)
	}
	var check string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&check); err != nil || check != "ok" {
		t.Fatalf("integrity = %q, %v", check, err)
	}

	pre, err := sql.Open("sqlite3", "file:"+preRestore+"?mode=ro&immutable=1")
	if err != nil {
		t.Fatal(err)
	}
	defer pre.Close()
	if got := marker(t, pre); got != "after" {
		t.Fatalf("pre-restore marker = %q", got)
	}
}

func TestApplyPendingRestoreResumesAfterCrash(t *testing.T) {
	e := newEnv(t)
	valid := readFile(t, snapshot(t, e))
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "arrgo.db")
	if applied, err := backup.ApplyPendingRestore(dbPath); err != nil || applied {
		t.Fatalf("nothing staged = %v, %v", applied, err)
	}
	// Crash after the WAL was removed but before the rename: only the staged
	// file and the old database remain.
	for path, data := range map[string]string{dbPath: "old", dbPath + ".restore": string(valid), dbPath + "-shm": "shm"} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if applied, err := backup.ApplyPendingRestore(dbPath); err != nil || !applied {
		t.Fatalf("apply = %v, %v", applied, err)
	}
	if got := string(readFile(t, dbPath)); got != string(valid) {
		t.Fatalf("db was not replaced by the staged file")
	}
	for _, leftover := range []string{dbPath + ".restore", dbPath + "-shm"} {
		if _, err := os.Stat(leftover); !os.IsNotExist(err) {
			t.Fatalf("%s kept: %v", leftover, err)
		}
	}
}

func TestApplyPendingRestoreFailedSwapKeepsTheLiveDatabaseAndWAL(t *testing.T) {
	e := newEnv(t)
	valid := readFile(t, snapshot(t, e))
	dbPath := filepath.Join(t.TempDir(), "arrgo.db")
	live := map[string]string{dbPath: "live", dbPath + "-wal": "live wal", dbPath + "-shm": "live shm"}
	for path, data := range live {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(dbPath+".restore", valid, 0o600); err != nil {
		t.Fatal(err)
	}
	restore := backup.SetRenameFile(func(string, string) error { return errors.New("disk error") })
	applied, err := backup.ApplyPendingRestore(dbPath)
	restore()
	if err == nil || applied {
		t.Fatalf("apply = %v, %v", applied, err)
	}
	for path, data := range live {
		if got, err := os.ReadFile(path); err != nil || string(got) != data {
			t.Fatalf("%s = %q, %v after a failed swap", path, got, err)
		}
	}
	// The next start retries and succeeds.
	if applied, err := backup.ApplyPendingRestore(dbPath); err != nil || !applied {
		t.Fatalf("retry = %v, %v", applied, err)
	}
	if got := string(readFile(t, dbPath)); got != string(valid) {
		t.Fatal("db was not replaced by the staged file")
	}
	for _, leftover := range []string{dbPath + "-wal", dbPath + "-shm", dbPath + ".replaced", dbPath + ".replaced-wal"} {
		if _, err := os.Stat(leftover); !os.IsNotExist(err) {
			t.Fatalf("%s kept: %v", leftover, err)
		}
	}
}

func TestApplyPendingRestoreCleansUpAfterACrashPastTheSwap(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "arrgo.db")
	for path, data := range map[string]string{dbPath: "restored", dbPath + ".replaced": "old", dbPath + ".replaced-wal": "old wal"} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if applied, err := backup.ApplyPendingRestore(dbPath); err != nil || applied {
		t.Fatalf("apply = %v, %v", applied, err)
	}
	if got := string(readFile(t, dbPath)); got != "restored" {
		t.Fatalf("db = %q", got)
	}
	for _, leftover := range []string{dbPath + ".replaced", dbPath + ".replaced-wal"} {
		if _, err := os.Stat(leftover); !os.IsNotExist(err) {
			t.Fatalf("%s kept: %v", leftover, err)
		}
	}
}

func TestApplyPendingRestoreRejectsBadStagedFile(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "arrgo.db")
	for path, data := range map[string]string{dbPath: "live", dbPath + ".restore": "garbage"} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if applied, err := backup.ApplyPendingRestore(dbPath); err != nil || applied {
		t.Fatalf("apply = %v, %v", applied, err)
	}
	if got := string(readFile(t, dbPath)); got != "live" {
		t.Fatalf("live db replaced by a bad file: %q", got)
	}
	if _, err := os.Stat(dbPath + ".restore.rejected"); err != nil {
		t.Fatalf("rejected file not kept: %v", err)
	}
}

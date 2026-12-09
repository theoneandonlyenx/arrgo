// Package backup snapshots the SQLite database into <db dir>/backups, prunes
// scheduled snapshots, and stages uploaded backups for restore at startup.
package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/database/migrations"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"

	_ "github.com/mattn/go-sqlite3"
)

type Kind string

const (
	KindScheduled  Kind = "scheduled"
	KindManual     Kind = "manual"
	KindPreRestore Kind = "pre-restore"
)

const (
	KeyIntervalHours = "backup_interval_hours"
	KeyRetentionDays = "backup_retention_days"

	DefaultIntervalHours = 24
	DefaultRetentionDays = 14
	MaxIntervalHours     = 24 * 30
	MaxRetentionDays     = 3650

	// MaxRestoreBytes caps an uploaded restore file.
	MaxRestoreBytes int64 = 4 << 30

	tempPrefix  = ".tmp-"
	uploadInfix = ".restore-upload-"
	timeLayout  = "20060102-150405"
)

var (
	ErrNotFound    = errors.New("backup not found")
	ErrInvalidName = errors.New("invalid backup name")

	namePattern = regexp.MustCompile(`^arrgo-(scheduled|manual|pre-restore)-(\d{8}-\d{6})(?:-([1-9]\d{0,3}))?\.db$`)
)

// ValidationError explains why a settings change or restore upload was refused.
type ValidationError struct{ Reason string }

func (e *ValidationError) Error() string { return e.Reason }

func invalid(format string, args ...any) error {
	return &ValidationError{Reason: fmt.Sprintf(format, args...)}
}

type Backup struct {
	Name      string    `json:"name"`
	Kind      Kind      `json:"kind"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"createdAt"`
	seq       int
}

type Settings struct {
	IntervalHours int `json:"intervalHours"`
	RetentionDays int `json:"retentionDays"`
}

// SettingsStore is the key/value settings table (settings.Service).
type SettingsStore interface {
	Get(key string) (string, error)
	Set(key, value string) error
}

type Service struct {
	db       *sql.DB
	dbPath   string
	dir      string
	settings SettingsStore
	clock    fulfillment.Clock
	mu       sync.Mutex
}

// New prepares the backups directory next to dbPath and removes temp files a
// crash left behind; the live database is db.
func New(db *sql.DB, dbPath string, settings SettingsStore, clock fulfillment.Clock) (*Service, error) {
	dir := filepath.Join(filepath.Dir(dbPath), "backups")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("creating backup directory: %w", err)
	}
	stale, err := filepath.Glob(filepath.Join(dir, tempPrefix+"*"))
	if err != nil {
		return nil, fmt.Errorf("listing stale backup temp files: %w", err)
	}
	uploads, err := filepath.Glob(dbPath + uploadInfix + "*")
	if err != nil {
		return nil, fmt.Errorf("listing stale restore uploads: %w", err)
	}
	for _, path := range append(stale, uploads...) {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("removing stale backup temp file: %w", err)
		}
	}
	return &Service{db: db, dbPath: dbPath, dir: dir, settings: settings, clock: clock}, nil
}

func (s *Service) Dir() string { return s.dir }

func (s *Service) Create(ctx context.Context, kind Kind) (Backup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.create(ctx, kind)
}

func (s *Service) create(ctx context.Context, kind Kind) (Backup, error) {
	if kind != KindScheduled && kind != KindManual && kind != KindPreRestore {
		return Backup{}, fmt.Errorf("unknown backup kind %q", kind)
	}
	tmp, err := s.tempPath()
	if err != nil {
		return Backup{}, err
	}
	defer os.Remove(tmp)
	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
		return Backup{}, fmt.Errorf("writing database snapshot: %w", err)
	}
	if err := syncFile(tmp); err != nil {
		return Backup{}, err
	}
	now := s.clock.Now().UTC().Truncate(time.Second)
	for seq := 0; seq < 1000; seq++ {
		name := fmt.Sprintf("arrgo-%s-%s.db", kind, now.Format(timeLayout))
		if seq > 0 {
			name = fmt.Sprintf("arrgo-%s-%s-%d.db", kind, now.Format(timeLayout), seq+1)
		}
		final := filepath.Join(s.dir, name)
		if _, err := os.Lstat(final); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return Backup{}, fmt.Errorf("checking backup name: %w", err)
		}
		if err := os.Rename(tmp, final); err != nil {
			return Backup{}, fmt.Errorf("finalising backup: %w", err)
		}
		return s.entry(name)
	}
	return Backup{}, errors.New("no free backup name")
}

// tempPath returns an empty file name in the backup dir; VACUUM INTO refuses
// to write into a non-empty file.
func (s *Service) tempPath() (string, error) {
	f, err := os.CreateTemp(s.dir, tempPrefix+"*.db")
	if err != nil {
		return "", fmt.Errorf("creating backup temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("closing backup temp file: %w", err)
	}
	return f.Name(), nil
}

func syncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("opening backup for sync: %w", err)
	}
	defer f.Close()
	if err := f.Sync(); err != nil {
		return fmt.Errorf("syncing backup: %w", err)
	}
	return nil
}

func parseName(name string) (Backup, bool) {
	m := namePattern.FindStringSubmatch(name)
	if m == nil {
		return Backup{}, false
	}
	created, err := time.Parse(timeLayout, m[2])
	if err != nil {
		return Backup{}, false
	}
	seq := 1
	if m[3] != "" {
		seq, _ = strconv.Atoi(m[3])
	}
	return Backup{Name: name, Kind: Kind(m[1]), CreatedAt: created.UTC(), seq: seq}, true
}

func (s *Service) entry(name string) (Backup, error) {
	b, ok := parseName(name)
	if !ok {
		return Backup{}, ErrInvalidName
	}
	info, err := os.Lstat(filepath.Join(s.dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return Backup{}, ErrNotFound
	}
	if err != nil {
		return Backup{}, fmt.Errorf("reading backup: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Backup{}, ErrNotFound
	}
	b.Size = info.Size()
	return b, nil
}

// List returns the backups in the directory, newest first.
func (s *Service) List() ([]Backup, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("listing backups: %w", err)
	}
	backups := []Backup{}
	for _, e := range entries {
		if _, ok := parseName(e.Name()); !ok {
			continue
		}
		b, err := s.entry(e.Name())
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		backups = append(backups, b)
	}
	sort.Slice(backups, func(i, j int) bool {
		if !backups[i].CreatedAt.Equal(backups[j].CreatedAt) {
			return backups[i].CreatedAt.After(backups[j].CreatedAt)
		}
		if backups[i].seq != backups[j].seq {
			return backups[i].seq > backups[j].seq
		}
		return backups[i].Name > backups[j].Name
	})
	return backups, nil
}

// Open returns the backup file for download; the caller closes it.
func (s *Service) Open(name string) (*os.File, error) {
	if _, err := s.entry(name); err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(s.dir, name))
	if err != nil {
		return nil, fmt.Errorf("opening backup: %w", err)
	}
	return f, nil
}

func (s *Service) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.entry(name); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(s.dir, name)); err != nil {
		return fmt.Errorf("deleting backup: %w", err)
	}
	return nil
}

func (s *Service) Settings() (Settings, error) {
	interval, err := s.intSetting(KeyIntervalHours, DefaultIntervalHours, 0, MaxIntervalHours)
	if err != nil {
		return Settings{}, err
	}
	retention, err := s.intSetting(KeyRetentionDays, DefaultRetentionDays, 1, MaxRetentionDays)
	if err != nil {
		return Settings{}, err
	}
	return Settings{IntervalHours: interval, RetentionDays: retention}, nil
}

// intSetting falls back to def for a missing or out-of-range stored value.
func (s *Service) intSetting(key string, def, lo, hi int) (int, error) {
	raw, err := s.settings.Get(key)
	if err != nil {
		return 0, fmt.Errorf("reading %s: %w", key, err)
	}
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v < lo || v > hi {
		return def, nil
	}
	return v, nil
}

func (s *Service) SetSettings(in Settings) error {
	if in.IntervalHours < 0 || in.IntervalHours > MaxIntervalHours {
		return invalid("intervalHours must be between 0 and %d", MaxIntervalHours)
	}
	if in.RetentionDays < 1 || in.RetentionDays > MaxRetentionDays {
		return invalid("retentionDays must be between 1 and %d", MaxRetentionDays)
	}
	if err := s.settings.Set(KeyIntervalHours, strconv.Itoa(in.IntervalHours)); err != nil {
		return fmt.Errorf("saving backup interval: %w", err)
	}
	if err := s.settings.Set(KeyRetentionDays, strconv.Itoa(in.RetentionDays)); err != nil {
		return fmt.Errorf("saving backup retention: %w", err)
	}
	return nil
}

// Tick takes a scheduled backup when the newest one on disk is older than the
// interval, then prunes scheduled backups past retention. All state is on
// disk, so a restart neither skips nor repeats a backup.
func (s *Service) Tick(ctx context.Context) error {
	set, err := s.Settings()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	scheduled, err := s.scheduled()
	if err != nil {
		return err
	}
	now := s.clock.Now()
	if set.IntervalHours > 0 && (len(scheduled) == 0 || now.Sub(scheduled[0].CreatedAt) < 0 || now.Sub(scheduled[0].CreatedAt) >= time.Duration(set.IntervalHours)*time.Hour) {
		if _, err := s.create(ctx, KindScheduled); err != nil {
			return err
		}
		if scheduled, err = s.scheduled(); err != nil {
			return err
		}
	}
	retention := time.Duration(set.RetentionDays) * 24 * time.Hour
	for _, b := range scheduled[min(1, len(scheduled)):] {
		if now.Sub(b.CreatedAt) > retention {
			if err := os.Remove(filepath.Join(s.dir, b.Name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("pruning backup %s: %w", b.Name, err)
			}
		}
	}
	return nil
}

func (s *Service) scheduled() ([]Backup, error) {
	all, err := s.List()
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, b := range all {
		if b.Kind == KindScheduled {
			out = append(out, b)
		}
	}
	return out, nil
}

// Run calls Tick at startup and then hourly until ctx is cancelled.
func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := s.Tick(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Scheduled backup failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// StageRestore validates an uploaded backup, snapshots the live database as a
// pre-restore backup, and stages the upload as <dbPath>.restore for
// ApplyPendingRestore at the next start. A refused upload is deleted and a
// *ValidationError returned.
func (s *Service) StageRestore(ctx context.Context, r io.Reader) error {
	// The upload lands beside the database, not in the backup dir, so the final
	// rename never crosses a filesystem; the lock is only held after the slow part.
	f, err := os.CreateTemp(filepath.Dir(s.dbPath), filepath.Base(s.dbPath)+uploadInfix+"*")
	if err != nil {
		return fmt.Errorf("creating restore upload file: %w", err)
	}
	tmp := f.Name()
	f.Close()
	defer os.Remove(tmp)
	if err := writeUpload(tmp, r); err != nil {
		return err
	}
	if err := validate(ctx, tmp); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.create(ctx, KindPreRestore); err != nil {
		return fmt.Errorf("taking pre-restore backup: %w", err)
	}
	if err := os.Rename(tmp, s.dbPath+".restore"); err != nil {
		return fmt.Errorf("staging restore: %w", err)
	}
	return nil
}

func writeUpload(path string, r io.Reader) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("opening restore upload: %w", err)
	}
	defer f.Close()
	n, err := io.Copy(f, io.LimitReader(r, MaxRestoreBytes+1))
	if err != nil {
		return fmt.Errorf("receiving restore upload: %w", err)
	}
	if n > MaxRestoreBytes {
		return invalid("file is larger than %d bytes", MaxRestoreBytes)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("syncing restore upload: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("closing restore upload: %w", err)
	}
	return nil
}

func validate(ctx context.Context, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("opening restore upload: %w", err)
	}
	header := make([]byte, 16)
	_, err = io.ReadFull(f, header)
	f.Close()
	if err != nil || string(header) != "SQLite format 3\x00" {
		return invalid("not a SQLite database")
	}

	// immutable=1 reads the file without creating -wal/-shm files or locks.
	db, err := sql.Open("sqlite3", "file:"+(&url.URL{Path: path}).EscapedPath()+"?mode=ro&immutable=1")
	if err != nil {
		return fmt.Errorf("opening restore upload: %w", err)
	}
	defer db.Close()

	var check string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&check); err != nil {
		return checkErr(ctx, "integrity check failed: %v", err)
	}
	if check != "ok" {
		return invalid("integrity check failed: %s", check)
	}
	var version int64
	var dirty bool
	if err := db.QueryRowContext(ctx, "SELECT version, dirty FROM schema_migrations LIMIT 1").Scan(&version, &dirty); err != nil {
		return checkErr(ctx, "not an ArrGo database (no schema version): %v", err)
	}
	if dirty {
		return invalid("schema version %d is dirty (an interrupted migration)", version)
	}
	latest, err := LatestMigration()
	if err != nil {
		return err
	}
	if version < 1 {
		return invalid("schema version %d is not valid", version)
	}
	if version > int64(latest) {
		return invalid("schema version %d is newer than this ArrGo supports (%d)", version, latest)
	}
	var tables int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table'
		AND name IN ('settings', 'movies', 'shows', 'users')`).Scan(&tables); err != nil {
		return checkErr(ctx, "reading tables: %v", err)
	}
	if tables != 4 {
		return invalid("not an ArrGo database (core tables missing)")
	}
	return nil
}

func checkErr(ctx context.Context, format string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return invalid(format, err)
}

// LatestMigration is the highest schema version embedded in this binary.
func LatestMigration() (int, error) {
	names, err := fs.Glob(migrations.FS, "*.up.sql")
	if err != nil {
		return 0, fmt.Errorf("listing migrations: %w", err)
	}
	latest := 0
	for _, name := range names {
		v, err := strconv.Atoi(strings.SplitN(name, "_", 2)[0])
		if err != nil {
			return 0, fmt.Errorf("parsing migration %s: %w", name, err)
		}
		latest = max(latest, v)
	}
	return latest, nil
}

// ApplyPendingRestore swaps a staged restore into place. It must run before
// the database is opened. Safe to re-run after a crash at any step.
func ApplyPendingRestore(dbPath string) (bool, error) {
	staged, aside := dbPath+".restore", dbPath+".replaced"
	if _, err := os.Stat(staged); errors.Is(err, fs.ErrNotExist) {
		return false, finishReplaced(dbPath, aside)
	} else if err != nil {
		return false, fmt.Errorf("checking staged restore: %w", err)
	}
	if err := validate(context.Background(), staged); err != nil {
		// A bad staged file must not brick startup or replace a good database.
		if rerr := os.Rename(staged, staged+".rejected"); rerr != nil {
			return false, fmt.Errorf("rejecting staged restore (%v): %w", err, rerr)
		}
		return false, nil
	}
	// The old WAL belongs to the replaced file and replaying it onto the
	// restored one would corrupt it, but it also holds the live database's
	// latest commits. So the live set moves aside together, and only once the
	// restored file is in place is it deleted; a failed swap puts it back.
	if err := moveDBSet(dbPath, aside); err != nil {
		if rerr := moveDBSet(aside, dbPath); rerr != nil {
			return false, fmt.Errorf("moving the live database aside: %w (putting it back failed too, it is at %s: %v)", err, aside, rerr)
		}
		return false, fmt.Errorf("moving the live database aside: %w", err)
	}
	if err := renameFile(staged, dbPath); err != nil {
		if rerr := moveDBSet(aside, dbPath); rerr != nil {
			return false, fmt.Errorf("applying staged restore: %w (putting the live database back failed, it is at %s: %v)", err, aside, rerr)
		}
		return false, fmt.Errorf("applying staged restore: %w", err)
	}
	return true, removeDBSet(aside)
}

// renameFile is os.Rename; tests replace it to make the swap fail.
var renameFile = os.Rename

var dbSetSuffixes = []string{"", "-wal", "-shm"}

// moveDBSet renames a database file with its -wal and -shm files, skipping
// the ones that do not exist.
func moveDBSet(from, to string) error {
	for _, suffix := range dbSetSuffixes {
		if err := os.Rename(from+suffix, to+suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("moving %s: %w", from+suffix, err)
		}
	}
	return nil
}

func removeDBSet(base string) error {
	for _, suffix := range dbSetSuffixes {
		if err := os.Remove(base + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("removing replaced database file %s: %w", base+suffix, err)
		}
	}
	return nil
}

// finishReplaced completes a swap a crash interrupted after the restored file
// was renamed in: the replaced set is deleted. Without a database in place the
// replaced one is put back instead, since it is then the only copy.
func finishReplaced(dbPath, aside string) error {
	if _, err := os.Stat(dbPath); errors.Is(err, fs.ErrNotExist) {
		if _, err := os.Stat(aside); err == nil {
			return moveDBSet(aside, dbPath)
		}
		return nil
	}
	return removeDBSet(aside)
}

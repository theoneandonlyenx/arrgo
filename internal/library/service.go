// Package library reconciles configured movie-library evidence. It never
// changes filesystem content or fabricates availability.
package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

type State string

const (
	StateImported  State = "imported"
	StateMatched   State = "matched"
	StateUnmatched State = "unmatched"
	StateAmbiguous State = "ambiguous"
	StateDuplicate State = "duplicate"
	StateMissing   State = "missing"
	StateMoved     State = "moved"
	StateRejected  State = "rejected"
)

type Observation struct {
	ID              int64     `json:"id"`
	ScanID          int64     `json:"scanId"`
	Path            string    `json:"path"`
	SizeBytes       int64     `json:"sizeBytes"`
	ModifiedAt      time.Time `json:"modifiedAt,omitempty"`
	State           State     `json:"state"`
	Reason          string    `json:"reason,omitempty"`
	IntentID        int64     `json:"intentId,omitempty"`
	ImportedMediaID int64     `json:"importedMediaId,omitempty"`
	ObservedAt      time.Time `json:"observedAt"`
	Adopted         bool      `json:"adopted"`
}

type Scan struct {
	ID         int64     `json:"id"`
	RootPath   string    `json:"rootPath"`
	State      string    `json:"state"`
	Reason     string    `json:"reason,omitempty"`
	StartedAt  time.Time `json:"startedAt"`
	FinishedAt time.Time `json:"finishedAt,omitempty"`
}

type Health struct {
	Latest       *Scan          `json:"latest,omitempty"`
	Counts       map[State]int  `json:"counts"`
	Review       []*Observation `json:"review"`
	NextActionAt time.Time      `json:"nextActionAt,omitempty"`
}

type Probe interface {
	Probe(context.Context, string) error
}

// MissingFileRecovery consumes persisted missing imported-file evidence. It
// owns any guarded fulfillment transition and durable follow-up scheduling.
type MissingFileRecovery interface {
	RecoverMissingImportedFile(context.Context, int64, int64) error
}

type Service struct {
	db         *database.DB
	root       string
	extensions map[string]bool
	clock      fulfillment.Clock
	interval   time.Duration
	probeOn    bool
	probe      Probe
	recovery   MissingFileRecovery
	scheduler  *fulfillment.Scheduler
	mu         sync.Mutex
	rootMu     sync.RWMutex
}

func New(db *database.DB, root string, extensions []string, interval time.Duration, probeEnabled bool, clock fulfillment.Clock) (*Service, error) {
	if db == nil || clock == nil || interval <= 0 {
		return nil, fmt.Errorf("library service requires database, clock, and positive interval")
	}
	exts := make(map[string]bool, len(extensions))
	for _, extension := range extensions {
		exts[strings.ToLower(extension)] = true
	}
	s := &Service{db: db, extensions: exts, clock: clock, interval: interval, probeOn: probeEnabled}
	if err := s.SetRoot(root); err != nil {
		return nil, err
	}
	return s, nil
}

// SetRoot changes the folder later scans read. An empty root makes scans fail
// as root_unavailable until one is set. Scans only judge files inside the
// current root, so a change never marks media under the old root missing.
func (s *Service) SetRoot(root string) error {
	resolved := ""
	if strings.TrimSpace(root) != "" {
		abs, err := filepath.Abs(root)
		if err != nil {
			return fmt.Errorf("resolve library root: %w", err)
		}
		resolved = filepath.Clean(abs)
	}
	s.rootMu.Lock()
	defer s.rootMu.Unlock()
	s.root = resolved
	return nil
}

func (s *Service) currentRoot() string {
	s.rootMu.RLock()
	defer s.rootMu.RUnlock()
	return s.root
}

func (s *Service) SetProbe(probe Probe) { s.probe = probe }

func (s *Service) SetMissingFileRecovery(recovery MissingFileRecovery) { s.recovery = recovery }

func (s *Service) Register(scheduler *fulfillment.Scheduler) error {
	if scheduler == nil {
		return fmt.Errorf("library register: scheduler is required")
	}
	s.scheduler = scheduler
	scheduler.RegisterRecurringHandler(fulfillment.WorkKindLibraryScan, func(ctx context.Context, _ *fulfillment.WorkItem) (time.Time, error) {
		_, err := s.Scan(ctx)
		return s.clock.Now().Add(s.interval), err
	})
	_, err := scheduler.EnqueueGlobal(fulfillment.WorkKindLibraryScan, nil, s.clock.Now(), 3)
	if errors.Is(err, fulfillment.ErrDuplicate) {
		return nil
	}
	return err
}

func (s *Service) Scan(ctx context.Context) (*Scan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	configuredRoot := s.currentRoot()
	scan := &Scan{RootPath: configuredRoot, State: "running", StartedAt: now}
	result, err := s.db.Exec(`INSERT INTO library_scans (root_path,state,reason,started_at) VALUES (?,?,?,?)`, scan.RootPath, scan.State, "", now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, fmt.Errorf("create library scan: %w", err)
	}
	scan.ID, _ = result.LastInsertId()
	if configuredRoot == "" {
		return s.finish(scan, "failed", "root_unavailable", fmt.Errorf("no movies folder is set"))
	}
	root, err := filepath.EvalSymlinks(configuredRoot)
	if err == nil {
		root, err = filepath.Abs(root)
	}
	if err != nil {
		return s.finish(scan, "failed", "root_unavailable", err)
	}
	files, err := s.collect(ctx, root)
	if err != nil {
		return s.finish(scan, "failed", "scan_failed", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return s.finish(scan, "failed", "root_unavailable", err)
	}
	degraded, err := s.record(ctx, scan, root, files, len(entries) == 0)
	if err != nil {
		return s.finish(scan, "failed", "persistence_failed", err)
	}
	if degraded != "" {
		return s.finish(scan, "degraded", degraded, nil)
	}
	return s.finish(scan, "completed", "", nil)
}

// massLossMinimum is how many known files must vanish in one scan, together
// with more than half of all known files under the root, before the scan is
// treated as an outage (an unmounted or half-synced share) instead of deletions.
const massLossMinimum = 5

// degradedReason judges whether the missing files of one scan are evidence of
// deletions or of a broken root. A bind mount that failed to mount is an empty
// directory, so an empty root with known files is never read as "all deleted".
func degradedReason(rootEmpty bool, known, vanished int) string {
	switch {
	case vanished == 0:
		return ""
	case rootEmpty:
		return "root_empty"
	case vanished >= massLossMinimum && vanished*2 > known:
		return "mass_missing"
	}
	return ""
}

// previouslyMissing returns the imported files the last completed scan of root
// already saw missing. A file is only handed to recovery once two consecutive
// completed scans agree, so one flaky listing never triggers a re-download.
func (s *Service) previouslyMissing(scanID int64, root string) (map[int64]bool, error) {
	out := map[int64]bool{}
	var prev int64
	err := s.db.QueryRow(`SELECT id FROM library_scans WHERE id < ? AND root_path = ? AND state = 'completed' ORDER BY id DESC LIMIT 1`, scanID, root).Scan(&prev)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read previous library scan: %w", err)
	}
	rows, err := s.db.Query(`SELECT imported_media_id FROM library_observations WHERE scan_id = ? AND state = ? AND imported_media_id IS NOT NULL`, prev, StateMissing)
	if err != nil {
		return nil, fmt.Errorf("read previous missing evidence: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

type fileFact struct {
	path     string
	size     int64
	modified time.Time
	probeErr string
}

func (s *Service) collect(ctx context.Context, root string) ([]fileFact, error) {
	var files []fileFact
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return nil
		}
		if !s.extensions[strings.ToLower(filepath.Ext(entry.Name()))] {
			return nil
		}
		realPath, err := filepath.EvalSymlinks(path)
		if err != nil || !contained(root, realPath) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if s.probeOn && s.probe != nil {
			if err := s.probe.Probe(ctx, realPath); err != nil {
				files = append(files, fileFact{path: realPath, size: info.Size(), modified: info.ModTime(), probeErr: err.Error()})
				return nil
			}
		} else if s.probeOn {
			files = append(files, fileFact{path: realPath, size: info.Size(), modified: info.ModTime(), probeErr: "media_probe_unavailable"})
			return nil
		}
		files = append(files, fileFact{path: realPath, size: info.Size(), modified: info.ModTime()})
		return nil
	})
	return files, err
}

func (s *Service) record(ctx context.Context, scan *Scan, root string, files []fileFact, rootEmpty bool) (string, error) {
	imported, err := fulfillment.NewRepository(s.db.DB).ListImportedMediaFiles()
	if err != nil {
		return "", err
	}
	movieRows, err := movies.NewRepository(s.db).List()
	if err != nil {
		return "", err
	}
	byPath := make(map[string]*fulfillment.ImportedMediaFile, len(imported))
	for _, item := range imported {
		if contained(root, item.Path) {
			byPath[filepath.Clean(item.Path)] = item
		}
	}
	present := map[string]fileFact{}
	for _, file := range files {
		present[filepath.Clean(file.path)] = file
	}
	type gone struct {
		item   *fulfillment.ImportedMediaFile
		state  State
		reason string
		path   string
	}
	var vanished []gone
	missing := 0
	for _, item := range imported {
		path := filepath.Clean(item.Path)
		if !contained(root, path) || present[path].path != "" {
			continue
		}
		state, reason := StateMissing, "imported_path_not_found"
		for _, candidate := range files {
			if candidate.probeErr == "" && candidate.size == item.SizeBytes && filepath.Base(candidate.path) == filepath.Base(path) {
				state, reason = StateMoved, "same_name_and_size_at_new_path"
				break
			}
		}
		if state == StateMissing {
			missing++
		}
		vanished = append(vanished, gone{item: item, state: state, reason: reason, path: path})
	}
	degraded := degradedReason(rootEmpty, len(byPath), missing)
	confirmed := map[int64]bool{}
	if degraded == "" && missing > 0 {
		if confirmed, err = s.previouslyMissing(scan.ID, scan.RootPath); err != nil {
			return "", err
		}
	}
	for _, g := range vanished {
		if degraded != "" && g.state == StateMissing {
			continue
		}
		if err := s.insertObservation(scan.ID, Observation{Path: g.path, SizeBytes: g.item.SizeBytes, State: g.state, Reason: g.reason, IntentID: g.item.IntentID, ImportedMediaID: g.item.ID, ObservedAt: s.clock.Now()}); err != nil {
			return "", err
		}
		if g.state == StateMissing && s.recovery != nil && confirmed[g.item.ID] {
			if err := s.recovery.RecoverMissingImportedFile(ctx, g.item.IntentID, g.item.ID); err != nil {
				return "", fmt.Errorf("recover missing imported file %d: %w", g.item.ID, err)
			}
		}
	}
	matched := map[int64]int{}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		observation := Observation{Path: file.path, SizeBytes: file.size, ModifiedAt: file.modified, State: StateUnmatched, Reason: "no_unique_movie_match", ObservedAt: s.clock.Now()}
		if file.probeErr != "" {
			observation.State, observation.Reason = StateRejected, "media_probe_failed"
			if file.probeErr == "media_probe_unavailable" {
				observation.Reason = file.probeErr
			}
		} else if item := byPath[filepath.Clean(file.path)]; item != nil {
			observation.State, observation.Reason, observation.IntentID, observation.ImportedMediaID = StateImported, "imported_provenance", item.IntentID, item.ID
		} else {
			matches := matchingMovies(movieRows, file.path)
			if len(matches) == 1 {
				observation.State, observation.Reason, observation.IntentID = StateMatched, "title_year_match", matches[0].FulfillmentIntentID
				matched[observation.IntentID]++
			} else if len(matches) > 1 {
				observation.State, observation.Reason = StateAmbiguous, "multiple_title_year_matches"
			}
		}
		if err := s.insertObservation(scan.ID, observation); err != nil {
			return "", err
		}
	}
	// A matched unimported file is review-only. Duplicate evidence is surfaced
	// without choosing or replacing a version.
	for intentID, count := range matched {
		if count > 1 {
			_, _ = s.db.Exec(`UPDATE library_observations SET state=?, reason=? WHERE scan_id=? AND intent_id=? AND state=?`, StateDuplicate, "multiple_matching_versions", scan.ID, intentID, StateMatched)
		}
	}
	return degraded, nil
}

func (s *Service) finish(scan *Scan, state, reason string, cause error) (*Scan, error) {
	scan.State, scan.Reason, scan.FinishedAt = state, reason, s.clock.Now()
	_, updateErr := s.db.Exec(`UPDATE library_scans SET state=?, reason=?, finished_at=? WHERE id=?`, state, reason, scan.FinishedAt.UTC().Format(time.RFC3339Nano), scan.ID)
	if cause != nil {
		return scan, cause
	}
	return scan, updateErr
}

func (s *Service) insertObservation(scanID int64, observation Observation) error {
	_, err := s.db.Exec(`INSERT INTO library_observations (scan_id,path,size_bytes,modified_at,state,reason,intent_id,imported_media_id,observed_at) VALUES (?,?,?,?,?,?,NULLIF(?,0),NULLIF(?,0),?)`, scanID, observation.Path, observation.SizeBytes, nullTime(observation.ModifiedAt), observation.State, observation.Reason, observation.IntentID, observation.ImportedMediaID, observation.ObservedAt.UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Service) Health() (*Health, error) {
	h := &Health{Counts: map[State]int{}, Review: []*Observation{}}
	row := s.db.QueryRow(`SELECT id,root_path,state,reason,started_at,finished_at FROM library_scans ORDER BY id DESC LIMIT 1`)
	latest, err := scanScan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return h, nil
	}
	if err != nil {
		return nil, err
	}
	h.Latest = latest
	rows, err := s.db.Query(`SELECT state, COUNT(*) FROM library_observations WHERE scan_id=? GROUP BY state`, latest.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var state State
		var count int
		if err := rows.Scan(&state, &count); err != nil {
			return nil, err
		}
		h.Counts[state] = count
	}
	h.Review, err = s.Observations(latest.ID)
	if err != nil {
		return nil, err
	}
	if s.scheduler != nil {
		items, err := s.scheduler.ListWorkItems()
		if err == nil {
			for _, item := range items {
				if item.Kind == fulfillment.WorkKindLibraryScan && (item.State == fulfillment.WorkPending || item.State == fulfillment.WorkClaimed) {
					h.NextActionAt = item.RunAt
					break
				}
			}
		}
	}
	return h, nil
}

func (s *Service) Observations(scanID int64) ([]*Observation, error) {
	rows, err := s.db.Query(`SELECT o.id,o.scan_id,o.path,o.size_bytes,o.modified_at,o.state,o.reason,COALESCE(o.intent_id,0),COALESCE(o.imported_media_id,0),o.observed_at,EXISTS(SELECT 1 FROM library_adoptions a WHERE a.observation_id=o.id) FROM library_observations o WHERE o.scan_id=? ORDER BY CASE o.state WHEN 'ambiguous' THEN 0 WHEN 'unmatched' THEN 1 WHEN 'duplicate' THEN 2 WHEN 'missing' THEN 3 WHEN 'moved' THEN 4 ELSE 5 END, o.path`, scanID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Observation
	for rows.Next() {
		observation, err := scanObservation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, observation)
	}
	return out, rows.Err()
}

func (s *Service) Adopt(observationID int64, key string) (*Observation, error) {
	if strings.TrimSpace(key) == "" {
		return nil, fmt.Errorf("adoption requires idempotency key")
	}
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	observation, err := scanObservation(tx.QueryRow(`SELECT o.id,o.scan_id,o.path,o.size_bytes,o.modified_at,o.state,o.reason,COALESCE(o.intent_id,0),COALESCE(o.imported_media_id,0),o.observed_at,EXISTS(SELECT 1 FROM library_adoptions a WHERE a.observation_id=o.id) FROM library_observations o WHERE o.id=?`, observationID))
	if err != nil {
		return nil, err
	}
	if observation.Adopted {
		return observation, nil
	}
	if observation.State != StateMatched || observation.IntentID == 0 {
		return nil, fmt.Errorf("only a uniquely matched observation can be adopted")
	}
	file, path, err := s.revalidateAdoptionFile(observation.Path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var title string
	var year int
	if err := tx.QueryRow(`SELECT title,year FROM movies WHERE fulfillment_intent_id=?`, observation.IntentID).Scan(&title, &year); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("matched movie metadata no longer exists")
		}
		return nil, err
	}
	if !moviePathMatches(title, year, path) {
		return nil, fmt.Errorf("observation no longer matches movie metadata")
	}
	if err := adoptionPathMatchesFile(observation.Path, file); err != nil {
		return nil, err
	}
	_, err = tx.Exec(`INSERT INTO library_adoptions (observation_id,intent_id,path,idempotency_key,adopted_at) VALUES (?,?,?,?,?)`, observation.ID, observation.IntentID, path, key, s.clock.Now().UTC().Format(time.RFC3339Nano))
	if err != nil && !isUnique(err) {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.observation(observationID)
}

func (s *Service) revalidateAdoptionFile(path string) (*os.File, string, error) {
	root, err := filepath.EvalSymlinks(s.currentRoot())
	if err != nil {
		return nil, "", fmt.Errorf("configured root is unavailable: %w", err)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, "", fmt.Errorf("observation path is unavailable: %w", err)
	}
	keep := false
	defer func() {
		if !keep {
			_ = file.Close()
		}
	}()
	path, err = filepath.EvalSymlinks(descriptorPath(file))
	if err != nil {
		return nil, "", fmt.Errorf("resolve open observation file: %w", err)
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, "", fmt.Errorf("observation path is not a regular file")
	}
	if !contained(root, path) || !s.extensions[strings.ToLower(filepath.Ext(path))] {
		return nil, "", fmt.Errorf("observation path is outside the configured supported library")
	}
	if s.probeOn {
		if s.probe == nil {
			return nil, "", fmt.Errorf("media probe is unavailable")
		}
		if err := s.probe.Probe(context.Background(), descriptorPath(file)); err != nil {
			return nil, "", fmt.Errorf("media probe rejected observation: %w", err)
		}
	}
	if err := adoptionPathMatchesFile(path, file); err != nil {
		return nil, "", err
	}
	keep = true
	return file, path, nil
}

func descriptorPath(file *os.File) string {
	return filepath.Join("/proc/self/fd", strconv.FormatUint(uint64(file.Fd()), 10))
}

func adoptionPathMatchesFile(path string, file *os.File) error {
	current, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("observation path is unavailable: %w", err)
	}
	opened, err := file.Stat()
	if err != nil || !os.SameFile(opened, current) {
		return fmt.Errorf("observation path changed during validation")
	}
	return nil
}

func (s *Service) observation(id int64) (*Observation, error) {
	return scanObservation(s.db.QueryRow(`SELECT o.id,o.scan_id,o.path,o.size_bytes,o.modified_at,o.state,o.reason,COALESCE(o.intent_id,0),COALESCE(o.imported_media_id,0),o.observed_at,EXISTS(SELECT 1 FROM library_adoptions a WHERE a.observation_id=o.id) FROM library_observations o WHERE o.id=?`, id))
}

func matchingMovies(rows []movies.Movie, path string) []movies.Movie {
	var matches []movies.Movie
	for _, movie := range rows {
		if movie.FulfillmentIntentID != 0 && moviePathMatches(movie.Title, movie.Year, path) {
			matches = append(matches, movie)
		}
	}
	return matches
}
func moviePathMatches(title string, year int, path string) bool {
	titleTokens := canonicalTokens(title)
	pathTokens := canonicalTokens(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	if len(titleTokens) == 0 || len(pathTokens) < len(titleTokens) {
		return false
	}
	if year == 0 {
		return sameTokens(pathTokens[:len(titleTokens)], titleTokens)
	}
	yearToken := fmt.Sprintf("%d", year)
	for i, token := range pathTokens {
		if token == yearToken {
			return sameTokens(pathTokens[:i], titleTokens)
		}
	}
	return false
}
func canonicalTokens(value string) []string {
	var tokens []string
	var b strings.Builder
	for _, r := range strings.ToLower(value) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			continue
		}
		if b.Len() != 0 {
			tokens = append(tokens, b.String())
			b.Reset()
		}
	}
	if b.Len() != 0 {
		tokens = append(tokens, b.String())
	}
	return tokens
}
func sameTokens(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
func contained(root, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
func nullTime(value time.Time) any {
	if value.IsZero() {
		return nil
	}
	return value.UTC().Format(time.RFC3339Nano)
}
func isUnique(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "unique constraint")
}

type scanner interface{ Scan(...any) error }

func scanScan(row scanner) (*Scan, error) {
	var scan Scan
	var started string
	var finished sql.NullString
	if err := row.Scan(&scan.ID, &scan.RootPath, &scan.State, &scan.Reason, &started, &finished); err != nil {
		return nil, err
	}
	var err error
	scan.StartedAt, err = time.Parse(time.RFC3339Nano, started)
	if err != nil {
		return nil, err
	}
	if finished.Valid {
		scan.FinishedAt, err = time.Parse(time.RFC3339Nano, finished.String)
		if err != nil {
			return nil, err
		}
	}
	return &scan, nil
}
func scanObservation(row scanner) (*Observation, error) {
	var o Observation
	var modified sql.NullString
	var observed string
	if err := row.Scan(&o.ID, &o.ScanID, &o.Path, &o.SizeBytes, &modified, &o.State, &o.Reason, &o.IntentID, &o.ImportedMediaID, &observed, &o.Adopted); err != nil {
		return nil, err
	}
	var err error
	if modified.Valid {
		o.ModifiedAt, err = time.Parse(time.RFC3339Nano, modified.String)
		if err != nil {
			return nil, err
		}
	}
	o.ObservedAt, err = time.Parse(time.RFC3339Nano, observed)
	if err != nil {
		return nil, err
	}
	return &o, nil
}

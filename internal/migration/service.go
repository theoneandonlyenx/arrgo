package migration

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/libraryimport"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

// Clock supplies the current time. fulfillment.Clock satisfies it.
type Clock interface {
	Now() time.Time
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

// DirectFileRegistrar registers media that already exists on disk without
// moving, copying, or scanning it. *libraryimport.Service implements it.
type DirectFileRegistrar interface {
	RegisterMovieFile(ctx context.Context, req libraryimport.DirectMovieFile) (libraryimport.RegisterOutcome, error)
	RegisterEpisodeFile(ctx context.Context, req libraryimport.DirectEpisodeFile) (libraryimport.RegisterOutcome, error)
}

// TVDBResolver resolves a TVDB ID to a TMDb show identity. *tmdb.Client
// satisfies it; tests can supply a deterministic fake.
type TVDBResolver interface {
	FindTVByTVDBID(id int) (*tmdb.TVShowResult, error)
}

// ServiceDeps wires the migration service to its persistence and domain peers.
type ServiceDeps struct {
	DB                  *sql.DB
	Repository          *Repository
	LibraryImport       DirectFileRegistrar
	Fulfillment         *fulfillment.Repository
	Indexers            *indexer.Service
	Movies              *movies.Service
	Shows               *shows.Service
	TMDb                TVDBResolver
	ReconnectDownloader func(ctx context.Context) error
	TempBaseDir         string
	Readers             map[SourceApp]SourceReader
	Clock               Clock
}

// Service is the public migration facade used by the HTTP layer and scheduler.
type Service struct {
	db          *sql.DB
	repo        *Repository
	registrar   DirectFileRegistrar
	fulfill     *fulfillment.Repository
	indexers    *indexer.Service
	movies      *movies.Service
	shows       *shows.Service
	tmdb        TVDBResolver
	reconnect   func(ctx context.Context) error
	tempBaseDir string
	readers     map[SourceApp]SourceReader
	clock       Clock
	// applyFailure is a test seam used to prove the whole Phase 2A transaction
	// rolls back after rows were written. Production leaves it nil.
	applyFailure func() error
}

// NewService builds the migration service and cleans up stale extraction dirs.
func NewService(deps ServiceDeps) *Service {
	clock := deps.Clock
	if clock == nil {
		clock = realClock{}
	}
	tempBase := strings.TrimSpace(deps.TempBaseDir)
	readers := deps.Readers
	if readers == nil {
		readers = defaultReaders()
	}
	repo := deps.Repository
	if repo == nil && deps.DB != nil {
		repo = NewRepository(deps.DB)
	}
	s := &Service{
		db:          deps.DB,
		repo:        repo,
		registrar:   deps.LibraryImport,
		fulfill:     deps.Fulfillment,
		indexers:    deps.Indexers,
		movies:      deps.Movies,
		shows:       deps.Shows,
		tmdb:        deps.TMDb,
		reconnect:   deps.ReconnectDownloader,
		tempBaseDir: tempBase,
		readers:     readers,
		clock:       clock,
	}
	_ = s.CleanupTempDirs()
	return s
}

func defaultReaders() map[SourceApp]SourceReader {
	client := &http.Client{Timeout: 60 * time.Second}
	return map[SourceApp]SourceReader{
		SourceRadarr:      NewRadarrReader(client),
		SourceSonarr:      NewSonarrReader(client),
		SourceProwlarr:    NewProwlarrReader(client),
		SourceBazarr:      NewBazarrReader(client),
		SourceQBittorrent: NewQBittorrentReader(client),
	}
}

func (s *Service) now() time.Time {
	if s.clock == nil {
		return time.Now().UTC()
	}
	return s.clock.Now().UTC()
}

// CleanupTempDirs removes stale "<tempBase>/.arrgo-migrate-*" extraction dirs.
func (s *Service) CleanupTempDirs() error {
	return CleanupStaleTempDirs(s.tempBaseDir)
}

// CaptureLiveSnapshot reads a live app once, verifies no submitted credential
// leaked into the payload, and stores a secret-free snapshot.
func (s *Service) CaptureLiveSnapshot(ctx context.Context, req LiveSourceRequest) (*Snapshot, error) {
	if !req.SourceApp.Valid() {
		return nil, fmt.Errorf("capture live snapshot: invalid source app %q", req.SourceApp)
	}
	reader := s.readers[req.SourceApp]
	if reader == nil {
		return nil, fmt.Errorf("capture live snapshot: source app %q is not configured", req.SourceApp)
	}
	payload, err := reader.ReadLive(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("capture %s live snapshot: %w", req.SourceApp, err)
	}
	if payload == nil {
		return nil, fmt.Errorf("capture %s live snapshot: reader returned no payload", req.SourceApp)
	}
	forbidden := []string{strings.TrimSpace(req.APIKey), strings.TrimSpace(req.Password)}
	if err := AssertNoSecrets(payload, forbidden...); err != nil {
		return nil, fmt.Errorf("capture %s live snapshot: %w", req.SourceApp, err)
	}

	label := credentialFreeLabel(req.URL)
	return s.repo.CreateSnapshot(ctx, &Snapshot{
		SourceApp:     req.SourceApp,
		SourceMode:    SourceModeAPI,
		SourceLabel:   label,
		SourceVersion: strings.TrimSpace(payload.SourceVersion),
		Payload:       payload,
		CreatedAt:     s.now(),
	})
}

// CaptureArchiveSnapshot safely extracts an uploaded backup zip and stores a
// secret-free snapshot. Nothing outside the temporary extraction dir is written.
func (s *Service) CaptureArchiveSnapshot(ctx context.Context, sourceApp SourceApp, filename string, r io.Reader, size int64) (*Snapshot, error) {
	if !sourceApp.Valid() {
		return nil, fmt.Errorf("capture archive snapshot: invalid source app %q", sourceApp)
	}
	if r == nil {
		return nil, fmt.Errorf("capture archive snapshot: archive reader is nil")
	}
	if size > MaxArchiveBytes {
		return nil, fmt.Errorf("capture archive snapshot: %w", ErrArchiveTooLarge)
	}
	reader := s.readers[sourceApp]
	if reader == nil {
		return nil, fmt.Errorf("capture archive snapshot: source app %q is not configured", sourceApp)
	}
	extracted, err := ExtractSafeArchive(s.tempBaseDir, r)
	if err != nil {
		return nil, fmt.Errorf("capture %s archive snapshot: %w", sourceApp, err)
	}
	defer func() { _ = extracted.Cleanup() }()

	payload, err := reader.ReadArchive(ctx, extracted.Dir)
	if err != nil {
		return nil, fmt.Errorf("capture %s archive snapshot: %w", sourceApp, err)
	}
	if payload == nil {
		return nil, fmt.Errorf("capture %s archive snapshot: reader returned no payload", sourceApp)
	}
	return s.repo.CreateSnapshot(ctx, &Snapshot{
		SourceApp:     sourceApp,
		SourceMode:    SourceModeArchive,
		SourceLabel:   filepath.Base(strings.TrimSpace(filename)),
		SourceVersion: strings.TrimSpace(payload.SourceVersion),
		Payload:       payload,
		CreatedAt:     s.now(),
	})
}

func credentialFreeLabel(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	cleaned, _ := StripURLCredentials(trimmed)
	u, err := url.Parse(cleaned)
	if err != nil || u.Host == "" {
		return cleaned
	}
	return u.Host
}

// ListSnapshots returns snapshot summaries newest-first.
func (s *Service) ListSnapshots(ctx context.Context) ([]Snapshot, error) {
	return s.repo.ListSnapshots(ctx)
}

// GetSnapshot loads one snapshot with its full payload.
func (s *Service) GetSnapshot(ctx context.Context, id int64) (*Snapshot, error) {
	return s.repo.GetSnapshot(ctx, id)
}

// DeleteSnapshot removes a stored snapshot without touching imported data.
func (s *Service) DeleteSnapshot(ctx context.Context, id int64) error {
	return s.repo.DeleteSnapshot(ctx, id)
}

// Preview merges selected snapshots and reports what apply would create,
// update, skip, or conflict with, including root folder reachability.
func (s *Service) Preview(ctx context.Context, snapshotIDs []int64, rootMappings []RootPathMapping) (*Preview, error) {
	snaps, err := s.repo.GetSnapshotsByIDs(ctx, snapshotIDs)
	if err != nil {
		return nil, err
	}
	if len(snaps) == 0 && len(snapshotIDs) > 0 {
		return nil, fmt.Errorf("preview: no matching snapshots: %w", ErrNotFound)
	}
	sel := &Selection{SnapshotIDs: snapshotIDs, RootMappings: rootMappings}
	plan := buildPlan(snaps, sel, true)
	out := &Preview{
		SnapshotIDs:          append([]int64(nil), snapshotIDs...),
		RootMappings:         rootMappings,
		Warnings:             append([]Warning(nil), plan.warnings...),
		OmittedItems:         append([]OmittedItem(nil), plan.omitted...),
		NeedsSecrets:         dedupeSecretHints(plan.needsSecrets),
		Indexers:             plan.indexers,
		SkippedIndexers:      plan.skippedIndexers,
		Notifications:        plan.notifications,
		SkippedNotifications: plan.skippedNotifs,
		SubtitleProviders:    mergeSubtitleProviders(snaps),
	}

	for _, rec := range plan.customFormats {
		status := PreviewStatusNew
		var id int64
		err := s.db.QueryRowContext(ctx, `SELECT id FROM custom_formats WHERE name = ?`, rec.record.Name).Scan(&id)
		if err == nil {
			status = PreviewStatusExisting
		} else if err != sql.ErrNoRows {
			return nil, fmt.Errorf("preview custom formats: %w", err)
		}
		out.CustomFormats = append(out.CustomFormats, PreviewItem{
			Key: strings.ToLower(rec.record.Name), Name: rec.record.Name, Status: status,
			Detail: fmt.Sprintf("%d specifications", len(rec.record.Specifications)),
		})
		if plan.conflictFormats[strings.ToLower(rec.record.Name)] {
			out.CustomFormats[len(out.CustomFormats)-1].Status = PreviewStatusConflict
		}
	}
	for _, rec := range plan.qualityProfiles {
		status := PreviewStatusNew
		var id int64
		err := s.db.QueryRowContext(ctx, `SELECT id FROM quality_profiles WHERE name = ?`, rec.record.Name).Scan(&id)
		if err == nil {
			status = PreviewStatusExisting
		} else if err != sql.ErrNoRows {
			return nil, fmt.Errorf("preview quality profiles: %w", err)
		}
		out.QualityProfiles = append(out.QualityProfiles, PreviewItem{
			Key: strings.ToLower(rec.record.Name), Name: rec.record.Name, Status: status,
			Detail: fmt.Sprintf("%d qualities, cutoff %d", len(rec.record.Items), rec.record.Cutoff),
		})
		if plan.conflictProfiles[strings.ToLower(rec.record.Name)] {
			out.QualityProfiles[len(out.QualityProfiles)-1].Status = PreviewStatusConflict
		}
	}
	for _, root := range plan.rootFolders {
		item := PreviewRootFolder{
			MediaType: root.mediaType, SourcePath: root.sourcePath, TargetPath: root.targetPath,
			Exists: root.exists, Status: PreviewStatusNew,
		}
		if !root.exists {
			item.Status = PreviewStatusSkipped
			item.Reason = "path does not exist on disk (not remapped or not mounted)"
		} else {
			var id int64
			err := s.db.QueryRowContext(ctx, `SELECT id FROM root_folders WHERE path = ?`, root.targetPath).Scan(&id)
			if err == nil {
				item.Status = PreviewStatusExisting
			} else if err != sql.ErrNoRows {
				return nil, fmt.Errorf("preview root folders: %w", err)
			}
		}
		out.RootFolders = append(out.RootFolders, item)
	}
	if plan.naming != nil {
		status := PreviewStatusNew
		var value string
		err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, "media_naming").Scan(&value)
		if err == nil {
			status = PreviewStatusUpdate
		} else if err != sql.ErrNoRows {
			return nil, fmt.Errorf("preview naming: %w", err)
		}
		out.Naming = PreviewNaming{Available: true, Config: &plan.naming.config, Warnings: plan.naming.warnings, Status: status}
	}
	for _, rec := range plan.exclusions {
		status := PreviewStatusNew
		var id int64
		err := s.db.QueryRowContext(ctx,
			`SELECT id FROM import_exclusions WHERE media_type = ? AND tmdb_id = ? AND tvdb_id = ?`,
			rec.MediaType, rec.TmdbID, rec.TvdbID).Scan(&id)
		if err == nil {
			status = PreviewStatusExisting
		} else if err != sql.ErrNoRows {
			return nil, fmt.Errorf("preview exclusions: %w", err)
		}
		out.Exclusions = append(out.Exclusions, PreviewItem{
			Key:  fmt.Sprintf("%s:%d:%d", rec.MediaType, rec.TmdbID, rec.TvdbID),
			Name: rec.Title, Status: status,
		})
	}
	for _, rec := range plan.blocklist {
		out.Blocklist = append(out.Blocklist, PreviewItem{
			Key: rec.CanonicalHash, Name: rec.SourceTitle, Status: PreviewStatusNew,
			Detail: fmt.Sprintf("%s %s", rec.MediaType, rec.Protocol),
		})
	}
	for _, rec := range plan.importLists {
		status := PreviewStatusNew
		if rec.Skipped {
			status = PreviewStatusSkipped
		} else {
			var id int64
			err := s.db.QueryRowContext(ctx,
				`SELECT id FROM import_lists WHERE name = ? AND kind = ? AND media_type = ?`,
				rec.Name, rec.Kind, rec.MediaType).Scan(&id)
			if err == nil {
				status = PreviewStatusExisting
			} else if err != sql.ErrNoRows {
				return nil, fmt.Errorf("preview import lists: %w", err)
			}
		}
		out.ImportLists = append(out.ImportLists, PreviewItem{
			Key: strings.ToLower(rec.Name), Name: rec.Name, Status: status,
			Reason: rec.SkipReason, NeedsSecrets: rec.NeedsSecrets,
		})
	}
	for _, rec := range plan.remoteMappings {
		status := PreviewStatusNew
		var id int64
		err := s.db.QueryRowContext(ctx,
			`SELECT id FROM remote_path_mappings WHERE host = ? AND remote_path = ?`,
			rec.Host, rec.RemotePath).Scan(&id)
		if err == nil {
			status = PreviewStatusExisting
		} else if err != sql.ErrNoRows {
			return nil, fmt.Errorf("preview remote path mappings: %w", err)
		}
		out.RemotePathMappings = append(out.RemotePathMappings, PreviewItem{
			Key: rec.Host + "|" + rec.RemotePath, Name: rec.Host + " " + rec.RemotePath,
			Detail: rec.LocalPath, Status: status,
		})
	}
	for _, rec := range plan.subtitleProfiles {
		status := PreviewStatusNew
		var id int64
		err := s.db.QueryRowContext(ctx, `SELECT id FROM subtitle_profiles WHERE name = ?`, rec.Name).Scan(&id)
		if err == nil {
			status = PreviewStatusExisting
		} else if err != sql.ErrNoRows {
			return nil, fmt.Errorf("preview subtitle profiles: %w", err)
		}
		out.SubtitleProfiles = append(out.SubtitleProfiles, PreviewItem{
			Key: strings.ToLower(rec.Name), Name: rec.Name, Status: status,
		})
	}
	hasClient, clientType, clientHost, err := s.existingDownloadClient(ctx)
	if err != nil {
		return nil, err
	}
	out.DownloadClients = PreviewDownloadClients{
		HasExistingClient:  hasClient,
		ExistingClientType: clientType,
		ExistingClientHost: clientHost,
		Candidates:         plan.downloadClients,
		Skipped:            plan.skippedClients,
	}
	for _, rec := range plan.movies {
		status := PreviewStatusNew
		var id int64
		err := s.db.QueryRowContext(ctx, `SELECT id FROM movies WHERE tmdb_id = ?`, rec.TmdbID).Scan(&id)
		if err == nil {
			status = PreviewStatusExisting
		} else if err != sql.ErrNoRows {
			return nil, fmt.Errorf("preview movies: %w", err)
		}
		out.Movies = append(out.Movies, PreviewItem{
			Key: fmt.Sprintf("tmdb:%d", rec.TmdbID), Name: fmt.Sprintf("%s (%d)", rec.Title, rec.Year),
			Status: status, Detail: rec.RootFolderPath,
		})
		if plan.conflictMovies[fmt.Sprintf("tmdb:%d", rec.TmdbID)] {
			out.Movies[len(out.Movies)-1].Status = PreviewStatusConflict
		}
	}
	for _, rec := range plan.shows {
		status := PreviewStatusNew
		detail := ""
		if rec.TmdbID > 0 {
			var id int64
			err := s.db.QueryRowContext(ctx, `SELECT id FROM shows WHERE tmdb_id = ?`, rec.TmdbID).Scan(&id)
			if err == nil {
				status = PreviewStatusExisting
			} else if err != sql.ErrNoRows {
				return nil, fmt.Errorf("preview shows: %w", err)
			}
		} else {
			detail = "TMDb ID will be resolved from TVDB during import"
		}
		out.Shows = append(out.Shows, PreviewItem{
			Key: showKey(rec.TmdbID, rec.TvdbID), Name: fmt.Sprintf("%s (%d)", rec.Title, rec.Year),
			Status: status, Detail: detail,
		})
		if plan.conflictShows[showKey(rec.TmdbID, rec.TvdbID)] {
			out.Shows[len(out.Shows)-1].Status = PreviewStatusConflict
		}
	}
	return out, nil
}

func mergeSubtitleProviders(snaps []Snapshot) []SubtitleProviderHint {
	seen := map[string]bool{}
	out := []SubtitleProviderHint{}
	for _, snap := range snaps {
		if snap.Payload == nil {
			continue
		}
		for _, hint := range snap.Payload.SubtitleProviderHints {
			key := hint.Kind + "|" + hint.Name
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, hint)
		}
	}
	return out
}

func (s *Service) existingDownloadClient(ctx context.Context) (bool, string, string, error) {
	var clientType, host string
	var enabled bool
	err := s.db.QueryRowContext(ctx,
		`SELECT client_type, host, enabled FROM qbittorrent_connection WHERE id = 1`).Scan(&clientType, &host, &enabled)
	if err == sql.ErrNoRows {
		return false, "", "", nil
	}
	if err != nil {
		return false, "", "", fmt.Errorf("preview download client: %w", err)
	}
	configured := strings.TrimSpace(host) != "" || enabled
	return configured, clientType, host, nil
}

// Apply starts one Phase 2 import. Phase 2A runs atomically; Phase 2B is
// enqueued as durable global work and processed by ProcessPendingBatchItems.
func (s *Service) Apply(ctx context.Context, sel Selection) (*Batch, error) {
	if s.db == nil || s.repo == nil {
		return nil, fmt.Errorf("apply migration: service is not configured")
	}
	if len(sel.SnapshotIDs) == 0 {
		return nil, fmt.Errorf("apply migration: at least one snapshot is required")
	}
	applying, err := s.repo.HasApplyingBatch(ctx)
	if err != nil {
		return nil, err
	}
	if applying {
		return nil, fmt.Errorf("apply migration: another migration batch is still applying")
	}
	snaps, err := s.repo.GetSnapshotsByIDs(ctx, sel.SnapshotIDs)
	if err != nil {
		return nil, err
	}
	if len(snaps) != len(uniqueInt64s(sel.SnapshotIDs)) {
		return nil, fmt.Errorf("apply migration: one or more snapshots no longer exist: %w", ErrNotFound)
	}
	plan := buildPlan(snaps, &sel, false)
	if err := s.validateConfigPlan(plan); err != nil {
		return nil, fmt.Errorf("apply migration: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("apply migration: begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Re-check inside BEGIN IMMEDIATE: the write lock serializes concurrent
	// Apply calls, so neither can pass the guard between check and insert.
	applying, err = s.repo.HasApplyingBatchTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	if applying {
		return nil, fmt.Errorf("apply migration: another migration batch is still applying")
	}

	batch, err := s.repo.CreateBatchTx(ctx, tx, &Batch{
		State:       BatchStatePending,
		SnapshotIDs: append([]int64(nil), sel.SnapshotIDs...),
		Selection:   sel,
		CreatedAt:   s.now(),
	})
	if err != nil {
		return nil, err
	}
	summary, err := s.applyConfigTx(ctx, tx, batch.ID, plan, sel)
	if err != nil {
		return nil, err
	}
	_ = summary
	if s.applyFailure != nil {
		if err := s.applyFailure(); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("apply migration: commit transaction: %w", err)
	}
	s.postCommit(ctx)
	return s.repo.GetBatch(ctx, batch.ID)
}

func (s *Service) postCommit(ctx context.Context) {
	if s.indexers != nil {
		_ = s.indexers.Reload(ctx)
	}
	if s.reconnect != nil {
		_ = s.reconnect(ctx)
	}
}

func uniqueInt64s(in []int64) []int64 {
	seen := map[int64]bool{}
	out := make([]int64, 0, len(in))
	for _, v := range in {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// ListBatches returns every migration batch newest-first.
func (s *Service) ListBatches(ctx context.Context) ([]Batch, error) {
	return s.repo.ListBatches(ctx)
}

// GetBatch loads one batch with its durable per-title items and undo readiness.
func (s *Service) GetBatch(ctx context.Context, id int64) (*Batch, error) {
	batch, err := s.repo.GetBatch(ctx, id)
	if err != nil {
		return nil, err
	}
	items, err := s.repo.ListBatchItems(ctx, id)
	if err != nil {
		return nil, err
	}
	batch.Items = items
	return batch, nil
}

// UndoBatch reverses untouched rows created by the batch; see undo.go.
func (s *Service) UndoBatch(ctx context.Context, id int64) (*UndoReport, error) {
	return s.undoBatch(ctx, id)
}

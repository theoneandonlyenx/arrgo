package migration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/libraryimport"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
)

type batchItemPayload struct {
	Kind                BatchItemKind `json:"kind"`
	Movie               *MovieRecord  `json:"movie,omitempty"`
	Show                *ShowRecord   `json:"show,omitempty"`
	QualityProfileID    int           `json:"qualityProfileId,omitempty"`
	SubtitleProfileName string        `json:"subtitleProfileName,omitempty"`
}

// ProcessPendingBatchItems runs Phase 2B for one batch, one durable title item
// at a time. It is restart-safe and idempotent: a crash after a title was
// imported but before its state was recorded simply replays the same matches.
func (s *Service) ProcessPendingBatchItems(ctx context.Context, batchID int64) error {
	batch, err := s.repo.GetBatch(ctx, batchID)
	if err != nil {
		return err
	}
	switch batch.State {
	case BatchStateUndone:
		return fmt.Errorf("process batch %d: batch is already undone", batchID)
	case BatchStateCompleted, BatchStateCompletedWithErrors, BatchStateFailed:
		return nil
	}

	snaps, err := s.repo.GetSnapshotsByIDs(ctx, batch.SnapshotIDs)
	if err != nil {
		return err
	}
	blocklist := collectBlocklist(snaps)

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		items, err := s.repo.ListPendingBatchItems(ctx, batchID, 1)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			break
		}
		item := items[0]
		state, reason, entityID, processErr := s.processBatchItem(ctx, batch, blocklist, item)
		if processErr != nil {
			state = BatchItemStateFailed
			reason = processErr.Error()
		}
		if err := s.repo.UpdateBatchItemState(ctx, item.ID, state, reason, entityID); err != nil {
			return err
		}
	}
	return s.finalizeBatch(ctx, batchID)
}

// ProcessMigrationApplyWork is the durable scheduler handler for
// fulfillment.WorkKindMigrationApply. Register it with
// scheduler.RegisterHandler(fulfillment.WorkKindMigrationApply, svc.ProcessMigrationApplyWork).
func (s *Service) ProcessMigrationApplyWork(ctx context.Context, item *fulfillment.WorkItem) error {
	if item == nil {
		return fmt.Errorf("migration apply work: nil work item")
	}
	var payload struct {
		BatchID int64 `json:"batchId"`
	}
	if len(item.Payload) > 0 {
		if err := json.Unmarshal(item.Payload, &payload); err != nil {
			return fmt.Errorf("migration apply work: decode payload: %w", err)
		}
	}
	if payload.BatchID > 0 {
		return s.ProcessPendingBatchItems(ctx, payload.BatchID)
	}
	batches, err := s.repo.ListBatches(ctx)
	if err != nil {
		return err
	}
	for _, batch := range batches {
		if batch.State != BatchStateApplying {
			continue
		}
		if err := s.ProcessPendingBatchItems(ctx, batch.ID); err != nil {
			return err
		}
	}
	return nil
}

func collectBlocklist(snaps []Snapshot) []BlocklistRecord {
	out := []BlocklistRecord{}
	for _, snap := range snaps {
		if snap.Payload == nil {
			continue
		}
		out = append(out, snap.Payload.Blocklist...)
	}
	return out
}

func (s *Service) processBatchItem(ctx context.Context, batch *Batch, blocklist []BlocklistRecord, item BatchItem) (BatchItemState, string, int64, error) {
	var payload batchItemPayload
	if err := json.Unmarshal(item.Payload, &payload); err != nil {
		return BatchItemStateFailed, "", 0, fmt.Errorf("decode item payload: %w", err)
	}
	switch item.ItemKind {
	case BatchItemKindMovie:
		if payload.Movie == nil {
			return BatchItemStateFailed, "", 0, fmt.Errorf("movie item %s has no payload", item.ItemKey)
		}
		return s.processMovieItem(ctx, batch, blocklist, payload)
	case BatchItemKindShow:
		if payload.Show == nil {
			return BatchItemStateFailed, "", 0, fmt.Errorf("show item %s has no payload", item.ItemKey)
		}
		return s.processShowItem(ctx, batch, blocklist, payload)
	default:
		return BatchItemStateFailed, "", 0, fmt.Errorf("unknown item kind %q", item.ItemKind)
	}
}

func (s *Service) processMovieItem(ctx context.Context, batch *Batch, blocklist []BlocklistRecord, payload batchItemPayload) (BatchItemState, string, int64, error) {
	rec := *payload.Movie
	if rec.TmdbID <= 0 {
		return BatchItemStateSkipped, "missing_tmdb_id", 0, nil
	}
	profileID := s.effectiveProfileID(ctx, payload.QualityProfileID, rec.QualityProfileName)
	rootPath := s.resolveTitleRoot(ctx, batch.Selection.RootMappings, rec.RootFolderPath, rec.Path, "movie")

	existingID, err := s.movieIDByTmdb(ctx, rec.TmdbID)
	if err != nil {
		return BatchItemStateFailed, "", 0, err
	}
	existedBefore := existingID > 0

	created := false
	filePath := ""
	if rec.MovieFile != nil {
		filePath = strings.TrimSpace(rec.MovieFile.Path)
		if filePath == "" && strings.TrimSpace(rec.MovieFile.RelativePath) != "" {
			filePath = filepath.Join(rec.Path, rec.MovieFile.RelativePath)
		}
		filePath, _ = ApplyRootMappings(filePath, batch.Selection.RootMappings)
	}

	hasVerifiedFile := false
	if rec.MovieFile != nil && filePath != "" && rootPath != "" && s.registrar != nil {
		if err := libraryimport.CheckFile(rootPath, filePath); err == nil {
			outcome, err := s.registrar.RegisterMovieFile(ctx, libraryimport.DirectMovieFile{
				TmdbID:              rec.TmdbID,
				MovieID:             int(existingID),
				Title:               rec.Title,
				Year:                rec.Year,
				Monitored:           rec.Monitored,
				QualityProfileID:    profileID,
				RootFolderPath:      rootPath,
				MinimumAvailability: rec.MinimumAvailability,
				FilePath:            filePath,
				QualityID:           rec.MovieFile.QualityID,
				ReleaseGroup:        rec.MovieFile.ReleaseGroup,
				SceneName:           rec.MovieFile.SceneName,
			})
			if err != nil {
				return BatchItemStateFailed, "", 0, fmt.Errorf("register movie file %s: %w", filepath.Base(filePath), err)
			}
			hasVerifiedFile = true
			if existingID == 0 {
				existingID = int64(outcome.MovieID)
			}
		}
	}

	if existingID == 0 {
		movieID, err := s.insertMovie(ctx, rec, profileID, rootPath, hasVerifiedFile)
		if err != nil {
			return BatchItemStateFailed, "", 0, err
		}
		existingID = movieID
		created = true
		if err := s.recordBatchRow(ctx, batch.ID, EntityMovie, strconv.FormatInt(movieID, 10), BatchRowActionCreated, ""); err != nil {
			return BatchItemStateFailed, "", movieID, err
		}
	} else if !existedBefore {
		created = true
		if err := s.recordBatchRow(ctx, batch.ID, EntityMovie, strconv.FormatInt(existingID, 10), BatchRowActionCreated, ""); err != nil {
			return BatchItemStateFailed, "", existingID, err
		}
	}

	// A movie without a verified on-disk file is imported unfulfilled on purpose.
	reason := ""
	if rec.MovieFile != nil && !hasVerifiedFile {
		reason = "file_missing_on_disk"
	}

	if err := s.attachMovieBlocklist(ctx, batch, blocklist, rec, profileID, rootPath); err != nil {
		return BatchItemStateFailed, "", existingID, err
	}
	if err := s.attachMovieSubtitleAssignment(ctx, batch, rec, payload.SubtitleProfileName, existingID); err != nil {
		return BatchItemStateFailed, "", existingID, err
	}

	if created {
		return BatchItemStateImported, reason, existingID, nil
	}
	return BatchItemStateExisting, reason, existingID, nil
}

func (s *Service) processShowItem(ctx context.Context, batch *Batch, blocklist []BlocklistRecord, payload batchItemPayload) (BatchItemState, string, int64, error) {
	rec := *payload.Show
	tmdbID := rec.TmdbID
	if tmdbID <= 0 {
		if rec.TvdbID <= 0 || s.tmdb == nil {
			return BatchItemStateSkipped, "tmdb_unresolved", 0, nil
		}
		found, err := s.tmdb.FindTVByTVDBID(rec.TvdbID)
		if err != nil || found == nil || found.ID <= 0 {
			return BatchItemStateSkipped, "tmdb_unresolved", 0, nil
		}
		tmdbID = found.ID
	}
	profileID := s.effectiveProfileID(ctx, payload.QualityProfileID, rec.QualityProfileName)
	rootPath := s.resolveTitleRoot(ctx, batch.Selection.RootMappings, rec.RootFolderPath, rec.Path, "show")

	existingID, err := s.showIDByTmdb(ctx, tmdbID)
	if err != nil {
		return BatchItemStateFailed, "", 0, err
	}
	created := false
	if existingID == 0 {
		showID, err := s.insertShow(ctx, rec, tmdbID, profileID, rootPath)
		if err != nil {
			return BatchItemStateFailed, "", 0, err
		}
		existingID = showID
		created = true
		if err := s.recordBatchRow(ctx, batch.ID, EntityShow, strconv.FormatInt(showID, 10), BatchRowActionCreated, ""); err != nil {
			return BatchItemStateFailed, "", showID, err
		}
	}

	missingFiles := 0
	for _, file := range rec.EpisodeFiles {
		if len(file.EpisodeNumbers) == 0 || s.registrar == nil || rootPath == "" {
			continue
		}
		path := strings.TrimSpace(file.Path)
		if path == "" && strings.TrimSpace(file.RelativePath) != "" {
			path = filepath.Join(rec.Path, file.RelativePath)
		}
		path, _ = ApplyRootMappings(path, batch.Selection.RootMappings)
		if path == "" {
			continue
		}
		if err := libraryimport.CheckFile(rootPath, path); err != nil {
			missingFiles++
			continue
		}
		refs := make([]parser.EpisodeRef, 0, len(file.EpisodeNumbers))
		for _, episode := range file.EpisodeNumbers {
			refs = append(refs, parser.EpisodeRef{Season: file.SeasonNumber, Episode: episode})
		}
		if _, err := s.registrar.RegisterEpisodeFile(ctx, libraryimport.DirectEpisodeFile{
			ShowTmdbID:       tmdbID,
			ShowTitle:        rec.Title,
			ShowYear:         rec.Year,
			Monitored:        rec.Monitored,
			QualityProfileID: profileID,
			RootFolderPath:   rootPath,
			FilePath:         path,
			Episodes:         refs,
			QualityID:        file.QualityID,
			ReleaseGroup:     file.ReleaseGroup,
			SceneName:        file.SceneName,
		}); err != nil {
			return BatchItemStateFailed, "", existingID, fmt.Errorf("register episode file %s: %w", filepath.Base(path), err)
		}
	}

	if err := s.attachShowBlocklist(ctx, batch, blocklist, rec, tmdbID, profileID, rootPath); err != nil {
		return BatchItemStateFailed, "", existingID, err
	}
	if err := s.attachShowSubtitleAssignment(ctx, batch, rec, tmdbID, payload.SubtitleProfileName, existingID); err != nil {
		return BatchItemStateFailed, "", existingID, err
	}

	reason := ""
	if missingFiles > 0 {
		reason = fmt.Sprintf("%d file(s) missing on disk", missingFiles)
	}
	if created {
		return BatchItemStateImported, reason, existingID, nil
	}
	return BatchItemStateExisting, reason, existingID, nil
}

func (s *Service) effectiveProfileID(ctx context.Context, preferred int, name string) int {
	if preferred > 0 {
		return preferred
	}
	name = strings.TrimSpace(name)
	if name != "" {
		var id int
		if err := s.db.QueryRowContext(ctx,
			`SELECT id FROM quality_profiles WHERE name = ?`, name).Scan(&id); err == nil {
			return id
		}
	}
	var id int
	if err := s.db.QueryRowContext(ctx,
		`SELECT id FROM quality_profiles ORDER BY id LIMIT 1`).Scan(&id); err == nil {
		return id
	}
	return 0
}

func (s *Service) resolveTitleRoot(ctx context.Context, mappings []RootPathMapping, rootPath, folderPath, mediaType string) string {
	target, _ := ApplyRootMappings(rootPath, mappings)
	if strings.TrimSpace(target) != "" {
		return filepath.Clean(target)
	}
	mappedFolder, _ := ApplyRootMappings(folderPath, mappings)
	if strings.TrimSpace(mappedFolder) == "" {
		return ""
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT path FROM root_folders WHERE media_type = ? ORDER BY length(path) DESC`, mediaType)
	if err != nil {
		return ""
	}
	defer rows.Close()
	cleanFolder := filepath.Clean(mappedFolder)
	for rows.Next() {
		var candidate string
		if err := rows.Scan(&candidate); err != nil {
			continue
		}
		cleanCandidate := filepath.Clean(candidate)
		rel, err := filepath.Rel(cleanCandidate, cleanFolder)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return cleanCandidate
		}
	}
	return ""
}

func (s *Service) movieIDByTmdb(ctx context.Context, tmdbID int) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM movies WHERE tmdb_id = ?`, tmdbID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("look up movie %d: %w", tmdbID, err)
	}
	return id, nil
}

func (s *Service) showIDByTmdb(ctx context.Context, tmdbID int) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM shows WHERE tmdb_id = ?`, tmdbID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("look up show %d: %w", tmdbID, err)
	}
	return id, nil
}

func (s *Service) insertMovie(ctx context.Context, rec MovieRecord, profileID int, rootPath string, hasFile bool) (int64, error) {
	availability := rec.MinimumAvailability
	if strings.TrimSpace(availability) == "" {
		availability = "released"
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO movies
		 (tmdb_id, title, year, overview, poster_path, monitored, quality_profile_id, root_folder_path, has_file,
		  minimum_availability, imdb_id)
		 VALUES (?, ?, ?, '', '', ?, ?, ?, ?, ?, ?)`,
		rec.TmdbID, rec.Title, rec.Year, rec.Monitored, profileID, rootPath, hasFile,
		availability, rec.ImdbID)
	if err != nil {
		return 0, fmt.Errorf("insert movie %q: %w", rec.Title, err)
	}
	return s.movieIDByTmdb(ctx, rec.TmdbID)
}

func (s *Service) insertShow(ctx context.Context, rec ShowRecord, tmdbID, profileID int, rootPath string) (int64, error) {
	seriesType := strings.ToLower(strings.TrimSpace(rec.SeriesType))
	if !shows.SeriesType(seriesType).Valid() {
		seriesType = string(shows.SeriesTypeStandard)
	}
	mode := showMonitoringMode(rec)

	// Show, seasons and episodes must land together. A failure part-way leaves
	// no rows for undo to miss.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("insert show %q: begin transaction: %w", rec.Title, err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`INSERT INTO shows
		 (tmdb_id, tvdb_id, imdb_id, title, year, overview, poster_path, backdrop_path, status, network,
		  monitored, quality_profile_id, root_folder_path,
		  watch_order, monitoring_mode, metadata_status, series_type)
		 VALUES (?, ?, ?, ?, ?, '', '', '', '', '', ?, ?, ?, 'standard', ?, 'legacy', ?)`,
		tmdbID, rec.TvdbID, rec.ImdbID, rec.Title, rec.Year, rec.Monitored, profileID,
		rootPath, string(mode), seriesType)
	if err != nil {
		return 0, fmt.Errorf("insert show %q: %w", rec.Title, err)
	}
	showID, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("insert show %q: last insert id: %w", rec.Title, err)
	}

	seasonMonitored := map[int]bool{}
	seasonSeen := map[int]bool{}
	for _, season := range rec.Seasons {
		seasonMonitored[season.SeasonNumber] = season.Monitored
		seasonSeen[season.SeasonNumber] = true
	}
	for _, ep := range rec.Episodes {
		if !seasonSeen[ep.SeasonNumber] {
			seasonSeen[ep.SeasonNumber] = true
			seasonMonitored[ep.SeasonNumber] = ep.Monitored
		}
	}
	for seasonNumber, monitored := range seasonMonitored {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO seasons (show_id, season_number, aired_episode_count, monitored)
			 VALUES (?, ?, 0, ?)
			 ON CONFLICT (show_id, season_number) DO UPDATE SET monitored = excluded.monitored`,
			showID, seasonNumber, monitored); err != nil {
			return 0, fmt.Errorf("insert season %d for %q: %w", seasonNumber, rec.Title, err)
		}
	}
	for _, ep := range rec.Episodes {
		var absolute any
		if ep.AbsoluteEpisodeNumber > 0 {
			absolute = ep.AbsoluteEpisodeNumber
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO episodes
			 (show_id, season_id, season_number, episode_number, absolute_number, title, air_date,
			  is_special, monitored, runtime_minutes)
			 VALUES (?, (SELECT id FROM seasons WHERE show_id = ? AND season_number = ?), ?, ?, ?, ?, ?, 0, ?, 0)
			 ON CONFLICT (show_id, season_number, episode_number) DO UPDATE SET
			  absolute_number = excluded.absolute_number, title = excluded.title,
			  air_date = excluded.air_date, monitored = excluded.monitored`,
			showID, showID, ep.SeasonNumber, ep.SeasonNumber, ep.EpisodeNumber, absolute,
			ep.Title, ep.AirDate, ep.Monitored); err != nil {
			return 0, fmt.Errorf("insert episode S%02dE%02d for %q: %w", ep.SeasonNumber, ep.EpisodeNumber, rec.Title, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("insert show %q: commit: %w", rec.Title, err)
	}
	return showID, nil
}

func showMonitoringMode(rec ShowRecord) shows.MonitoringMode {
	if len(rec.Episodes) == 0 {
		if rec.Monitored {
			return shows.MonitoringModeAll
		}
		return shows.MonitoringModePicked
	}
	monitored := 0
	for _, ep := range rec.Episodes {
		if ep.Monitored {
			monitored++
		}
	}
	switch monitored {
	case len(rec.Episodes):
		return shows.MonitoringModeAll
	case 0:
		return shows.MonitoringModePicked
	default:
		return shows.MonitoringModePicked
	}
}

func (s *Service) attachMovieBlocklist(ctx context.Context, batch *Batch, blocklist []BlocklistRecord, rec MovieRecord, profileID int, rootPath string) error {
	for _, entry := range blocklist {
		if entry.MovieTmdbID != rec.TmdbID || entry.Skipped || strings.TrimSpace(entry.CanonicalHash) == "" {
			continue
		}
		intentID, err := s.ensureIntent(ctx, "movie", fmt.Sprintf("tmdb:%d", rec.TmdbID), rec.Title, rec.Year, rec.Monitored, profileID, rootPath)
		if err != nil {
			return err
		}
		if err := s.insertBlocklist(ctx, batch.ID, intentID, entry); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) attachShowBlocklist(ctx context.Context, batch *Batch, blocklist []BlocklistRecord, rec ShowRecord, tmdbID, profileID int, rootPath string) error {
	for _, entry := range blocklist {
		if entry.Skipped || strings.TrimSpace(entry.CanonicalHash) == "" {
			continue
		}
		match := (entry.ShowTmdbID > 0 && entry.ShowTmdbID == tmdbID) ||
			(entry.ShowTmdbID == 0 && rec.TvdbID > 0 && entry.ShowTvdbID == rec.TvdbID)
		if !match {
			continue
		}
		intentID, err := s.ensureIntent(ctx, "show", fmt.Sprintf("tmdb:%d", tmdbID), rec.Title, rec.Year, rec.Monitored, profileID, rootPath)
		if err != nil {
			return err
		}
		if err := s.insertBlocklist(ctx, batch.ID, intentID, entry); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) insertBlocklist(ctx context.Context, batchID, intentID int64, entry BlocklistRecord) error {
	hash := strings.ToLower(strings.TrimSpace(entry.CanonicalHash))
	var existingID int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM fulfillment_release_blacklists WHERE intent_id = ? AND canonical_hash = ?`,
		intentID, hash).Scan(&existingID)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("look up blocklist %s: %w", hash, err)
	}
	reason := strings.TrimSpace(entry.Message)
	if reason == "" {
		reason = "migrated from source application blocklist"
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO fulfillment_release_blacklists
		 (intent_id, canonical_hash, originating_attempt_id, classification_reason, expires_at, actor, created_at)
		 VALUES (?, ?, NULL, ?, NULL, 'migration', ?)`,
		intentID, hash, reason, s.now().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("insert blocklist %s: %w", hash, err)
	}
	inserted, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("insert blocklist %s: rows affected: %w", hash, err)
	}
	if inserted != 1 {
		return nil
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("insert blocklist %s: last insert id: %w", hash, err)
	}
	return s.recordBatchRow(ctx, batchID, EntityBlocklist, strconv.FormatInt(id, 10), BatchRowActionCreated, "")
}

func (s *Service) attachMovieSubtitleAssignment(ctx context.Context, batch *Batch, rec MovieRecord, profileName string, movieID int64) error {
	name := strings.TrimSpace(profileName)
	if name == "" {
		name = strings.TrimSpace(rec.SubtitleProfileName)
	}
	if name == "" {
		return nil
	}
	return s.assignSubtitle(ctx, batch.ID, "movie", movieID, name)
}

func (s *Service) attachShowSubtitleAssignment(ctx context.Context, batch *Batch, rec ShowRecord, tmdbID int, profileName string, showID int64) error {
	name := strings.TrimSpace(profileName)
	if name == "" {
		name = strings.TrimSpace(rec.SubtitleProfileName)
	}
	if name == "" {
		return nil
	}
	return s.assignSubtitle(ctx, batch.ID, "show", showID, name)
}

func (s *Service) assignSubtitle(ctx context.Context, batchID int64, ownerKind string, ownerID int64, profileName string) error {
	if ownerID <= 0 || strings.TrimSpace(profileName) == "" {
		return nil
	}
	var profileID, revision int
	err := s.db.QueryRowContext(ctx,
		`SELECT id, revision FROM subtitle_profiles WHERE name = ?`, profileName).Scan(&profileID, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("look up subtitle profile %q: %w", profileName, err)
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO subtitle_profile_assignments
		 (owner_kind, owner_id, profile_id, monitored, profile_revision, created_at, updated_at)
		 VALUES (?, ?, ?, 1, ?, ?, ?)`,
		ownerKind, ownerID, profileID, revision,
		s.now().Format(time.RFC3339Nano), s.now().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("assign subtitle profile %q: %w", profileName, err)
	}
	inserted, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("assign subtitle profile %q: rows affected: %w", profileName, err)
	}
	if inserted != 1 {
		return nil
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("assign subtitle profile %q: last insert id: %w", profileName, err)
	}
	return s.recordBatchRow(ctx, batchID, EntitySubtitleAssignment, strconv.FormatInt(id, 10), BatchRowActionCreated, "")
}

func (s *Service) ensureIntent(ctx context.Context, mediaType, externalKey, title string, year int, monitored bool, profileID int, rootPath string) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM fulfillment_intents WHERE media_type = ? AND external_key = ?`,
		mediaType, externalKey).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("look up intent %s %s: %w", mediaType, externalKey, err)
	}
	now := s.now().Format(time.RFC3339Nano)
	_, err = s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO fulfillment_intents
		 (media_type, external_key, title, year, monitored, quality_profile_id, root_folder_path,
		  state, reason, policy_version, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 'intent.wanted', 'intent_created', 1, ?, ?)`,
		mediaType, externalKey, title, year, monitored, profileID, rootPath, now, now)
	if err != nil {
		return 0, fmt.Errorf("create intent %s %s: %w", mediaType, externalKey, err)
	}
	err = s.db.QueryRowContext(ctx,
		`SELECT id FROM fulfillment_intents WHERE media_type = ? AND external_key = ?`,
		mediaType, externalKey).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("read created intent %s %s: %w", mediaType, externalKey, err)
	}
	return id, nil
}

func (s *Service) recordBatchRow(ctx context.Context, batchID int64, kind EntityKind, entityID string, action BatchRowAction, previous string) error {
	fingerprint, exists, err := FingerprintEntity(ctx, s.db, kind, entityID)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	return s.repo.InsertBatchRowTx(ctx, s.db, BatchRow{
		BatchID:            batchID,
		EntityKind:         kind,
		EntityID:           entityID,
		Action:             action,
		CreatedFingerprint: fingerprint,
		PreviousState:      previous,
		CreatedAt:          s.now(),
	})
}

func (s *Service) finalizeBatch(ctx context.Context, batchID int64) error {
	batch, err := s.repo.GetBatch(ctx, batchID)
	if err != nil {
		return err
	}
	if batch.State == BatchStateCompleted || batch.State == BatchStateCompletedWithErrors || batch.State == BatchStateUndone {
		return nil
	}
	counts, err := s.repo.CountBatchItemsByState(ctx, batchID)
	if err != nil {
		return err
	}
	summary := batch.Summary
	if summary.ByCategory == nil {
		summary.ByCategory = map[string]CategoryCounts{}
	}
	summary.PendingTitles = counts[BatchItemStatePending]
	summary.CompletedTitles = counts[BatchItemStateImported] + counts[BatchItemStateExisting]

	rows, err := s.db.QueryContext(ctx,
		`SELECT item_kind, state, COUNT(*) FROM migration_batch_items WHERE batch_id = ? GROUP BY item_kind, state`,
		batchID)
	if err != nil {
		return fmt.Errorf("count batch %d title outcomes: %w", batchID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind, state string
		var n int
		if err := rows.Scan(&kind, &state, &n); err != nil {
			return err
		}
		category := kind
		if category != "movie" && category != "show" {
			continue
		}
		projected := summary.ByCategory[category]
		switch BatchItemState(state) {
		case BatchItemStateImported:
			projected.Created += n
			summary.TotalCreated += n
		case BatchItemStateExisting:
			projected.Existing += n
			summary.TotalExisting += n
		case BatchItemStateSkipped:
			projected.Skipped += n
			summary.TotalSkipped += n
		case BatchItemStateFailed:
			projected.Failed += n
			summary.TotalFailed += n
		}
		summary.ByCategory[category] = projected
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	itemRows, err := s.db.QueryContext(ctx,
		`SELECT item_kind, item_key, reason FROM migration_batch_items
		 WHERE batch_id = ? AND reason <> '' AND state IN ('imported', 'existing', 'skipped') ORDER BY id`, batchID)
	if err != nil {
		return fmt.Errorf("read batch %d title warnings: %w", batchID, err)
	}
	defer itemRows.Close()
	for itemRows.Next() {
		var kind, key, reason string
		if err := itemRows.Scan(&kind, &key, &reason); err != nil {
			return err
		}
		category := kind
		summary.Warnings = append(summary.Warnings, Warning{
			Category: category, Code: reason, Item: key,
			Message: fmt.Sprintf("%s %s: %s", kind, key, reason),
		})
	}
	if err := itemRows.Err(); err != nil {
		return err
	}

	state := BatchStateCompleted
	if counts[BatchItemStateFailed] > 0 {
		state = BatchStateCompletedWithErrors
	}
	completedAt := s.now().UTC()
	return s.repo.UpdateBatchStateTx(ctx, s.db, batchID, state, &summary, "", &completedAt, nil)
}

package migration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/importlists"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/naming"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/subtitles"
)

type plannedFormat struct {
	record   CustomFormatRecord
	compiled *indexer.CompiledFormat
}

type plannedProfile struct {
	record       QualityProfileRecord
	formatScores []QualityProfileFormatScore
}

type plannedRoot struct {
	mediaType  string
	sourcePath string
	targetPath string
	exists     bool
}

type plannedNaming struct {
	config   naming.Config
	warnings []NamingWarning
}

type configPlan struct {
	snapshotIDs      []int64
	customFormats    []plannedFormat
	qualityProfiles  []plannedProfile
	rootFolders      []plannedRoot
	naming           *plannedNaming
	exclusions       []ExclusionRecord
	importLists      []ImportListRecord
	indexers         []IndexerRecord
	skippedIndexers  []IndexerRecord
	downloadClients  []DownloadClientRecord
	skippedClients   []DownloadClientRecord
	remoteMappings   []downloader.PathMapping
	notifications    []NotificationRecord
	skippedNotifs    []NotificationRecord
	subtitleProfiles []SubtitleProfileRecord
	assignments      []SubtitleAssignmentRecord
	movies           []MovieRecord
	shows            []ShowRecord
	blocklist        []BlocklistRecord
	warnings         []Warning
	omitted          []OmittedItem
	needsSecrets     []SecretHint
	mappingErr       error
	conflictFormats  map[string]bool
	conflictProfiles map[string]bool
	conflictMovies   map[string]bool
	conflictShows    map[string]bool
}

func stringSelected(list []string, value string) bool {
	if len(list) == 0 {
		return true
	}
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func intSelected(list []int, value int) bool {
	if len(list) == 0 {
		return true
	}
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func showKey(tmdbID, tvdbID int) string {
	if tmdbID > 0 {
		return fmt.Sprintf("tmdb:%d", tmdbID)
	}
	if tvdbID > 0 {
		return fmt.Sprintf("tvdb:%d", tvdbID)
	}
	return ""
}

// buildPlan merges every selected snapshot into one de-duplicated import plan.
// When selection is nil the plan covers every category and item (preview mode).
func buildPlan(snaps []Snapshot, sel *Selection, includeAll bool) *configPlan {
	plan := &configPlan{
		conflictFormats:  map[string]bool{},
		conflictProfiles: map[string]bool{},
		conflictMovies:   map[string]bool{},
		conflictShows:    map[string]bool{},
	}
	include := func(category string) bool {
		if includeAll || sel == nil {
			return true
		}
		switch category {
		case "custom_formats":
			return sel.IncludeCustomFormats
		case "quality_profiles":
			return sel.IncludeQualityProfiles
		case "root_folders":
			return sel.IncludeRootFolders
		case "naming":
			return sel.IncludeNaming
		case "exclusions":
			return sel.IncludeExclusions
		case "blocklist":
			return sel.IncludeBlocklist
		case "import_lists":
			return sel.IncludeImportLists
		case "indexers":
			return sel.IncludeIndexers
		case "remote_path_mappings":
			return sel.IncludeRemotePathMappings
		case "notifications":
			return sel.IncludeNotifications
		case "subtitle_profiles":
			return sel.IncludeSubtitleProfiles
		case "movies":
			return sel.IncludeMovies
		case "shows":
			return sel.IncludeShows
		}
		return true
	}

	var rawFormats []CustomFormatRecord
	var rawProfiles []QualityProfileRecord
	var rawIndexers []IndexerRecord
	var rawClients []DownloadClientRecord
	var rawNotifications []NotificationRecord
	rootSeen := map[string]bool{}
	formatSeen := map[string]int{}
	profileSeen := map[string]int{}
	exclusionSeen := map[string]bool{}
	listSeen := map[string]bool{}
	subtitleSeen := map[string]bool{}
	showSeen := map[string]bool{}
	movieSeen := map[string]bool{}
	mappingSeen := map[string]bool{}

	namingMerged := naming.Config{}
	var namingWarnings []NamingWarning
	namingPresent := false

	for i := range snaps {
		snap := &snaps[i]
		plan.snapshotIDs = append(plan.snapshotIDs, snap.ID)
		if snap.Payload == nil {
			continue
		}
		p := snap.Payload
		plan.warnings = append(plan.warnings, p.Warnings...)
		plan.omitted = append(plan.omitted, p.OmittedItems...)
		plan.needsSecrets = append(plan.needsSecrets, p.NeedsSecrets...)

		if include("custom_formats") {
			for _, rec := range p.CustomFormats {
				key := strings.ToLower(strings.TrimSpace(rec.Name))
				if key == "" {
					continue
				}
				if idx, ok := formatSeen[key]; ok {
					if !sameFormatSpecs(rawFormats[idx], rec) {
						plan.conflictFormats[key] = true
						plan.warnings = append(plan.warnings, Warning{
							Category: "custom_formats", Code: "conflict", Item: rec.Name,
							Message: fmt.Sprintf("custom format %q differs between snapshots; keeping the first definition", rec.Name),
						})
					}
					continue
				}
				formatSeen[key] = len(rawFormats)
				rawFormats = append(rawFormats, rec)
			}
		}

		if include("quality_profiles") {
			for _, rec := range p.QualityProfiles {
				key := strings.ToLower(strings.TrimSpace(rec.Name))
				if key == "" {
					continue
				}
				if _, ok := profileSeen[key]; ok {
					plan.conflictProfiles[key] = true
					plan.warnings = append(plan.warnings, Warning{
						Category: "quality_profiles", Code: "duplicate", Item: rec.Name,
						Message: fmt.Sprintf("quality profile %q appears in multiple snapshots; keeping the first", rec.Name),
					})
					continue
				}
				profileSeen[key] = len(rawProfiles)
				rawProfiles = append(rawProfiles, rec)
			}
		}

		if include("root_folders") {
			for _, rec := range p.RootFolders {
				if !stringSelected(selectionStrings(sel, "root_folders"), rec.Path) {
					continue
				}
				target, remapped := ApplyRootMappings(rec.Path, selectionMappings(sel))
				if target == "" {
					continue
				}
				mediaType := normalizeRootMediaType(rec.MediaType)
				key := mediaType + "|" + filepath.Clean(target)
				if rootSeen[key] {
					continue
				}
				rootSeen[key] = true
				exists := false
				if info, err := os.Stat(target); err == nil && info.IsDir() {
					exists = true
				}
				if remapped && !exists {
					plan.warnings = append(plan.warnings, Warning{
						Category: "root_folders", Code: "missing_path", Item: rec.Path,
						Message: fmt.Sprintf("root folder %q maps to %q, which does not exist on disk; skipping it", rec.Path, target),
					})
				}
				plan.rootFolders = append(plan.rootFolders, plannedRoot{
					mediaType:  mediaType,
					sourcePath: rec.Path,
					targetPath: target,
					exists:     exists,
				})
			}
		}

		if include("naming") && p.Naming != nil {
			nr := p.Naming
			namingPresent = true
			namingWarnings = append(namingWarnings, nr.Warnings...)
			if nr.HasMovie || (nr.Config.MovieFolder != "" && !nr.HasSeries) {
				if nr.Config.MovieFolder != "" {
					namingMerged.MovieFolder = nr.Config.MovieFolder
				}
				if nr.Config.MovieFile != "" {
					namingMerged.MovieFile = nr.Config.MovieFile
				}
			}
			if nr.HasSeries {
				if nr.Config.SeriesFolder != "" {
					namingMerged.SeriesFolder = nr.Config.SeriesFolder
				}
				if nr.Config.SeasonFolder != "" {
					namingMerged.SeasonFolder = nr.Config.SeasonFolder
				}
				if nr.Config.StandardEpisode != "" {
					namingMerged.StandardEpisode = nr.Config.StandardEpisode
				}
				if nr.Config.DailyEpisode != "" {
					namingMerged.DailyEpisode = nr.Config.DailyEpisode
				}
				if nr.Config.AnimeEpisode != "" {
					namingMerged.AnimeEpisode = nr.Config.AnimeEpisode
				}
			}
		}

		if include("exclusions") {
			for _, rec := range p.Exclusions {
				key := fmt.Sprintf("%s|%d|%d", rec.MediaType, rec.TmdbID, rec.TvdbID)
				if exclusionSeen[key] {
					continue
				}
				exclusionSeen[key] = true
				plan.exclusions = append(plan.exclusions, rec)
			}
		}

		if include("blocklist") {
			for _, rec := range p.Blocklist {
				if rec.Skipped || strings.TrimSpace(rec.CanonicalHash) == "" {
					continue
				}
				plan.blocklist = append(plan.blocklist, rec)
			}
		}

		if include("import_lists") {
			for _, rec := range p.ImportLists {
				if !stringSelected(selectionStrings(sel, "import_lists"), rec.Name) {
					continue
				}
				key := fmt.Sprintf("%s|%s|%s", strings.ToLower(rec.Name), rec.Kind, rec.MediaType)
				if listSeen[key] {
					continue
				}
				listSeen[key] = true
				plan.importLists = append(plan.importLists, rec)
			}
		}

		if include("indexers") {
			for _, rec := range p.Indexers {
				if len(selectionStrings(sel, "indexers")) > 0 && !stringSelected(selectionStrings(sel, "indexers"), rec.Key) {
					continue
				}
				rawIndexers = append(rawIndexers, rec)
			}
		}

		rawClients = append(rawClients, p.DownloadClients...)

		if include("remote_path_mappings") {
			for _, rec := range p.RemotePathMappings {
				key := strings.ToLower(rec.Host) + "|" + rec.RemotePath
				if mappingSeen[key] {
					continue
				}
				mappingSeen[key] = true
				plan.remoteMappings = append(plan.remoteMappings, downloader.PathMapping{
					Host: rec.Host, RemotePath: rec.RemotePath, LocalPath: rec.LocalPath,
				})
			}
		}

		if include("notifications") {
			for _, rec := range p.Notifications {
				if !stringSelected(selectionStrings(sel, "notifications"), rec.Key) {
					continue
				}
				rawNotifications = append(rawNotifications, rec)
			}
		}

		if include("subtitle_profiles") {
			for _, rec := range p.SubtitleProfiles {
				if !stringSelected(selectionStrings(sel, "subtitle_profiles"), rec.Name) {
					continue
				}
				key := strings.ToLower(strings.TrimSpace(rec.Name))
				if key == "" || subtitleSeen[key] {
					continue
				}
				subtitleSeen[key] = true
				plan.subtitleProfiles = append(plan.subtitleProfiles, rec)
			}
			plan.assignments = append(plan.assignments, p.SubtitleAssignments...)
		}

		if include("movies") {
			for _, rec := range p.Movies {
				if !intSelected(selectionInts(sel, "movies"), rec.TmdbID) {
					continue
				}
				key := fmt.Sprintf("tmdb:%d", rec.TmdbID)
				if rec.TmdbID <= 0 {
					plan.warnings = append(plan.warnings, Warning{
						Category: "movies", Code: "missing_tmdb_id", Item: rec.Title,
						Message: fmt.Sprintf("skipped movie %q because it has no TMDb ID", rec.Title),
					})
					continue
				}
				if movieSeen[key] {
					plan.conflictMovies[key] = true
					continue
				}
				movieSeen[key] = true
				plan.movies = append(plan.movies, rec)
			}
		}

		if include("shows") {
			for _, rec := range p.Shows {
				if !stringSelected(selectionStrings(sel, "shows"), showKey(rec.TmdbID, rec.TvdbID)) {
					continue
				}
				key := showKey(rec.TmdbID, rec.TvdbID)
				if key == "" {
					plan.warnings = append(plan.warnings, Warning{
						Category: "shows", Code: "missing_ids", Item: rec.Title,
						Message: fmt.Sprintf("skipped show %q because it has no TMDb or TVDB ID", rec.Title),
					})
					continue
				}
				if showSeen[key] {
					plan.conflictShows[key] = true
					continue
				}
				showSeen[key] = true
				plan.shows = append(plan.shows, rec)
			}
		}
	}

	for _, rec := range rawFormats {
		plan.customFormats = append(plan.customFormats, plannedFormat{record: rec})
	}
	for _, rec := range rawProfiles {
		plan.qualityProfiles = append(plan.qualityProfiles, plannedProfile{record: rec, formatScores: rec.FormatScores})
	}

	if include("naming") && namingPresent {
		def := naming.Default()
		if namingMerged.MovieFolder == "" {
			namingMerged.MovieFolder = def.MovieFolder
		}
		if namingMerged.MovieFile == "" {
			namingMerged.MovieFile = def.MovieFile
		}
		if namingMerged.SeriesFolder == "" {
			namingMerged.SeriesFolder = def.SeriesFolder
		}
		if namingMerged.SeasonFolder == "" {
			namingMerged.SeasonFolder = def.SeasonFolder
		}
		if namingMerged.StandardEpisode == "" {
			namingMerged.StandardEpisode = def.StandardEpisode
		}
		if namingMerged.DailyEpisode == "" {
			namingMerged.DailyEpisode = def.DailyEpisode
		}
		if namingMerged.AnimeEpisode == "" {
			namingMerged.AnimeEpisode = def.AnimeEpisode
		}
		plan.naming = &plannedNaming{config: namingMerged, warnings: namingWarnings}
	}

	if len(rawIndexers) > 0 {
		plan.indexers, plan.skippedIndexers = DeduplicateIndexers(rawIndexers)
	}
	if len(rawClients) > 0 {
		plan.downloadClients, plan.skippedClients = DeduplicateDownloadClients(rawClients)
	}
	if len(rawNotifications) > 0 {
		for _, rec := range rawNotifications {
			if rec.Skipped {
				plan.skippedNotifs = append(plan.skippedNotifs, rec)
				continue
			}
			plan.notifications = append(plan.notifications, rec)
		}
	}

	normalizedMappings, err := downloader.NormalizePathMappings(plan.remoteMappings)
	if err != nil {
		plan.mappingErr = err
		plan.warnings = append(plan.warnings, Warning{
			Category: "remote_path_mappings", Code: "invalid", Message: err.Error(),
		})
	} else {
		plan.remoteMappings = normalizedMappings
	}
	return plan
}

func selectionMappings(sel *Selection) []RootPathMapping {
	if sel == nil {
		return nil
	}
	return sel.RootMappings
}

func selectionStrings(sel *Selection, category string) []string {
	if sel == nil {
		return nil
	}
	switch category {
	case "root_folders":
		return sel.RootFolderPaths
	case "import_lists":
		return sel.ImportListNames
	case "indexers":
		return sel.IndexerKeys
	case "notifications":
		return sel.NotificationKeys
	case "subtitle_profiles":
		return sel.SubtitleProfileNames
	case "shows":
		return sel.ShowKeys
	case "custom_formats":
		return sel.CustomFormatNames
	case "quality_profiles":
		return sel.QualityProfileNames
	}
	return nil
}

func selectionInts(sel *Selection, category string) []int {
	if sel == nil {
		return nil
	}
	if category == "movies" {
		return sel.MovieTmdbIDs
	}
	return nil
}

func normalizeRootMediaType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "movie", "movies":
		return "movie"
	case "show", "shows", "series", "tv":
		return "show"
	}
	return strings.ToLower(strings.TrimSpace(raw))
}

func sameFormatSpecs(a, b CustomFormatRecord) bool {
	if a.IncludeCustomFormatWhenRenaming != b.IncludeCustomFormatWhenRenaming || len(a.Specifications) != len(b.Specifications) {
		return false
	}
	left, err := json.Marshal(a.Specifications)
	if err != nil {
		return false
	}
	right, err := json.Marshal(b.Specifications)
	if err != nil {
		return false
	}
	return string(left) == string(right)
}

func (s *Service) validateConfigPlan(plan *configPlan) error {
	for i := range plan.customFormats {
		compiled, err := indexer.CompileFormat(indexer.CustomFormat{
			Name:                            plan.customFormats[i].record.Name,
			IncludeCustomFormatWhenRenaming: plan.customFormats[i].record.IncludeCustomFormatWhenRenaming,
			Specifications:                  plan.customFormats[i].record.Specifications,
		})
		if err != nil {
			return fmt.Errorf("custom format %q: %w", plan.customFormats[i].record.Name, err)
		}
		plan.customFormats[i].compiled = compiled
	}

	for _, profile := range plan.qualityProfiles {
		if strings.TrimSpace(profile.record.Name) == "" {
			return fmt.Errorf("quality profile name is required")
		}
		if len(profile.record.Items) == 0 {
			return fmt.Errorf("quality profile %q has no qualities", profile.record.Name)
		}
		for _, item := range profile.record.Items {
			if _, ok := quality.GetQualityByID(item.QualityID); !ok {
				return fmt.Errorf("quality profile %q references unknown quality id %d", profile.record.Name, item.QualityID)
			}
		}
		if _, ok := quality.GetQualityByID(profile.record.Cutoff); !ok {
			return fmt.Errorf("quality profile %q references unknown cutoff quality id %d", profile.record.Name, profile.record.Cutoff)
		}
	}

	for _, root := range plan.rootFolders {
		if root.mediaType != "movie" && root.mediaType != "show" {
			return fmt.Errorf("root folder %q has invalid media type %q", root.targetPath, root.mediaType)
		}
	}

	if plan.naming != nil {
		if errs := plan.naming.config.Validate(); errs != nil {
			return fmt.Errorf("naming config: %w", errs)
		}
	}
	if plan.mappingErr != nil {
		return fmt.Errorf("remote path mappings: %w", plan.mappingErr)
	}

	for _, list := range plan.importLists {
		if list.Skipped {
			continue
		}
		input := listInputForRecord(list, nil)
		if err := input.Normalize(); err != nil {
			return fmt.Errorf("import list %q: %w", list.Name, err)
		}
	}

	for _, profile := range plan.subtitleProfiles {
		sp := subtitles.SubtitleProfile{
			Name:               profile.Name,
			Enabled:            true,
			Languages:          append([]subtitles.Language(nil), profile.Languages...),
			Kinds:              append([]subtitles.TrackKind(nil), profile.Kinds...),
			HearingImpaired:    profile.HearingImpaired,
			OriginalAudioAware: profile.OriginalAudioAware,
			AllowFallback:      profile.AllowFallback,
			CutoffLanguage:     profile.CutoffLanguage,
			EmbeddedPolicy:     profile.EmbeddedPolicy,
			Monitored:          true,
			IsDefault:          profile.IsDefault,
		}
		if err := subtitles.ValidateProfile(sp); err != nil {
			return fmt.Errorf("subtitle profile %q: %w", profile.Name, err)
		}
	}
	return nil
}

func listInputForRecord(rec ImportListRecord, profileIDs map[string]int64) importlists.ListInput {
	input := importlists.ListInput{
		Name:                rec.Name,
		Kind:                importlists.Kind(rec.Kind),
		Source:              rec.Source,
		MediaType:           importlists.MediaType(rec.MediaType),
		Enabled:             rec.Enabled,
		RootFolderPath:      rec.RootFolderPath,
		Monitor:             rec.Monitor,
		SearchOnAdd:         rec.SearchOnAdd,
		SyncIntervalMinutes: rec.SyncIntervalMinutes,
	}
	if profileIDs != nil {
		input.QualityProfileID = int(profileIDs[strings.ToLower(rec.QualityProfileName)])
	}
	return input
}

// applyConfigTx performs Phase 2A inside one BEGIN IMMEDIATE transaction.
func (s *Service) applyConfigTx(ctx context.Context, tx *sql.Tx, batchID int64, plan *configPlan, sel Selection) (BatchSummary, error) {
	summary := BatchSummary{ByCategory: map[string]CategoryCounts{}}
	bump := func(category string, created, updated, existing, skipped int) {
		counts := summary.ByCategory[category]
		counts.Created += created
		counts.Updated += updated
		counts.Existing += existing
		counts.Skipped += skipped
		summary.ByCategory[category] = counts
		summary.TotalCreated += created
		summary.TotalUpdated += updated
		summary.TotalExisting += existing
		summary.TotalSkipped += skipped
	}
	now := s.now().UTC()

	recordRow := func(kind EntityKind, entityID string, action BatchRowAction, previous string) error {
		fingerprint, exists, err := FingerprintEntity(ctx, tx, kind, entityID)
		if err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("record %s %s: row disappeared before fingerprinting", kind, entityID)
		}
		return s.repo.InsertBatchRowTx(ctx, tx, BatchRow{
			BatchID:            batchID,
			EntityKind:         kind,
			EntityID:           entityID,
			Action:             action,
			CreatedFingerprint: fingerprint,
			PreviousState:      previous,
			CreatedAt:          now,
		})
	}

	// Custom formats.
	formatIDs := map[string]int64{}
	for _, planned := range plan.customFormats {
		name := strings.TrimSpace(planned.record.Name)
		var id int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM custom_formats WHERE name = ?`, name).Scan(&id)
		switch {
		case err == nil:
			bump("custom_formats", 0, 0, 1, 0)
		case errors.Is(err, sql.ErrNoRows):
			res, execErr := tx.ExecContext(ctx,
				`INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES (?, ?, ?)`,
				name, planned.record.IncludeCustomFormatWhenRenaming, mustJSON(planned.record.Specifications))
			if execErr != nil {
				return summary, fmt.Errorf("insert custom format %q: %w", name, execErr)
			}
			id, _ = res.LastInsertId()
			if err := recordRow(EntityCustomFormat, strconv.FormatInt(id, 10), BatchRowActionCreated, ""); err != nil {
				return summary, err
			}
			bump("custom_formats", 1, 0, 0, 0)
		default:
			return summary, fmt.Errorf("look up custom format %q: %w", name, err)
		}
		formatIDs[strings.ToLower(name)] = id
	}

	// Quality profiles.
	profileIDs := map[string]int64{}
	formatNameBySource := map[string]string{}
	for _, planned := range plan.customFormats {
		formatNameBySource[formatSourceKey(planned.record.SourceApp, planned.record.SourceID)] = planned.record.Name
	}
	for _, planned := range plan.qualityProfiles {
		rec := planned.record
		name := strings.TrimSpace(rec.Name)
		var existingID int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM quality_profiles WHERE name = ?`, name).Scan(&existingID)
		switch {
		case err == nil:
			profileIDs[strings.ToLower(name)] = existingID
			bump("quality_profiles", 0, 0, 1, 0)
			continue
		case errors.Is(err, sql.ErrNoRows):
			// Insert below.
		default:
			return summary, fmt.Errorf("look up quality profile %q: %w", name, err)
		}

		items := make([]quality.QualityProfileItem, 0, len(rec.Items))
		for _, item := range rec.Items {
			items = append(items, quality.QualityProfileItem{QualityID: item.QualityID, Allowed: item.Allowed})
		}
		formatItems := make([]quality.FormatItem, 0, len(planned.formatScores))
		for _, score := range planned.formatScores {
			formatName := strings.TrimSpace(score.FormatName)
			if formatName == "" {
				formatName = formatNameBySource[formatSourceKey(rec.SourceApp, score.SourceFormatID)]
			}
			id, ok := formatIDs[strings.ToLower(formatName)]
			if !ok || formatName == "" {
				if score.Score != 0 {
					summary.Warnings = append(summary.Warnings, Warning{
						Category: "quality_profiles", Code: "unmapped_format", Item: rec.Name,
						Message: fmt.Sprintf("profile %q score for custom format %q was skipped because the format was not selected", rec.Name, formatName),
					})
				}
				continue
			}
			formatItems = append(formatItems, quality.FormatItem{Format: int(id), Name: formatName, Score: score.Score})
		}

		policy := indexer.DefaultPolicy()
		if err := indexer.NormalizePolicy(&policy); err != nil {
			return summary, fmt.Errorf("quality profile %q policy: %w", rec.Name, err)
		}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO quality_profiles
			 (name, upgrade_allowed, cutoff, items, policy, policy_version, format_items, min_format_score, cutoff_format_score)
			 VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?)`,
			name, rec.UpgradeAllowed, rec.Cutoff, mustJSON(items), mustJSON(policy),
			mustJSON(formatItems), rec.MinFormatScore, rec.CutoffFormatScore)
		if err != nil {
			return summary, fmt.Errorf("insert quality profile %q: %w", name, err)
		}
		id, _ := res.LastInsertId()
		profileIDs[strings.ToLower(name)] = id
		if err := recordRow(EntityQualityProfile, strconv.FormatInt(id, 10), BatchRowActionCreated, ""); err != nil {
			return summary, err
		}
		bump("quality_profiles", 1, 0, 0, 0)
	}

	// Root folders.
	for _, root := range plan.rootFolders {
		if !root.exists {
			bump("root_folders", 0, 0, 0, 1)
			summary.Warnings = append(summary.Warnings, Warning{
				Category: "root_folders", Code: "missing_path", Item: root.targetPath,
				Message: fmt.Sprintf("root folder %q does not exist on disk; skipped", root.targetPath),
			})
			continue
		}
		var id int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM root_folders WHERE path = ?`, root.targetPath).Scan(&id)
		switch {
		case err == nil:
			bump("root_folders", 0, 0, 1, 0)
		case errors.Is(err, sql.ErrNoRows):
			res, execErr := tx.ExecContext(ctx,
				`INSERT INTO root_folders (media_type, path) VALUES (?, ?)`,
				root.mediaType, root.targetPath)
			if execErr != nil {
				return summary, fmt.Errorf("insert root folder %q: %w", root.targetPath, execErr)
			}
			id, _ = res.LastInsertId()
			if err := recordRow(EntityRootFolder, strconv.FormatInt(id, 10), BatchRowActionCreated, ""); err != nil {
				return summary, err
			}
			bump("root_folders", 1, 0, 0, 0)
		default:
			return summary, fmt.Errorf("look up root folder %q: %w", root.targetPath, err)
		}
	}

	// Naming.
	if plan.naming != nil {
		encoded, err := json.Marshal(plan.naming.config)
		if err != nil {
			return summary, fmt.Errorf("encode naming config: %w", err)
		}
		var previous string
		err = tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, naming.SettingsKey).Scan(&previous)
		switch {
		case err == nil:
			if previous != string(encoded) {
				if _, err := tx.ExecContext(ctx,
					`UPDATE settings SET value = ?, updated_at = ? WHERE key = ?`,
					string(encoded), now.Format(time.RFC3339Nano), naming.SettingsKey); err != nil {
					return summary, fmt.Errorf("update naming config: %w", err)
				}
				if err := recordRow(EntityNaming, naming.SettingsKey, BatchRowActionUpdated, previous); err != nil {
					return summary, err
				}
				bump("naming", 0, 1, 0, 0)
			} else {
				bump("naming", 0, 0, 1, 0)
			}
		case errors.Is(err, sql.ErrNoRows):
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO settings (key, value, created_at, updated_at) VALUES (?, ?, ?, ?)`,
				naming.SettingsKey, string(encoded), now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
				return summary, fmt.Errorf("insert naming config: %w", err)
			}
			if err := recordRow(EntityNaming, naming.SettingsKey, BatchRowActionCreated, ""); err != nil {
				return summary, err
			}
			bump("naming", 1, 0, 0, 0)
		default:
			return summary, fmt.Errorf("read naming config: %w", err)
		}
	}

	// Import exclusions.
	for _, rec := range plan.exclusions {
		var id int64
		err := tx.QueryRowContext(ctx,
			`SELECT id FROM import_exclusions WHERE media_type = ? AND tmdb_id = ? AND tvdb_id = ?`,
			rec.MediaType, rec.TmdbID, rec.TvdbID).Scan(&id)
		switch {
		case err == nil:
			bump("exclusions", 0, 0, 1, 0)
		case errors.Is(err, sql.ErrNoRows):
			res, execErr := tx.ExecContext(ctx,
				`INSERT INTO import_exclusions (media_type, tmdb_id, tvdb_id, title, year, created_at)
				 VALUES (?, ?, ?, ?, ?, ?)`,
				rec.MediaType, rec.TmdbID, rec.TvdbID, rec.Title, rec.Year, now.Format(time.RFC3339Nano))
			if execErr != nil {
				return summary, fmt.Errorf("insert exclusion %q: %w", rec.Title, execErr)
			}
			id, _ = res.LastInsertId()
			if err := recordRow(EntityExclusion, strconv.FormatInt(id, 10), BatchRowActionCreated, ""); err != nil {
				return summary, err
			}
			bump("exclusions", 1, 0, 0, 0)
		default:
			return summary, fmt.Errorf("look up exclusion %q: %w", rec.Title, err)
		}
	}

	// Import lists.
	for _, rec := range plan.importLists {
		if rec.Skipped {
			bump("import_lists", 0, 0, 0, 1)
			continue
		}
		input := listInputForRecord(rec, profileIDs)
		if rec.RootFolderPath != "" {
			input.RootFolderPath, _ = ApplyRootMappings(rec.RootFolderPath, selectionMappings(&sel))
		}
		if err := input.Normalize(); err != nil {
			return summary, fmt.Errorf("import list %q: %w", rec.Name, err)
		}
		var id int64
		err := tx.QueryRowContext(ctx,
			`SELECT id FROM import_lists WHERE name = ? AND kind = ? AND media_type = ?`,
			input.Name, input.Kind, input.MediaType).Scan(&id)
		switch {
		case err == nil:
			bump("import_lists", 0, 0, 1, 0)
		case errors.Is(err, sql.ErrNoRows):
			next := now.Add(time.Duration(input.SyncIntervalMinutes) * time.Minute)
			res, execErr := tx.ExecContext(ctx,
				`INSERT INTO import_lists
				 (name, kind, source, media_type, enabled, quality_profile_id, root_folder_path, monitor,
				  search_on_add, sync_interval_minutes, next_sync_at, created_at, updated_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				input.Name, input.Kind, input.Source, input.MediaType, input.Enabled, input.QualityProfileID,
				input.RootFolderPath, input.Monitor, input.SearchOnAdd, input.SyncIntervalMinutes,
				next.UTC().Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
			if execErr != nil {
				return summary, fmt.Errorf("insert import list %q: %w", rec.Name, execErr)
			}
			id, _ = res.LastInsertId()
			if err := recordRow(EntityImportList, strconv.FormatInt(id, 10), BatchRowActionCreated, ""); err != nil {
				return summary, err
			}
			bump("import_lists", 1, 0, 0, 0)
		default:
			return summary, fmt.Errorf("look up import list %q: %w", rec.Name, err)
		}
	}

	// Indexers (paused, no credentials).
	for _, rec := range plan.indexers {
		if strings.TrimSpace(rec.Name) == "" {
			bump("indexers", 0, 0, 0, 1)
			continue
		}
		var id int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM indexer_configurations WHERE name = ?`, rec.Name).Scan(&id)
		switch {
		case err == nil:
			bump("indexers", 0, 0, 1, 0)
		case errors.Is(err, sql.ErrNoRows):
			res, execErr := tx.ExecContext(ctx,
				`INSERT INTO indexer_configurations
				 (kind, name, base_url, api_key, cookie, enabled, categories, rate_limit_ms, timeout_ms,
				  health, reason, updated_at, revision, source, arr_app, arr_resource)
				 VALUES (?, ?, ?, '', '', 0, ?, 1000, 30000, 'unknown', '', ?, 1, '', '', '{}')`,
				rec.Kind, rec.Name, rec.BaseURL, mustJSON(rec.Categories), now.Format(time.RFC3339Nano))
			if execErr != nil {
				return summary, fmt.Errorf("insert indexer %q: %w", rec.Name, execErr)
			}
			id, _ = res.LastInsertId()
			if err := recordRow(EntityIndexer, strconv.FormatInt(id, 10), BatchRowActionCreated, ""); err != nil {
				return summary, err
			}
			bump("indexers", 1, 0, 0, 0)
		default:
			return summary, fmt.Errorf("look up indexer %q: %w", rec.Name, err)
		}
	}
	bump("indexers", 0, 0, 0, len(plan.skippedIndexers))

	// Single download client.
	client := plan.selectDownloadClient(sel.SelectedDownloadClientKey)
	configured, err := s.hasConfiguredDownloadClient(ctx, tx)
	if err != nil {
		return summary, err
	}
	switch {
	case client == nil:
		bump("download_clients", 0, 0, 0, 1+len(plan.skippedClients))
	case configured && !sel.OverwriteExistingClient:
		bump("download_clients", 0, 0, 0, 1)
		summary.Warnings = append(summary.Warnings, Warning{
			Category: "download_clients", Code: "existing_client",
			Item: client.Name, Message: "ArrGo already has a configured download client; the migrated client was skipped",
		})
		break
	default:
		var previous string
		var existingType, existingHost, existingUsername string
		var existingEnabled bool
		err := tx.QueryRowContext(ctx,
			`SELECT client_type, host, username, enabled FROM qbittorrent_connection WHERE id = 1`,
		).Scan(&existingType, &existingHost, &existingUsername, &existingEnabled)
		switch {
		case err == nil:
			prev := struct {
				ClientType string `json:"clientType"`
				Host       string `json:"host"`
				Username   string `json:"username"`
				Enabled    bool   `json:"enabled"`
			}{existingType, existingHost, existingUsername, existingEnabled}
			encoded, _ := json.Marshal(prev)
			previous = string(encoded)
			// Keep the stored credential: the operator's key must survive both the
			// overwrite and a later undo. Pause instead, because the migrated host
			// may not match the credential.
			if _, err := tx.ExecContext(ctx,
				`UPDATE qbittorrent_connection SET client_type = ?, host = ?, username = ?,
				 enabled = 0, revision = revision + 1, updated_at = ? WHERE id = 1`,
				client.ClientType, client.Host, client.Username, now.Format(time.RFC3339Nano)); err != nil {
				return summary, fmt.Errorf("update download client: %w", err)
			}
			if err := recordRow(EntityDownloadClient, "1", BatchRowActionUpdated, previous); err != nil {
				return summary, err
			}
			bump("download_clients", 0, 1, 0, 0)
		case errors.Is(err, sql.ErrNoRows):
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO qbittorrent_connection
				 (id, client_type, host, username, api_key, tracker_list_url, enabled, revision, updated_at)
				 VALUES (1, ?, ?, ?, '', '', 0, 0, ?)`,
				client.ClientType, client.Host, client.Username, now.Format(time.RFC3339Nano)); err != nil {
				return summary, fmt.Errorf("insert download client: %w", err)
			}
			if err := recordRow(EntityDownloadClient, "1", BatchRowActionCreated, ""); err != nil {
				return summary, err
			}
			bump("download_clients", 1, 0, 0, 0)
		default:
			return summary, fmt.Errorf("read download client: %w", err)
		}
		bump("download_clients", 0, 0, 0, len(plan.skippedClients))
	}

	// Remote path mappings.
	for _, mapping := range plan.remoteMappings {
		var id int64
		err := tx.QueryRowContext(ctx,
			`SELECT id FROM remote_path_mappings WHERE host = ? AND remote_path = ?`,
			mapping.Host, mapping.RemotePath).Scan(&id)
		switch {
		case err == nil:
			bump("remote_path_mappings", 0, 0, 1, 0)
		case errors.Is(err, sql.ErrNoRows):
			res, execErr := tx.ExecContext(ctx,
				`INSERT INTO remote_path_mappings (host, remote_path, local_path) VALUES (?, ?, ?)`,
				mapping.Host, mapping.RemotePath, mapping.LocalPath)
			if execErr != nil {
				return summary, fmt.Errorf("insert remote path mapping %s:%s: %w", mapping.Host, mapping.RemotePath, execErr)
			}
			id, _ = res.LastInsertId()
			if err := recordRow(EntityRemotePathMapping, strconv.FormatInt(id, 10), BatchRowActionCreated, ""); err != nil {
				return summary, err
			}
			bump("remote_path_mappings", 1, 0, 0, 0)
		default:
			return summary, fmt.Errorf("look up remote path mapping: %w", err)
		}
	}

	// Notifications, always stored disabled.
	for _, rec := range plan.notifications {
		var id int64
		err := tx.QueryRowContext(ctx,
			`SELECT id FROM notifications WHERE implementation = ? AND name = ?`,
			rec.Implementation, rec.Name).Scan(&id)
		switch {
		case err == nil:
			bump("notifications", 0, 0, 1, 0)
		case errors.Is(err, sql.ErrNoRows):
			res, execErr := tx.ExecContext(ctx,
				`INSERT INTO notifications
				 (name, implementation, config, tags, enabled, on_grab, on_import, on_upgrade, on_rename,
				  on_movie_added, on_movie_delete, on_movie_file_delete, on_movie_file_delete_upgrade,
				  on_download_failure, on_manual_interaction_required, on_health_issue,
				  include_health_warnings, on_application_update)
				 VALUES (?, ?, ?, '', 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				rec.Name, rec.Implementation, mustJSON(rec.Config),
				rec.OnGrab, rec.OnImport, rec.OnUpgrade, rec.OnRename, rec.OnMovieAdded, rec.OnMovieDelete,
				rec.OnMovieFileDelete, rec.OnMovieFileDeleteUpgrade, rec.OnDownloadFailure,
				rec.OnManualInteractionRequired, rec.OnHealthIssue, rec.IncludeHealthWarnings,
				rec.OnApplicationUpdate)
			if execErr != nil {
				return summary, fmt.Errorf("insert notification %q: %w", rec.Name, execErr)
			}
			id, _ = res.LastInsertId()
			if err := recordRow(EntityNotification, strconv.FormatInt(id, 10), BatchRowActionCreated, ""); err != nil {
				return summary, err
			}
			bump("notifications", 1, 0, 0, 0)
		default:
			return summary, fmt.Errorf("look up notification %q: %w", rec.Name, err)
		}
	}
	bump("notifications", 0, 0, 0, len(plan.skippedNotifs))

	// Subtitle profiles.
	type plannedSubtitleProfile struct {
		id      int64
		created bool
	}
	subtitleProfiles := make([]plannedSubtitleProfile, 0, len(plan.subtitleProfiles))
	createdSubtitleIDs := map[int64]bool{}
	var defaultProfileID int64
	for _, rec := range plan.subtitleProfiles {
		name := strings.TrimSpace(rec.Name)
		var id int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM subtitle_profiles WHERE name = ?`, name).Scan(&id)
		switch {
		case err == nil:
			// Existing rows are only updated when the final default changes.
		case errors.Is(err, sql.ErrNoRows):
			// Insert with no default: the partial unique index allows one default,
			// and the final default is chosen after every profile exists.
			res, execErr := tx.ExecContext(ctx,
				`INSERT INTO subtitle_profiles
				 (name, enabled, languages, kinds, hearing_impaired, original_audio_aware, allow_fallback,
				  cutoff_language, embedded_policy, monitored, revision, created_at, updated_at, is_default)
				 VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?, 1, 1, ?, ?, 0)`,
				name, mustJSON(rec.Languages), mustJSON(rec.Kinds), rec.HearingImpaired,
				rec.OriginalAudioAware, rec.AllowFallback, rec.CutoffLanguage, string(rec.EmbeddedPolicy),
				now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
			if execErr != nil {
				return summary, fmt.Errorf("insert subtitle profile %q: %w", name, execErr)
			}
			id, err = res.LastInsertId()
			if err != nil {
				return summary, fmt.Errorf("insert subtitle profile %q: last insert id: %w", name, err)
			}
			createdSubtitleIDs[id] = true
		default:
			return summary, fmt.Errorf("look up subtitle profile %q: %w", name, err)
		}
		subtitleProfiles = append(subtitleProfiles, plannedSubtitleProfile{id: id, created: createdSubtitleIDs[id]})
		if rec.IsDefault {
			defaultProfileID = id
		}
	}

	if defaultProfileID > 0 {
		previousDefaults := map[int64]bool{}
		rows, err := tx.QueryContext(ctx, `SELECT id, is_default FROM subtitle_profiles`)
		if err != nil {
			return summary, fmt.Errorf("read subtitle profile defaults: %w", err)
		}
		for rows.Next() {
			var id int64
			var isDefault bool
			if err := rows.Scan(&id, &isDefault); err != nil {
				rows.Close()
				return summary, fmt.Errorf("scan subtitle profile default: %w", err)
			}
			previousDefaults[id] = isDefault
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return summary, fmt.Errorf("iterate subtitle profile defaults: %w", err)
		}
		rows.Close()

		oldDefaults := []int64{}
		for id, isDefault := range previousDefaults {
			if isDefault && id != defaultProfileID {
				oldDefaults = append(oldDefaults, id)
			}
		}
		targetChanged := !previousDefaults[defaultProfileID]
		if len(oldDefaults) > 0 || targetChanged {
			// Clear the old default first; the partial unique index rejects a
			// second default row.
			if _, err := tx.ExecContext(ctx,
				`UPDATE subtitle_profiles SET is_default = 0 WHERE is_default = 1 AND id <> ?`,
				defaultProfileID); err != nil {
				return summary, fmt.Errorf("clear previous subtitle default: %w", err)
			}
			if targetChanged {
				if _, err := tx.ExecContext(ctx,
					`UPDATE subtitle_profiles SET is_default = 1 WHERE id = ?`,
					defaultProfileID); err != nil {
					return summary, fmt.Errorf("set default subtitle profile: %w", err)
				}
			}
			// Undo reads batch rows newest-first, so record the old defaults
			// before the new default: the new default is cleared before an old
			// one is restored.
			for _, id := range oldDefaults {
				if err := recordRow(EntitySubtitleProfile, strconv.FormatInt(id, 10), BatchRowActionUpdated, `{"isDefault":true}`); err != nil {
					return summary, err
				}
			}
			if targetChanged && !createdSubtitleIDs[defaultProfileID] {
				if err := recordRow(EntitySubtitleProfile, strconv.FormatInt(defaultProfileID, 10), BatchRowActionUpdated, `{"isDefault":false}`); err != nil {
					return summary, err
				}
			}
		}
	}

	for _, planned := range subtitleProfiles {
		if planned.created {
			if err := recordRow(EntitySubtitleProfile, strconv.FormatInt(planned.id, 10), BatchRowActionCreated, ""); err != nil {
				return summary, err
			}
			bump("subtitle_profiles", 1, 0, 0, 0)
			continue
		}
		bump("subtitle_profiles", 0, 0, 1, 0)
	}

	// Durable Phase 2B title items.
	items := make([]BatchItem, 0, len(plan.movies)+len(plan.shows))
	for _, movie := range plan.movies {
		profileName := movie.SubtitleProfileName
		if strings.TrimSpace(profileName) == "" {
			profileName = assignmentProfileName(plan.assignments, "movie", movie.TmdbID, 0)
		}
		payload, err := json.Marshal(batchItemPayload{
			Kind:                BatchItemKindMovie,
			Movie:               &movie,
			QualityProfileID:    int(profileIDs[strings.ToLower(movie.QualityProfileName)]),
			SubtitleProfileName: profileName,
		})
		if err != nil {
			return summary, fmt.Errorf("encode movie item %q: %w", movie.Title, err)
		}
		items = append(items, BatchItem{
			ItemKind: BatchItemKindMovie,
			ItemKey:  fmt.Sprintf("tmdb:%d", movie.TmdbID),
			Payload:  payload,
			State:    BatchItemStatePending,
		})
	}
	for _, show := range plan.shows {
		profileName := show.SubtitleProfileName
		if strings.TrimSpace(profileName) == "" {
			profileName = assignmentProfileName(plan.assignments, "show", show.TmdbID, show.TvdbID)
		}
		payload, err := json.Marshal(batchItemPayload{
			Kind:                BatchItemKindShow,
			Show:                &show,
			QualityProfileID:    int(profileIDs[strings.ToLower(show.QualityProfileName)]),
			SubtitleProfileName: profileName,
		})
		if err != nil {
			return summary, fmt.Errorf("encode show item %q: %w", show.Title, err)
		}
		items = append(items, BatchItem{
			ItemKind: BatchItemKindShow,
			ItemKey:  showKey(show.TmdbID, show.TvdbID),
			Payload:  payload,
			State:    BatchItemStatePending,
		})
	}
	if err := s.repo.InsertBatchItemsTx(ctx, tx, batchID, items); err != nil {
		return summary, err
	}
	summary.PendingTitles = len(items)
	summary.SecretsChecklist = dedupeSecretHints(plan.needsSecrets)
	summary.Warnings = append(summary.Warnings, plan.warnings...)
	if plan.naming != nil {
		for _, warning := range plan.naming.warnings {
			summary.Warnings = append(summary.Warnings, Warning{
				Category: "naming", Code: warning.Action, Item: warning.Field, Message: warning.Message,
			})
		}
	}

	if len(items) > 0 {
		if err := s.repo.UpdateBatchStateTx(ctx, tx, batchID, BatchStateApplying, &summary, "", nil, nil); err != nil {
			return summary, err
		}
		payload, err := json.Marshal(map[string]int64{"batchId": batchID})
		if err != nil {
			return summary, fmt.Errorf("encode migration work payload: %w", err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE fulfillment_work_items SET state = 'work.done', updated_at = ?
			 WHERE kind = ? AND intent_id = 0 AND state IN ('work.pending', 'work.claimed')`,
			now.Format(time.RFC3339Nano), fulfillment.WorkKindMigrationApply); err != nil {
			return summary, fmt.Errorf("retire stale migration work: %w", err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO fulfillment_work_items
			 (kind, intent_id, payload, state, run_at, attempts, max_attempts, lease_until, last_error, created_at, updated_at)
			 VALUES (?, 0, ?, 'work.pending', ?, 0, 3, NULL, '', ?, ?)`,
			fulfillment.WorkKindMigrationApply, string(payload), now.Format(time.RFC3339Nano),
			now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)); err != nil {
			// The global unique index only allows one active migration item. If one
			// already exists for this applying batch it is ours, so ignore it.
			if !strings.Contains(strings.ToLower(err.Error()), "unique") {
				return summary, fmt.Errorf("enqueue migration apply work: %w", err)
			}
		}
	} else {
		completedAt := now
		if err := s.repo.UpdateBatchStateTx(ctx, tx, batchID, BatchStateCompleted, &summary, "", &completedAt, nil); err != nil {
			return summary, err
		}
	}
	return summary, nil
}

func formatSourceKey(app SourceApp, id int) string {
	return string(app) + ":" + strconv.Itoa(id)
}

func (p *configPlan) selectDownloadClient(key string) *DownloadClientRecord {
	if strings.TrimSpace(key) == "" {
		return nil
	}
	for i := range p.downloadClients {
		if p.downloadClients[i].Key == key {
			return &p.downloadClients[i]
		}
	}
	return nil
}

func (s *Service) hasConfiguredDownloadClient(ctx context.Context, tx *sql.Tx) (bool, error) {
	var host string
	var enabled bool
	err := tx.QueryRowContext(ctx, `SELECT host, enabled FROM qbittorrent_connection WHERE id = 1`).Scan(&host, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read download client state: %w", err)
	}
	return strings.TrimSpace(host) != "" || enabled, nil
}

func assignmentProfileName(assignments []SubtitleAssignmentRecord, mediaType string, tmdbID, tvdbID int) string {
	for _, assignment := range assignments {
		if assignment.MediaType != mediaType {
			continue
		}
		if (assignment.TmdbID > 0 && assignment.TmdbID == tmdbID) ||
			(assignment.TmdbID == 0 && assignment.TvdbID > 0 && assignment.TvdbID == tvdbID) {
			if strings.TrimSpace(assignment.ProfileName) != "" {
				return assignment.ProfileName
			}
			if assignment.ProfileSourceID > 0 {
				return fmt.Sprintf("source-profile-%d", assignment.ProfileSourceID)
			}
		}
	}
	return ""
}

func dedupeSecretHints(in []SecretHint) []SecretHint {
	seen := map[string]bool{}
	out := make([]SecretHint, 0, len(in))
	for _, hint := range in {
		key := hint.Category + "|" + hint.Name + "|" + hint.Implementation + "|" + strings.Join(hint.Fields, ",")
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, hint)
	}
	return out
}

func mustJSON(v any) string {
	encoded, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("migration: encode JSON: %v", err))
	}
	return string(encoded)
}

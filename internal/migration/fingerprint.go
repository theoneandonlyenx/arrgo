package migration

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
)

type fpJSONValue struct {
	JSON any    `json:"json,omitempty"`
	Raw  string `json:"raw,omitempty"`
	Kind string `json:"kind"`
}

type fpNullInt struct {
	Valid bool  `json:"valid"`
	Value int64 `json:"value,omitempty"`
}

type fpNullString struct {
	Valid bool   `json:"valid"`
	Value string `json:"value,omitempty"`
}

type fpNullBool struct {
	Valid bool `json:"valid"`
	Value bool `json:"value,omitempty"`
}

type fpEnvelope struct {
	EntityKind EntityKind `json:"entityKind"`
	Fields     any        `json:"fields"`
}

type fpSeasonMonitored struct {
	SeasonNumber int  `json:"seasonNumber"`
	Monitored    bool `json:"monitored"`
}

type fpEpisodeMonitored struct {
	SeasonNumber  int  `json:"seasonNumber"`
	EpisodeNumber int  `json:"episodeNumber"`
	Monitored     bool `json:"monitored"`
}

type fpFormatItemRef struct {
	Format int64 `json:"format"`
	Score  int   `json:"score"`
}

func fpNullIntFrom(n sql.NullInt64) fpNullInt {
	return fpNullInt{Valid: n.Valid, Value: n.Int64}
}

func fpNullStringFrom(s sql.NullString) fpNullString {
	return fpNullString{Valid: s.Valid, Value: s.String}
}

func fpNullBoolFrom(b sql.NullBool) fpNullBool {
	return fpNullBool{Valid: b.Valid, Value: b.Bool}
}

func fpCanonicalJSON(raw string) fpJSONValue {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fpJSONValue{Kind: "raw", Raw: ""}
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return fpJSONValue{Kind: "raw", Raw: raw}
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return fpJSONValue{Kind: "raw", Raw: raw}
	}
	return fpJSONValue{Kind: "json", JSON: parsed}
}

func fpHash(kind EntityKind, fields any) (string, error) {
	encoded, err := json.Marshal(fpEnvelope{
		EntityKind: kind,
		Fields:     fields,
	})
	if err != nil {
		return "", fmt.Errorf("fingerprint %s: encode canonical payload: %w", kind, err)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

func fpParseIntID(kind EntityKind, entityID string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(entityID), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("fingerprint %s: invalid entity id %q: %w", kind, entityID, err)
	}
	return id, nil
}

// FingerprintEntity queries SQLite directly via q and computes a deterministic
// canonical SHA-256 hex digest over all user-mutable columns for kind/entityID.
// When the row does not exist, it returns ("", false, nil).
func FingerprintEntity(ctx context.Context, q DBTX, kind EntityKind, entityID string) (string, bool, error) {
	if q == nil {
		return "", false, fmt.Errorf("fingerprint %s: query handle is nil", kind)
	}
	switch kind {
	case EntityCustomFormat:
		return fpCustomFormat(ctx, q, entityID)
	case EntityQualityProfile:
		return fpQualityProfile(ctx, q, entityID)
	case EntityRootFolder:
		return fpRootFolder(ctx, q, entityID)
	case EntityNaming:
		return fpNaming(ctx, q, entityID)
	case EntityExclusion:
		return fpExclusion(ctx, q, entityID)
	case EntityImportList:
		return fpImportList(ctx, q, entityID)
	case EntityIndexer:
		return fpIndexer(ctx, q, entityID)
	case EntityDownloadClient:
		return fpDownloadClient(ctx, q, entityID)
	case EntityRemotePathMapping:
		return fpRemotePathMapping(ctx, q, entityID)
	case EntityNotification:
		return fpNotification(ctx, q, entityID)
	case EntitySubtitleProfile:
		return fpSubtitleProfile(ctx, q, entityID)
	case EntitySubtitleAssignment:
		return fpSubtitleAssignment(ctx, q, entityID)
	case EntityMovie:
		return fpMovie(ctx, q, entityID)
	case EntityShow:
		return fpShow(ctx, q, entityID)
	case EntityBlocklist:
		return fpBlocklist(ctx, q, entityID)
	default:
		return "", false, fmt.Errorf("fingerprint: unsupported entity kind %q", kind)
	}
}

func fpCustomFormat(ctx context.Context, q DBTX, entityID string) (string, bool, error) {
	id, err := fpParseIntID(EntityCustomFormat, entityID)
	if err != nil {
		return "", false, err
	}
	var (
		name                string
		includeWhenRenaming bool
		specifications      string
	)
	err = q.QueryRowContext(ctx,
		`SELECT name, include_when_renaming, specifications FROM custom_formats WHERE id = ?`,
		id,
	).Scan(&name, &includeWhenRenaming, &specifications)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("fingerprint custom_format %d: %w", id, err)
	}
	h, err := fpHash(EntityCustomFormat, struct {
		Name                string      `json:"name"`
		IncludeWhenRenaming bool        `json:"includeWhenRenaming"`
		Specifications      fpJSONValue `json:"specifications"`
	}{
		Name:                name,
		IncludeWhenRenaming: includeWhenRenaming,
		Specifications:      fpCanonicalJSON(specifications),
	})
	return h, err == nil, err
}

func fpQualityProfile(ctx context.Context, q DBTX, entityID string) (string, bool, error) {
	id, err := fpParseIntID(EntityQualityProfile, entityID)
	if err != nil {
		return "", false, err
	}
	var (
		name              string
		upgradeAllowed    sql.NullBool
		cutoff            int
		items             string
		policy            string
		policyVersion     int
		formatItems       string
		minFormatScore    int
		cutoffFormatScore int
	)
	err = q.QueryRowContext(ctx,
		`SELECT name, upgrade_allowed, cutoff, items, policy, policy_version, format_items, min_format_score, cutoff_format_score
		 FROM quality_profiles WHERE id = ?`,
		id,
	).Scan(&name, &upgradeAllowed, &cutoff, &items, &policy, &policyVersion, &formatItems, &minFormatScore, &cutoffFormatScore)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("fingerprint quality_profile %d: %w", id, err)
	}
	h, err := fpHash(EntityQualityProfile, struct {
		Name              string      `json:"name"`
		UpgradeAllowed    fpNullBool  `json:"upgradeAllowed"`
		Cutoff            int         `json:"cutoff"`
		Items             fpJSONValue `json:"items"`
		Policy            fpJSONValue `json:"policy"`
		PolicyVersion     int         `json:"policyVersion"`
		FormatItems       fpJSONValue `json:"formatItems"`
		MinFormatScore    int         `json:"minFormatScore"`
		CutoffFormatScore int         `json:"cutoffFormatScore"`
	}{
		Name:              name,
		UpgradeAllowed:    fpNullBoolFrom(upgradeAllowed),
		Cutoff:            cutoff,
		Items:             fpCanonicalJSON(items),
		Policy:            fpCanonicalJSON(policy),
		PolicyVersion:     policyVersion,
		FormatItems:       fpCanonicalJSON(formatItems),
		MinFormatScore:    minFormatScore,
		CutoffFormatScore: cutoffFormatScore,
	})
	return h, err == nil, err
}

func fpRootFolder(ctx context.Context, q DBTX, entityID string) (string, bool, error) {
	id, err := fpParseIntID(EntityRootFolder, entityID)
	if err != nil {
		return "", false, err
	}
	var mediaType, path string
	err = q.QueryRowContext(ctx,
		`SELECT media_type, path FROM root_folders WHERE id = ?`,
		id,
	).Scan(&mediaType, &path)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("fingerprint root_folder %d: %w", id, err)
	}
	h, err := fpHash(EntityRootFolder, struct {
		MediaType string `json:"mediaType"`
		Path      string `json:"path"`
	}{
		MediaType: mediaType,
		Path:      path,
	})
	return h, err == nil, err
}

func fpNaming(ctx context.Context, q DBTX, entityID string) (string, bool, error) {
	key := strings.TrimSpace(entityID)
	if key == "" {
		return "", false, fmt.Errorf("fingerprint naming: setting key is empty")
	}
	var dbKey, value string
	err := q.QueryRowContext(ctx,
		`SELECT key, value FROM settings WHERE key = ?`,
		key,
	).Scan(&dbKey, &value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("fingerprint naming %q: %w", key, err)
	}
	h, err := fpHash(EntityNaming, struct {
		Key   string      `json:"key"`
		Value fpJSONValue `json:"value"`
	}{
		Key:   dbKey,
		Value: fpCanonicalJSON(value),
	})
	return h, err == nil, err
}

func fpExclusion(ctx context.Context, q DBTX, entityID string) (string, bool, error) {
	id, err := fpParseIntID(EntityExclusion, entityID)
	if err != nil {
		return "", false, err
	}
	var (
		mediaType string
		tmdbID    int
		tvdbID    int
		title     string
		year      int
	)
	err = q.QueryRowContext(ctx,
		`SELECT media_type, tmdb_id, tvdb_id, title, year FROM import_exclusions WHERE id = ?`,
		id,
	).Scan(&mediaType, &tmdbID, &tvdbID, &title, &year)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("fingerprint exclusion %d: %w", id, err)
	}
	h, err := fpHash(EntityExclusion, struct {
		MediaType string `json:"mediaType"`
		TmdbID    int    `json:"tmdbId"`
		TvdbID    int    `json:"tvdbId"`
		Title     string `json:"title"`
		Year      int    `json:"year"`
	}{
		MediaType: mediaType,
		TmdbID:    tmdbID,
		TvdbID:    tvdbID,
		Title:     title,
		Year:      year,
	})
	return h, err == nil, err
}

func fpImportList(ctx context.Context, q DBTX, entityID string) (string, bool, error) {
	id, err := fpParseIntID(EntityImportList, entityID)
	if err != nil {
		return "", false, err
	}
	var (
		name                string
		kind                string
		source              string
		mediaType           string
		enabled             bool
		qualityProfileID    int
		rootFolderPath      string
		monitor             string
		searchOnAdd         bool
		syncIntervalMinutes int
	)
	err = q.QueryRowContext(ctx,
		`SELECT name, kind, source, media_type, enabled, quality_profile_id, root_folder_path, monitor, search_on_add, sync_interval_minutes
		 FROM import_lists WHERE id = ?`,
		id,
	).Scan(&name, &kind, &source, &mediaType, &enabled, &qualityProfileID, &rootFolderPath, &monitor, &searchOnAdd, &syncIntervalMinutes)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("fingerprint import_list %d: %w", id, err)
	}
	h, err := fpHash(EntityImportList, struct {
		Name                string `json:"name"`
		Kind                string `json:"kind"`
		Source              string `json:"source"`
		MediaType           string `json:"mediaType"`
		Enabled             bool   `json:"enabled"`
		QualityProfileID    int    `json:"qualityProfileId"`
		RootFolderPath      string `json:"rootFolderPath"`
		Monitor             string `json:"monitor"`
		SearchOnAdd         bool   `json:"searchOnAdd"`
		SyncIntervalMinutes int    `json:"syncIntervalMinutes"`
	}{
		Name:                name,
		Kind:                kind,
		Source:              source,
		MediaType:           mediaType,
		Enabled:             enabled,
		QualityProfileID:    qualityProfileID,
		RootFolderPath:      rootFolderPath,
		Monitor:             monitor,
		SearchOnAdd:         searchOnAdd,
		SyncIntervalMinutes: syncIntervalMinutes,
	})
	return h, err == nil, err
}

func fpIndexer(ctx context.Context, q DBTX, entityID string) (string, bool, error) {
	id, err := fpParseIntID(EntityIndexer, entityID)
	if err != nil {
		return "", false, err
	}
	var (
		kind        string
		name        string
		baseURL     string
		apiKey      string
		cookie      string
		enabled     bool
		categories  string
		rateLimitMs int
		timeoutMs   int
		source      string
		arrApp      string
		arrResource string
	)
	// api_key and cookie are hashed (never stored in plaintext) so re-entering credentials
	// after migration marks the row as user-modified and protects it from undo.
	err = q.QueryRowContext(ctx,
		`SELECT kind, name, base_url, api_key, cookie, enabled, categories, rate_limit_ms, timeout_ms, source, arr_app, arr_resource
		 FROM indexer_configurations WHERE id = ?`,
		id,
	).Scan(&kind, &name, &baseURL, &apiKey, &cookie, &enabled, &categories, &rateLimitMs, &timeoutMs, &source, &arrApp, &arrResource)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("fingerprint indexer %d: %w", id, err)
	}
	h, err := fpHash(EntityIndexer, struct {
		Kind        string      `json:"kind"`
		Name        string      `json:"name"`
		BaseURL     string      `json:"baseUrl"`
		APIKey      string      `json:"apiKey"`
		Cookie      string      `json:"cookie"`
		Enabled     bool        `json:"enabled"`
		Categories  fpJSONValue `json:"categories"`
		RateLimitMs int         `json:"rateLimitMs"`
		TimeoutMs   int         `json:"timeoutMs"`
		Source      string      `json:"source"`
		ArrApp      string      `json:"arrApp"`
		ArrResource fpJSONValue `json:"arrResource"`
	}{
		Kind:        kind,
		Name:        name,
		BaseURL:     baseURL,
		APIKey:      apiKey,
		Cookie:      cookie,
		Enabled:     enabled,
		Categories:  fpCanonicalJSON(categories),
		RateLimitMs: rateLimitMs,
		TimeoutMs:   timeoutMs,
		Source:      source,
		ArrApp:      arrApp,
		ArrResource: fpCanonicalJSON(arrResource),
	})
	return h, err == nil, err
}

func fpDownloadClient(ctx context.Context, q DBTX, entityID string) (string, bool, error) {
	id, err := fpParseIntID(EntityDownloadClient, entityID)
	if err != nil {
		return "", false, err
	}
	var (
		clientType     string
		host           string
		username       string
		apiKey         string
		trackerListURL string
		enabled        bool
	)
	err = q.QueryRowContext(ctx,
		`SELECT client_type, host, username, api_key, tracker_list_url, enabled
		 FROM qbittorrent_connection WHERE id = ?`,
		id,
	).Scan(&clientType, &host, &username, &apiKey, &trackerListURL, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("fingerprint download_client %d: %w", id, err)
	}
	h, err := fpHash(EntityDownloadClient, struct {
		ClientType     string `json:"clientType"`
		Host           string `json:"host"`
		Username       string `json:"username"`
		APIKey         string `json:"apiKey"`
		TrackerListURL string `json:"trackerListUrl"`
		Enabled        bool   `json:"enabled"`
	}{
		ClientType:     clientType,
		Host:           host,
		Username:       username,
		APIKey:         apiKey,
		TrackerListURL: trackerListURL,
		Enabled:        enabled,
	})
	return h, err == nil, err
}

func fpRemotePathMapping(ctx context.Context, q DBTX, entityID string) (string, bool, error) {
	id, err := fpParseIntID(EntityRemotePathMapping, entityID)
	if err != nil {
		return "", false, err
	}
	var host, remotePath, localPath string
	err = q.QueryRowContext(ctx,
		`SELECT host, remote_path, local_path FROM remote_path_mappings WHERE id = ?`,
		id,
	).Scan(&host, &remotePath, &localPath)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("fingerprint remote_path_mapping %d: %w", id, err)
	}
	h, err := fpHash(EntityRemotePathMapping, struct {
		Host       string `json:"host"`
		RemotePath string `json:"remotePath"`
		LocalPath  string `json:"localPath"`
	}{
		Host:       host,
		RemotePath: remotePath,
		LocalPath:  localPath,
	})
	return h, err == nil, err
}

func fpNotification(ctx context.Context, q DBTX, entityID string) (string, bool, error) {
	id, err := fpParseIntID(EntityNotification, entityID)
	if err != nil {
		return "", false, err
	}
	var (
		name                        string
		implementation              string
		config                      string
		tags                        string
		enabled                     bool
		onGrab                      bool
		onImport                    bool
		onUpgrade                   bool
		onRename                    bool
		onMovieAdded                bool
		onMovieDelete               bool
		onMovieFileDelete           bool
		onMovieFileDeleteUpgrade    bool
		onDownloadFailure           bool
		onManualInteractionRequired bool
		onHealthIssue               bool
		includeHealthWarnings       bool
		onApplicationUpdate         bool
	)
	err = q.QueryRowContext(ctx,
		`SELECT name, implementation, config, tags, enabled,
		        on_grab, on_import, on_upgrade, on_rename,
		        on_movie_added, on_movie_delete, on_movie_file_delete, on_movie_file_delete_upgrade,
		        on_download_failure, on_manual_interaction_required,
		        on_health_issue, include_health_warnings, on_application_update
		 FROM notifications WHERE id = ?`,
		id,
	).Scan(
		&name, &implementation, &config, &tags, &enabled,
		&onGrab, &onImport, &onUpgrade, &onRename,
		&onMovieAdded, &onMovieDelete, &onMovieFileDelete, &onMovieFileDeleteUpgrade,
		&onDownloadFailure, &onManualInteractionRequired,
		&onHealthIssue, &includeHealthWarnings, &onApplicationUpdate,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("fingerprint notification %d: %w", id, err)
	}
	h, err := fpHash(EntityNotification, struct {
		Name                        string      `json:"name"`
		Implementation              string      `json:"implementation"`
		Config                      fpJSONValue `json:"config"`
		Tags                        string      `json:"tags"`
		Enabled                     bool        `json:"enabled"`
		OnGrab                      bool        `json:"onGrab"`
		OnImport                    bool        `json:"onImport"`
		OnUpgrade                   bool        `json:"onUpgrade"`
		OnRename                    bool        `json:"onRename"`
		OnMovieAdded                bool        `json:"onMovieAdded"`
		OnMovieDelete               bool        `json:"onMovieDelete"`
		OnMovieFileDelete           bool        `json:"onMovieFileDelete"`
		OnMovieFileDeleteUpgrade    bool        `json:"onMovieFileDeleteUpgrade"`
		OnDownloadFailure           bool        `json:"onDownloadFailure"`
		OnManualInteractionRequired bool        `json:"onManualInteractionRequired"`
		OnHealthIssue               bool        `json:"onHealthIssue"`
		IncludeHealthWarnings       bool        `json:"includeHealthWarnings"`
		OnApplicationUpdate         bool        `json:"onApplicationUpdate"`
	}{
		Name:                        name,
		Implementation:              implementation,
		Config:                      fpCanonicalJSON(config),
		Tags:                        tags,
		Enabled:                     enabled,
		OnGrab:                      onGrab,
		OnImport:                    onImport,
		OnUpgrade:                   onUpgrade,
		OnRename:                    onRename,
		OnMovieAdded:                onMovieAdded,
		OnMovieDelete:               onMovieDelete,
		OnMovieFileDelete:           onMovieFileDelete,
		OnMovieFileDeleteUpgrade:    onMovieFileDeleteUpgrade,
		OnDownloadFailure:           onDownloadFailure,
		OnManualInteractionRequired: onManualInteractionRequired,
		OnHealthIssue:               onHealthIssue,
		IncludeHealthWarnings:       includeHealthWarnings,
		OnApplicationUpdate:         onApplicationUpdate,
	})
	return h, err == nil, err
}

func fpSubtitleProfile(ctx context.Context, q DBTX, entityID string) (string, bool, error) {
	id, err := fpParseIntID(EntitySubtitleProfile, entityID)
	if err != nil {
		return "", false, err
	}
	var (
		name               string
		enabled            bool
		languages          string
		kinds              string
		hearingImpaired    bool
		originalAudioAware bool
		allowFallback      bool
		cutoffLanguage     string
		embeddedPolicy     string
		monitored          bool
		isDefault          bool
	)
	err = q.QueryRowContext(ctx,
		`SELECT name, enabled, languages, kinds, hearing_impaired, original_audio_aware,
		        allow_fallback, cutoff_language, embedded_policy, monitored, is_default
		 FROM subtitle_profiles WHERE id = ?`,
		id,
	).Scan(
		&name, &enabled, &languages, &kinds, &hearingImpaired, &originalAudioAware,
		&allowFallback, &cutoffLanguage, &embeddedPolicy, &monitored, &isDefault,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("fingerprint subtitle_profile %d: %w", id, err)
	}
	h, err := fpHash(EntitySubtitleProfile, struct {
		Name               string      `json:"name"`
		Enabled            bool        `json:"enabled"`
		Languages          fpJSONValue `json:"languages"`
		Kinds              fpJSONValue `json:"kinds"`
		HearingImpaired    bool        `json:"hearingImpaired"`
		OriginalAudioAware bool        `json:"originalAudioAware"`
		AllowFallback      bool        `json:"allowFallback"`
		CutoffLanguage     string      `json:"cutoffLanguage"`
		EmbeddedPolicy     string      `json:"embeddedPolicy"`
		Monitored          bool        `json:"monitored"`
		IsDefault          bool        `json:"isDefault"`
	}{
		Name:               name,
		Enabled:            enabled,
		Languages:          fpCanonicalJSON(languages),
		Kinds:              fpCanonicalJSON(kinds),
		HearingImpaired:    hearingImpaired,
		OriginalAudioAware: originalAudioAware,
		AllowFallback:      allowFallback,
		CutoffLanguage:     cutoffLanguage,
		EmbeddedPolicy:     embeddedPolicy,
		Monitored:          monitored,
		IsDefault:          isDefault,
	})
	return h, err == nil, err
}

func fpSubtitleAssignment(ctx context.Context, q DBTX, entityID string) (string, bool, error) {
	id, err := fpParseIntID(EntitySubtitleAssignment, entityID)
	if err != nil {
		return "", false, err
	}
	var (
		ownerKind string
		ownerID   int64
		profileID int64
		monitored bool
	)
	err = q.QueryRowContext(ctx,
		`SELECT owner_kind, owner_id, profile_id, monitored FROM subtitle_profile_assignments WHERE id = ?`,
		id,
	).Scan(&ownerKind, &ownerID, &profileID, &monitored)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("fingerprint subtitle_assignment %d: %w", id, err)
	}
	h, err := fpHash(EntitySubtitleAssignment, struct {
		OwnerKind string `json:"ownerKind"`
		OwnerID   int64  `json:"ownerId"`
		ProfileID int64  `json:"profileId"`
		Monitored bool   `json:"monitored"`
	}{
		OwnerKind: ownerKind,
		OwnerID:   ownerID,
		ProfileID: profileID,
		Monitored: monitored,
	})
	return h, err == nil, err
}

func fpMovie(ctx context.Context, q DBTX, entityID string) (string, bool, error) {
	id, err := fpParseIntID(EntityMovie, entityID)
	if err != nil {
		return "", false, err
	}
	var (
		tmdbID              int
		title               string
		year                sql.NullInt64
		monitored           sql.NullBool
		qualityProfileID    sql.NullInt64
		rootFolderPath      sql.NullString
		minimumAvailability string
		hasFile             sql.NullBool
		removedAt           sql.NullString
	)
	err = q.QueryRowContext(ctx,
		`SELECT tmdb_id, title, year, monitored, quality_profile_id, root_folder_path, minimum_availability, has_file, removed_at
		 FROM movies WHERE id = ?`,
		id,
	).Scan(&tmdbID, &title, &year, &monitored, &qualityProfileID, &rootFolderPath, &minimumAvailability, &hasFile, &removedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("fingerprint movie %d: %w", id, err)
	}
	h, err := fpHash(EntityMovie, struct {
		TmdbID              int          `json:"tmdbId"`
		Title               string       `json:"title"`
		Year                fpNullInt    `json:"year"`
		Monitored           fpNullBool   `json:"monitored"`
		QualityProfileID    fpNullInt    `json:"qualityProfileId"`
		RootFolderPath      fpNullString `json:"rootFolderPath"`
		MinimumAvailability string       `json:"minimumAvailability"`
		HasFile             fpNullBool   `json:"hasFile"`
		RemovedAt           fpNullString `json:"removedAt"`
	}{
		TmdbID:              tmdbID,
		Title:               title,
		Year:                fpNullIntFrom(year),
		Monitored:           fpNullBoolFrom(monitored),
		QualityProfileID:    fpNullIntFrom(qualityProfileID),
		RootFolderPath:      fpNullStringFrom(rootFolderPath),
		MinimumAvailability: minimumAvailability,
		HasFile:             fpNullBoolFrom(hasFile),
		RemovedAt:           fpNullStringFrom(removedAt),
	})
	return h, err == nil, err
}

func fpShow(ctx context.Context, q DBTX, entityID string) (string, bool, error) {
	id, err := fpParseIntID(EntityShow, entityID)
	if err != nil {
		return "", false, err
	}
	var (
		tmdbID           int
		tvdbID           sql.NullInt64
		title            string
		year             sql.NullInt64
		monitored        bool
		qualityProfileID int
		rootFolderPath   sql.NullString
		watchOrder       string
		monitoringMode   string
		startFromSeason  sql.NullInt64
		startFromEpisode sql.NullInt64
		seriesType       string
		nextCount        sql.NullInt64
	)
	err = q.QueryRowContext(ctx,
		`SELECT tmdb_id, tvdb_id, title, year, monitored, quality_profile_id, root_folder_path,
		        watch_order, monitoring_mode, start_from_season, start_from_episode, series_type, next_count
		 FROM shows WHERE id = ?`,
		id,
	).Scan(
		&tmdbID, &tvdbID, &title, &year, &monitored, &qualityProfileID, &rootFolderPath,
		&watchOrder, &monitoringMode, &startFromSeason, &startFromEpisode, &seriesType, &nextCount,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("fingerprint show %d: %w", id, err)
	}

	seasonRows, err := q.QueryContext(ctx,
		`SELECT season_number, monitored FROM seasons WHERE show_id = ? ORDER BY season_number ASC`,
		id,
	)
	if err != nil {
		return "", false, fmt.Errorf("fingerprint show %d seasons: %w", id, err)
	}
	seasons := []fpSeasonMonitored{}
	for seasonRows.Next() {
		var s fpSeasonMonitored
		if err := seasonRows.Scan(&s.SeasonNumber, &s.Monitored); err != nil {
			seasonRows.Close()
			return "", false, fmt.Errorf("fingerprint show %d scan season: %w", id, err)
		}
		seasons = append(seasons, s)
	}
	if err := seasonRows.Err(); err != nil {
		seasonRows.Close()
		return "", false, fmt.Errorf("fingerprint show %d iterate seasons: %w", id, err)
	}
	seasonRows.Close()

	epRows, err := q.QueryContext(ctx,
		`SELECT season_number, episode_number, monitored FROM episodes WHERE show_id = ? ORDER BY season_number ASC, episode_number ASC`,
		id,
	)
	if err != nil {
		return "", false, fmt.Errorf("fingerprint show %d episodes: %w", id, err)
	}
	episodes := []fpEpisodeMonitored{}
	for epRows.Next() {
		var ep fpEpisodeMonitored
		if err := epRows.Scan(&ep.SeasonNumber, &ep.EpisodeNumber, &ep.Monitored); err != nil {
			epRows.Close()
			return "", false, fmt.Errorf("fingerprint show %d scan episode: %w", id, err)
		}
		episodes = append(episodes, ep)
	}
	if err := epRows.Err(); err != nil {
		epRows.Close()
		return "", false, fmt.Errorf("fingerprint show %d iterate episodes: %w", id, err)
	}
	epRows.Close()

	h, err := fpHash(EntityShow, struct {
		TmdbID           int                  `json:"tmdbId"`
		TvdbID           fpNullInt            `json:"tvdbId"`
		Title            string               `json:"title"`
		Year             fpNullInt            `json:"year"`
		Monitored        bool                 `json:"monitored"`
		QualityProfileID int                  `json:"qualityProfileId"`
		RootFolderPath   fpNullString         `json:"rootFolderPath"`
		WatchOrder       string               `json:"watchOrder"`
		MonitoringMode   string               `json:"monitoringMode"`
		StartFromSeason  fpNullInt            `json:"startFromSeason"`
		StartFromEpisode fpNullInt            `json:"startFromEpisode"`
		SeriesType       string               `json:"seriesType"`
		NextCount        fpNullInt            `json:"nextCount"`
		Seasons          []fpSeasonMonitored  `json:"seasons"`
		Episodes         []fpEpisodeMonitored `json:"episodes"`
	}{
		TmdbID:           tmdbID,
		TvdbID:           fpNullIntFrom(tvdbID),
		Title:            title,
		Year:             fpNullIntFrom(year),
		Monitored:        monitored,
		QualityProfileID: qualityProfileID,
		RootFolderPath:   fpNullStringFrom(rootFolderPath),
		WatchOrder:       watchOrder,
		MonitoringMode:   monitoringMode,
		StartFromSeason:  fpNullIntFrom(startFromSeason),
		StartFromEpisode: fpNullIntFrom(startFromEpisode),
		SeriesType:       seriesType,
		NextCount:        fpNullIntFrom(nextCount),
		Seasons:          seasons,
		Episodes:         episodes,
	})
	return h, err == nil, err
}

func fpBlocklist(ctx context.Context, q DBTX, entityID string) (string, bool, error) {
	id, err := fpParseIntID(EntityBlocklist, entityID)
	if err != nil {
		return "", false, err
	}
	var (
		intentID             int64
		canonicalHash        string
		originatingAttemptID sql.NullInt64
		classificationReason string
		expiresAt            sql.NullString
		actor                string
	)
	err = q.QueryRowContext(ctx,
		`SELECT intent_id, canonical_hash, originating_attempt_id, classification_reason, expires_at, actor
		 FROM fulfillment_release_blacklists WHERE id = ?`,
		id,
	).Scan(&intentID, &canonicalHash, &originatingAttemptID, &classificationReason, &expiresAt, &actor)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("fingerprint blocklist %d: %w", id, err)
	}
	h, err := fpHash(EntityBlocklist, struct {
		IntentID             int64        `json:"intentId"`
		CanonicalHash        string       `json:"canonicalHash"`
		OriginatingAttemptID fpNullInt    `json:"originatingAttemptId"`
		ClassificationReason string       `json:"classificationReason"`
		ExpiresAt            fpNullString `json:"expiresAt"`
		Actor                string       `json:"actor"`
	}{
		IntentID:             intentID,
		CanonicalHash:        canonicalHash,
		OriginatingAttemptID: fpNullIntFrom(originatingAttemptID),
		ClassificationReason: classificationReason,
		ExpiresAt:            fpNullStringFrom(expiresAt),
		Actor:                actor,
	})
	return h, err == nil, err
}

// HasProtectedMediaTx reports whether a movie or show is linked to any row in
// fulfillment_verified_media_files or fulfillment_imported_media_files. Undo must
// never delete a title or media record once verified/imported media exists.
func HasProtectedMediaTx(ctx context.Context, q DBTX, kind EntityKind, entityID string) (bool, error) {
	if q == nil {
		return false, fmt.Errorf("protected media check %s: query handle is nil", kind)
	}
	switch kind {
	case EntityMovie:
		return fpMovieHasProtectedMedia(ctx, q, entityID)
	case EntityShow:
		return fpShowHasProtectedMedia(ctx, q, entityID)
	default:
		return false, nil
	}
}

func fpMovieHasProtectedMedia(ctx context.Context, q DBTX, entityID string) (bool, error) {
	id, err := fpParseIntID(EntityMovie, entityID)
	if err != nil {
		return false, err
	}
	var (
		tmdbID   int
		intentID sql.NullInt64
	)
	err = q.QueryRowContext(ctx, `SELECT tmdb_id, fulfillment_intent_id FROM movies WHERE id = ?`, id).Scan(&tmdbID, &intentID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("protected media movie %d: %w", id, err)
	}

	var intentVal int64
	if intentID.Valid && intentID.Int64 > 0 {
		intentVal = intentID.Int64
	}
	movieKey := ""
	if tmdbID > 0 {
		movieKey = fmt.Sprintf("tmdb:%d", tmdbID)
	}
	if intentVal == 0 && movieKey == "" {
		return false, nil
	}

	var protected bool
	err = q.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM fulfillment_verified_media_files v
			WHERE (? > 0 AND v.intent_id = ?)
			   OR (? <> '' AND v.intent_id IN (
					SELECT id FROM fulfillment_intents WHERE media_type = 'movie' AND external_key = ?
			   ))
		) OR EXISTS(
			SELECT 1 FROM fulfillment_imported_media_files im
			WHERE (? > 0 AND im.intent_id = ?)
			   OR (? <> '' AND im.intent_id IN (
					SELECT id FROM fulfillment_intents WHERE media_type = 'movie' AND external_key = ?
			   ))
		)`,
		intentVal, intentVal, movieKey, movieKey,
		intentVal, intentVal, movieKey, movieKey,
	).Scan(&protected)
	if err != nil {
		return false, fmt.Errorf("protected media movie %d query: %w", id, err)
	}
	return protected, nil
}

func fpShowHasProtectedMedia(ctx context.Context, q DBTX, entityID string) (bool, error) {
	id, err := fpParseIntID(EntityShow, entityID)
	if err != nil {
		return false, err
	}
	var (
		tmdbID   int
		intentID sql.NullInt64
	)
	err = q.QueryRowContext(ctx, `SELECT tmdb_id, fulfillment_intent_id FROM shows WHERE id = ?`, id).Scan(&tmdbID, &intentID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("protected media show %d: %w", id, err)
	}

	var intentVal int64
	if intentID.Valid && intentID.Int64 > 0 {
		intentVal = intentID.Int64
	}
	showKey := ""
	episodePrefix := ""
	if tmdbID > 0 {
		showKey = fmt.Sprintf("tmdb:%d", tmdbID)
		episodePrefix = fmt.Sprintf("tmdb:%d:%%", tmdbID)
	}
	if intentVal == 0 && tmdbID <= 0 {
		return false, nil
	}

	var protected bool
	err = q.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM fulfillment_verified_media_files v
			WHERE (? > 0 AND v.intent_id = ?)
			   OR (? > 0 AND v.show_tmdb_id = ?)
			   OR (? > 0 AND v.intent_id IN (
					SELECT id FROM fulfillment_intents
					WHERE (media_type = 'episode' AND external_key LIKE ?)
					   OR (media_type = 'show' AND external_key = ?)
			   ))
		) OR EXISTS(
			SELECT 1 FROM fulfillment_imported_media_files im
			WHERE (? > 0 AND im.intent_id = ?)
			   OR (? > 0 AND im.show_tmdb_id = ?)
			   OR (? > 0 AND im.intent_id IN (
					SELECT id FROM fulfillment_intents
					WHERE (media_type = 'episode' AND external_key LIKE ?)
					   OR (media_type = 'show' AND external_key = ?)
			   ))
		)`,
		intentVal, intentVal, tmdbID, tmdbID, tmdbID, episodePrefix, showKey,
		intentVal, intentVal, tmdbID, tmdbID, tmdbID, episodePrefix, showKey,
	).Scan(&protected)
	if err != nil {
		return false, fmt.Errorf("protected media show %d query: %w", id, err)
	}
	return protected, nil
}

// IsEntityInUseTx reports whether deleting kind/entityID during undo would break
// surviving references (movies, shows, import lists, quality profiles, or subtitle assignments).
func IsEntityInUseTx(ctx context.Context, q DBTX, kind EntityKind, entityID string) (bool, error) {
	if q == nil {
		return false, fmt.Errorf("entity in-use check %s: query handle is nil", kind)
	}
	switch kind {
	case EntityQualityProfile:
		return fpQualityProfileInUse(ctx, q, entityID)
	case EntityRootFolder:
		return fpRootFolderInUse(ctx, q, entityID)
	case EntityCustomFormat:
		return fpCustomFormatInUse(ctx, q, entityID)
	case EntitySubtitleProfile:
		return fpSubtitleProfileInUse(ctx, q, entityID)
	default:
		return false, nil
	}
}

func fpQualityProfileInUse(ctx context.Context, q DBTX, entityID string) (bool, error) {
	id, err := fpParseIntID(EntityQualityProfile, entityID)
	if err != nil {
		return false, err
	}
	var inUse bool
	err = q.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM movies WHERE removed_at IS NULL AND quality_profile_id = ?)
		    OR EXISTS(SELECT 1 FROM shows WHERE quality_profile_id = ?)
		    OR EXISTS(SELECT 1 FROM import_lists WHERE quality_profile_id = ?)`,
		id, id, id,
	).Scan(&inUse)
	if err != nil {
		return false, fmt.Errorf("check quality_profile %d in use: %w", id, err)
	}
	return inUse, nil
}

func fpRootFolderInUse(ctx context.Context, q DBTX, entityID string) (bool, error) {
	id, err := fpParseIntID(EntityRootFolder, entityID)
	if err != nil {
		return false, err
	}
	var folderPath string
	err = q.QueryRowContext(ctx, `SELECT path FROM root_folders WHERE id = ?`, id).Scan(&folderPath)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load root_folder %d: %w", id, err)
	}
	target := filepath.Clean(strings.TrimSpace(folderPath))

	rows, err := q.QueryContext(ctx, `
		SELECT root_folder_path FROM movies WHERE removed_at IS NULL AND root_folder_path IS NOT NULL AND root_folder_path <> ''
		UNION
		SELECT root_folder_path FROM shows WHERE root_folder_path IS NOT NULL AND root_folder_path <> ''
		UNION
		SELECT root_folder_path FROM import_lists WHERE root_folder_path <> ''`)
	if err != nil {
		return false, fmt.Errorf("check root_folder %d in use: %w", id, err)
	}
	defer rows.Close()

	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return false, fmt.Errorf("scan root_folder %d reference: %w", id, err)
		}
		if filepath.Clean(strings.TrimSpace(p)) == target {
			return true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("iterate root_folder %d references: %w", id, err)
	}
	return false, nil
}

func fpCustomFormatInUse(ctx context.Context, q DBTX, entityID string) (bool, error) {
	id, err := fpParseIntID(EntityCustomFormat, entityID)
	if err != nil {
		return false, err
	}
	rows, err := q.QueryContext(ctx, `SELECT format_items FROM quality_profiles WHERE format_items <> '' AND format_items <> '[]'`)
	if err != nil {
		return false, fmt.Errorf("check custom_format %d in use: %w", id, err)
	}
	defer rows.Close()

	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return false, fmt.Errorf("scan quality_profiles format_items: %w", err)
		}
		var refs []fpFormatItemRef
		if err := json.Unmarshal([]byte(raw), &refs); err != nil {
			return false, fmt.Errorf("decode quality_profiles format_items: %w", err)
		}
		for _, ref := range refs {
			if ref.Format == id {
				return true, nil
			}
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("iterate quality_profiles format_items: %w", err)
	}
	return false, nil
}

func fpSubtitleProfileInUse(ctx context.Context, q DBTX, entityID string) (bool, error) {
	id, err := fpParseIntID(EntitySubtitleProfile, entityID)
	if err != nil {
		return false, err
	}
	var inUse bool
	err = q.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM subtitle_profile_assignments WHERE profile_id = ?)`,
		id,
	).Scan(&inUse)
	if err != nil {
		return false, fmt.Errorf("check subtitle_profile %d in use: %w", id, err)
	}
	return inUse, nil
}

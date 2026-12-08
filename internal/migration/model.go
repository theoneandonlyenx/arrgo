// Package migration implements read-only capture, normalization, deduplication,
// atomic config import, durable title adoption, and safe undo for migrating
// from existing *arr setups (Radarr v5, Sonarr v4, Prowlarr, Bazarr, qBittorrent).
package migration

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/naming"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/subtitles"
)

// SourceApp identifies an external application that ArrGo can capture from.
type SourceApp string

const (
	SourceRadarr      SourceApp = "radarr"
	SourceSonarr      SourceApp = "sonarr"
	SourceProwlarr    SourceApp = "prowlarr"
	SourceBazarr      SourceApp = "bazarr"
	SourceQBittorrent SourceApp = "qbittorrent"
)

// Valid reports whether a is a supported migration source application.
func (a SourceApp) Valid() bool {
	switch a {
	case SourceRadarr, SourceSonarr, SourceProwlarr, SourceBazarr, SourceQBittorrent:
		return true
	}
	return false
}

// SourceMode distinguishes live HTTP API capture from backup zip extraction.
type SourceMode string

const (
	SourceModeAPI     SourceMode = "api"
	SourceModeArchive SourceMode = "archive"
)

// Valid reports whether m is a supported snapshot capture mode.
func (m SourceMode) Valid() bool {
	return m == SourceModeAPI || m == SourceModeArchive
}

// BatchState tracks the lifecycle of one migration apply run.
type BatchState string

const (
	BatchStatePending             BatchState = "pending"
	BatchStateApplying            BatchState = "applying"
	BatchStateCompleted           BatchState = "completed"
	BatchStateCompletedWithErrors BatchState = "completed_with_errors"
	BatchStateFailed              BatchState = "failed"
	BatchStateUndone              BatchState = "undone"
)

// BatchItemKind identifies durable per-title work queue entries in Phase 2B.
type BatchItemKind string

const (
	BatchItemKindMovie BatchItemKind = "movie"
	BatchItemKindShow  BatchItemKind = "show"
)

// BatchItemState tracks a single title item inside a migration batch.
type BatchItemState string

const (
	BatchItemStatePending  BatchItemState = "pending"
	BatchItemStateImported BatchItemState = "imported"
	BatchItemStateExisting BatchItemState = "existing"
	BatchItemStateSkipped  BatchItemState = "skipped"
	BatchItemStateFailed   BatchItemState = "failed"
)

// BatchRowAction records whether a batch created a new row or updated a singleton.
type BatchRowAction string

const (
	BatchRowActionCreated BatchRowAction = "created"
	BatchRowActionUpdated BatchRowAction = "updated"
)

// EntityKind identifies rows recorded in migration_batch_rows for undo provenance.
type EntityKind string

const (
	EntityCustomFormat       EntityKind = "custom_format"
	EntityQualityProfile     EntityKind = "quality_profile"
	EntityRootFolder         EntityKind = "root_folder"
	EntityNaming             EntityKind = "naming"
	EntityExclusion          EntityKind = "exclusion"
	EntityImportList         EntityKind = "import_list"
	EntityIndexer            EntityKind = "indexer"
	EntityDownloadClient     EntityKind = "download_client"
	EntityRemotePathMapping  EntityKind = "remote_path_mapping"
	EntityNotification       EntityKind = "notification"
	EntitySubtitleProfile    EntityKind = "subtitle_profile"
	EntitySubtitleAssignment EntityKind = "subtitle_assignment"
	EntityMovie              EntityKind = "movie"
	EntityShow               EntityKind = "show"
	EntityBlocklist          EntityKind = "blocklist"
)

// UndoReverseOrder defines the strict reverse-dependency order used when undoing
// a migration batch so foreign-key and usage invariants are preserved.
var UndoReverseOrder = []EntityKind{
	EntitySubtitleAssignment,
	EntitySubtitleProfile,
	EntityBlocklist,
	EntityMovie,
	EntityShow,
	EntityImportList,
	EntityExclusion,
	EntityNotification,
	EntityIndexer,
	EntityRemotePathMapping,
	EntityDownloadClient,
	EntityQualityProfile,
	EntityCustomFormat,
	EntityRootFolder,
	EntityNaming,
}

// Settings deep-link paths surfaced in the post-import secrets checklist.
const (
	SettingsPathIndexers      = "#settings/indexers"
	SettingsPathConnections   = "#settings/connections"
	SettingsPathNotifications = "#settings/notifications"
	SettingsPathLists         = "#settings/lists"
	SettingsPathSubtitles     = "#settings/subtitles"
)

// LiveSourceRequest holds ephemeral credentials for a single read-only live API
// snapshot. Credentials must never be persisted to SQLite or written to logs.
type LiveSourceRequest struct {
	SourceApp SourceApp `json:"sourceApp"`
	URL       string    `json:"url"`
	APIKey    string    `json:"apiKey,omitempty"`
	Username  string    `json:"username,omitempty"`
	Password  string    `json:"password,omitempty"`
}

// SourceReader extracts a canonical, secret-free SnapshotPayload from a live
// external application or a safely extracted backup archive directory.
type SourceReader interface {
	ReadLive(ctx context.Context, req LiveSourceRequest) (*SnapshotPayload, error)
	ReadArchive(ctx context.Context, archiveDir string) (*SnapshotPayload, error)
}

// Snapshot is one persisted Phase 1 read-only capture stored in migration_snapshots.
type Snapshot struct {
	ID            int64            `json:"id"`
	SourceApp     SourceApp        `json:"sourceApp"`
	SourceMode    SourceMode       `json:"sourceMode"`
	SourceLabel   string           `json:"sourceLabel"`
	SourceVersion string           `json:"sourceVersion"`
	Payload       *SnapshotPayload `json:"payload,omitempty"`
	Summary       SnapshotSummary  `json:"summary"`
	CreatedAt     time.Time        `json:"createdAt"`
}

// SnapshotSummary holds counts, warnings, omitted items, and secret hints for
// fast listing without loading the full payload.
type SnapshotSummary struct {
	Movies                int           `json:"movies"`
	MovieFiles            int           `json:"movieFiles"`
	Shows                 int           `json:"shows"`
	Episodes              int           `json:"episodes"`
	EpisodeFiles          int           `json:"episodeFiles"`
	CustomFormats         int           `json:"customFormats"`
	QualityProfiles       int           `json:"qualityProfiles"`
	RootFolders           int           `json:"rootFolders"`
	HasNaming             bool          `json:"hasNaming"`
	Exclusions            int           `json:"exclusions"`
	Blocklist             int           `json:"blocklist"`
	ImportLists           int           `json:"importLists"`
	Indexers              int           `json:"indexers"`
	DownloadClients       int           `json:"downloadClients"`
	RemotePathMappings    int           `json:"remotePathMappings"`
	Notifications         int           `json:"notifications"`
	SubtitleProfiles      int           `json:"subtitleProfiles"`
	SubtitleAssignments   int           `json:"subtitleAssignments"`
	SubtitleProviderHints int           `json:"subtitleProviderHints"`
	WarningCount          int           `json:"warningCount"`
	OmittedCount          int           `json:"omittedCount"`
	NeedsSecretsCount     int           `json:"needsSecretsCount"`
	Warnings              []Warning     `json:"warnings,omitempty"`
	OmittedItems          []OmittedItem `json:"omittedItems,omitempty"`
	NeedsSecrets          []SecretHint  `json:"needsSecrets,omitempty"`
}

// SnapshotPayload is the canonical, strictly secret-free capture produced by
// every SourceReader.
type SnapshotPayload struct {
	SourceApp             SourceApp                  `json:"sourceApp"`
	SourceVersion         string                     `json:"sourceVersion,omitempty"`
	Movies                []MovieRecord              `json:"movies,omitempty"`
	Shows                 []ShowRecord               `json:"shows,omitempty"`
	CustomFormats         []CustomFormatRecord       `json:"customFormats,omitempty"`
	QualityProfiles       []QualityProfileRecord     `json:"qualityProfiles,omitempty"`
	RootFolders           []RootFolderRecord         `json:"rootFolders,omitempty"`
	Naming                *NamingRecord              `json:"naming,omitempty"`
	Exclusions            []ExclusionRecord          `json:"exclusions,omitempty"`
	Blocklist             []BlocklistRecord          `json:"blocklist,omitempty"`
	ImportLists           []ImportListRecord         `json:"importLists,omitempty"`
	Indexers              []IndexerRecord            `json:"indexers,omitempty"`
	DownloadClients       []DownloadClientRecord     `json:"downloadClients,omitempty"`
	RemotePathMappings    []RemotePathMappingRecord  `json:"remotePathMappings,omitempty"`
	Notifications         []NotificationRecord       `json:"notifications,omitempty"`
	SubtitleProfiles      []SubtitleProfileRecord    `json:"subtitleProfiles,omitempty"`
	SubtitleAssignments   []SubtitleAssignmentRecord `json:"subtitleAssignments,omitempty"`
	SubtitleProviderHints []SubtitleProviderHint     `json:"subtitleProviderHints,omitempty"`
	Warnings              []Warning                  `json:"warnings,omitempty"`
	OmittedItems          []OmittedItem              `json:"omittedItems,omitempty"`
	NeedsSecrets          []SecretHint               `json:"needsSecrets,omitempty"`
}

// Summarize computes a SnapshotSummary from p.
func (p *SnapshotPayload) Summarize() SnapshotSummary {
	if p == nil {
		return SnapshotSummary{}
	}
	movieFiles := 0
	for i := range p.Movies {
		if p.Movies[i].MovieFile != nil {
			movieFiles++
		}
	}
	episodes := 0
	episodeFiles := 0
	for i := range p.Shows {
		episodes += len(p.Shows[i].Episodes)
		episodeFiles += len(p.Shows[i].EpisodeFiles)
	}
	omittedCount := 0
	for _, o := range p.OmittedItems {
		if o.Count > 0 {
			omittedCount += o.Count
		} else {
			omittedCount++
		}
	}
	return SnapshotSummary{
		Movies:                len(p.Movies),
		MovieFiles:            movieFiles,
		Shows:                 len(p.Shows),
		Episodes:              episodes,
		EpisodeFiles:          episodeFiles,
		CustomFormats:         len(p.CustomFormats),
		QualityProfiles:       len(p.QualityProfiles),
		RootFolders:           len(p.RootFolders),
		HasNaming:             p.Naming != nil,
		Exclusions:            len(p.Exclusions),
		Blocklist:             len(p.Blocklist),
		ImportLists:           len(p.ImportLists),
		Indexers:              len(p.Indexers),
		DownloadClients:       len(p.DownloadClients),
		RemotePathMappings:    len(p.RemotePathMappings),
		Notifications:         len(p.Notifications),
		SubtitleProfiles:      len(p.SubtitleProfiles),
		SubtitleAssignments:   len(p.SubtitleAssignments),
		SubtitleProviderHints: len(p.SubtitleProviderHints),
		WarningCount:          len(p.Warnings),
		OmittedCount:          omittedCount,
		NeedsSecretsCount:     len(p.NeedsSecrets),
		Warnings:              append([]Warning(nil), p.Warnings...),
		OmittedItems:          append([]OmittedItem(nil), p.OmittedItems...),
		NeedsSecrets:          append([]SecretHint(nil), p.NeedsSecrets...),
	}
}

type MovieRecord struct {
	SourceID                int              `json:"sourceId,omitempty"`
	TmdbID                  int              `json:"tmdbId"`
	ImdbID                  string           `json:"imdbId,omitempty"`
	Title                   string           `json:"title"`
	Year                    int              `json:"year,omitempty"`
	Monitored               bool             `json:"monitored"`
	MinimumAvailability     string           `json:"minimumAvailability,omitempty"`
	QualityProfileSourceID  int              `json:"qualityProfileSourceId,omitempty"`
	QualityProfileName      string           `json:"qualityProfileName,omitempty"`
	RootFolderPath          string           `json:"rootFolderPath,omitempty"`
	Path                    string           `json:"path,omitempty"`
	MovieFile               *MovieFileRecord `json:"movieFile,omitempty"`
	SubtitleProfileSourceID int              `json:"subtitleProfileSourceId,omitempty"`
	SubtitleProfileName     string           `json:"subtitleProfileName,omitempty"`
}

type MovieFileRecord struct {
	SourceID        int    `json:"sourceId,omitempty"`
	RelativePath    string `json:"relativePath,omitempty"`
	Path            string `json:"path,omitempty"`
	SizeBytes       int64  `json:"sizeBytes,omitempty"`
	QualityID       int    `json:"qualityId,omitempty"`
	QualityName     string `json:"qualityName,omitempty"`
	SourceQualityID int    `json:"sourceQualityId,omitempty"`
	ReleaseGroup    string `json:"releaseGroup,omitempty"`
	SceneName       string `json:"sceneName,omitempty"`
	Edition         string `json:"edition,omitempty"`
}

type ShowRecord struct {
	SourceID                int                 `json:"sourceId,omitempty"`
	TmdbID                  int                 `json:"tmdbId,omitempty"`
	TvdbID                  int                 `json:"tvdbId,omitempty"`
	ImdbID                  string              `json:"imdbId,omitempty"`
	Title                   string              `json:"title"`
	Year                    int                 `json:"year,omitempty"`
	Monitored               bool                `json:"monitored"`
	SeriesType              string              `json:"seriesType,omitempty"`
	SeasonFolder            bool                `json:"seasonFolder,omitempty"`
	QualityProfileSourceID  int                 `json:"qualityProfileSourceId,omitempty"`
	QualityProfileName      string              `json:"qualityProfileName,omitempty"`
	RootFolderPath          string              `json:"rootFolderPath,omitempty"`
	Path                    string              `json:"path,omitempty"`
	Seasons                 []SeasonRecord      `json:"seasons,omitempty"`
	Episodes                []EpisodeRecord     `json:"episodes,omitempty"`
	EpisodeFiles            []EpisodeFileRecord `json:"episodeFiles,omitempty"`
	SubtitleProfileSourceID int                 `json:"subtitleProfileSourceId,omitempty"`
	SubtitleProfileName     string              `json:"subtitleProfileName,omitempty"`
}

type SeasonRecord struct {
	SeasonNumber int  `json:"seasonNumber"`
	Monitored    bool `json:"monitored"`
}

type EpisodeRecord struct {
	SourceID              int    `json:"sourceId,omitempty"`
	SeasonNumber          int    `json:"seasonNumber"`
	EpisodeNumber         int    `json:"episodeNumber"`
	AbsoluteEpisodeNumber int    `json:"absoluteEpisodeNumber,omitempty"`
	Title                 string `json:"title,omitempty"`
	AirDate               string `json:"airDate,omitempty"`
	Monitored             bool   `json:"monitored"`
	HasFile               bool   `json:"hasFile"`
	EpisodeFileSourceID   int    `json:"episodeFileSourceId,omitempty"`
}

type EpisodeFileRecord struct {
	SourceID        int    `json:"sourceId,omitempty"`
	SeasonNumber    int    `json:"seasonNumber"`
	EpisodeNumbers  []int  `json:"episodeNumbers,omitempty"`
	RelativePath    string `json:"relativePath,omitempty"`
	Path            string `json:"path,omitempty"`
	SizeBytes       int64  `json:"sizeBytes,omitempty"`
	QualityID       int    `json:"qualityId,omitempty"`
	QualityName     string `json:"qualityName,omitempty"`
	SourceQualityID int    `json:"sourceQualityId,omitempty"`
	ReleaseGroup    string `json:"releaseGroup,omitempty"`
	SceneName       string `json:"sceneName,omitempty"`
}

type CustomFormatRecord struct {
	SourceApp                       SourceApp                     `json:"sourceApp,omitempty"`
	SourceID                        int                           `json:"sourceId,omitempty"`
	Name                            string                        `json:"name"`
	IncludeCustomFormatWhenRenaming bool                          `json:"includeCustomFormatWhenRenaming"`
	Specifications                  []indexer.FormatSpecification `json:"specifications"`
}

type QualityProfileRecord struct {
	SourceApp         SourceApp                    `json:"sourceApp,omitempty"`
	SourceID          int                          `json:"sourceId,omitempty"`
	Name              string                       `json:"name"`
	UpgradeAllowed    bool                         `json:"upgradeAllowed"`
	Cutoff            int                          `json:"cutoff"`
	Items             []quality.QualityProfileItem `json:"items"`
	MinFormatScore    int                          `json:"minFormatScore"`
	CutoffFormatScore int                          `json:"cutoffFormatScore"`
	FormatScores      []QualityProfileFormatScore  `json:"formatScores,omitempty"`
	Warnings          []string                     `json:"warnings,omitempty"`
}

type QualityProfileFormatScore struct {
	SourceFormatID int    `json:"sourceFormatId,omitempty"`
	FormatName     string `json:"formatName,omitempty"`
	Score          int    `json:"score"`
}

type RootFolderRecord struct {
	SourceApp SourceApp `json:"sourceApp,omitempty"`
	MediaType string    `json:"mediaType"`
	Path      string    `json:"path"`
}

type NamingRecord struct {
	SourceApp               SourceApp       `json:"sourceApp,omitempty"`
	Config                  naming.Config   `json:"config"`
	HasMovie                bool            `json:"hasMovie,omitempty"`
	HasSeries               bool            `json:"hasSeries,omitempty"`
	RenameMovies            bool            `json:"renameMovies,omitempty"`
	RenameEpisodes          bool            `json:"renameEpisodes,omitempty"`
	OriginalMovieFolder     string          `json:"originalMovieFolder,omitempty"`
	OriginalMovieFile       string          `json:"originalMovieFile,omitempty"`
	OriginalSeriesFolder    string          `json:"originalSeriesFolder,omitempty"`
	OriginalSeasonFolder    string          `json:"originalSeasonFolder,omitempty"`
	OriginalStandardEpisode string          `json:"originalStandardEpisode,omitempty"`
	OriginalDailyEpisode    string          `json:"originalDailyEpisode,omitempty"`
	OriginalAnimeEpisode    string          `json:"originalAnimeEpisode,omitempty"`
	Warnings                []NamingWarning `json:"warnings,omitempty"`
}

type NamingWarning struct {
	Field   string `json:"field"`
	Token   string `json:"token,omitempty"`
	Action  string `json:"action"` // "dropped", "adapted", "fallback"
	Message string `json:"message"`
}

type ExclusionRecord struct {
	SourceApp SourceApp `json:"sourceApp,omitempty"`
	MediaType string    `json:"mediaType"`
	TmdbID    int       `json:"tmdbId,omitempty"`
	TvdbID    int       `json:"tvdbId,omitempty"`
	Title     string    `json:"title"`
	Year      int       `json:"year,omitempty"`
}

type BlocklistRecord struct {
	SourceApp      SourceApp `json:"sourceApp,omitempty"`
	MediaType      string    `json:"mediaType"`
	MovieTmdbID    int       `json:"movieTmdbId,omitempty"`
	ShowTmdbID     int       `json:"showTmdbId,omitempty"`
	ShowTvdbID     int       `json:"showTvdbId,omitempty"`
	SeasonNumber   int       `json:"seasonNumber,omitempty"`
	EpisodeNumbers []int     `json:"episodeNumbers,omitempty"`
	SourceTitle    string    `json:"sourceTitle"`
	Protocol       string    `json:"protocol,omitempty"`
	CanonicalHash  string    `json:"canonicalHash,omitempty"`
	Message        string    `json:"message,omitempty"`
	Skipped        bool      `json:"skipped,omitempty"`
	SkipReason     string    `json:"skipReason,omitempty"`
}

type ImportListRecord struct {
	SourceApp              SourceApp `json:"sourceApp,omitempty"`
	SourceID               int       `json:"sourceId,omitempty"`
	Name                   string    `json:"name"`
	Implementation         string    `json:"implementation,omitempty"`
	Kind                   string    `json:"kind,omitempty"`
	Source                 string    `json:"source,omitempty"`
	MediaType              string    `json:"mediaType"`
	Enabled                bool      `json:"enabled"`
	QualityProfileSourceID int       `json:"qualityProfileSourceId,omitempty"`
	QualityProfileName     string    `json:"qualityProfileName,omitempty"`
	RootFolderPath         string    `json:"rootFolderPath,omitempty"`
	Monitor                string    `json:"monitor,omitempty"`
	SearchOnAdd            bool      `json:"searchOnAdd"`
	SyncIntervalMinutes    int       `json:"syncIntervalMinutes,omitempty"`
	NeedsSecrets           []string  `json:"needsSecrets,omitempty"`
	Skipped                bool      `json:"skipped,omitempty"`
	SkipReason             string    `json:"skipReason,omitempty"`
}

type IndexerRecord struct {
	Key            string    `json:"key,omitempty"`
	SourceApp      SourceApp `json:"sourceApp,omitempty"`
	SourceID       int       `json:"sourceId,omitempty"`
	Name           string    `json:"name"`
	Kind           string    `json:"kind"`
	Implementation string    `json:"implementation,omitempty"`
	Protocol       string    `json:"protocol,omitempty"`
	BaseURL        string    `json:"baseUrl,omitempty"`
	Categories     []string  `json:"categories,omitempty"`
	Enabled        bool      `json:"enabled"`
	MergedFrom     []string  `json:"mergedFrom,omitempty"`
	NeedsSecrets   []string  `json:"needsSecrets,omitempty"`
	Skipped        bool      `json:"skipped,omitempty"`
	SkipReason     string    `json:"skipReason,omitempty"`
}

type DownloadClientRecord struct {
	Key            string    `json:"key,omitempty"`
	SourceApp      SourceApp `json:"sourceApp,omitempty"`
	SourceID       int       `json:"sourceId,omitempty"`
	Name           string    `json:"name"`
	ClientType     string    `json:"clientType"`
	Implementation string    `json:"implementation,omitempty"`
	Protocol       string    `json:"protocol,omitempty"`
	Host           string    `json:"host,omitempty"`
	Username       string    `json:"username,omitempty"`
	Category       string    `json:"category,omitempty"`
	SavePath       string    `json:"savePath,omitempty"`
	Enabled        bool      `json:"enabled"`
	MergedFrom     []string  `json:"mergedFrom,omitempty"`
	NeedsSecrets   []string  `json:"needsSecrets,omitempty"`
	Skipped        bool      `json:"skipped,omitempty"`
	SkipReason     string    `json:"skipReason,omitempty"`
}

type RemotePathMappingRecord struct {
	SourceApp  SourceApp `json:"sourceApp,omitempty"`
	Host       string    `json:"host"`
	RemotePath string    `json:"remotePath"`
	LocalPath  string    `json:"localPath"`
}

type NotificationRecord struct {
	Key                         string         `json:"key,omitempty"`
	SourceApp                   SourceApp      `json:"sourceApp,omitempty"`
	SourceID                    int            `json:"sourceId,omitempty"`
	Name                        string         `json:"name"`
	Implementation              string         `json:"implementation"`
	SourceImplementation        string         `json:"sourceImplementation,omitempty"`
	Config                      map[string]any `json:"config,omitempty"`
	OnGrab                      bool           `json:"onGrab"`
	OnImport                    bool           `json:"onImport"`
	OnUpgrade                   bool           `json:"onUpgrade"`
	OnRename                    bool           `json:"onRename"`
	OnMovieAdded                bool           `json:"onMovieAdded"`
	OnMovieDelete               bool           `json:"onMovieDelete"`
	OnMovieFileDelete           bool           `json:"onMovieFileDelete"`
	OnMovieFileDeleteUpgrade    bool           `json:"onMovieFileDeleteForUpgrade"`
	OnDownloadFailure           bool           `json:"onDownloadFailure"`
	OnManualInteractionRequired bool           `json:"onManualInteractionRequired"`
	OnHealthIssue               bool           `json:"onHealthIssue"`
	IncludeHealthWarnings       bool           `json:"includeHealthWarnings"`
	OnApplicationUpdate         bool           `json:"onApplicationUpdate"`
	NeedsSecrets                []string       `json:"needsSecrets,omitempty"`
	Skipped                     bool           `json:"skipped,omitempty"`
	SkipReason                  string         `json:"skipReason,omitempty"`
}

type SubtitleProfileRecord struct {
	SourceApp          SourceApp                `json:"sourceApp,omitempty"`
	SourceID           int                      `json:"sourceId,omitempty"`
	Name               string                   `json:"name"`
	Languages          []subtitles.Language     `json:"languages"`
	Kinds              []subtitles.TrackKind    `json:"kinds"`
	HearingImpaired    bool                     `json:"hearingImpaired"`
	OriginalAudioAware bool                     `json:"originalAudioAware"`
	AllowFallback      bool                     `json:"allowFallback"`
	CutoffLanguage     string                   `json:"cutoffLanguage,omitempty"`
	EmbeddedPolicy     subtitles.EmbeddedPolicy `json:"embeddedPolicy"`
	IsDefault          bool                     `json:"isDefault"`
}

type SubtitleAssignmentRecord struct {
	SourceApp       SourceApp `json:"sourceApp,omitempty"`
	MediaType       string    `json:"mediaType"`
	TmdbID          int       `json:"tmdbId,omitempty"`
	TvdbID          int       `json:"tvdbId,omitempty"`
	ProfileSourceID int       `json:"profileSourceId,omitempty"`
	ProfileName     string    `json:"profileName,omitempty"`
}

type SubtitleProviderHint struct {
	SourceApp    SourceApp `json:"sourceApp,omitempty"`
	Name         string    `json:"name"`
	Kind         string    `json:"kind"`
	Enabled      bool      `json:"enabled"`
	NeedsSecrets []string  `json:"needsSecrets,omitempty"`
	Note         string    `json:"note,omitempty"`
}

type Warning struct {
	Category string `json:"category"`
	Code     string `json:"code"`
	Item     string `json:"item,omitempty"`
	Message  string `json:"message"`
}

type OmittedItem struct {
	SourceApp SourceApp `json:"sourceApp,omitempty"`
	Category  string    `json:"category"`
	Count     int       `json:"count"`
	Reason    string    `json:"reason"`
}

type SecretHint struct {
	Category       string   `json:"category"`
	Name           string   `json:"name"`
	Implementation string   `json:"implementation,omitempty"`
	Fields         []string `json:"fields"`
	SettingsPath   string   `json:"settingsPath,omitempty"`
}

// RootPathMapping translates a source root folder prefix to a local ArrGo root
// folder prefix during preview and apply.
type RootPathMapping struct {
	OldRoot string `json:"oldRoot"`
	NewRoot string `json:"newRoot"`
}

// ApplyRootMappings translates path using the longest whole-component OldRoot
// match in mappings. Unmatched paths are returned unchanged.
func ApplyRootMappings(path string, mappings []RootPathMapping) (string, bool) {
	raw := strings.TrimSpace(path)
	if raw == "" || len(mappings) == 0 {
		return path, false
	}
	cleanPath := filepath.Clean(raw)
	bestLen := -1
	result := path
	remapped := false
	for _, m := range mappings {
		oldRoot := strings.TrimSpace(m.OldRoot)
		newRoot := strings.TrimSpace(m.NewRoot)
		if oldRoot == "" || newRoot == "" {
			continue
		}
		oldClean := filepath.Clean(oldRoot)
		newClean := filepath.Clean(newRoot)
		if len(oldClean) <= bestLen {
			continue
		}
		if cleanPath == oldClean {
			bestLen = len(oldClean)
			result = newClean
			remapped = true
			continue
		}
		prefix := oldClean
		if !strings.HasSuffix(prefix, string(filepath.Separator)) {
			prefix += string(filepath.Separator)
		}
		if strings.HasPrefix(cleanPath, prefix) {
			rest := strings.TrimPrefix(cleanPath, prefix)
			bestLen = len(oldClean)
			result = filepath.Join(newClean, rest)
			remapped = true
		}
	}
	return result, remapped
}

// Selection expresses what the operator chose to import in Phase 2.
type Selection struct {
	SnapshotIDs               []int64           `json:"snapshotIds"`
	RootMappings              []RootPathMapping `json:"rootMappings,omitempty"`
	IncludeCustomFormats      bool              `json:"includeCustomFormats"`
	IncludeQualityProfiles    bool              `json:"includeQualityProfiles"`
	IncludeRootFolders        bool              `json:"includeRootFolders"`
	IncludeNaming             bool              `json:"includeNaming"`
	IncludeExclusions         bool              `json:"includeExclusions"`
	IncludeBlocklist          bool              `json:"includeBlocklist"`
	IncludeImportLists        bool              `json:"includeImportLists"`
	IncludeIndexers           bool              `json:"includeIndexers"`
	IncludeRemotePathMappings bool              `json:"includeRemotePathMappings"`
	IncludeNotifications      bool              `json:"includeNotifications"`
	IncludeSubtitleProfiles   bool              `json:"includeSubtitleProfiles"`
	IncludeMovies             bool              `json:"includeMovies"`
	IncludeShows              bool              `json:"includeShows"`

	// Optional item-level filters; an empty slice includes all items in an enabled category.
	CustomFormatNames    []string `json:"customFormatNames,omitempty"`
	QualityProfileNames  []string `json:"qualityProfileNames,omitempty"`
	RootFolderPaths      []string `json:"rootFolderPaths,omitempty"`
	IndexerKeys          []string `json:"indexerKeys,omitempty"`
	NotificationKeys     []string `json:"notificationKeys,omitempty"`
	ImportListNames      []string `json:"importListNames,omitempty"`
	SubtitleProfileNames []string `json:"subtitleProfileNames,omitempty"`
	MovieTmdbIDs         []int    `json:"movieTmdbIds,omitempty"`
	ShowKeys             []string `json:"showKeys,omitempty"`

	// Single download client constraint (qbittorrent_connection id=1):
	// an empty SelectedDownloadClientKey skips download client import.
	SelectedDownloadClientKey string `json:"selectedDownloadClientKey,omitempty"`
	OverwriteExistingClient   bool   `json:"overwriteExistingClient,omitempty"`
}

// PreviewItemStatus describes what apply will do for a previewed item.
type PreviewItemStatus string

const (
	PreviewStatusNew      PreviewItemStatus = "new"
	PreviewStatusExisting PreviewItemStatus = "existing"
	PreviewStatusUpdate   PreviewItemStatus = "update"
	PreviewStatusSkipped  PreviewItemStatus = "skipped"
	PreviewStatusConflict PreviewItemStatus = "conflict"
)

type PreviewItem struct {
	Key            string            `json:"key"`
	Name           string            `json:"name"`
	Detail         string            `json:"detail,omitempty"`
	SourceApps     []SourceApp       `json:"sourceApps,omitempty"`
	MergedFrom     []string          `json:"mergedFrom,omitempty"`
	Status         PreviewItemStatus `json:"status"`
	Reason         string            `json:"reason,omitempty"`
	NeedsSecrets   []string          `json:"needsSecrets,omitempty"`
	PausedByPolicy bool              `json:"pausedByPolicy,omitempty"`
}

type PreviewRootFolder struct {
	MediaType  string            `json:"mediaType"`
	SourcePath string            `json:"sourcePath"`
	TargetPath string            `json:"targetPath"`
	Exists     bool              `json:"exists"`
	Status     PreviewItemStatus `json:"status"`
	Reason     string            `json:"reason,omitempty"`
}

type PreviewNaming struct {
	Available bool              `json:"available"`
	Config    *naming.Config    `json:"config,omitempty"`
	Warnings  []NamingWarning   `json:"warnings,omitempty"`
	Status    PreviewItemStatus `json:"status"`
}

type PreviewDownloadClients struct {
	HasExistingClient  bool                   `json:"hasExistingClient"`
	ExistingClientType string                 `json:"existingClientType,omitempty"`
	ExistingClientHost string                 `json:"existingClientHost,omitempty"`
	Candidates         []DownloadClientRecord `json:"candidates"`
	Skipped            []DownloadClientRecord `json:"skipped,omitempty"`
}

// Preview is the merged, deduplicated Phase 2 dry-run plan returned by /preview.
type Preview struct {
	SnapshotIDs          []int64                `json:"snapshotIds"`
	RootMappings         []RootPathMapping      `json:"rootMappings,omitempty"`
	CustomFormats        []PreviewItem          `json:"customFormats"`
	QualityProfiles      []PreviewItem          `json:"qualityProfiles"`
	RootFolders          []PreviewRootFolder    `json:"rootFolders"`
	Naming               PreviewNaming          `json:"naming"`
	Exclusions           []PreviewItem          `json:"exclusions"`
	Blocklist            []PreviewItem          `json:"blocklist"`
	ImportLists          []PreviewItem          `json:"importLists"`
	Indexers             []IndexerRecord        `json:"indexers"`
	SkippedIndexers      []IndexerRecord        `json:"skippedIndexers,omitempty"`
	DownloadClients      PreviewDownloadClients `json:"downloadClients"`
	RemotePathMappings   []PreviewItem          `json:"remotePathMappings"`
	Notifications        []NotificationRecord   `json:"notifications"`
	SkippedNotifications []NotificationRecord   `json:"skippedNotifications,omitempty"`
	SubtitleProfiles     []PreviewItem          `json:"subtitleProfiles"`
	SubtitleProviders    []SubtitleProviderHint `json:"subtitleProviders,omitempty"`
	Movies               []PreviewItem          `json:"movies"`
	Shows                []PreviewItem          `json:"shows"`
	Warnings             []Warning              `json:"warnings"`
	OmittedItems         []OmittedItem          `json:"omittedItems"`
	NeedsSecrets         []SecretHint           `json:"needsSecrets"`
}

type CategoryCounts struct {
	Created  int `json:"created"`
	Updated  int `json:"updated"`
	Existing int `json:"existing"`
	Skipped  int `json:"skipped"`
	Failed   int `json:"failed"`
}

type BatchSummary struct {
	TotalCreated     int                       `json:"totalCreated"`
	TotalUpdated     int                       `json:"totalUpdated"`
	TotalExisting    int                       `json:"totalExisting"`
	TotalSkipped     int                       `json:"totalSkipped"`
	TotalFailed      int                       `json:"totalFailed"`
	PendingTitles    int                       `json:"pendingTitles"`
	CompletedTitles  int                       `json:"completedTitles"`
	ByCategory       map[string]CategoryCounts `json:"byCategory,omitempty"`
	SecretsChecklist []SecretHint              `json:"secretsChecklist,omitempty"`
	Warnings         []Warning                 `json:"warnings,omitempty"`
}

// Batch is one migration apply run stored in migration_batches.
type Batch struct {
	ID          int64        `json:"id"`
	State       BatchState   `json:"state"`
	SnapshotIDs []int64      `json:"snapshotIds"`
	Selection   Selection    `json:"selection"`
	Summary     BatchSummary `json:"summary"`
	Error       string       `json:"error,omitempty"`
	CanUndo     bool         `json:"canUndo"`
	CreatedAt   time.Time    `json:"createdAt"`
	UpdatedAt   time.Time    `json:"updatedAt"`
	CompletedAt *time.Time   `json:"completedAt,omitempty"`
	UndoneAt    *time.Time   `json:"undoneAt,omitempty"`
	Items       []BatchItem  `json:"items,omitempty"`
}

// BatchItem is one durable per-title work queue item in migration_batch_items.
type BatchItem struct {
	ID        int64           `json:"id"`
	BatchID   int64           `json:"batchId"`
	ItemKind  BatchItemKind   `json:"itemKind"`
	ItemKey   string          `json:"itemKey"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	State     BatchItemState  `json:"state"`
	Reason    string          `json:"reason,omitempty"`
	EntityID  int64           `json:"entityId,omitempty"`
	UpdatedAt time.Time       `json:"updatedAt"`
}

// BatchRow records one row created or updated by a batch for safe undo verification.
type BatchRow struct {
	ID                 int64          `json:"id"`
	BatchID            int64          `json:"batchId"`
	EntityKind         EntityKind     `json:"entityKind"`
	EntityID           string         `json:"entityId"`
	Action             BatchRowAction `json:"action"`
	CreatedFingerprint string         `json:"createdFingerprint"`
	PreviousState      string         `json:"previousState,omitempty"`
	CreatedAt          time.Time      `json:"createdAt"`
}

// UndoEntityCounts summarizes undo outcomes for one entity kind.
type UndoEntityCounts struct {
	Removed            int `json:"removed"`
	Restored           int `json:"restored"`
	KeptModified       int `json:"keptModified"`
	KeptProtectedMedia int `json:"keptProtectedMedia"`
	KeptInUse          int `json:"keptInUse"`
	AlreadyDeleted     int `json:"alreadyDeleted"`
}

// UndoReport is returned by UndoBatch with per-entity-kind outcomes.
type UndoReport struct {
	BatchID            int64                       `json:"batchId"`
	UndoneAt           time.Time                   `json:"undoneAt"`
	TotalRemoved       int                         `json:"totalRemoved"`
	TotalRestored      int                         `json:"totalRestored"`
	TotalKeptModified  int                         `json:"totalKeptModified"`
	TotalKeptProtected int                         `json:"totalKeptProtected"`
	TotalKeptInUse     int                         `json:"totalKeptInUse"`
	TotalAlreadyGone   int                         `json:"totalAlreadyGone"`
	ByEntity           map[string]UndoEntityCounts `json:"byEntity"`
	Warnings           []string                    `json:"warnings,omitempty"`
}

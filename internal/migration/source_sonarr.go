package migration

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/importlists"
	"github.com/theoneandonlyenx/arrgo/internal/naming"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

// SonarrReader extracts read-only, secret-free migration snapshots from a live
// Sonarr v4 instance or an extracted Sonarr v4 backup archive.
type SonarrReader struct {
	httpClient *http.Client
}

var _ SourceReader = (*SonarrReader)(nil)

// NewSonarrReader constructs a Sonarr v4 SourceReader. When httpClient is nil,
// a default client with a sane timeout is used.
func NewSonarrReader(httpClient *http.Client) *SonarrReader {
	return &SonarrReader{httpClient: httpClient}
}

type sonarrAPIStatus struct {
	Version string `json:"version"`
}

type sonarrAPICustomFormat struct {
	ID                              int             `json:"id"`
	Name                            string          `json:"name"`
	IncludeCustomFormatWhenRenaming bool            `json:"includeCustomFormatWhenRenaming"`
	Specifications                  json.RawMessage `json:"specifications"`
}

type sonarrAPIQualityProfile struct {
	ID                int                    `json:"id"`
	Name              string                 `json:"name"`
	UpgradeAllowed    bool                   `json:"upgradeAllowed"`
	UpgradesAllowed   *bool                  `json:"upgradesAllowed,omitempty"`
	Cutoff            int                    `json:"cutoff"`
	Items             []SourceProfileItem    `json:"items"`
	MinFormatScore    int                    `json:"minFormatScore"`
	CutoffFormatScore int                    `json:"cutoffFormatScore"`
	FormatItems       []arrProfileFormatItem `json:"formatItems"`
}

type sonarrAPIRootFolder struct {
	ID   int    `json:"id"`
	Path string `json:"path"`
}

type sonarrAPINamingConfig struct {
	RenameEpisodes        bool   `json:"renameEpisodes"`
	StandardEpisodeFormat string `json:"standardEpisodeFormat"`
	DailyEpisodeFormat    string `json:"dailyEpisodeFormat"`
	AnimeEpisodeFormat    string `json:"animeEpisodeFormat"`
	SeriesFolderFormat    string `json:"seriesFolderFormat"`
	SeasonFolderFormat    string `json:"seasonFolderFormat"`
}

type sonarrAPIExclusion struct {
	ID     int    `json:"id"`
	TvdbID int    `json:"tvdbId"`
	TmdbID int    `json:"tmdbId"`
	Title  string `json:"title"`
}

type sonarrAPISeason struct {
	SeasonNumber int  `json:"seasonNumber"`
	Monitored    bool `json:"monitored"`
}

type sonarrAPISeries struct {
	ID               int               `json:"id"`
	TmdbID           int               `json:"tmdbId"`
	TvdbID           int               `json:"tvdbId"`
	ImdbID           string            `json:"imdbId"`
	Title            string            `json:"title"`
	Year             int               `json:"year"`
	Monitored        bool              `json:"monitored"`
	SeriesType       string            `json:"seriesType"`
	SeasonFolder     bool              `json:"seasonFolder"`
	Seasons          []sonarrAPISeason `json:"seasons"`
	QualityProfileID int               `json:"qualityProfileId"`
	Path             string            `json:"path"`
	RootFolderPath   string            `json:"rootFolderPath"`
}

type sonarrAPIEpisode struct {
	ID                    int    `json:"id"`
	SeriesID              int    `json:"seriesId"`
	SeasonNumber          int    `json:"seasonNumber"`
	EpisodeNumber         int    `json:"episodeNumber"`
	AbsoluteEpisodeNumber int    `json:"absoluteEpisodeNumber"`
	Title                 string `json:"title"`
	AirDate               string `json:"airDate"`
	Monitored             bool   `json:"monitored"`
	HasFile               bool   `json:"hasFile"`
	EpisodeFileID         int    `json:"episodeFileId"`
}

type sonarrAPIEpisodeFile struct {
	ID           int             `json:"id"`
	SeriesID     int             `json:"seriesId"`
	SeasonNumber int             `json:"seasonNumber"`
	RelativePath string          `json:"relativePath"`
	Path         string          `json:"path"`
	Size         int64           `json:"size"`
	Quality      json.RawMessage `json:"quality"`
	ReleaseGroup string          `json:"releaseGroup"`
	SceneName    string          `json:"sceneName"`
}

type sonarrAPIBlocklistItem struct {
	ID              int    `json:"id"`
	SeriesID        int    `json:"seriesId"`
	EpisodeIDs      []int  `json:"episodeIds"`
	SourceTitle     string `json:"sourceTitle"`
	Protocol        string `json:"protocol"`
	Message         string `json:"message"`
	TorrentInfoHash string `json:"torrentInfoHash"`
}

type sonarrAPIImportList struct {
	ID                 int           `json:"id"`
	Name               string        `json:"name"`
	Implementation     string        `json:"implementation"`
	Enabled            bool          `json:"enabled"`
	EnableAutomaticAdd bool          `json:"enableAutomaticAdd"`
	QualityProfileID   int           `json:"qualityProfileId"`
	RootFolderPath     string        `json:"rootFolderPath"`
	ShouldMonitor      string        `json:"shouldMonitor"`
	Monitor            string        `json:"monitor"`
	SearchForMissing   bool          `json:"searchForMissingEpisodes"`
	MinRefreshInterval string        `json:"minRefreshInterval"`
	Fields             []arrAPIField `json:"fields"`
}

type sonarrAPIIndexer struct {
	ID             int           `json:"id"`
	Name           string        `json:"name"`
	Implementation string        `json:"implementation"`
	ConfigContract string        `json:"configContract"`
	Protocol       string        `json:"protocol"`
	Fields         []arrAPIField `json:"fields"`
}

type sonarrAPIDownloadClient struct {
	ID             int           `json:"id"`
	Name           string        `json:"name"`
	Implementation string        `json:"implementation"`
	ConfigContract string        `json:"configContract"`
	Protocol       string        `json:"protocol"`
	Enable         bool          `json:"enable"`
	Fields         []arrAPIField `json:"fields"`
}

type sonarrAPIRemotePathMapping struct {
	ID         int    `json:"id"`
	Host       string `json:"host"`
	RemotePath string `json:"remotePath"`
	LocalPath  string `json:"localPath"`
}

type sonarrAPINotification struct {
	ID                            int           `json:"id"`
	Name                          string        `json:"name"`
	Implementation                string        `json:"implementation"`
	Fields                        []arrAPIField `json:"fields"`
	OnGrab                        bool          `json:"onGrab"`
	OnDownload                    bool          `json:"onDownload"`
	OnImport                      bool          `json:"onImport"`
	OnUpgrade                     bool          `json:"onUpgrade"`
	OnRename                      bool          `json:"onRename"`
	OnSeriesAdd                   bool          `json:"onSeriesAdd"`
	OnSeriesDelete                bool          `json:"onSeriesDelete"`
	OnEpisodeFileDelete           bool          `json:"onEpisodeFileDelete"`
	OnEpisodeFileDeleteForUpgrade bool          `json:"onEpisodeFileDeleteForUpgrade"`
	OnDownloadFailure             bool          `json:"onDownloadFailure"`
	OnImportFailure               bool          `json:"onImportFailure"`
	OnManualInteractionRequired   bool          `json:"onManualInteractionRequired"`
	OnHealthIssue                 bool          `json:"onHealthIssue"`
	OnHealth                      bool          `json:"onHealth"`
	IncludeHealthWarnings         bool          `json:"includeHealthWarnings"`
	OnApplicationUpdate           bool          `json:"onApplicationUpdate"`
}

type sonarrSeriesLookup struct {
	TmdbID int
	TvdbID int
}

type sonarrEpisodeLookup struct {
	SeasonNumber  int
	EpisodeNumber int
}

// ReadLive connects read-only (HTTP GET with X-Api-Key) to a live Sonarr v4
// instance and produces a secret-free SnapshotPayload.
func (r *SonarrReader) ReadLive(ctx context.Context, req LiveSourceRequest) (*SnapshotPayload, error) {
	baseURL, err := arrNormalizeBaseURL(req.URL)
	if err != nil {
		return nil, fmt.Errorf("sonarr live capture: %w", err)
	}
	client := arrNewHTTPClient(r.httpClient)
	apiKey := req.APIKey

	var status sonarrAPIStatus
	if _, err := arrGetJSON(ctx, client, baseURL, "/api/v3/system/status", apiKey, &status); err != nil {
		return nil, fmt.Errorf("sonarr system status: %w", err)
	}

	payload := &SnapshotPayload{
		SourceApp:     SourceSonarr,
		SourceVersion: strings.TrimSpace(status.Version),
	}

	// Custom Formats
	cfNames := make(map[int]string)
	var rawCFs []json.RawMessage
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/customformat", apiKey, &rawCFs); err != nil {
		return nil, fmt.Errorf("sonarr custom formats: %w", err)
	} else if ok {
		for _, elem := range rawCFs {
			var wire sonarrAPICustomFormat
			if err := json.Unmarshal(elem, &wire); err != nil {
				payload.Warnings = append(payload.Warnings, Warning{
					Category: "custom_formats",
					Code:     "decode_failed",
					Message:  fmt.Sprintf("skipped unreadable custom format: %v", err),
				})
				continue
			}
			rec, err := arrDecodeCustomFormatSpecs(quality.AppSonarr, SourceSonarr, wire.ID, wire.Name, wire.IncludeCustomFormatWhenRenaming, wire.Specifications)
			if err != nil {
				payload.Warnings = append(payload.Warnings, Warning{
					Category: "custom_formats",
					Code:     "unsupported_specification",
					Item:     wire.Name,
					Message:  fmt.Sprintf("skipped custom format %q: %v", wire.Name, err),
				})
				continue
			}
			payload.CustomFormats = append(payload.CustomFormats, rec)
			cfNames[rec.SourceID] = rec.Name
		}
	}

	// Quality Profiles
	qpNames := make(map[int]string)
	var apiProfiles []sonarrAPIQualityProfile
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/qualityprofile", apiKey, &apiProfiles); err != nil {
		return nil, fmt.Errorf("sonarr quality profiles: %w", err)
	} else if ok {
		for _, ap := range apiProfiles {
			upgradeAllowed := ap.UpgradeAllowed
			if ap.UpgradesAllowed != nil {
				upgradeAllowed = *ap.UpgradesAllowed
			}
			rec := arrMapQualityProfile(SourceSonarr, ap.ID, ap.Name, upgradeAllowed, ap.Cutoff, ap.Items, ap.MinFormatScore, ap.CutoffFormatScore, ap.FormatItems, cfNames)
			payload.QualityProfiles = append(payload.QualityProfiles, rec)
			qpNames[rec.SourceID] = rec.Name
		}
	}

	// Root Folders
	var apiRoots []sonarrAPIRootFolder
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/rootfolder", apiKey, &apiRoots); err != nil {
		return nil, fmt.Errorf("sonarr root folders: %w", err)
	} else if ok {
		for _, rf := range apiRoots {
			p := strings.TrimSpace(rf.Path)
			if p == "" {
				continue
			}
			payload.RootFolders = append(payload.RootFolders, RootFolderRecord{
				SourceApp: SourceSonarr,
				MediaType: "series",
				Path:      p,
			})
		}
	}

	// Naming Config
	var apiNaming sonarrAPINamingConfig
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/config/naming", apiKey, &apiNaming); err != nil {
		return nil, fmt.Errorf("sonarr naming config: %w", err)
	} else if ok {
		sonarrApplyNaming(payload, apiNaming.RenameEpisodes, apiNaming.SeriesFolderFormat, apiNaming.SeasonFolderFormat, apiNaming.StandardEpisodeFormat, apiNaming.DailyEpisodeFormat, apiNaming.AnimeEpisodeFormat)
	}

	// Import List Exclusions
	var apiExclusions []sonarrAPIExclusion
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/importlistexclusion", apiKey, &apiExclusions); err != nil {
		return nil, fmt.Errorf("sonarr exclusions: %w", err)
	} else if ok {
		for _, ex := range apiExclusions {
			if ex.TvdbID <= 0 && ex.TmdbID <= 0 {
				continue
			}
			payload.Exclusions = append(payload.Exclusions, ExclusionRecord{
				SourceApp: SourceSonarr,
				MediaType: "show",
				TmdbID:    ex.TmdbID,
				TvdbID:    ex.TvdbID,
				Title:     strings.TrimSpace(ex.Title),
			})
		}
	}

	// Series + Episodes + EpisodeFiles
	var apiSeries []sonarrAPISeries
	if _, err := arrGetJSON(ctx, client, baseURL, "/api/v3/series", apiKey, &apiSeries); err != nil {
		return nil, fmt.Errorf("sonarr series: %w", err)
	}

	seriesLookup := make(map[int]sonarrSeriesLookup, len(apiSeries))
	episodeLookup := make(map[int]sonarrEpisodeLookup)

	for _, as := range apiSeries {
		if as.TvdbID <= 0 && as.TmdbID <= 0 {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "shows",
				Code:     "missing_external_ids",
				Item:     as.Title,
				Message:  fmt.Sprintf("skipped series %q (id=%d) with neither TVDB nor TMDb ID", as.Title, as.ID),
			})
			continue
		}
		seriesLookup[as.ID] = sonarrSeriesLookup{TmdbID: as.TmdbID, TvdbID: as.TvdbID}

		rootPath := strings.TrimSpace(as.RootFolderPath)
		if rootPath == "" {
			rootPath = arrInferRootFolder(as.Path, payload.RootFolders)
		}

		seasons := make([]SeasonRecord, 0, len(as.Seasons))
		for _, s := range as.Seasons {
			seasons = append(seasons, SeasonRecord{
				SeasonNumber: s.SeasonNumber,
				Monitored:    s.Monitored,
			})
		}
		sort.Slice(seasons, func(i, j int) bool {
			return seasons[i].SeasonNumber < seasons[j].SeasonNumber
		})

		var apiEpisodes []sonarrAPIEpisode
		epEndpoint := fmt.Sprintf("/api/v3/episode?seriesId=%d", as.ID)
		if _, err := arrGetJSON(ctx, client, baseURL, epEndpoint, apiKey, &apiEpisodes); err != nil {
			return nil, fmt.Errorf("sonarr episodes for series %d: %w", as.ID, err)
		}

		var apiEpisodeFiles []sonarrAPIEpisodeFile
		efEndpoint := fmt.Sprintf("/api/v3/episodefile?seriesId=%d", as.ID)
		if ok, err := arrGetOptionalJSON(ctx, client, baseURL, efEndpoint, apiKey, &apiEpisodeFiles); err != nil {
			return nil, fmt.Errorf("sonarr episode files for series %d: %w", as.ID, err)
		} else if !ok {
			apiEpisodeFiles = nil
		}

		episodes, epByFileID := sonarrBuildEpisodes(apiEpisodes, episodeLookup)
		epFiles := sonarrBuildEpisodeFiles(payload, as.Title, as.Path, apiEpisodeFiles, epByFileID)

		payload.Shows = append(payload.Shows, ShowRecord{
			SourceID:               as.ID,
			TmdbID:                 as.TmdbID,
			TvdbID:                 as.TvdbID,
			ImdbID:                 strings.TrimSpace(as.ImdbID),
			Title:                  strings.TrimSpace(as.Title),
			Year:                   as.Year,
			Monitored:              as.Monitored,
			SeriesType:             sonarrNormalizeSeriesType(as.SeriesType),
			SeasonFolder:           as.SeasonFolder,
			QualityProfileSourceID: as.QualityProfileID,
			QualityProfileName:     qpNames[as.QualityProfileID],
			RootFolderPath:         rootPath,
			Path:                   strings.TrimSpace(as.Path),
			Seasons:                seasons,
			Episodes:               episodes,
			EpisodeFiles:           epFiles,
		})
	}

	// Blocklist
	if err := sonarrReadLiveBlocklist(ctx, client, baseURL, apiKey, seriesLookup, episodeLookup, payload); err != nil {
		return nil, fmt.Errorf("sonarr blocklist: %w", err)
	}

	// Import Lists
	var apiLists []sonarrAPIImportList
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/importlist", apiKey, &apiLists); err != nil {
		return nil, fmt.Errorf("sonarr import lists: %w", err)
	} else if ok {
		for _, al := range apiLists {
			enabled := al.Enabled || al.EnableAutomaticAdd
			monitor := al.ShouldMonitor
			if strings.TrimSpace(monitor) == "" {
				monitor = al.Monitor
			}
			rec, hint := arrMapImportList(
				SourceSonarr, al.ID, al.Name, al.Implementation, string(importlists.MediaShow),
				enabled, al.QualityProfileID, qpNames[al.QualityProfileID],
				al.RootFolderPath, monitor, al.SearchForMissing,
				arrParseDurationMinutes(al.MinRefreshInterval),
				arrFieldsToMap(al.Fields),
			)
			payload.ImportLists = append(payload.ImportLists, rec)
			arrAppendSecretHint(&payload.NeedsSecrets, hint)
		}
	}

	// Indexers
	var apiIndexers []sonarrAPIIndexer
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/indexer", apiKey, &apiIndexers); err != nil {
		return nil, fmt.Errorf("sonarr indexers: %w", err)
	} else if ok {
		for _, ai := range apiIndexers {
			rec, hint := arrMapIndexer(SourceSonarr, ai.ID, ai.Name, ai.Implementation, ai.ConfigContract, ai.Protocol, arrFieldsToMap(ai.Fields))
			payload.Indexers = append(payload.Indexers, rec)
			arrAppendSecretHint(&payload.NeedsSecrets, hint)
		}
	}

	// Download Clients
	var apiClients []sonarrAPIDownloadClient
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/downloadclient", apiKey, &apiClients); err != nil {
		return nil, fmt.Errorf("sonarr download clients: %w", err)
	} else if ok {
		for _, ac := range apiClients {
			rec, hint := arrMapDownloadClient(SourceSonarr, ac.ID, ac.Name, ac.Implementation, ac.ConfigContract, ac.Protocol, arrFieldsToMap(ac.Fields))
			payload.DownloadClients = append(payload.DownloadClients, rec)
			arrAppendSecretHint(&payload.NeedsSecrets, hint)
		}
	}

	// Remote Path Mappings
	var apiRPMs []sonarrAPIRemotePathMapping
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/remotepathmapping", apiKey, &apiRPMs); err != nil {
		return nil, fmt.Errorf("sonarr remote path mappings: %w", err)
	} else if ok {
		for _, rpm := range apiRPMs {
			sonarrAppendRemotePathMapping(payload, rpm.Host, rpm.RemotePath, rpm.LocalPath)
		}
	}

	// Notifications
	var apiNotifs []sonarrAPINotification
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/notification", apiKey, &apiNotifs); err != nil {
		return nil, fmt.Errorf("sonarr notifications: %w", err)
	} else if ok {
		for _, an := range apiNotifs {
			events := arrNotificationEvents{
				OnGrab:                      an.OnGrab,
				OnImport:                    an.OnDownload || an.OnImport,
				OnUpgrade:                   an.OnUpgrade,
				OnRename:                    an.OnRename,
				OnMovieAdded:                an.OnSeriesAdd,
				OnMovieDelete:               an.OnSeriesDelete,
				OnMovieFileDelete:           an.OnEpisodeFileDelete,
				OnMovieFileDeleteUpgrade:    an.OnEpisodeFileDeleteForUpgrade,
				OnDownloadFailure:           an.OnDownloadFailure || an.OnImportFailure,
				OnManualInteractionRequired: an.OnManualInteractionRequired,
				OnHealthIssue:               an.OnHealthIssue || an.OnHealth,
				IncludeHealthWarnings:       an.IncludeHealthWarnings,
				OnApplicationUpdate:         an.OnApplicationUpdate,
			}
			rec, hint := arrMapNotification(SourceSonarr, an.ID, an.Name, an.Implementation, arrFieldsToMap(an.Fields), events)
			payload.Notifications = append(payload.Notifications, rec)
			arrAppendSecretHint(&payload.NeedsSecrets, hint)
		}
	}

	// Omitted items (Tags, DelayProfiles, ReleaseProfiles, History)
	payload.OmittedItems = append(payload.OmittedItems, arrCollectLiveOmitted(ctx, client, baseURL, apiKey, SourceSonarr)...)
	arrSortSecretHints(payload.NeedsSecrets)

	return payload, nil
}

func sonarrReadLiveBlocklist(ctx context.Context, client *http.Client, baseURL, apiKey string, seriesLookup map[int]sonarrSeriesLookup, episodeLookup map[int]sonarrEpisodeLookup, payload *SnapshotPayload) error {
	for page := 1; page <= arrBlocklistMaxPages; page++ {
		endpoint := fmt.Sprintf("/api/v3/blocklist?page=%d&pageSize=%d", page, arrBlocklistPageSize)
		raw, status, err := arrGetRaw(ctx, client, baseURL, endpoint, apiKey)
		if err != nil {
			if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
				return nil
			}
			return err
		}
		records, totalRecords, paginated, err := arrDecodeBlocklistEnvelope(raw)
		if err != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "blocklist",
				Code:     "decode_failed",
				Message:  fmt.Sprintf("skipped unreadable blocklist page %d: %v", page, err),
			})
			return nil
		}
		for _, elem := range records {
			var item sonarrAPIBlocklistItem
			if err := json.Unmarshal(elem, &item); err != nil {
				payload.Warnings = append(payload.Warnings, Warning{
					Category: "blocklist",
					Code:     "decode_failed",
					Message:  fmt.Sprintf("skipped corrupt blocklist entry: %v", err),
				})
				continue
			}
			sl := seriesLookup[item.SeriesID]
			seasonNum, epNums := sonarrResolveEpisodeIDs(item.EpisodeIDs, episodeLookup)
			payload.Blocklist = append(payload.Blocklist, sonarrBuildBlocklistRecord(
				sl.TmdbID, sl.TvdbID, seasonNum, epNums,
				item.SourceTitle, arrProtocolName(item.Protocol, 0, false),
				item.TorrentInfoHash, item.Message,
			))
		}
		if !paginated || len(records) == 0 || page*arrBlocklistPageSize >= totalRecords {
			break
		}
	}
	return nil
}

// ReadArchive opens sonarr.db / nzbdrone.db (or a schema-matching *.db) in
// archiveDir in immutable read-only SQLite mode and produces a secret-free
// SnapshotPayload. config.xml is never opened or read.
func (r *SonarrReader) ReadArchive(ctx context.Context, archiveDir string) (*SnapshotPayload, error) {
	dbPath, err := arrFindSQLiteDB(ctx, archiveDir, []string{"sonarr.db", "nzbdrone.db"}, []string{"Series"})
	if err != nil {
		return nil, fmt.Errorf("locating sonarr database: %w", err)
	}

	db, err := OpenReadOnlySQLite(ctx, dbPath)
	if err != nil {
		return nil, fmt.Errorf("opening sonarr database: %w", err)
	}
	defer db.Close()

	tables, err := arrSQLiteTables(ctx, db)
	if err != nil {
		return nil, fmt.Errorf("inspecting sonarr schema: %w", err)
	}

	payload := &SnapshotPayload{
		SourceApp:     SourceSonarr,
		SourceVersion: arrSQLiteReadSchemaVersion(ctx, db, tables),
	}

	cfNames, err := sonarrReadSQLiteCustomFormats(ctx, db, tables, payload)
	if err != nil {
		return nil, err
	}
	qpNames, err := sonarrReadSQLiteQualityProfiles(ctx, db, tables, cfNames, payload)
	if err != nil {
		return nil, err
	}
	if err := sonarrReadSQLiteRootFolders(ctx, db, tables, payload); err != nil {
		return nil, err
	}
	if err := sonarrReadSQLiteNamingConfig(ctx, db, tables, payload); err != nil {
		return nil, err
	}
	if err := sonarrReadSQLiteExclusions(ctx, db, tables, payload); err != nil {
		return nil, err
	}
	seriesLookup, episodeLookup, err := sonarrReadSQLiteSeriesEpisodesFiles(ctx, db, tables, qpNames, payload)
	if err != nil {
		return nil, err
	}
	if err := sonarrReadSQLiteBlocklist(ctx, db, tables, seriesLookup, episodeLookup, payload); err != nil {
		return nil, err
	}
	if err := sonarrReadSQLiteImportLists(ctx, db, tables, qpNames, payload); err != nil {
		return nil, err
	}
	if err := sonarrReadSQLiteIndexers(ctx, db, tables, payload); err != nil {
		return nil, err
	}
	if err := sonarrReadSQLiteDownloadClients(ctx, db, tables, payload); err != nil {
		return nil, err
	}
	if err := sonarrReadSQLiteRemotePathMappings(ctx, db, tables, payload); err != nil {
		return nil, err
	}
	if err := sonarrReadSQLiteNotifications(ctx, db, tables, payload); err != nil {
		return nil, err
	}

	payload.OmittedItems = append(payload.OmittedItems, arrCollectSQLiteOmitted(ctx, db, tables, SourceSonarr)...)
	arrSortSecretHints(payload.NeedsSecrets)

	return payload, nil
}

func sonarrReadSQLiteCustomFormats(ctx context.Context, db *sql.DB, tables map[string]string, payload *SnapshotPayload) (map[int]string, error) {
	cfNames := make(map[int]string)
	exact, ok := tables["customformats"]
	if !ok {
		return cfNames, nil
	}
	cols, err := arrSQLiteColumns(ctx, db, exact)
	if err != nil {
		return nil, err
	}
	q := fmt.Sprintf("SELECT %s, %s, %s, %s FROM %s ORDER BY %s",
		arrSQLiteColExpr(cols, "", "Id", "0"),
		arrSQLiteColExpr(cols, "", "Name", "''"),
		arrSQLiteColExpr(cols, "", "IncludeCustomFormatWhenRenaming", "0"),
		arrSQLiteColExpr(cols, "", "Specifications", "'[]'"),
		arrSQLiteQuoteIdent(exact),
		arrSQLiteColExpr(cols, "", "Id", "1"),
	)
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("querying Sonarr CustomFormats: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id int
		var name, specs sql.NullString
		var includeRename sql.NullInt64
		if err := rows.Scan(&id, &name, &includeRename, &specs); err != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "custom_formats",
				Code:     "scan_failed",
				Message:  fmt.Sprintf("skipped corrupt CustomFormats row: %v", err),
			})
			continue
		}
		rec, err := arrDecodeCustomFormatSpecs(quality.AppSonarr, SourceSonarr, id, name.String, arrSQLiteBool(includeRename), []byte(specs.String))
		if err != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "custom_formats",
				Code:     "unsupported_specification",
				Item:     name.String,
				Message:  fmt.Sprintf("skipped custom format %q: %v", name.String, err),
			})
			continue
		}
		payload.CustomFormats = append(payload.CustomFormats, rec)
		cfNames[rec.SourceID] = rec.Name
	}
	return cfNames, rows.Err()
}

func sonarrReadSQLiteQualityProfiles(ctx context.Context, db *sql.DB, tables map[string]string, cfNames map[int]string, payload *SnapshotPayload) (map[int]string, error) {
	qpNames := make(map[int]string)
	exact, ok := tables["qualityprofiles"]
	if !ok {
		return qpNames, nil
	}
	cols, err := arrSQLiteColumns(ctx, db, exact)
	if err != nil {
		return nil, err
	}
	upgradeExpr := arrSQLiteColExpr(cols, "", "UpgradeAllowed", arrSQLiteColExpr(cols, "", "UpgradesAllowed", "0"))
	q := fmt.Sprintf("SELECT %s, %s, %s, %s, %s, %s, %s, %s FROM %s ORDER BY %s",
		arrSQLiteColExpr(cols, "", "Id", "0"),
		arrSQLiteColExpr(cols, "", "Name", "''"),
		arrSQLiteColExpr(cols, "", "Cutoff", "0"),
		arrSQLiteColExpr(cols, "", "Items", "'[]'"),
		upgradeExpr,
		arrSQLiteColExpr(cols, "", "MinFormatScore", "0"),
		arrSQLiteColExpr(cols, "", "CutoffFormatScore", "0"),
		arrSQLiteColExpr(cols, "", "FormatItems", "'[]'"),
		arrSQLiteQuoteIdent(exact),
		arrSQLiteColExpr(cols, "", "Id", "1"),
	)
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("querying Sonarr QualityProfiles: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id, cutoff, minScore, cutoffScore, upgradeAllowed sql.NullInt64
		var name, itemsRaw, formatItemsRaw sql.NullString
		if err := rows.Scan(&id, &name, &cutoff, &itemsRaw, &upgradeAllowed, &minScore, &cutoffScore, &formatItemsRaw); err != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "quality_profiles",
				Code:     "scan_failed",
				Message:  fmt.Sprintf("skipped corrupt QualityProfiles row: %v", err),
			})
			continue
		}
		var items []SourceProfileItem
		if strings.TrimSpace(itemsRaw.String) != "" && strings.TrimSpace(itemsRaw.String) != "null" {
			if err := json.Unmarshal([]byte(itemsRaw.String), &items); err != nil {
				payload.Warnings = append(payload.Warnings, Warning{
					Category: "quality_profiles",
					Code:     "decode_failed",
					Item:     name.String,
					Message:  fmt.Sprintf("skipped quality profile %q with corrupt items JSON: %v", name.String, err),
				})
				continue
			}
		}
		var formatItems []arrProfileFormatItem
		if strings.TrimSpace(formatItemsRaw.String) != "" && strings.TrimSpace(formatItemsRaw.String) != "null" {
			if err := json.Unmarshal([]byte(formatItemsRaw.String), &formatItems); err != nil {
				payload.Warnings = append(payload.Warnings, Warning{
					Category: "quality_profiles",
					Code:     "format_items_decode_failed",
					Item:     name.String,
					Message:  fmt.Sprintf("quality profile %q had unreadable format scores: %v", name.String, err),
				})
			}
		}
		rec := arrMapQualityProfile(
			SourceSonarr, int(id.Int64), name.String, arrSQLiteBool(upgradeAllowed),
			int(cutoff.Int64), items, int(minScore.Int64), int(cutoffScore.Int64),
			formatItems, cfNames,
		)
		payload.QualityProfiles = append(payload.QualityProfiles, rec)
		qpNames[rec.SourceID] = rec.Name
	}
	return qpNames, rows.Err()
}

func sonarrReadSQLiteRootFolders(ctx context.Context, db *sql.DB, tables map[string]string, payload *SnapshotPayload) error {
	exact, ok := tables["rootfolders"]
	if !ok {
		return nil
	}
	rows, err := db.QueryContext(ctx, "SELECT Path FROM "+arrSQLiteQuoteIdent(exact)+" ORDER BY Id")
	if err != nil {
		return fmt.Errorf("querying Sonarr RootFolders: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var p sql.NullString
		if err := rows.Scan(&p); err != nil {
			continue
		}
		trimmed := strings.TrimSpace(p.String)
		if trimmed == "" {
			continue
		}
		payload.RootFolders = append(payload.RootFolders, RootFolderRecord{
			SourceApp: SourceSonarr,
			MediaType: "series",
			Path:      trimmed,
		})
	}
	return rows.Err()
}

func sonarrReadSQLiteNamingConfig(ctx context.Context, db *sql.DB, tables map[string]string, payload *SnapshotPayload) error {
	exact, ok := tables["namingconfig"]
	if !ok {
		return nil
	}
	cols, err := arrSQLiteColumns(ctx, db, exact)
	if err != nil {
		return err
	}
	q := fmt.Sprintf("SELECT %s, %s, %s, %s, %s, %s FROM %s LIMIT 1",
		arrSQLiteColExpr(cols, "", "RenameEpisodes", "0"),
		arrSQLiteColExpr(cols, "", "SeriesFolderFormat", "''"),
		arrSQLiteColExpr(cols, "", "SeasonFolderFormat", "''"),
		arrSQLiteColExpr(cols, "", "StandardEpisodeFormat", "''"),
		arrSQLiteColExpr(cols, "", "DailyEpisodeFormat", "''"),
		arrSQLiteColExpr(cols, "", "AnimeEpisodeFormat", "''"),
		arrSQLiteQuoteIdent(exact),
	)
	var rename sql.NullInt64
	var seriesFmt, seasonFmt, stdFmt, dailyFmt, animeFmt sql.NullString
	if err := db.QueryRowContext(ctx, q).Scan(&rename, &seriesFmt, &seasonFmt, &stdFmt, &dailyFmt, &animeFmt); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return fmt.Errorf("querying Sonarr NamingConfig: %w", err)
	}
	sonarrApplyNaming(payload, arrSQLiteBool(rename), seriesFmt.String, seasonFmt.String, stdFmt.String, dailyFmt.String, animeFmt.String)
	return nil
}

func sonarrReadSQLiteExclusions(ctx context.Context, db *sql.DB, tables map[string]string, payload *SnapshotPayload) error {
	exact, ok := tables["importlistexclusions"]
	if !ok {
		return nil
	}
	cols, err := arrSQLiteColumns(ctx, db, exact)
	if err != nil {
		return err
	}
	q := fmt.Sprintf("SELECT %s, %s, %s FROM %s ORDER BY %s",
		arrSQLiteColExpr(cols, "", "TvdbId", "0"),
		arrSQLiteColExpr(cols, "", "TmdbId", "0"),
		arrSQLiteColExpr(cols, "", "Title", "''"),
		arrSQLiteQuoteIdent(exact),
		arrSQLiteColExpr(cols, "", "Id", "1"),
	)
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return fmt.Errorf("querying Sonarr ImportListExclusions: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var tvdbID, tmdbID sql.NullInt64
		var title sql.NullString
		if err := rows.Scan(&tvdbID, &tmdbID, &title); err != nil {
			continue
		}
		if tvdbID.Int64 <= 0 && tmdbID.Int64 <= 0 {
			continue
		}
		payload.Exclusions = append(payload.Exclusions, ExclusionRecord{
			SourceApp: SourceSonarr,
			MediaType: "show",
			TmdbID:    int(tmdbID.Int64),
			TvdbID:    int(tvdbID.Int64),
			Title:     strings.TrimSpace(title.String),
		})
	}
	return rows.Err()
}

func sonarrReadSQLiteSeriesEpisodesFiles(ctx context.Context, db *sql.DB, tables map[string]string, qpNames map[int]string, payload *SnapshotPayload) (map[int]sonarrSeriesLookup, map[int]sonarrEpisodeLookup, error) {
	seriesLookup := make(map[int]sonarrSeriesLookup)
	episodeLookup := make(map[int]sonarrEpisodeLookup)

	exactSeries, ok := tables["series"]
	if !ok {
		return seriesLookup, episodeLookup, nil
	}

	// Preload Episodes grouped by SeriesId.
	episodesBySeries := make(map[int][]sonarrAPIEpisode)
	if exactEpisodes, hasEp := tables["episodes"]; hasEp {
		eCols, err := arrSQLiteColumns(ctx, db, exactEpisodes)
		if err != nil {
			return nil, nil, err
		}
		eq := fmt.Sprintf("SELECT %s, %s, %s, %s, %s, %s, %s, %s, %s FROM %s ORDER BY %s, %s, %s",
			arrSQLiteColExpr(eCols, "", "Id", "0"),
			arrSQLiteColExpr(eCols, "", "SeriesId", "0"),
			arrSQLiteColExpr(eCols, "", "SeasonNumber", "0"),
			arrSQLiteColExpr(eCols, "", "EpisodeNumber", "0"),
			arrSQLiteColExpr(eCols, "", "AbsoluteEpisodeNumber", "0"),
			arrSQLiteColExpr(eCols, "", "Title", "''"),
			arrSQLiteColExpr(eCols, "", "AirDate", "''"),
			arrSQLiteColExpr(eCols, "", "Monitored", "0"),
			arrSQLiteColExpr(eCols, "", "EpisodeFileId", "0"),
			arrSQLiteQuoteIdent(exactEpisodes),
			arrSQLiteColExpr(eCols, "", "SeriesId", "1"),
			arrSQLiteColExpr(eCols, "", "SeasonNumber", "1"),
			arrSQLiteColExpr(eCols, "", "EpisodeNumber", "1"),
		)
		eRows, err := db.QueryContext(ctx, eq)
		if err != nil {
			return nil, nil, fmt.Errorf("querying Sonarr Episodes: %w", err)
		}
		for eRows.Next() {
			var id, seriesID, seasonNum, epNum, absNum, monitored, fileID sql.NullInt64
			var title, airDate sql.NullString
			if err := eRows.Scan(&id, &seriesID, &seasonNum, &epNum, &absNum, &title, &airDate, &monitored, &fileID); err != nil {
				payload.Warnings = append(payload.Warnings, Warning{
					Category: "episodes",
					Code:     "scan_failed",
					Message:  fmt.Sprintf("skipped corrupt Episodes row: %v", err),
				})
				continue
			}
			ep := sonarrAPIEpisode{
				ID:                    int(id.Int64),
				SeriesID:              int(seriesID.Int64),
				SeasonNumber:          int(seasonNum.Int64),
				EpisodeNumber:         int(epNum.Int64),
				AbsoluteEpisodeNumber: int(absNum.Int64),
				Title:                 strings.TrimSpace(title.String),
				AirDate:               strings.TrimSpace(airDate.String),
				Monitored:             arrSQLiteBool(monitored),
				HasFile:               fileID.Int64 > 0,
				EpisodeFileID:         int(fileID.Int64),
			}
			episodesBySeries[ep.SeriesID] = append(episodesBySeries[ep.SeriesID], ep)
		}
		eErr := eRows.Err()
		_ = eRows.Close()
		if eErr != nil {
			return nil, nil, eErr
		}
	}

	// Preload EpisodeFiles grouped by SeriesId.
	filesBySeries := make(map[int][]sonarrAPIEpisodeFile)
	if exactFiles, hasEF := tables["episodefiles"]; hasEF {
		fCols, err := arrSQLiteColumns(ctx, db, exactFiles)
		if err != nil {
			return nil, nil, err
		}
		fq := fmt.Sprintf("SELECT %s, %s, %s, %s, %s, %s, %s, %s FROM %s ORDER BY %s, %s",
			arrSQLiteColExpr(fCols, "", "Id", "0"),
			arrSQLiteColExpr(fCols, "", "SeriesId", "0"),
			arrSQLiteColExpr(fCols, "", "SeasonNumber", "0"),
			arrSQLiteColExpr(fCols, "", "RelativePath", "''"),
			arrSQLiteColExpr(fCols, "", "Size", "0"),
			arrSQLiteColExpr(fCols, "", "Quality", "''"),
			arrSQLiteColExpr(fCols, "", "ReleaseGroup", "''"),
			arrSQLiteColExpr(fCols, "", "SceneName", "''"),
			arrSQLiteQuoteIdent(exactFiles),
			arrSQLiteColExpr(fCols, "", "SeriesId", "1"),
			arrSQLiteColExpr(fCols, "", "Id", "1"),
		)
		fRows, err := db.QueryContext(ctx, fq)
		if err != nil {
			return nil, nil, fmt.Errorf("querying Sonarr EpisodeFiles: %w", err)
		}
		for fRows.Next() {
			var id, seriesID, seasonNum, size sql.NullInt64
			var relPath, qualRaw, relGroup, sceneName sql.NullString
			if err := fRows.Scan(&id, &seriesID, &seasonNum, &relPath, &size, &qualRaw, &relGroup, &sceneName); err != nil {
				payload.Warnings = append(payload.Warnings, Warning{
					Category: "episode_files",
					Code:     "scan_failed",
					Message:  fmt.Sprintf("skipped corrupt EpisodeFiles row: %v", err),
				})
				continue
			}
			ef := sonarrAPIEpisodeFile{
				ID:           int(id.Int64),
				SeriesID:     int(seriesID.Int64),
				SeasonNumber: int(seasonNum.Int64),
				RelativePath: strings.TrimSpace(relPath.String),
				Size:         size.Int64,
				Quality:      json.RawMessage(qualRaw.String),
				ReleaseGroup: strings.TrimSpace(relGroup.String),
				SceneName:    strings.TrimSpace(sceneName.String),
			}
			filesBySeries[ef.SeriesID] = append(filesBySeries[ef.SeriesID], ef)
		}
		fErr := fRows.Err()
		_ = fRows.Close()
		if fErr != nil {
			return nil, nil, fErr
		}
	}

	sCols, err := arrSQLiteColumns(ctx, db, exactSeries)
	if err != nil {
		return nil, nil, err
	}
	sq := fmt.Sprintf("SELECT %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s FROM %s ORDER BY %s",
		arrSQLiteColExpr(sCols, "", "Id", "0"),
		arrSQLiteColExpr(sCols, "", "TmdbId", "0"),
		arrSQLiteColExpr(sCols, "", "TvdbId", "0"),
		arrSQLiteColExpr(sCols, "", "ImdbId", "''"),
		arrSQLiteColExpr(sCols, "", "Title", "''"),
		arrSQLiteColExpr(sCols, "", "Year", "0"),
		arrSQLiteColExpr(sCols, "", "Monitored", "0"),
		arrSQLiteColExpr(sCols, "", "SeriesType", "''"),
		arrSQLiteColExpr(sCols, "", "SeasonFolder", "0"),
		arrSQLiteColExpr(sCols, "", "Seasons", "'[]'"),
		arrSQLiteColExpr(sCols, "", "QualityProfileId", "0"),
		arrSQLiteColExpr(sCols, "", "Path", "''"),
		arrSQLiteColExpr(sCols, "", "RootFolderPath", "''"),
		arrSQLiteQuoteIdent(exactSeries),
		arrSQLiteColExpr(sCols, "", "Id", "1"),
	)
	sRows, err := db.QueryContext(ctx, sq)
	if err != nil {
		return nil, nil, fmt.Errorf("querying Sonarr Series: %w", err)
	}
	defer sRows.Close()

	for sRows.Next() {
		var id, tmdbID, tvdbID, year, monitored, seasonFolder, qpID sql.NullInt64
		var imdbID, title, seriesType, seasonsRaw, seriesPath, rootPath sql.NullString
		if err := sRows.Scan(&id, &tmdbID, &tvdbID, &imdbID, &title, &year, &monitored, &seriesType, &seasonFolder, &seasonsRaw, &qpID, &seriesPath, &rootPath); err != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "shows",
				Code:     "scan_failed",
				Message:  fmt.Sprintf("skipped corrupt Series row: %v", err),
			})
			continue
		}
		if tvdbID.Int64 <= 0 && tmdbID.Int64 <= 0 {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "shows",
				Code:     "missing_external_ids",
				Item:     title.String,
				Message:  fmt.Sprintf("skipped series %q (id=%d) with neither TVDB nor TMDb ID", title.String, id.Int64),
			})
			continue
		}

		sID := int(id.Int64)
		seriesLookup[sID] = sonarrSeriesLookup{TmdbID: int(tmdbID.Int64), TvdbID: int(tvdbID.Int64)}

		var seasons []SeasonRecord
		if strings.TrimSpace(seasonsRaw.String) != "" && strings.TrimSpace(seasonsRaw.String) != "null" {
			var parsedSeasons []sonarrAPISeason
			if err := json.Unmarshal([]byte(seasonsRaw.String), &parsedSeasons); err != nil {
				payload.Warnings = append(payload.Warnings, Warning{
					Category: "shows",
					Code:     "seasons_decode_failed",
					Item:     title.String,
					Message:  fmt.Sprintf("series %q had unreadable Seasons JSON: %v", title.String, err),
				})
			} else {
				for _, ps := range parsedSeasons {
					seasons = append(seasons, SeasonRecord{
						SeasonNumber: ps.SeasonNumber,
						Monitored:    ps.Monitored,
					})
				}
				sort.Slice(seasons, func(i, j int) bool {
					return seasons[i].SeasonNumber < seasons[j].SeasonNumber
				})
			}
		}

		rfPath := strings.TrimSpace(rootPath.String)
		if rfPath == "" {
			rfPath = arrInferRootFolder(seriesPath.String, payload.RootFolders)
		}

		episodes, epByFileID := sonarrBuildEpisodes(episodesBySeries[sID], episodeLookup)
		epFiles := sonarrBuildEpisodeFiles(payload, title.String, seriesPath.String, filesBySeries[sID], epByFileID)

		payload.Shows = append(payload.Shows, ShowRecord{
			SourceID:               sID,
			TmdbID:                 int(tmdbID.Int64),
			TvdbID:                 int(tvdbID.Int64),
			ImdbID:                 strings.TrimSpace(imdbID.String),
			Title:                  strings.TrimSpace(title.String),
			Year:                   int(year.Int64),
			Monitored:              arrSQLiteBool(monitored),
			SeriesType:             sonarrNormalizeSeriesType(seriesType.String),
			SeasonFolder:           arrSQLiteBool(seasonFolder),
			QualityProfileSourceID: int(qpID.Int64),
			QualityProfileName:     qpNames[int(qpID.Int64)],
			RootFolderPath:         rfPath,
			Path:                   strings.TrimSpace(seriesPath.String),
			Seasons:                seasons,
			Episodes:               episodes,
			EpisodeFiles:           epFiles,
		})
	}
	return seriesLookup, episodeLookup, sRows.Err()
}

func sonarrReadSQLiteBlocklist(ctx context.Context, db *sql.DB, tables map[string]string, seriesLookup map[int]sonarrSeriesLookup, episodeLookup map[int]sonarrEpisodeLookup, payload *SnapshotPayload) error {
	exact, ok := tables["blocklist"]
	if !ok {
		return nil
	}
	cols, err := arrSQLiteColumns(ctx, db, exact)
	if err != nil {
		return err
	}
	q := fmt.Sprintf("SELECT %s, %s, %s, %s, %s, %s FROM %s ORDER BY %s",
		arrSQLiteColExpr(cols, "", "SeriesId", "0"),
		arrSQLiteColExpr(cols, "", "EpisodeIds", "'[]'"),
		arrSQLiteColExpr(cols, "", "SourceTitle", "''"),
		arrSQLiteColExpr(cols, "", "Protocol", "''"),
		arrSQLiteColExpr(cols, "", "TorrentInfoHash", "''"),
		arrSQLiteColExpr(cols, "", "Message", "''"),
		arrSQLiteQuoteIdent(exact),
		arrSQLiteColExpr(cols, "", "Id", "1"),
	)
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return fmt.Errorf("querying Sonarr Blocklist: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var seriesID sql.NullInt64
		var epIDsRaw, sourceTitle, protoRaw, hashRaw, msg sql.NullString
		if err := rows.Scan(&seriesID, &epIDsRaw, &sourceTitle, &protoRaw, &hashRaw, &msg); err != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "blocklist",
				Code:     "scan_failed",
				Message:  fmt.Sprintf("skipped corrupt Blocklist row: %v", err),
			})
			continue
		}
		var epIDs []int
		if strings.TrimSpace(epIDsRaw.String) != "" && strings.TrimSpace(epIDsRaw.String) != "null" {
			if err := json.Unmarshal([]byte(epIDsRaw.String), &epIDs); err != nil {
				payload.Warnings = append(payload.Warnings, Warning{
					Category: "blocklist",
					Code:     "episode_ids_decode_failed",
					Item:     sourceTitle.String,
					Message:  fmt.Sprintf("blocklist entry %q had unreadable EpisodeIds JSON: %v", sourceTitle.String, err),
				})
			}
		}
		protoNum, pErr := strconv.Atoi(strings.TrimSpace(protoRaw.String))
		proto := arrProtocolName(protoRaw.String, protoNum, pErr == nil)
		sl := seriesLookup[int(seriesID.Int64)]
		seasonNum, epNums := sonarrResolveEpisodeIDs(epIDs, episodeLookup)
		payload.Blocklist = append(payload.Blocklist, sonarrBuildBlocklistRecord(
			sl.TmdbID, sl.TvdbID, seasonNum, epNums,
			sourceTitle.String, proto, hashRaw.String, msg.String,
		))
	}
	return rows.Err()
}

func sonarrReadSQLiteImportLists(ctx context.Context, db *sql.DB, tables map[string]string, qpNames map[int]string, payload *SnapshotPayload) error {
	exact, ok := tables["importlists"]
	if !ok {
		return nil
	}
	cols, err := arrSQLiteColumns(ctx, db, exact)
	if err != nil {
		return err
	}
	enableExpr := arrSQLiteColExpr(cols, "", "EnableAutomaticAdd", arrSQLiteColExpr(cols, "", "Enabled", "0"))
	monitorExpr := arrSQLiteColExpr(cols, "", "ShouldMonitor", arrSQLiteColExpr(cols, "", "Monitor", "'all'"))
	searchExpr := arrSQLiteColExpr(cols, "", "SearchForMissingEpisodes", arrSQLiteColExpr(cols, "", "SearchOnAdd", "0"))

	q := fmt.Sprintf("SELECT %s, %s, %s, %s, %s, %s, %s, %s, %s, %s FROM %s ORDER BY %s",
		arrSQLiteColExpr(cols, "", "Id", "0"),
		arrSQLiteColExpr(cols, "", "Name", "''"),
		arrSQLiteColExpr(cols, "", "Implementation", "''"),
		arrSQLiteColExpr(cols, "", "Settings", "'{}'"),
		enableExpr,
		arrSQLiteColExpr(cols, "", "QualityProfileId", "0"),
		arrSQLiteColExpr(cols, "", "RootFolderPath", "''"),
		monitorExpr,
		searchExpr,
		arrSQLiteColExpr(cols, "", "MinRefreshInterval", "''"),
		arrSQLiteQuoteIdent(exact),
		arrSQLiteColExpr(cols, "", "Id", "1"),
	)
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return fmt.Errorf("querying Sonarr ImportLists: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id, enabled, qpID, searchOnAdd sql.NullInt64
		var name, impl, settingsRaw, rootPath, monitor, refresh sql.NullString
		if err := rows.Scan(&id, &name, &impl, &settingsRaw, &enabled, &qpID, &rootPath, &monitor, &searchOnAdd, &refresh); err != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "import_lists",
				Code:     "scan_failed",
				Message:  fmt.Sprintf("skipped corrupt ImportLists row: %v", err),
			})
			continue
		}
		settings, err := arrParseSettingsJSON(settingsRaw.String)
		if err != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "import_lists",
				Code:     "decode_failed",
				Item:     name.String,
				Message:  fmt.Sprintf("skipped import list %q with corrupt settings JSON: %v", name.String, err),
			})
			continue
		}
		rec, hint := arrMapImportList(
			SourceSonarr, int(id.Int64), name.String, impl.String, string(importlists.MediaShow),
			arrSQLiteBool(enabled), int(qpID.Int64), qpNames[int(qpID.Int64)],
			rootPath.String, monitor.String, arrSQLiteBool(searchOnAdd),
			arrParseDurationMinutes(refresh.String), settings,
		)
		payload.ImportLists = append(payload.ImportLists, rec)
		arrAppendSecretHint(&payload.NeedsSecrets, hint)
	}
	return rows.Err()
}

func sonarrReadSQLiteIndexers(ctx context.Context, db *sql.DB, tables map[string]string, payload *SnapshotPayload) error {
	exact, ok := tables["indexers"]
	if !ok {
		return nil
	}
	cols, err := arrSQLiteColumns(ctx, db, exact)
	if err != nil {
		return err
	}
	q := fmt.Sprintf("SELECT %s, %s, %s, %s, %s, %s FROM %s ORDER BY %s",
		arrSQLiteColExpr(cols, "", "Id", "0"),
		arrSQLiteColExpr(cols, "", "Name", "''"),
		arrSQLiteColExpr(cols, "", "Implementation", "''"),
		arrSQLiteColExpr(cols, "", "ConfigContract", "''"),
		arrSQLiteColExpr(cols, "", "Protocol", "''"),
		arrSQLiteColExpr(cols, "", "Settings", "'{}'"),
		arrSQLiteQuoteIdent(exact),
		arrSQLiteColExpr(cols, "", "Id", "1"),
	)
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return fmt.Errorf("querying Sonarr Indexers: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id sql.NullInt64
		var name, impl, contract, protoRaw, settingsRaw sql.NullString
		if err := rows.Scan(&id, &name, &impl, &contract, &protoRaw, &settingsRaw); err != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "indexers",
				Code:     "scan_failed",
				Message:  fmt.Sprintf("skipped corrupt Indexers row: %v", err),
			})
			continue
		}
		settings, err := arrParseSettingsJSON(settingsRaw.String)
		if err != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "indexers",
				Code:     "decode_failed",
				Item:     name.String,
				Message:  fmt.Sprintf("skipped indexer %q with corrupt settings JSON: %v", name.String, err),
			})
			continue
		}
		protoNum, pErr := strconv.Atoi(strings.TrimSpace(protoRaw.String))
		proto := arrProtocolName(protoRaw.String, protoNum, pErr == nil)
		rec, hint := arrMapIndexer(SourceSonarr, int(id.Int64), name.String, impl.String, contract.String, proto, settings)
		payload.Indexers = append(payload.Indexers, rec)
		arrAppendSecretHint(&payload.NeedsSecrets, hint)
	}
	return rows.Err()
}

func sonarrReadSQLiteDownloadClients(ctx context.Context, db *sql.DB, tables map[string]string, payload *SnapshotPayload) error {
	exact, ok := tables["downloadclients"]
	if !ok {
		return nil
	}
	cols, err := arrSQLiteColumns(ctx, db, exact)
	if err != nil {
		return err
	}
	q := fmt.Sprintf("SELECT %s, %s, %s, %s, %s, %s FROM %s ORDER BY %s",
		arrSQLiteColExpr(cols, "", "Id", "0"),
		arrSQLiteColExpr(cols, "", "Name", "''"),
		arrSQLiteColExpr(cols, "", "Implementation", "''"),
		arrSQLiteColExpr(cols, "", "ConfigContract", "''"),
		arrSQLiteColExpr(cols, "", "Protocol", "''"),
		arrSQLiteColExpr(cols, "", "Settings", "'{}'"),
		arrSQLiteQuoteIdent(exact),
		arrSQLiteColExpr(cols, "", "Id", "1"),
	)
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return fmt.Errorf("querying Sonarr DownloadClients: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id sql.NullInt64
		var name, impl, contract, protoRaw, settingsRaw sql.NullString
		if err := rows.Scan(&id, &name, &impl, &contract, &protoRaw, &settingsRaw); err != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "download_clients",
				Code:     "scan_failed",
				Message:  fmt.Sprintf("skipped corrupt DownloadClients row: %v", err),
			})
			continue
		}
		settings, err := arrParseSettingsJSON(settingsRaw.String)
		if err != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "download_clients",
				Code:     "decode_failed",
				Item:     name.String,
				Message:  fmt.Sprintf("skipped download client %q with corrupt settings JSON: %v", name.String, err),
			})
			continue
		}
		protoNum, pErr := strconv.Atoi(strings.TrimSpace(protoRaw.String))
		proto := arrProtocolName(protoRaw.String, protoNum, pErr == nil)
		rec, hint := arrMapDownloadClient(SourceSonarr, int(id.Int64), name.String, impl.String, contract.String, proto, settings)
		payload.DownloadClients = append(payload.DownloadClients, rec)
		arrAppendSecretHint(&payload.NeedsSecrets, hint)
	}
	return rows.Err()
}

func sonarrReadSQLiteRemotePathMappings(ctx context.Context, db *sql.DB, tables map[string]string, payload *SnapshotPayload) error {
	exact, ok := tables["remotepathmappings"]
	if !ok {
		return nil
	}
	cols, err := arrSQLiteColumns(ctx, db, exact)
	if err != nil {
		return err
	}
	q := fmt.Sprintf("SELECT %s, %s, %s FROM %s ORDER BY %s",
		arrSQLiteColExpr(cols, "", "Host", "''"),
		arrSQLiteColExpr(cols, "", "RemotePath", "''"),
		arrSQLiteColExpr(cols, "", "LocalPath", "''"),
		arrSQLiteQuoteIdent(exact),
		arrSQLiteColExpr(cols, "", "Id", "1"),
	)
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return fmt.Errorf("querying Sonarr RemotePathMappings: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var host, remotePath, localPath sql.NullString
		if err := rows.Scan(&host, &remotePath, &localPath); err != nil {
			continue
		}
		sonarrAppendRemotePathMapping(payload, host.String, remotePath.String, localPath.String)
	}
	return rows.Err()
}

func sonarrReadSQLiteNotifications(ctx context.Context, db *sql.DB, tables map[string]string, payload *SnapshotPayload) error {
	exact, ok := tables["notifications"]
	if !ok {
		return nil
	}
	cols, err := arrSQLiteColumns(ctx, db, exact)
	if err != nil {
		return err
	}
	q := fmt.Sprintf(`SELECT %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s
		FROM %s ORDER BY %s`,
		arrSQLiteColExpr(cols, "", "Id", "0"),
		arrSQLiteColExpr(cols, "", "Name", "''"),
		arrSQLiteColExpr(cols, "", "Implementation", "''"),
		arrSQLiteColExpr(cols, "", "Settings", "'{}'"),
		arrSQLiteColExpr(cols, "", "OnGrab", "0"),
		arrSQLiteColExpr(cols, "", "OnDownload", arrSQLiteColExpr(cols, "", "OnImport", "0")),
		arrSQLiteColExpr(cols, "", "OnUpgrade", "0"),
		arrSQLiteColExpr(cols, "", "OnRename", "0"),
		arrSQLiteColExpr(cols, "", "OnSeriesAdd", "0"),
		arrSQLiteColExpr(cols, "", "OnSeriesDelete", "0"),
		arrSQLiteColExpr(cols, "", "OnEpisodeFileDelete", "0"),
		arrSQLiteColExpr(cols, "", "OnEpisodeFileDeleteForUpgrade", "0"),
		arrSQLiteColExpr(cols, "", "OnImportFailure", arrSQLiteColExpr(cols, "", "OnDownloadFailure", "0")),
		arrSQLiteColExpr(cols, "", "OnManualInteractionRequired", "0"),
		arrSQLiteColExpr(cols, "", "OnHealthIssue", arrSQLiteColExpr(cols, "", "OnHealth", "0")),
		arrSQLiteColExpr(cols, "", "IncludeHealthWarnings", "0"),
		arrSQLiteColExpr(cols, "", "OnApplicationUpdate", "0"),
		arrSQLiteQuoteIdent(exact),
		arrSQLiteColExpr(cols, "", "Id", "1"),
	)
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return fmt.Errorf("querying Sonarr Notifications: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id sql.NullInt64
		var name, impl, settingsRaw sql.NullString
		var onGrab, onDownload, onUpgrade, onRename, onAdded, onDelete, onFileDel, onFileDelUpg, onFail, onManual, onHealth, incWarn, onAppUpd sql.NullInt64
		if err := rows.Scan(&id, &name, &impl, &settingsRaw, &onGrab, &onDownload, &onUpgrade, &onRename, &onAdded, &onDelete, &onFileDel, &onFileDelUpg, &onFail, &onManual, &onHealth, &incWarn, &onAppUpd); err != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "notifications",
				Code:     "scan_failed",
				Message:  fmt.Sprintf("skipped corrupt Notifications row: %v", err),
			})
			continue
		}
		settings, err := arrParseSettingsJSON(settingsRaw.String)
		if err != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "notifications",
				Code:     "decode_failed",
				Item:     name.String,
				Message:  fmt.Sprintf("skipped notification %q with corrupt settings JSON: %v", name.String, err),
			})
			continue
		}
		events := arrNotificationEvents{
			OnGrab:                      arrSQLiteBool(onGrab),
			OnImport:                    arrSQLiteBool(onDownload),
			OnUpgrade:                   arrSQLiteBool(onUpgrade),
			OnRename:                    arrSQLiteBool(onRename),
			OnMovieAdded:                arrSQLiteBool(onAdded),
			OnMovieDelete:               arrSQLiteBool(onDelete),
			OnMovieFileDelete:           arrSQLiteBool(onFileDel),
			OnMovieFileDeleteUpgrade:    arrSQLiteBool(onFileDelUpg),
			OnDownloadFailure:           arrSQLiteBool(onFail),
			OnManualInteractionRequired: arrSQLiteBool(onManual),
			OnHealthIssue:               arrSQLiteBool(onHealth),
			IncludeHealthWarnings:       arrSQLiteBool(incWarn),
			OnApplicationUpdate:         arrSQLiteBool(onAppUpd),
		}
		rec, hint := arrMapNotification(SourceSonarr, int(id.Int64), name.String, impl.String, settings, events)
		payload.Notifications = append(payload.Notifications, rec)
		arrAppendSecretHint(&payload.NeedsSecrets, hint)
	}
	return rows.Err()
}

func sonarrBuildEpisodes(apiEpisodes []sonarrAPIEpisode, episodeLookup map[int]sonarrEpisodeLookup) ([]EpisodeRecord, map[int][]int) {
	episodes := make([]EpisodeRecord, 0, len(apiEpisodes))
	epNumsByFileID := make(map[int][]int)

	for _, ae := range apiEpisodes {
		if ae.ID > 0 {
			episodeLookup[ae.ID] = sonarrEpisodeLookup{
				SeasonNumber:  ae.SeasonNumber,
				EpisodeNumber: ae.EpisodeNumber,
			}
		}
		hasFile := ae.HasFile || ae.EpisodeFileID > 0
		episodes = append(episodes, EpisodeRecord{
			SourceID:              ae.ID,
			SeasonNumber:          ae.SeasonNumber,
			EpisodeNumber:         ae.EpisodeNumber,
			AbsoluteEpisodeNumber: ae.AbsoluteEpisodeNumber,
			Title:                 strings.TrimSpace(ae.Title),
			AirDate:               strings.TrimSpace(ae.AirDate),
			Monitored:             ae.Monitored,
			HasFile:               hasFile,
			EpisodeFileSourceID:   ae.EpisodeFileID,
		})
		if ae.EpisodeFileID > 0 {
			epNumsByFileID[ae.EpisodeFileID] = append(epNumsByFileID[ae.EpisodeFileID], ae.EpisodeNumber)
		}
	}

	sort.Slice(episodes, func(i, j int) bool {
		if episodes[i].SeasonNumber != episodes[j].SeasonNumber {
			return episodes[i].SeasonNumber < episodes[j].SeasonNumber
		}
		return episodes[i].EpisodeNumber < episodes[j].EpisodeNumber
	})
	for fileID, nums := range epNumsByFileID {
		epNumsByFileID[fileID] = sonarrUniqueSortedInts(nums)
	}
	return episodes, epNumsByFileID
}

func sonarrBuildEpisodeFiles(payload *SnapshotPayload, seriesTitle, seriesPath string, apiFiles []sonarrAPIEpisodeFile, epNumsByFileID map[int][]int) []EpisodeFileRecord {
	files := make([]EpisodeFileRecord, 0, len(apiFiles))
	for _, ef := range apiFiles {
		qID, qName, srcQID, resolved, parseErr := arrParseFileQuality(SourceSonarr, string(ef.Quality))
		if parseErr != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "episode_files",
				Code:     "quality_decode_failed",
				Item:     seriesTitle,
				Message:  fmt.Sprintf("series %q episode file (id=%d) had unreadable quality JSON: %v", seriesTitle, ef.ID, parseErr),
			})
		} else if !resolved && (srcQID != 0 || qName != "") {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "episode_files",
				Code:     "unmapped_quality",
				Item:     seriesTitle,
				Message:  fmt.Sprintf("series %q episode file (id=%d) quality (id=%d, name=%q) could not be mapped to ArrGo quality", seriesTitle, ef.ID, srcQID, qName),
			})
		}

		fullPath := strings.TrimSpace(ef.Path)
		if fullPath == "" {
			fullPath = arrJoinMediaPath(seriesPath, ef.RelativePath)
		}

		files = append(files, EpisodeFileRecord{
			SourceID:        ef.ID,
			SeasonNumber:    ef.SeasonNumber,
			EpisodeNumbers:  append([]int(nil), epNumsByFileID[ef.ID]...),
			RelativePath:    strings.TrimSpace(ef.RelativePath),
			Path:            fullPath,
			SizeBytes:       ef.Size,
			QualityID:       qID,
			QualityName:     qName,
			SourceQualityID: srcQID,
			ReleaseGroup:    strings.TrimSpace(ef.ReleaseGroup),
			SceneName:       strings.TrimSpace(ef.SceneName),
		})
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].SeasonNumber != files[j].SeasonNumber {
			return files[i].SeasonNumber < files[j].SeasonNumber
		}
		if len(files[i].EpisodeNumbers) > 0 && len(files[j].EpisodeNumbers) > 0 && files[i].EpisodeNumbers[0] != files[j].EpisodeNumbers[0] {
			return files[i].EpisodeNumbers[0] < files[j].EpisodeNumbers[0]
		}
		return files[i].SourceID < files[j].SourceID
	})
	return files
}

func sonarrResolveEpisodeIDs(epIDs []int, lookup map[int]sonarrEpisodeLookup) (int, []int) {
	if len(epIDs) == 0 {
		return 0, nil
	}
	seasonNum := 0
	var epNums []int
	for _, id := range epIDs {
		ep, ok := lookup[id]
		if !ok {
			continue
		}
		if seasonNum == 0 {
			seasonNum = ep.SeasonNumber
		}
		epNums = append(epNums, ep.EpisodeNumber)
	}
	return seasonNum, sonarrUniqueSortedInts(epNums)
}

func sonarrUniqueSortedInts(in []int) []int {
	if len(in) == 0 {
		return nil
	}
	cp := append([]int(nil), in...)
	sort.Ints(cp)
	out := cp[:0]
	for _, v := range cp {
		if len(out) == 0 || out[len(out)-1] != v {
			out = append(out, v)
		}
	}
	return out
}

func sonarrApplyNaming(payload *SnapshotPayload, renameEpisodes bool, seriesFolder, seasonFolder, standardEp, dailyEp, animeEp string) {
	rawSeries := strings.TrimSpace(seriesFolder)
	rawSeason := strings.TrimSpace(seasonFolder)
	rawStd := strings.TrimSpace(standardEp)
	rawDaily := strings.TrimSpace(dailyEp)
	rawAnime := strings.TrimSpace(animeEp)
	if rawSeries == "" && rawSeason == "" && rawStd == "" && rawDaily == "" && rawAnime == "" && !renameEpisodes {
		return
	}
	cfg, warns := NormalizeNamingConfig(naming.Config{
		SeriesFolder:    rawSeries,
		SeasonFolder:    rawSeason,
		StandardEpisode: rawStd,
		DailyEpisode:    rawDaily,
		AnimeEpisode:    rawAnime,
	})
	payload.Naming = &NamingRecord{
		SourceApp:               SourceSonarr,
		Config:                  cfg,
		HasSeries:               true,
		RenameEpisodes:          renameEpisodes,
		OriginalSeriesFolder:    rawSeries,
		OriginalSeasonFolder:    rawSeason,
		OriginalStandardEpisode: rawStd,
		OriginalDailyEpisode:    rawDaily,
		OriginalAnimeEpisode:    rawAnime,
		Warnings:                warns,
	}
	for _, w := range warns {
		payload.Warnings = append(payload.Warnings, Warning{
			Category: "naming",
			Code:     w.Action,
			Item:     w.Field,
			Message:  w.Message,
		})
	}
}

func sonarrBuildBlocklistRecord(tmdbID, tvdbID, seasonNum int, epNums []int, sourceTitle, protocol, rawHash, message string) BlocklistRecord {
	rec := BlocklistRecord{
		SourceApp:      SourceSonarr,
		MediaType:      "show",
		ShowTmdbID:     tmdbID,
		ShowTvdbID:     tvdbID,
		SeasonNumber:   seasonNum,
		EpisodeNumbers: epNums,
		SourceTitle:    strings.TrimSpace(sourceTitle),
		Protocol:       protocol,
		Message:        strings.TrimSpace(message),
	}
	if protocol == "usenet" {
		rec.Skipped = true
		rec.SkipReason = "usenet blocklist entries are not supported"
		return rec
	}
	hash, ok := arrExtractBlocklistHash(rawHash)
	if !ok {
		rec.Skipped = true
		rec.SkipReason = "blocklist entry has no valid torrent infohash"
		return rec
	}
	rec.Protocol = "torrent"
	rec.CanonicalHash = hash
	return rec
}

func sonarrAppendRemotePathMapping(payload *SnapshotPayload, host, remotePath, localPath string) {
	h := strings.TrimSpace(host)
	r := strings.TrimSpace(remotePath)
	l := strings.TrimSpace(localPath)
	if h == "" || r == "" || l == "" {
		return
	}
	h, _ = StripURLCredentials(h)
	payload.RemotePathMappings = append(payload.RemotePathMappings, RemotePathMappingRecord{
		SourceApp:  SourceSonarr,
		Host:       h,
		RemotePath: r,
		LocalPath:  l,
	})
}

func sonarrNormalizeSeriesType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "daily":
		return "daily"
	case "2", "anime":
		return "anime"
	default:
		return "standard"
	}
}

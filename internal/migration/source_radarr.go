package migration

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/importlists"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/naming"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

// RadarrReader extracts read-only, secret-free migration snapshots from a live
// Radarr v5 instance or an extracted Radarr v5 backup archive.
type RadarrReader struct {
	httpClient *http.Client
}

var _ SourceReader = (*RadarrReader)(nil)

// NewRadarrReader constructs a Radarr v5 SourceReader. When httpClient is nil,
// a default client with a sane timeout is used.
func NewRadarrReader(httpClient *http.Client) *RadarrReader {
	return &RadarrReader{httpClient: httpClient}
}

type radarrAPIStatus struct {
	Version string `json:"version"`
}

type radarrAPICustomFormat struct {
	ID                              int             `json:"id"`
	Name                            string          `json:"name"`
	IncludeCustomFormatWhenRenaming bool            `json:"includeCustomFormatWhenRenaming"`
	Specifications                  json.RawMessage `json:"specifications"`
}

type radarrAPIQualityProfile struct {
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

type radarrAPIRootFolder struct {
	ID   int    `json:"id"`
	Path string `json:"path"`
}

type radarrAPINamingConfig struct {
	RenameMovies        bool   `json:"renameMovies"`
	StandardMovieFormat string `json:"standardMovieFormat"`
	MovieFolderFormat   string `json:"movieFolderFormat"`
}

type radarrAPIExclusion struct {
	ID         int    `json:"id"`
	TmdbID     int    `json:"tmdbId"`
	MovieTitle string `json:"movieTitle"`
	MovieYear  int    `json:"movieYear"`
}

type radarrAPIMovieFile struct {
	ID           int             `json:"id"`
	MovieID      int             `json:"movieId"`
	RelativePath string          `json:"relativePath"`
	Path         string          `json:"path"`
	Size         int64           `json:"size"`
	Quality      json.RawMessage `json:"quality"`
	ReleaseGroup string          `json:"releaseGroup"`
	SceneName    string          `json:"sceneName"`
	Edition      string          `json:"edition"`
}

type radarrAPIMovie struct {
	ID                  int                 `json:"id"`
	TmdbID              int                 `json:"tmdbId"`
	ImdbID              string              `json:"imdbId"`
	Title               string              `json:"title"`
	Year                int                 `json:"year"`
	Monitored           bool                `json:"monitored"`
	MinimumAvailability string              `json:"minimumAvailability"`
	QualityProfileID    int                 `json:"qualityProfileId"`
	RootFolderPath      string              `json:"rootFolderPath"`
	Path                string              `json:"path"`
	MovieFileID         int                 `json:"movieFileId"`
	MovieFile           *radarrAPIMovieFile `json:"movieFile"`
}

type radarrAPIBlocklistItem struct {
	ID              int    `json:"id"`
	MovieID         int    `json:"movieId"`
	SourceTitle     string `json:"sourceTitle"`
	Protocol        string `json:"protocol"`
	Message         string `json:"message"`
	TorrentInfoHash string `json:"torrentInfoHash"`
}

type radarrAPIImportList struct {
	ID                 int           `json:"id"`
	Name               string        `json:"name"`
	Implementation     string        `json:"implementation"`
	Enabled            bool          `json:"enabled"`
	EnableAuto         bool          `json:"enableAuto"`
	QualityProfileID   int           `json:"qualityProfileId"`
	RootFolderPath     string        `json:"rootFolderPath"`
	Monitor            string        `json:"monitor"`
	SearchOnAdd        bool          `json:"searchOnAdd"`
	MinRefreshInterval string        `json:"minRefreshInterval"`
	Fields             []arrAPIField `json:"fields"`
}

type radarrAPIIndexer struct {
	ID             int           `json:"id"`
	Name           string        `json:"name"`
	Implementation string        `json:"implementation"`
	ConfigContract string        `json:"configContract"`
	Protocol       string        `json:"protocol"`
	Fields         []arrAPIField `json:"fields"`
}

type radarrAPIDownloadClient struct {
	ID             int           `json:"id"`
	Name           string        `json:"name"`
	Implementation string        `json:"implementation"`
	ConfigContract string        `json:"configContract"`
	Protocol       string        `json:"protocol"`
	Enable         bool          `json:"enable"`
	Fields         []arrAPIField `json:"fields"`
}

type radarrAPIRemotePathMapping struct {
	ID         int    `json:"id"`
	Host       string `json:"host"`
	RemotePath string `json:"remotePath"`
	LocalPath  string `json:"localPath"`
}

type radarrAPINotification struct {
	ID                          int           `json:"id"`
	Name                        string        `json:"name"`
	Implementation              string        `json:"implementation"`
	Fields                      []arrAPIField `json:"fields"`
	OnGrab                      bool          `json:"onGrab"`
	OnDownload                  bool          `json:"onDownload"`
	OnImport                    bool          `json:"onImport"`
	OnUpgrade                   bool          `json:"onUpgrade"`
	OnRename                    bool          `json:"onRename"`
	OnMovieAdded                bool          `json:"onMovieAdded"`
	OnMovieDelete               bool          `json:"onMovieDelete"`
	OnMovieFileDelete           bool          `json:"onMovieFileDelete"`
	OnMovieFileDeleteForUpgrade bool          `json:"onMovieFileDeleteForUpgrade"`
	OnDownloadFailure           bool          `json:"onDownloadFailure"`
	OnManualInteractionRequired bool          `json:"onManualInteractionRequired"`
	OnHealthIssue               bool          `json:"onHealthIssue"`
	OnHealth                    bool          `json:"onHealth"`
	IncludeHealthWarnings       bool          `json:"includeHealthWarnings"`
	OnApplicationUpdate         bool          `json:"onApplicationUpdate"`
}

// ReadLive connects read-only (HTTP GET with X-Api-Key) to a live Radarr v5
// instance and produces a secret-free SnapshotPayload.
func (r *RadarrReader) ReadLive(ctx context.Context, req LiveSourceRequest) (*SnapshotPayload, error) {
	baseURL, err := arrNormalizeBaseURL(req.URL)
	if err != nil {
		return nil, fmt.Errorf("radarr live capture: %w", err)
	}
	client := arrNewHTTPClient(r.httpClient)
	apiKey := req.APIKey

	var status radarrAPIStatus
	if _, err := arrGetJSON(ctx, client, baseURL, "/api/v3/system/status", apiKey, &status); err != nil {
		return nil, fmt.Errorf("radarr system status: %w", err)
	}

	payload := &SnapshotPayload{
		SourceApp:     SourceRadarr,
		SourceVersion: strings.TrimSpace(status.Version),
	}

	// Custom Formats
	cfNames := make(map[int]string)
	var rawCFs []json.RawMessage
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/customformat", apiKey, &rawCFs); err != nil {
		return nil, fmt.Errorf("radarr custom formats: %w", err)
	} else if ok {
		for _, elem := range rawCFs {
			var wire radarrAPICustomFormat
			if err := json.Unmarshal(elem, &wire); err != nil {
				payload.Warnings = append(payload.Warnings, Warning{
					Category: "custom_formats",
					Code:     "decode_failed",
					Message:  fmt.Sprintf("skipped unreadable custom format: %v", err),
				})
				continue
			}
			rec, err := arrDecodeCustomFormatSpecs(quality.AppRadarr, SourceRadarr, wire.ID, wire.Name, wire.IncludeCustomFormatWhenRenaming, wire.Specifications)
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
	var apiProfiles []radarrAPIQualityProfile
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/qualityprofile", apiKey, &apiProfiles); err != nil {
		return nil, fmt.Errorf("radarr quality profiles: %w", err)
	} else if ok {
		for _, ap := range apiProfiles {
			upgradeAllowed := ap.UpgradeAllowed
			if ap.UpgradesAllowed != nil {
				upgradeAllowed = *ap.UpgradesAllowed
			}
			rec := arrMapQualityProfile(SourceRadarr, ap.ID, ap.Name, upgradeAllowed, ap.Cutoff, ap.Items, ap.MinFormatScore, ap.CutoffFormatScore, ap.FormatItems, cfNames)
			payload.QualityProfiles = append(payload.QualityProfiles, rec)
			qpNames[rec.SourceID] = rec.Name
		}
	}

	// Root Folders
	var apiRoots []radarrAPIRootFolder
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/rootfolder", apiKey, &apiRoots); err != nil {
		return nil, fmt.Errorf("radarr root folders: %w", err)
	} else if ok {
		for _, rf := range apiRoots {
			p := strings.TrimSpace(rf.Path)
			if p == "" {
				continue
			}
			payload.RootFolders = append(payload.RootFolders, RootFolderRecord{
				SourceApp: SourceRadarr,
				MediaType: "movie",
				Path:      p,
			})
		}
	}

	// Naming Config
	var apiNaming radarrAPINamingConfig
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/config/naming", apiKey, &apiNaming); err != nil {
		return nil, fmt.Errorf("radarr naming config: %w", err)
	} else if ok {
		radarrApplyNaming(payload, apiNaming.RenameMovies, apiNaming.MovieFolderFormat, apiNaming.StandardMovieFormat)
	}

	// Import Exclusions
	var apiExclusions []radarrAPIExclusion
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/exclusions", apiKey, &apiExclusions); err != nil {
		return nil, fmt.Errorf("radarr exclusions: %w", err)
	} else if ok {
		for _, ex := range apiExclusions {
			if ex.TmdbID <= 0 {
				continue
			}
			payload.Exclusions = append(payload.Exclusions, ExclusionRecord{
				SourceApp: SourceRadarr,
				MediaType: "movie",
				TmdbID:    ex.TmdbID,
				Title:     strings.TrimSpace(ex.MovieTitle),
				Year:      ex.MovieYear,
			})
		}
	}

	// Movies & MovieFiles
	var apiMovies []radarrAPIMovie
	if _, err := arrGetJSON(ctx, client, baseURL, "/api/v3/movie", apiKey, &apiMovies); err != nil {
		return nil, fmt.Errorf("radarr movies: %w", err)
	}

	movieFilesByID := make(map[int]radarrAPIMovieFile)
	movieFilesByMovieID := make(map[int]radarrAPIMovieFile)
	var apiMovieFiles []radarrAPIMovieFile
	// Some Radarr versions require movieId query param on /api/v3/moviefile (returning 400).
	// Ignore 400/404/405 and rely on inline movie.movieFile when unavailable.
	if statusCode, mfErr := arrGetJSON(ctx, client, baseURL, "/api/v3/moviefile", apiKey, &apiMovieFiles); mfErr == nil {
		for _, mf := range apiMovieFiles {
			if mf.ID > 0 {
				movieFilesByID[mf.ID] = mf
			}
			if mf.MovieID > 0 {
				movieFilesByMovieID[mf.MovieID] = mf
			}
		}
	} else if statusCode != http.StatusNotFound && statusCode != http.StatusBadRequest && statusCode != http.StatusMethodNotAllowed {
		return nil, fmt.Errorf("radarr movie files: %w", mfErr)
	}

	movieTmdbByID := make(map[int]int, len(apiMovies))
	for _, am := range apiMovies {
		if am.TmdbID <= 0 {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "movies",
				Code:     "missing_tmdb_id",
				Item:     am.Title,
				Message:  fmt.Sprintf("skipped movie %q (id=%d) with missing TMDb ID", am.Title, am.ID),
			})
			continue
		}
		movieTmdbByID[am.ID] = am.TmdbID

		rootPath := strings.TrimSpace(am.RootFolderPath)
		if rootPath == "" {
			rootPath = arrInferRootFolder(am.Path, payload.RootFolders)
		}

		rec := MovieRecord{
			SourceID:               am.ID,
			TmdbID:                 am.TmdbID,
			ImdbID:                 strings.TrimSpace(am.ImdbID),
			Title:                  strings.TrimSpace(am.Title),
			Year:                   am.Year,
			Monitored:              am.Monitored,
			MinimumAvailability:    radarrNormalizeAvailability(am.MinimumAvailability),
			QualityProfileSourceID: am.QualityProfileID,
			QualityProfileName:     qpNames[am.QualityProfileID],
			RootFolderPath:         rootPath,
			Path:                   strings.TrimSpace(am.Path),
		}

		var chosenFile *radarrAPIMovieFile
		if mf, ok := movieFilesByMovieID[am.ID]; ok {
			chosenFile = &mf
		} else if am.MovieFileID > 0 {
			if mf, ok := movieFilesByID[am.MovieFileID]; ok {
				chosenFile = &mf
			}
		}
		if chosenFile == nil && am.MovieFile != nil {
			chosenFile = am.MovieFile
		}
		if chosenFile != nil {
			rec.MovieFile = radarrMapMovieFile(payload, rec.Title, rec.Path, *chosenFile)
		}

		payload.Movies = append(payload.Movies, rec)
	}

	// Blocklist
	if err := radarrReadLiveBlocklist(ctx, client, baseURL, apiKey, movieTmdbByID, payload); err != nil {
		return nil, fmt.Errorf("radarr blocklist: %w", err)
	}

	// Import Lists
	var apiLists []radarrAPIImportList
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/importlist", apiKey, &apiLists); err != nil {
		return nil, fmt.Errorf("radarr import lists: %w", err)
	} else if ok {
		for _, al := range apiLists {
			enabled := al.Enabled || al.EnableAuto
			rec, hint := arrMapImportList(
				SourceRadarr, al.ID, al.Name, al.Implementation, string(importlists.MediaMovie),
				enabled, al.QualityProfileID, qpNames[al.QualityProfileID],
				al.RootFolderPath, al.Monitor, al.SearchOnAdd,
				arrParseDurationMinutes(al.MinRefreshInterval),
				arrFieldsToMap(al.Fields),
			)
			payload.ImportLists = append(payload.ImportLists, rec)
			arrAppendSecretHint(&payload.NeedsSecrets, hint)
		}
	}

	// Indexers
	var apiIndexers []radarrAPIIndexer
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/indexer", apiKey, &apiIndexers); err != nil {
		return nil, fmt.Errorf("radarr indexers: %w", err)
	} else if ok {
		for _, ai := range apiIndexers {
			rec, hint := arrMapIndexer(SourceRadarr, ai.ID, ai.Name, ai.Implementation, ai.ConfigContract, ai.Protocol, arrFieldsToMap(ai.Fields))
			payload.Indexers = append(payload.Indexers, rec)
			arrAppendSecretHint(&payload.NeedsSecrets, hint)
		}
	}

	// Download Clients
	var apiClients []radarrAPIDownloadClient
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/downloadclient", apiKey, &apiClients); err != nil {
		return nil, fmt.Errorf("radarr download clients: %w", err)
	} else if ok {
		for _, ac := range apiClients {
			rec, hint := arrMapDownloadClient(SourceRadarr, ac.ID, ac.Name, ac.Implementation, ac.ConfigContract, ac.Protocol, arrFieldsToMap(ac.Fields))
			payload.DownloadClients = append(payload.DownloadClients, rec)
			arrAppendSecretHint(&payload.NeedsSecrets, hint)
		}
	}

	// Remote Path Mappings
	var apiRPMs []radarrAPIRemotePathMapping
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/remotepathmapping", apiKey, &apiRPMs); err != nil {
		return nil, fmt.Errorf("radarr remote path mappings: %w", err)
	} else if ok {
		for _, rpm := range apiRPMs {
			radarrAppendRemotePathMapping(payload, rpm.Host, rpm.RemotePath, rpm.LocalPath)
		}
	}

	// Notifications
	var apiNotifs []radarrAPINotification
	if ok, err := arrGetOptionalJSON(ctx, client, baseURL, "/api/v3/notification", apiKey, &apiNotifs); err != nil {
		return nil, fmt.Errorf("radarr notifications: %w", err)
	} else if ok {
		for _, an := range apiNotifs {
			events := arrNotificationEvents{
				OnGrab:                      an.OnGrab,
				OnImport:                    an.OnDownload || an.OnImport,
				OnUpgrade:                   an.OnUpgrade,
				OnRename:                    an.OnRename,
				OnMovieAdded:                an.OnMovieAdded,
				OnMovieDelete:               an.OnMovieDelete,
				OnMovieFileDelete:           an.OnMovieFileDelete,
				OnMovieFileDeleteUpgrade:    an.OnMovieFileDeleteForUpgrade,
				OnDownloadFailure:           an.OnDownloadFailure,
				OnManualInteractionRequired: an.OnManualInteractionRequired,
				OnHealthIssue:               an.OnHealthIssue || an.OnHealth,
				IncludeHealthWarnings:       an.IncludeHealthWarnings,
				OnApplicationUpdate:         an.OnApplicationUpdate,
			}
			rec, hint := arrMapNotification(SourceRadarr, an.ID, an.Name, an.Implementation, arrFieldsToMap(an.Fields), events)
			payload.Notifications = append(payload.Notifications, rec)
			arrAppendSecretHint(&payload.NeedsSecrets, hint)
		}
	}

	// Omitted items (Tags, DelayProfiles, ReleaseProfiles, History)
	payload.OmittedItems = append(payload.OmittedItems, arrCollectLiveOmitted(ctx, client, baseURL, apiKey, SourceRadarr)...)
	arrSortSecretHints(payload.NeedsSecrets)

	return payload, nil
}

func radarrReadLiveBlocklist(ctx context.Context, client *http.Client, baseURL, apiKey string, movieTmdbByID map[int]int, payload *SnapshotPayload) error {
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
			var item radarrAPIBlocklistItem
			if err := json.Unmarshal(elem, &item); err != nil {
				payload.Warnings = append(payload.Warnings, Warning{
					Category: "blocklist",
					Code:     "decode_failed",
					Message:  fmt.Sprintf("skipped corrupt blocklist entry: %v", err),
				})
				continue
			}
			payload.Blocklist = append(payload.Blocklist, radarrBuildBlocklistRecord(
				movieTmdbByID[item.MovieID],
				item.SourceTitle,
				arrProtocolName(item.Protocol, 0, false),
				item.TorrentInfoHash,
				item.Message,
			))
		}
		if !paginated || len(records) == 0 || page*arrBlocklistPageSize >= totalRecords {
			break
		}
	}
	return nil
}

// ReadArchive opens radarr.db (or a schema-matching *.db) in archiveDir in
// immutable read-only SQLite mode and produces a secret-free SnapshotPayload.
// config.xml is never opened or read.
func (r *RadarrReader) ReadArchive(ctx context.Context, archiveDir string) (*SnapshotPayload, error) {
	dbPath, err := arrFindSQLiteDB(ctx, archiveDir, []string{"radarr.db"}, []string{"Movies"})
	if err != nil {
		return nil, fmt.Errorf("locating radarr database: %w", err)
	}

	db, err := OpenReadOnlySQLite(ctx, dbPath)
	if err != nil {
		return nil, fmt.Errorf("opening radarr database: %w", err)
	}
	defer db.Close()

	tables, err := arrSQLiteTables(ctx, db)
	if err != nil {
		return nil, fmt.Errorf("inspecting radarr schema: %w", err)
	}

	payload := &SnapshotPayload{
		SourceApp:     SourceRadarr,
		SourceVersion: arrSQLiteReadSchemaVersion(ctx, db, tables),
	}

	cfNames, err := radarrReadSQLiteCustomFormats(ctx, db, tables, payload)
	if err != nil {
		return nil, err
	}
	qpNames, err := radarrReadSQLiteQualityProfiles(ctx, db, tables, cfNames, payload)
	if err != nil {
		return nil, err
	}
	if err := radarrReadSQLiteRootFolders(ctx, db, tables, payload); err != nil {
		return nil, err
	}
	if err := radarrReadSQLiteNamingConfig(ctx, db, tables, payload); err != nil {
		return nil, err
	}
	if err := radarrReadSQLiteExclusions(ctx, db, tables, payload); err != nil {
		return nil, err
	}
	movieTmdbByID, err := radarrReadSQLiteMoviesAndFiles(ctx, db, tables, qpNames, payload)
	if err != nil {
		return nil, err
	}
	if err := radarrReadSQLiteBlocklist(ctx, db, tables, movieTmdbByID, payload); err != nil {
		return nil, err
	}
	if err := radarrReadSQLiteImportLists(ctx, db, tables, qpNames, payload); err != nil {
		return nil, err
	}
	if err := radarrReadSQLiteIndexers(ctx, db, tables, payload); err != nil {
		return nil, err
	}
	if err := radarrReadSQLiteDownloadClients(ctx, db, tables, payload); err != nil {
		return nil, err
	}
	if err := radarrReadSQLiteRemotePathMappings(ctx, db, tables, payload); err != nil {
		return nil, err
	}
	if err := radarrReadSQLiteNotifications(ctx, db, tables, payload); err != nil {
		return nil, err
	}

	payload.OmittedItems = append(payload.OmittedItems, arrCollectSQLiteOmitted(ctx, db, tables, SourceRadarr)...)
	arrSortSecretHints(payload.NeedsSecrets)

	return payload, nil
}

func radarrReadSQLiteCustomFormats(ctx context.Context, db *sql.DB, tables map[string]string, payload *SnapshotPayload) (map[int]string, error) {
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
		return nil, fmt.Errorf("querying Radarr CustomFormats: %w", err)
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
		rec, err := arrDecodeCustomFormatSpecs(quality.AppRadarr, SourceRadarr, id, name.String, arrSQLiteBool(includeRename), []byte(specs.String))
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

func radarrReadSQLiteQualityProfiles(ctx context.Context, db *sql.DB, tables map[string]string, cfNames map[int]string, payload *SnapshotPayload) (map[int]string, error) {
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
		return nil, fmt.Errorf("querying Radarr QualityProfiles: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id, cutoff, minScore, cutoffScore sql.NullInt64
		var upgradeAllowed sql.NullInt64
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
			SourceRadarr, int(id.Int64), name.String, arrSQLiteBool(upgradeAllowed),
			int(cutoff.Int64), items, int(minScore.Int64), int(cutoffScore.Int64),
			formatItems, cfNames,
		)
		payload.QualityProfiles = append(payload.QualityProfiles, rec)
		qpNames[rec.SourceID] = rec.Name
	}
	return qpNames, rows.Err()
}

func radarrReadSQLiteRootFolders(ctx context.Context, db *sql.DB, tables map[string]string, payload *SnapshotPayload) error {
	exact, ok := tables["rootfolders"]
	if !ok {
		return nil
	}
	rows, err := db.QueryContext(ctx, "SELECT Path FROM "+arrSQLiteQuoteIdent(exact)+" ORDER BY Id")
	if err != nil {
		return fmt.Errorf("querying Radarr RootFolders: %w", err)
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
			SourceApp: SourceRadarr,
			MediaType: "movie",
			Path:      trimmed,
		})
	}
	return rows.Err()
}

func radarrReadSQLiteNamingConfig(ctx context.Context, db *sql.DB, tables map[string]string, payload *SnapshotPayload) error {
	exact, ok := tables["namingconfig"]
	if !ok {
		return nil
	}
	cols, err := arrSQLiteColumns(ctx, db, exact)
	if err != nil {
		return err
	}
	q := fmt.Sprintf("SELECT %s, %s, %s FROM %s LIMIT 1",
		arrSQLiteColExpr(cols, "", "RenameMovies", "0"),
		arrSQLiteColExpr(cols, "", "MovieFolderFormat", "''"),
		arrSQLiteColExpr(cols, "", "StandardMovieFormat", "''"),
		arrSQLiteQuoteIdent(exact),
	)
	var rename sql.NullInt64
	var folderFmt, fileFmt sql.NullString
	if err := db.QueryRowContext(ctx, q).Scan(&rename, &folderFmt, &fileFmt); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return fmt.Errorf("querying Radarr NamingConfig: %w", err)
	}
	radarrApplyNaming(payload, arrSQLiteBool(rename), folderFmt.String, fileFmt.String)
	return nil
}

func radarrReadSQLiteExclusions(ctx context.Context, db *sql.DB, tables map[string]string, payload *SnapshotPayload) error {
	exact, ok := tables["importexclusions"]
	if !ok {
		return nil
	}
	cols, err := arrSQLiteColumns(ctx, db, exact)
	if err != nil {
		return err
	}
	q := fmt.Sprintf("SELECT %s, %s, %s FROM %s ORDER BY %s",
		arrSQLiteColExpr(cols, "", "TmdbId", "0"),
		arrSQLiteColExpr(cols, "", "MovieTitle", "''"),
		arrSQLiteColExpr(cols, "", "MovieYear", "0"),
		arrSQLiteQuoteIdent(exact),
		arrSQLiteColExpr(cols, "", "Id", "1"),
	)
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return fmt.Errorf("querying Radarr ImportExclusions: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var tmdbID, year sql.NullInt64
		var title sql.NullString
		if err := rows.Scan(&tmdbID, &title, &year); err != nil {
			continue
		}
		if tmdbID.Int64 <= 0 {
			continue
		}
		payload.Exclusions = append(payload.Exclusions, ExclusionRecord{
			SourceApp: SourceRadarr,
			MediaType: "movie",
			TmdbID:    int(tmdbID.Int64),
			Title:     strings.TrimSpace(title.String),
			Year:      int(year.Int64),
		})
	}
	return rows.Err()
}

func radarrReadSQLiteMoviesAndFiles(ctx context.Context, db *sql.DB, tables map[string]string, qpNames map[int]string, payload *SnapshotPayload) (map[int]int, error) {
	movieTmdbByID := make(map[int]int)
	exactMovies, ok := tables["movies"]
	if !ok {
		return movieTmdbByID, nil
	}

	// Preload MovieFiles by Id and MovieId.
	filesByID := make(map[int]radarrAPIMovieFile)
	filesByMovieID := make(map[int]radarrAPIMovieFile)
	if exactFiles, hasFiles := tables["moviefiles"]; hasFiles {
		fCols, err := arrSQLiteColumns(ctx, db, exactFiles)
		if err != nil {
			return nil, err
		}
		fq := fmt.Sprintf("SELECT %s, %s, %s, %s, %s, %s, %s, %s FROM %s",
			arrSQLiteColExpr(fCols, "", "Id", "0"),
			arrSQLiteColExpr(fCols, "", "MovieId", "0"),
			arrSQLiteColExpr(fCols, "", "RelativePath", "''"),
			arrSQLiteColExpr(fCols, "", "Size", "0"),
			arrSQLiteColExpr(fCols, "", "Quality", "''"),
			arrSQLiteColExpr(fCols, "", "ReleaseGroup", "''"),
			arrSQLiteColExpr(fCols, "", "SceneName", "''"),
			arrSQLiteColExpr(fCols, "", "Edition", "''"),
			arrSQLiteQuoteIdent(exactFiles),
		)
		fRows, err := db.QueryContext(ctx, fq)
		if err != nil {
			return nil, fmt.Errorf("querying Radarr MovieFiles: %w", err)
		}
		for fRows.Next() {
			var id, movieID, size sql.NullInt64
			var relPath, qualRaw, relGroup, sceneName, edition sql.NullString
			if err := fRows.Scan(&id, &movieID, &relPath, &size, &qualRaw, &relGroup, &sceneName, &edition); err != nil {
				payload.Warnings = append(payload.Warnings, Warning{
					Category: "movie_files",
					Code:     "scan_failed",
					Message:  fmt.Sprintf("skipped corrupt MovieFiles row: %v", err),
				})
				continue
			}
			mf := radarrAPIMovieFile{
				ID:           int(id.Int64),
				MovieID:      int(movieID.Int64),
				RelativePath: strings.TrimSpace(relPath.String),
				Size:         size.Int64,
				Quality:      json.RawMessage(qualRaw.String),
				ReleaseGroup: strings.TrimSpace(relGroup.String),
				SceneName:    strings.TrimSpace(sceneName.String),
				Edition:      strings.TrimSpace(edition.String),
			}
			if mf.ID > 0 {
				filesByID[mf.ID] = mf
			}
			if mf.MovieID > 0 {
				filesByMovieID[mf.MovieID] = mf
			}
		}
		fErr := fRows.Err()
		_ = fRows.Close()
		if fErr != nil {
			return nil, fErr
		}
	}

	mCols, err := arrSQLiteColumns(ctx, db, exactMovies)
	if err != nil {
		return nil, err
	}

	// Radarr v5 normalizes TmdbId/ImdbId/Title/Year into MovieMetadata joined on Movies.MovieMetadataId = MovieMetadata.Id.
	// Fall back to direct columns on Movies when MovieMetadata is absent.
	var q string
	exactMeta, hasMetaTable := tables["moviemetadata"]
	_, hasMetaFK := mCols["moviemetadataid"]
	if hasMetaTable && hasMetaFK {
		mmCols, err := arrSQLiteColumns(ctx, db, exactMeta)
		if err != nil {
			return nil, err
		}
		q = fmt.Sprintf(`SELECT %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s
			FROM %s m
			LEFT JOIN %s mm ON m.%s = mm.%s
			ORDER BY %s`,
			arrSQLiteColExpr(mCols, "m", "Id", "0"),
			arrSQLiteColExpr(mmCols, "mm", "TmdbId", arrSQLiteColExpr(mCols, "m", "TmdbId", "0")),
			arrSQLiteColExpr(mmCols, "mm", "ImdbId", arrSQLiteColExpr(mCols, "m", "ImdbId", "''")),
			arrSQLiteColExpr(mmCols, "mm", "Title", arrSQLiteColExpr(mCols, "m", "Title", "''")),
			arrSQLiteColExpr(mmCols, "mm", "Year", arrSQLiteColExpr(mCols, "m", "Year", "0")),
			arrSQLiteColExpr(mCols, "m", "Monitored", "0"),
			arrSQLiteColExpr(mCols, "m", "MinimumAvailability", "''"),
			arrSQLiteColExpr(mCols, "m", "QualityProfileId", "0"),
			arrSQLiteColExpr(mCols, "m", "RootFolderPath", "''"),
			arrSQLiteColExpr(mCols, "m", "Path", "''"),
			arrSQLiteColExpr(mCols, "m", "MovieFileId", "0"),
			arrSQLiteQuoteIdent(exactMovies),
			arrSQLiteQuoteIdent(exactMeta),
			arrSQLiteQuoteIdent(mCols["moviemetadataid"]),
			arrSQLiteQuoteIdent(mmCols["id"]),
			arrSQLiteColExpr(mCols, "m", "Id", "1"),
		)
	} else {
		q = fmt.Sprintf(`SELECT %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s
			FROM %s m
			ORDER BY %s`,
			arrSQLiteColExpr(mCols, "m", "Id", "0"),
			arrSQLiteColExpr(mCols, "m", "TmdbId", "0"),
			arrSQLiteColExpr(mCols, "m", "ImdbId", "''"),
			arrSQLiteColExpr(mCols, "m", "Title", "''"),
			arrSQLiteColExpr(mCols, "m", "Year", "0"),
			arrSQLiteColExpr(mCols, "m", "Monitored", "0"),
			arrSQLiteColExpr(mCols, "m", "MinimumAvailability", "''"),
			arrSQLiteColExpr(mCols, "m", "QualityProfileId", "0"),
			arrSQLiteColExpr(mCols, "m", "RootFolderPath", "''"),
			arrSQLiteColExpr(mCols, "m", "Path", "''"),
			arrSQLiteColExpr(mCols, "m", "MovieFileId", "0"),
			arrSQLiteQuoteIdent(exactMovies),
			arrSQLiteColExpr(mCols, "m", "Id", "1"),
		)
	}

	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("querying Radarr Movies: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id, tmdbID, year, monitored, qpID, fileID sql.NullInt64
		var imdbID, title, minAvail, rootPath, moviePath sql.NullString
		if err := rows.Scan(&id, &tmdbID, &imdbID, &title, &year, &monitored, &minAvail, &qpID, &rootPath, &moviePath, &fileID); err != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "movies",
				Code:     "scan_failed",
				Message:  fmt.Sprintf("skipped corrupt Movies row: %v", err),
			})
			continue
		}
		if tmdbID.Int64 <= 0 {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "movies",
				Code:     "missing_tmdb_id",
				Item:     title.String,
				Message:  fmt.Sprintf("skipped movie %q (id=%d) with missing TMDb ID", title.String, id.Int64),
			})
			continue
		}
		mID := int(id.Int64)
		movieTmdbByID[mID] = int(tmdbID.Int64)

		rfPath := strings.TrimSpace(rootPath.String)
		if rfPath == "" {
			rfPath = arrInferRootFolder(moviePath.String, payload.RootFolders)
		}

		rec := MovieRecord{
			SourceID:               mID,
			TmdbID:                 int(tmdbID.Int64),
			ImdbID:                 strings.TrimSpace(imdbID.String),
			Title:                  strings.TrimSpace(title.String),
			Year:                   int(year.Int64),
			Monitored:              arrSQLiteBool(monitored),
			MinimumAvailability:    radarrNormalizeAvailability(minAvail.String),
			QualityProfileSourceID: int(qpID.Int64),
			QualityProfileName:     qpNames[int(qpID.Int64)],
			RootFolderPath:         rfPath,
			Path:                   strings.TrimSpace(moviePath.String),
		}

		var chosen *radarrAPIMovieFile
		if fileID.Int64 > 0 {
			if mf, ok := filesByID[int(fileID.Int64)]; ok {
				chosen = &mf
			}
		}
		if chosen == nil {
			if mf, ok := filesByMovieID[mID]; ok {
				chosen = &mf
			}
		}
		if chosen != nil {
			rec.MovieFile = radarrMapMovieFile(payload, rec.Title, rec.Path, *chosen)
		}

		payload.Movies = append(payload.Movies, rec)
	}
	return movieTmdbByID, rows.Err()
}

func radarrReadSQLiteBlocklist(ctx context.Context, db *sql.DB, tables map[string]string, movieTmdbByID map[int]int, payload *SnapshotPayload) error {
	exact, ok := tables["blocklist"]
	if !ok {
		return nil
	}
	cols, err := arrSQLiteColumns(ctx, db, exact)
	if err != nil {
		return err
	}
	q := fmt.Sprintf("SELECT %s, %s, %s, %s, %s FROM %s ORDER BY %s",
		arrSQLiteColExpr(cols, "", "MovieId", "0"),
		arrSQLiteColExpr(cols, "", "SourceTitle", "''"),
		arrSQLiteColExpr(cols, "", "Protocol", "''"),
		arrSQLiteColExpr(cols, "", "TorrentInfoHash", "''"),
		arrSQLiteColExpr(cols, "", "Message", "''"),
		arrSQLiteQuoteIdent(exact),
		arrSQLiteColExpr(cols, "", "Id", "1"),
	)
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return fmt.Errorf("querying Radarr Blocklist: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var movieID sql.NullInt64
		var sourceTitle, protoRaw, hashRaw, msg sql.NullString
		if err := rows.Scan(&movieID, &sourceTitle, &protoRaw, &hashRaw, &msg); err != nil {
			payload.Warnings = append(payload.Warnings, Warning{
				Category: "blocklist",
				Code:     "scan_failed",
				Message:  fmt.Sprintf("skipped corrupt Blocklist row: %v", err),
			})
			continue
		}
		protoNum, err := strconv.Atoi(strings.TrimSpace(protoRaw.String))
		proto := arrProtocolName(protoRaw.String, protoNum, err == nil)
		payload.Blocklist = append(payload.Blocklist, radarrBuildBlocklistRecord(
			movieTmdbByID[int(movieID.Int64)],
			sourceTitle.String,
			proto,
			hashRaw.String,
			msg.String,
		))
	}
	return rows.Err()
}

func radarrReadSQLiteImportLists(ctx context.Context, db *sql.DB, tables map[string]string, qpNames map[int]string, payload *SnapshotPayload) error {
	exact, ok := tables["importlists"]
	if !ok {
		return nil
	}
	cols, err := arrSQLiteColumns(ctx, db, exact)
	if err != nil {
		return err
	}
	enableExpr := arrSQLiteColExpr(cols, "", "Enabled", arrSQLiteColExpr(cols, "", "EnableAuto", "0"))
	monitorExpr := arrSQLiteColExpr(cols, "", "Monitor", arrSQLiteColExpr(cols, "", "ShouldMonitor", "'movieOnly'"))
	searchExpr := arrSQLiteColExpr(cols, "", "SearchOnAdd", arrSQLiteColExpr(cols, "", "SearchForMissingMovies", "0"))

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
		return fmt.Errorf("querying Radarr ImportLists: %w", err)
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
			SourceRadarr, int(id.Int64), name.String, impl.String, string(importlists.MediaMovie),
			arrSQLiteBool(enabled), int(qpID.Int64), qpNames[int(qpID.Int64)],
			rootPath.String, monitor.String, arrSQLiteBool(searchOnAdd),
			arrParseDurationMinutes(refresh.String), settings,
		)
		payload.ImportLists = append(payload.ImportLists, rec)
		arrAppendSecretHint(&payload.NeedsSecrets, hint)
	}
	return rows.Err()
}

func radarrReadSQLiteIndexers(ctx context.Context, db *sql.DB, tables map[string]string, payload *SnapshotPayload) error {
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
		return fmt.Errorf("querying Radarr Indexers: %w", err)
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
		rec, hint := arrMapIndexer(SourceRadarr, int(id.Int64), name.String, impl.String, contract.String, proto, settings)
		payload.Indexers = append(payload.Indexers, rec)
		arrAppendSecretHint(&payload.NeedsSecrets, hint)
	}
	return rows.Err()
}

func radarrReadSQLiteDownloadClients(ctx context.Context, db *sql.DB, tables map[string]string, payload *SnapshotPayload) error {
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
		return fmt.Errorf("querying Radarr DownloadClients: %w", err)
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
		rec, hint := arrMapDownloadClient(SourceRadarr, int(id.Int64), name.String, impl.String, contract.String, proto, settings)
		payload.DownloadClients = append(payload.DownloadClients, rec)
		arrAppendSecretHint(&payload.NeedsSecrets, hint)
	}
	return rows.Err()
}

func radarrReadSQLiteRemotePathMappings(ctx context.Context, db *sql.DB, tables map[string]string, payload *SnapshotPayload) error {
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
		return fmt.Errorf("querying Radarr RemotePathMappings: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var host, remotePath, localPath sql.NullString
		if err := rows.Scan(&host, &remotePath, &localPath); err != nil {
			continue
		}
		radarrAppendRemotePathMapping(payload, host.String, remotePath.String, localPath.String)
	}
	return rows.Err()
}

func radarrReadSQLiteNotifications(ctx context.Context, db *sql.DB, tables map[string]string, payload *SnapshotPayload) error {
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
		arrSQLiteColExpr(cols, "", "OnMovieAdded", "0"),
		arrSQLiteColExpr(cols, "", "OnMovieDelete", "0"),
		arrSQLiteColExpr(cols, "", "OnMovieFileDelete", "0"),
		arrSQLiteColExpr(cols, "", "OnMovieFileDeleteForUpgrade", "0"),
		arrSQLiteColExpr(cols, "", "OnDownloadFailure", "0"),
		arrSQLiteColExpr(cols, "", "OnManualInteractionRequired", "0"),
		arrSQLiteColExpr(cols, "", "OnHealthIssue", arrSQLiteColExpr(cols, "", "OnHealth", "0")),
		arrSQLiteColExpr(cols, "", "IncludeHealthWarnings", "0"),
		arrSQLiteColExpr(cols, "", "OnApplicationUpdate", "0"),
		arrSQLiteQuoteIdent(exact),
		arrSQLiteColExpr(cols, "", "Id", "1"),
	)
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return fmt.Errorf("querying Radarr Notifications: %w", err)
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
		rec, hint := arrMapNotification(SourceRadarr, int(id.Int64), name.String, impl.String, settings, events)
		payload.Notifications = append(payload.Notifications, rec)
		arrAppendSecretHint(&payload.NeedsSecrets, hint)
	}
	return rows.Err()
}

func radarrApplyNaming(payload *SnapshotPayload, renameMovies bool, movieFolder, movieFile string) {
	rawFolder := strings.TrimSpace(movieFolder)
	rawFile := strings.TrimSpace(movieFile)
	if rawFolder == "" && rawFile == "" && !renameMovies {
		return
	}
	cfg, warns := NormalizeNamingConfig(naming.Config{
		MovieFolder: rawFolder,
		MovieFile:   rawFile,
	})
	payload.Naming = &NamingRecord{
		SourceApp:           SourceRadarr,
		Config:              cfg,
		HasMovie:            true,
		RenameMovies:        renameMovies,
		OriginalMovieFolder: rawFolder,
		OriginalMovieFile:   rawFile,
		Warnings:            warns,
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

func radarrMapMovieFile(payload *SnapshotPayload, movieTitle, moviePath string, mf radarrAPIMovieFile) *MovieFileRecord {
	qID, qName, srcQID, resolved, parseErr := arrParseFileQuality(SourceRadarr, string(mf.Quality))
	if parseErr != nil {
		payload.Warnings = append(payload.Warnings, Warning{
			Category: "movie_files",
			Code:     "quality_decode_failed",
			Item:     movieTitle,
			Message:  fmt.Sprintf("movie %q file had unreadable quality JSON: %v", movieTitle, parseErr),
		})
	} else if !resolved && (srcQID != 0 || qName != "") {
		payload.Warnings = append(payload.Warnings, Warning{
			Category: "movie_files",
			Code:     "unmapped_quality",
			Item:     movieTitle,
			Message:  fmt.Sprintf("movie %q file quality (id=%d, name=%q) could not be mapped to ArrGo quality", movieTitle, srcQID, qName),
		})
	}

	fullPath := strings.TrimSpace(mf.Path)
	if fullPath == "" {
		fullPath = arrJoinMediaPath(moviePath, mf.RelativePath)
	}

	return &MovieFileRecord{
		SourceID:        mf.ID,
		RelativePath:    strings.TrimSpace(mf.RelativePath),
		Path:            fullPath,
		SizeBytes:       mf.Size,
		QualityID:       qID,
		QualityName:     qName,
		SourceQualityID: srcQID,
		ReleaseGroup:    strings.TrimSpace(mf.ReleaseGroup),
		SceneName:       strings.TrimSpace(mf.SceneName),
		Edition:         strings.TrimSpace(mf.Edition),
	}
}

func radarrBuildBlocklistRecord(tmdbID int, sourceTitle, protocol, rawHash, message string) BlocklistRecord {
	rec := BlocklistRecord{
		SourceApp:   SourceRadarr,
		MediaType:   "movie",
		MovieTmdbID: tmdbID,
		SourceTitle: strings.TrimSpace(sourceTitle),
		Protocol:    protocol,
		Message:     strings.TrimSpace(message),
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

func radarrAppendRemotePathMapping(payload *SnapshotPayload, host, remotePath, localPath string) {
	h := strings.TrimSpace(host)
	r := strings.TrimSpace(remotePath)
	l := strings.TrimSpace(localPath)
	if h == "" || r == "" || l == "" {
		return
	}
	h, _ = StripURLCredentials(h)
	payload.RemotePathMappings = append(payload.RemotePathMappings, RemotePathMappingRecord{
		SourceApp:  SourceRadarr,
		Host:       h,
		RemotePath: r,
		LocalPath:  l,
	})
}

func radarrNormalizeAvailability(raw string) string {
	s := strings.TrimSpace(raw)
	switch s {
	case "-1", "1":
		return movies.AvailabilityAnnounced
	case "2":
		return movies.AvailabilityInCinemas
	case "3", "4":
		return movies.AvailabilityReleased
	}
	switch strings.ToLower(s) {
	case "announced", "tba":
		return movies.AvailabilityAnnounced
	case "incinemas":
		return movies.AvailabilityInCinemas
	default:
		return movies.NormalizeMinimumAvailability(s)
	}
}

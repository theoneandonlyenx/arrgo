// Package sonarr serves a Sonarr v3-compatible API so Seerr can request shows from ArrGo,
// including the setup endpoints Seerr probes.
package sonarr

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/naming"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/rootfolders"
	"github.com/theoneandonlyenx/arrgo/internal/shows"

	"github.com/go-chi/chi/v5"
)

// Handler serves the Sonarr-compatible v3 API. The server picks it over the Radarr handler when
// a request arrives with the hostname "sonarr".
type Handler struct {
	showService    *shows.Service
	qualityService *quality.Service
	cfg            *config.Config
	services       arrcommon.Services
	roots          *rootfolders.Service
	naming         func() (naming.Config, error)
}

// SetRootFolders serves every show root; without it only the shows path is served.
func (h *Handler) SetRootFolders(roots *rootfolders.Service) { h.roots = roots }

// New accepts a nil showService for endpoints that only need config.
func New(showService *shows.Service, qualityService *quality.Service, cfg *config.Config) *Handler {
	return &Handler{showService: showService, qualityService: qualityService, cfg: cfg}
}

// SetServices must be called before the routes serve requests.
func (h *Handler) SetServices(services arrcommon.Services) { h.services = services }

// RegisterRoutes adds no authentication: the server wraps these routes in its API-key middleware.
// The server lowercases /api/v3 paths and trims a trailing slash, so every route here is lowercase.
func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/system/status", h.handleSystemStatus)
	r.Get("/health", h.handleHealth)
	r.Get("/diskspace", h.handleDiskSpace)
	r.Get("/config/host", h.handleConfigHost)

	r.Get("/qualityprofile", h.handleQualityProfiles)
	r.Get("/qualityprofile/{id}", h.handleGetQualityProfile)
	r.Get("/languageprofile", h.handleLanguageProfiles)
	r.Get("/languageprofile/{id}", h.handleGetLanguageProfile)
	r.Get("/config/naming", h.handleNamingConfig)
	r.Get("/rootfolder", h.handleRootFolders)
	r.Get("/rootfolder/{id}", h.handleGetRootFolder)
	r.Post("/rootfolder", h.handleCreateRootFolder)

	r.Get("/series", h.handleListSeries)
	r.Post("/series", h.handleAddSeries)
	r.Put("/series", h.handleUpdateSeries)
	r.Get("/series/lookup", h.handleSeriesLookup)
	r.Get("/series/{id}", h.handleGetSeries)
	r.Put("/series/{id}", h.handleUpdateSeries)
	r.Delete("/series/{id}", h.handleDeleteSeries)
	r.Get("/series/{id}/episodes", h.handleListEpisodes)

	r.Get("/episode", h.handleListEpisodesAll)
	r.Put("/episode", h.handlePutEpisode)
	r.Put("/episode/monitor", h.handleMonitorEpisodes)
	r.Post("/seasonpass", h.handleSeasonPass)
	r.Get("/episode/{id}", h.handleGetEpisode)

	r.Get("/episodefile", h.handleEpisodeFiles)
	r.Get("/episodefile/{id}", h.handleGetEpisodeFile)
	r.Delete("/episodefile/{id}", h.handleDeleteEpisodeFile)

	r.Get("/release", h.handleListReleases)
	r.Post("/release", h.handleGrabRelease)

	r.Get("/tag", h.handleTags)
	r.Post("/tag", h.handleCreateTag)
	r.Get("/tag/detail", h.handleTagDetails)
	r.Get("/tag/detail/{id}", h.handleTagDetail)
	r.Get("/tag/{id}", h.handleGetTag)
	r.Put("/tag/{id}", h.handleUpdateTag)
	r.Delete("/tag/{id}", h.handleDeleteTag)

	r.Post("/command", h.handleCommand)
	r.Get("/command", h.handleListCommands)
	r.Get("/command/{id}", h.handleGetCommand)

	r.Get("/queue", h.handleQueue)
	r.Get("/queue/status", h.handleQueueStatus)
	r.Get("/queue/details", h.handleQueueDetails)
	r.Delete("/queue/bulk", h.handleDeleteQueueBulk)
	r.Delete("/queue/{id}", h.handleDeleteQueue)

	r.Get("/calendar", h.handleCalendar)
	r.Get("/wanted/missing", h.handleWantedMissing)
	r.Post("/wanted/missing/import", h.handleWantedImport)
	registerCustomFormats(r, h.qualityService)
	r.Get("/wanted/cutoff", h.handleWantedCutoff)

	r.Get("/history", h.handleHistory)
	r.Get("/history/series", h.handleSeriesHistory)
}

func (h *Handler) handleSystemStatus(w http.ResponseWriter, r *http.Request) {
	arrcommon.WriteJSON(w, http.StatusOK, arrcommon.Status("Sonarr", arrcommon.SonarrVersion))
}

type QualityProfile struct {
	ID              int                  `json:"id"`
	Name            string               `json:"name"`
	Items           []QualityProfileItem `json:"items"`
	FormatItems     []any                `json:"formatItems"`
	LanguageItems   []any                `json:"languageItems"`
	UpgradesAllowed bool                 `json:"upgradesAllowed"`
	Cutoff          int                  `json:"cutoff"`

	MinFormatScore    int `json:"minFormatScore"`
	CutoffFormatScore int `json:"cutoffFormatScore"`
}

type QualityProfileItem struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Quality int    `json:"quality"`
	Allowed bool   `json:"allowed"`
	Order   int    `json:"order"`
}

func (h *Handler) handleQualityProfiles(w http.ResponseWriter, r *http.Request) {
	profiles, err := h.qualityProfiles()
	if err != nil {
		http.Error(w, "Failed to list quality profiles", http.StatusInternalServerError)
		return
	}
	writeJSON(w, profiles)
}

func (h *Handler) handleGetQualityProfile(w http.ResponseWriter, r *http.Request) {
	profiles, err := h.qualityProfiles()
	if err != nil {
		http.Error(w, "Failed to list quality profiles", http.StatusInternalServerError)
		return
	}
	id, _ := strconv.Atoi(chi.URLParam(r, "id"))
	if id == 0 {
		id = 1
	}
	for _, profile := range profiles {
		if profile.ID == id {
			writeJSON(w, profile)
			return
		}
	}
	http.NotFound(w, r)
}

func (h *Handler) qualityProfiles() ([]QualityProfile, error) {
	if h.qualityService == nil {
		return []QualityProfile{{ID: 1, Name: "Default", Items: []QualityProfileItem{}, FormatItems: []any{}, LanguageItems: []any{}, UpgradesAllowed: true, Cutoff: 0}}, nil
	}
	profiles, err := h.qualityService.List()
	if err != nil {
		return nil, err
	}
	result := make([]QualityProfile, len(profiles))
	for i, profile := range profiles {
		items := make([]QualityProfileItem, len(profile.Items))
		for j, item := range profile.Items {
			name := ""
			if item.Quality != nil {
				name = item.Quality.Name
			}
			items[j] = QualityProfileItem{ID: item.QualityID, Name: name, Quality: item.QualityID, Allowed: item.Allowed, Order: j + 1}
		}
		formatItems := make([]any, len(profile.FormatItems))
		for j, f := range profile.FormatItems {
			formatItems[j] = f
		}
		result[i] = QualityProfile{MinFormatScore: profile.MinFormatScore, CutoffFormatScore: profile.CutoffFormatScore,
			ID: profile.ID, Name: profile.Name, Items: items, FormatItems: formatItems, LanguageItems: []any{}, UpgradesAllowed: profile.UpgradeAllowed, Cutoff: profile.Cutoff}
	}
	return result, nil
}

// LanguageProfile is required by Seerr when configuring a TV server; ArrGo exposes one English default.
type LanguageProfile struct {
	ID             int                       `json:"id"`
	Name           string                    `json:"name"`
	UpgradeAllowed bool                      `json:"upgradeAllowed"`
	Cutoff         string                    `json:"cutoff"`
	Languages      []LanguageProfileLanguage `json:"languages"`
}

type LanguageProfileLanguage struct {
	Language Language `json:"language"`
	Allowed  bool     `json:"allowed"`
}

type Language struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

func defaultLanguageProfile() LanguageProfile {
	return LanguageProfile{
		ID:             1,
		Name:           "English",
		UpgradeAllowed: true,
		Cutoff:         "English",
		Languages:      []LanguageProfileLanguage{{Language: Language{ID: 1, Name: "English"}, Allowed: true}},
	}
}

func (h *Handler) handleLanguageProfiles(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, []LanguageProfile{defaultLanguageProfile()})
}

func (h *Handler) handleGetLanguageProfile(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, defaultLanguageProfile())
}

type RootFolder struct {
	ID              int    `json:"id"`
	Path            string `json:"path"`
	Name            string `json:"name"`
	Accessible      bool   `json:"accessible"`
	FreeSpace       int64  `json:"freeSpace"`
	UnmappedFolders []any  `json:"unmappedFolders"`
}

func (h *Handler) rootPath() string {
	if h.cfg != nil {
		return h.cfg.MediaPaths().ShowsPath
	}
	return "/data"
}

func toRootFolder(f rootfolders.Folder) RootFolder {
	return RootFolder{ID: int(f.ID), Path: f.Path, Name: f.Path, Accessible: f.Accessible, FreeSpace: f.FreeSpace, UnmappedFolders: []any{}}
}

func (h *Handler) rootFolders(r *http.Request) ([]RootFolder, error) {
	if h.roots == nil {
		path := h.rootPath()
		return []RootFolder{{ID: 1, Path: path, Name: path, Accessible: true, FreeSpace: 0, UnmappedFolders: []any{}}}, nil
	}
	roots, err := h.roots.List(r.Context(), rootfolders.Show)
	if err != nil {
		return nil, err
	}
	folders := make([]RootFolder, 0, len(roots))
	for _, root := range roots {
		folders = append(folders, toRootFolder(root))
	}
	return folders, nil
}

// resolveRoot maps a requested root to a known show root; "" means the default.
func (h *Handler) resolveRoot(r *http.Request, path string) (string, error) {
	if h.roots != nil {
		return h.roots.Resolve(r.Context(), rootfolders.Show, path)
	}
	if path != "" && filepath.Clean(path) != filepath.Clean(h.rootPath()) {
		return "", rootfolders.ErrUnknown
	}
	return h.rootPath(), nil
}

func (h *Handler) handleRootFolders(w http.ResponseWriter, r *http.Request) {
	folders, err := h.rootFolders(r)
	if err != nil {
		http.Error(w, "Root folders unavailable", http.StatusInternalServerError)
		return
	}
	writeJSON(w, folders)
}

func (h *Handler) handleGetRootFolder(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid root folder id", http.StatusBadRequest)
		return
	}
	folders, err := h.rootFolders(r)
	if err != nil {
		http.Error(w, "Root folders unavailable", http.StatusInternalServerError)
		return
	}
	for _, folder := range folders {
		if folder.ID == id {
			writeJSON(w, folder)
			return
		}
	}
	http.Error(w, "Root folder not found", http.StatusNotFound)
}

func (h *Handler) handleCreateRootFolder(w http.ResponseWriter, r *http.Request) {
	if h.roots == nil {
		// Seerr sometimes validates a folder before adding series.
		path := filepath.Join(h.rootPath(), "Shows")
		writeJSON(w, RootFolder{ID: 1, Path: path, Name: path, Accessible: true, FreeSpace: 0, UnmappedFolders: []any{}})
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	folder, err := h.roots.Create(r.Context(), rootfolders.Show, body.Path)
	if errors.Is(err, rootfolders.ErrInvalid) || errors.Is(err, rootfolders.ErrConflict) {
		writeJSONStatus(w, http.StatusBadRequest, []map[string]string{{"propertyName": "Path", "errorMessage": err.Error()}})
		return
	} else if err != nil {
		http.Error(w, "Root folders unavailable", http.StatusInternalServerError)
		return
	}
	writeJSON(w, toRootFolder(folder))
}

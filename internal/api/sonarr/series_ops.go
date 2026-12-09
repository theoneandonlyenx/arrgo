package sonarr

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/theoneandonlyenx/arrgo/internal/rootfolders"
	"github.com/theoneandonlyenx/arrgo/internal/shows"

	"github.com/go-chi/chi/v5"
)

// handleAddSeries mirrors Sonarr's POST /series. Seerr sends a full series
// object; ArrGo upserts the show and applies the requested monitoring mode.
func (h *Handler) handleAddSeries(w http.ResponseWriter, r *http.Request) {
	if h.showService == nil {
		http.Error(w, "shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	var req AddSeriesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.TmdbID == 0 && req.TvdbID == 0 {
		http.Error(w, "Series requires a tmdbId or tvdbId", http.StatusBadRequest)
		return
	}
	tmdbID := req.TmdbID
	title := req.Title
	if tmdbID == 0 && req.TvdbID != 0 {
		results, err := h.showService.LookupTVDB(r.Context(), req.TvdbID)
		if err == nil && len(results) > 0 {
			tmdbID = results[0].TmdbID
			if title == "" {
				title = results[0].Title
			}
		}
	}
	if tmdbID == 0 {
		http.Error(w, "Could not resolve tmdbId", http.StatusBadRequest)
		return
	}
	root, err := h.resolveRoot(r, req.RootFolderPath)
	if errors.Is(err, rootfolders.ErrUnknown) {
		writeJSONStatus(w, http.StatusBadRequest, []map[string]string{{
			"propertyName": "RootFolderPath", "errorMessage": "unknown root folder", "errorCode": "NotEmptyValidator",
		}})
		return
	} else if err != nil {
		http.Error(w, "Root folders unavailable", http.StatusInternalServerError)
		return
	}
	// Re-adding must not repoint an existing show: its files stay where they are.
	if existing, err := h.showService.GetByTmdbID(tmdbID); err == nil && existing != nil && existing.RootFolderPath != "" {
		root = existing.RootFolderPath
	}
	show := shows.Show{
		TmdbID:           tmdbID,
		Title:            title,
		QualityProfileID: req.QualityProfileID,
		RootFolderPath:   root,
		MonitoringMode:   monitoringModeFromSonarr(req.Monitor, req.Seasons),
	}
	// Sonarr requires a monitored flag on add; omitted defaults to monitored so
	// a request always produces wanted episode intents. An explicit false
	// creates an unmonitored show whose episode intents are cancelled.
	show.Monitored = true
	if req.Monitored != nil {
		show.Monitored = *req.Monitored
	}
	if show.QualityProfileID == 0 {
		show.QualityProfileID = 1
	}
	if _, err := h.showService.Add(&show); err != nil {
		http.Error(w, "Failed to add series", http.StatusInternalServerError)
		return
	}
	if err := h.applySeasonSelection(show.ID, req.Seasons); err != nil {
		http.Error(w, "Failed to apply series monitoring", http.StatusInternalServerError)
		return
	}
	if !h.storeShowTags(w, show.ID, req.Tags) {
		return
	}
	writeJSONStatus(w, http.StatusCreated, h.projectSeries(&show, nil))
}

// monitoringModeFromSonarr maps Sonarr's "monitor" value (all, future, missing, none, pilot,
// recent, firstSeason, lastSeason or a season list) to an ArrGo monitoring mode.
func monitoringModeFromSonarr(monitor string, seasons []SonarrSeason) shows.MonitoringMode {
	switch monitor {
	case "":
		// Seerr sends no monitor, only the season list it wants monitored.
		for _, season := range seasons {
			if season.Monitored {
				return shows.MonitoringModeSeasons
			}
		}
		return shows.MonitoringModeAll
	case "all", "pilot":
		return shows.MonitoringModeAll
	case "future", "recent":
		return shows.MonitoringModeFuture
	case "missing":
		return shows.MonitoringModeMissing
	case "none":
		// Sonarr "none": nothing auto-monitored. ArrGo has no "none" mode,
		// so select zero seasons (seasons mode with empty selection).
		return shows.MonitoringModeSeasons
	default:
		if len(seasons) > 0 {
			return shows.MonitoringModeSeasons
		}
		return shows.MonitoringModeAll
	}
}

func (h *Handler) handleUpdateSeries(w http.ResponseWriter, r *http.Request) {
	if h.showService == nil {
		http.Error(w, "shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	var req AddSeriesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	// The URL id is authoritative over the body; PUT /series carries it only in the body.
	id := req.ID
	if v := chi.URLParam(r, "id"); v != "" {
		var err error
		if id, err = strconv.Atoi(v); err != nil {
			http.Error(w, "Invalid series ID", http.StatusBadRequest)
			return
		}
	}
	detail, err := h.showService.Get(id)
	if err != nil || detail == nil {
		http.Error(w, "Series not found", http.StatusNotFound)
		return
	}
	show := &detail.Show
	// GET /series projects ArrGo's own mode as "monitor", and Seerr PUTs the whole
	// series back when it requests more seasons. An echoed ArrGo mode (next,
	// start_from, picked...) is not a Sonarr value and must not be re-mapped.
	echoed := req.Monitor != "" && req.Monitor == string(show.MonitoringMode)
	if !echoed && (req.Monitor != "" || len(req.Seasons) > 0) {
		show.MonitoringMode = monitoringModeFromSonarr(req.Monitor, req.Seasons)
	}
	if req.QualityProfileID != 0 {
		show.QualityProfileID = req.QualityProfileID
	}
	if req.Monitored != nil {
		show.Monitored = *req.Monitored
	}
	if err := h.showService.Update(show); err != nil {
		http.Error(w, "Failed to update series", http.StatusInternalServerError)
		return
	}
	if err := h.applySeasonSelection(show.ID, req.Seasons); err != nil {
		http.Error(w, "Failed to apply series monitoring", http.StatusInternalServerError)
		return
	}
	if !h.storeShowTags(w, show.ID, req.Tags) {
		return
	}
	writeJSON(w, h.projectSeries(show, detail))
}

// storeShowTags replaces a show's tags when the request carried a list. It writes the error
// response itself and reports whether the caller may continue.
func (h *Handler) storeShowTags(w http.ResponseWriter, showID int, requested *[]int) bool {
	if requested == nil {
		return true
	}
	if h.services.Tags == nil {
		http.Error(w, "tags unavailable", http.StatusServiceUnavailable)
		return false
	}
	if err := h.services.Tags.SetShowTags(showID, *requested); err != nil {
		http.Error(w, "Failed to store tags", http.StatusInternalServerError)
		return false
	}
	return true
}

func (h *Handler) applySeasonSelection(showID int, requested []SonarrSeason) error {
	if len(requested) == 0 {
		return nil
	}
	requestedByNumber := make(map[int]bool, len(requested))
	for _, season := range requested {
		requestedByNumber[season.SeasonNumber] = season.Monitored
	}
	return h.showService.ApplySeasonSelection(showID, requestedByNumber)
}

func (h *Handler) handleDeleteSeries(w http.ResponseWriter, r *http.Request) {
	if h.showService == nil {
		http.Error(w, "shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid series ID", http.StatusBadRequest)
		return
	}
	// Seerr asks for this when it removes a series; it handles its own records.
	if _, err := h.showService.Remove(r.Context(), id, shows.RemoveOptions{DeleteFiles: r.URL.Query().Get("deleteFiles") == "true"}); err != nil {
		http.Error(w, "Failed to delete series", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleMonitorEpisodes serves PUT /episode/monitor. Unknown episode ids are ignored, as Sonarr does.
func (h *Handler) handleMonitorEpisodes(w http.ResponseWriter, r *http.Request) {
	if h.showService == nil {
		http.Error(w, "shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		EpisodeIDs []int `json:"episodeIds"`
		Monitored  bool  `json:"monitored"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if err := h.showService.SetEpisodesMonitored(req.EpisodeIDs, req.Monitored); err != nil {
		http.Error(w, "Failed to monitor episodes", http.StatusInternalServerError)
		return
	}
	writeJSONStatus(w, http.StatusAccepted, []SonarrEpisode{})
}

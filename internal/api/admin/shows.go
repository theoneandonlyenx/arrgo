package admin

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strconv"

	"github.com/theoneandonlyenx/arrgo/internal/auth"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/rootfolders"
	"github.com/theoneandonlyenx/arrgo/internal/shows"

	"github.com/go-chi/chi/v5"
)

type AddShowRequest struct {
	TmdbID           int    `json:"tmdbId"`
	Title            string `json:"title"`
	Year             int    `json:"year"`
	Monitored        bool   `json:"monitored"`
	QualityProfileID int    `json:"qualityProfileId"`
	RootFolderPath   string `json:"rootFolderPath"`
	WatchOrder       string `json:"watchOrder"`
	MonitoringMode   string `json:"monitoringMode"`
	SeriesType       string `json:"seriesType"`
}

type monitoringRequest struct {
	Mode             shows.MonitoringMode `json:"mode"`
	StartFromSeason  *int                 `json:"startFromSeason,omitempty"`
	StartFromEpisode *int                 `json:"startFromEpisode,omitempty"`
	NextCount        *int                 `json:"nextCount,omitempty"`
}

func (h *Handler) handleShowLookup(w http.ResponseWriter, r *http.Request) {
	if h.showsService == nil {
		http.Error(w, "Shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	term := r.URL.Query().Get("term")
	if term == "" {
		http.Error(w, "term parameter is required", http.StatusBadRequest)
		return
	}
	results, err := h.showsService.Lookup(r.Context(), term)
	if err != nil {
		http.Error(w, "Failed to search shows", http.StatusInternalServerError)
		return
	}
	renderJSON(w, results)
}

func (h *Handler) handleListShows(w http.ResponseWriter, r *http.Request) {
	if h.showsService == nil {
		http.Error(w, "Shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	shows, err := h.showsService.List()
	if err != nil {
		http.Error(w, "Failed to list shows", http.StatusInternalServerError)
		return
	}
	renderJSON(w, shows)
}

func (h *Handler) handleAddShow(w http.ResponseWriter, r *http.Request) {
	if h.showsService == nil {
		http.Error(w, "Shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	var req AddShowRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.TmdbID == 0 {
		http.Error(w, "tmdbId is required", http.StatusBadRequest)
		return
	}
	root, ok := h.resolveRoot(w, r, rootfolders.Show, req.RootFolderPath)
	if !ok {
		return
	}
	existing, err := h.showsService.GetByTmdbID(req.TmdbID)
	if err != nil {
		http.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	// Re-adding must not repoint an existing show: its files stay where they are.
	if existing != nil && existing.RootFolderPath != "" {
		root = existing.RootFolderPath
	}
	show := &shows.Show{
		TmdbID:           req.TmdbID,
		Title:            req.Title,
		Year:             req.Year,
		Monitored:        req.Monitored,
		QualityProfileID: req.QualityProfileID,
		RootFolderPath:   root,
		WatchOrder:       shows.WatchOrder(req.WatchOrder),
		MonitoringMode:   shows.MonitoringMode(req.MonitoringMode),
	}
	if show.WatchOrder == "" {
		show.WatchOrder = shows.WatchOrderStandard
	}
	if show.MonitoringMode == "" {
		show.MonitoringMode = shows.MonitoringModeAll
	}
	var created bool
	if existing != nil {
		err = h.showsService.RefreshIntake(show)
	} else {
		created, err = h.showsService.Add(show)
	}
	if err != nil {
		http.Error(w, "Failed to add show: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if existing != nil {
		w.WriteHeader(http.StatusOK)
	} else if !created {
		w.WriteHeader(http.StatusOK)
	} else {
		w.WriteHeader(http.StatusCreated)
	}
	renderJSON(w, show)
}

func (h *Handler) handleGetShow(w http.ResponseWriter, r *http.Request) {
	if h.showsService == nil {
		http.Error(w, "Shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid show ID", http.StatusBadRequest)
		return
	}
	detail, err := h.showsService.Get(id)
	if err != nil {
		http.Error(w, "Failed to get show", http.StatusInternalServerError)
		return
	}
	if detail == nil {
		http.Error(w, "Show not found", http.StatusNotFound)
		return
	}
	renderJSON(w, detail)
}

func (h *Handler) handleUpdateShow(w http.ResponseWriter, r *http.Request) {
	if h.showsService == nil {
		http.Error(w, "Shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid show ID", http.StatusBadRequest)
		return
	}
	var req AddShowRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	current, err := h.showsService.Get(id)
	if err != nil {
		http.Error(w, "Failed to update show", http.StatusInternalServerError)
		return
	}
	if current == nil {
		http.Error(w, "Show not found", http.StatusNotFound)
		return
	}
	root := current.Show.RootFolderPath
	if req.RootFolderPath != "" && filepath.Clean(req.RootFolderPath) != filepath.Clean(root) {
		http.Error(w, "A show's root folder cannot be changed here; its files would stay in the old folder", http.StatusConflict)
		return
	}
	show := &shows.Show{ID: id, Monitored: req.Monitored, QualityProfileID: req.QualityProfileID, RootFolderPath: root, WatchOrder: shows.WatchOrder(req.WatchOrder), SeriesType: shows.SeriesType(req.SeriesType)}
	if err := h.showsService.Update(show); err != nil {
		if errors.Is(err, shows.ErrInvalidSeriesType) {
			http.Error(w, "Invalid series type", http.StatusBadRequest)
			return
		}
		if errors.Is(err, shows.ErrShowNotFound) {
			http.Error(w, "Show not found", http.StatusNotFound)
			return
		}
		http.Error(w, "Failed to update show", http.StatusInternalServerError)
		return
	}
	renderJSON(w, show)
}

func (h *Handler) handleShowMonitoring(w http.ResponseWriter, r *http.Request) {
	if h.showsService == nil {
		http.Error(w, "Shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid show ID", http.StatusBadRequest)
		return
	}
	var req monitoringRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if !req.Mode.Valid() {
		http.Error(w, "Invalid monitoring mode", http.StatusBadRequest)
		return
	}
	if err := h.showsService.SetMonitoring(id, req.Mode, req.StartFromSeason, req.StartFromEpisode, req.NextCount); err != nil {
		if errors.Is(err, shows.ErrShowNotFound) {
			http.Error(w, "Show not found", http.StatusNotFound)
			return
		}
		http.Error(w, "Failed to set monitoring", http.StatusInternalServerError)
		return
	}
	detail, err := h.showsService.Get(id)
	if err != nil {
		http.Error(w, "Failed to get show", http.StatusInternalServerError)
		return
	}
	renderJSON(w, detail)
}

func (h *Handler) handleShowReadiness(w http.ResponseWriter, r *http.Request) {
	if h.showsService == nil {
		http.Error(w, "Shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid show ID", http.StatusBadRequest)
		return
	}
	proj, err := h.showsService.Readiness(id)
	if err != nil {
		http.Error(w, "Failed to get readiness", http.StatusInternalServerError)
		return
	}
	if proj == nil {
		http.Error(w, "Show not found", http.StatusNotFound)
		return
	}
	renderJSON(w, proj)
}

func (h *Handler) handleShowTimeline(w http.ResponseWriter, r *http.Request) {
	if h.showsService == nil {
		http.Error(w, "Shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid show ID", http.StatusBadRequest)
		return
	}
	timeline, err := h.showsService.Timeline(id)
	if err != nil {
		http.Error(w, "Failed to get timeline", http.StatusInternalServerError)
		return
	}
	if timeline == nil {
		http.Error(w, "Show not found", http.StatusNotFound)
		return
	}
	renderJSON(w, timeline)
}

func (h *Handler) handleShowOperations(w http.ResponseWriter, r *http.Request) {
	if h.showsService == nil {
		http.Error(w, "Shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid show ID", http.StatusBadRequest)
		return
	}
	ops, err := h.showsService.ShowOperations(id, h.fulfillmentControl != nil, h.downloadHealth())
	if err != nil {
		http.Error(w, "Failed to get show operations", http.StatusInternalServerError)
		return
	}
	if ops == nil {
		http.Error(w, "Show not found", http.StatusNotFound)
		return
	}
	renderJSON(w, ops)
}

func (h *Handler) handleEpisodeOperations(w http.ResponseWriter, r *http.Request) {
	if h.showsService == nil {
		http.Error(w, "Shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid show ID", http.StatusBadRequest)
		return
	}
	season, err := strconv.Atoi(chi.URLParam(r, "season"))
	if err != nil {
		http.Error(w, "Invalid season number", http.StatusBadRequest)
		return
	}
	episode, err := strconv.Atoi(chi.URLParam(r, "episode"))
	if err != nil {
		http.Error(w, "Invalid episode number", http.StatusBadRequest)
		return
	}
	ops, err := h.showsService.EpisodeOperations(id, season, episode, h.fulfillmentControl != nil, h.downloadHealth())
	if err != nil {
		http.Error(w, "Failed to get episode operations", http.StatusInternalServerError)
		return
	}
	if ops == nil {
		http.Error(w, "Episode not found", http.StatusNotFound)
		return
	}
	renderJSON(w, ops)
}

type episodeOperationRequest struct {
	Version        *int   `json:"version"`
	IdempotencyKey string `json:"idempotencyKey"`
	CandidateRank  int    `json:"candidateRank"`
}

func (h *Handler) handleEpisodeOperation(w http.ResponseWriter, r *http.Request) {
	if h.showsService == nil {
		http.Error(w, "Shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	if h.fulfillmentControl == nil {
		http.Error(w, "Fulfillment control is not configured", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid show ID", http.StatusBadRequest)
		return
	}
	season, err := strconv.Atoi(chi.URLParam(r, "season"))
	if err != nil {
		http.Error(w, "Invalid season number", http.StatusBadRequest)
		return
	}
	episode, err := strconv.Atoi(chi.URLParam(r, "episode"))
	if err != nil {
		http.Error(w, "Invalid episode number", http.StatusBadRequest)
		return
	}
	action := chi.URLParam(r, "action")
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	var request episodeOperationRequest
	if err := decoder.Decode(&request); err != nil || decoder.Decode(&struct{}{}) != io.EOF || request.Version == nil || request.IdempotencyKey == "" {
		http.Error(w, "invalid episode operation request", http.StatusBadRequest)
		return
	}
	ops, err := h.showsService.EpisodeOperations(id, season, episode, h.fulfillmentControl != nil, h.downloadHealth())
	if err != nil {
		http.Error(w, "Failed to get episode operations", http.StatusInternalServerError)
		return
	}
	if ops == nil {
		http.Error(w, "Episode not found", http.StatusNotFound)
		return
	}
	if ops.Version != *request.Version {
		http.Error(w, "The episode state changed since this view was loaded. Refresh and try again.", http.StatusConflict)
		return
	}
	command, err := ops.Command(action, request.CandidateRank)
	if err != nil {
		renderEpisodeOperationConflict(w, ops)
		return
	}
	actor := fulfillment.ActorSystem
	if userID, ok := auth.GetUserIDFromContext(r.Context()); ok {
		actor = fulfillment.Actor(string(fulfillment.ActorUserPrefix) + strconv.Itoa(userID))
	}
	result, err := h.fulfillmentControl.Execute(r.Context(), actor, fulfillment.InterventionCommand{IntentID: command.IntentID, Version: *request.Version, IdempotencyKey: request.IdempotencyKey, Action: command.Action, AttemptID: command.AttemptID, CandidateID: command.CandidateID})
	if err != nil {
		var commandErr *fulfillment.CommandError
		if errors.As(err, &commandErr) {
			renderEpisodeOperationConflict(w, ops)
			return
		}
		http.Error(w, "Operation failed: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	if result == nil {
		http.Error(w, "Operation failed", http.StatusServiceUnavailable)
		return
	}
	ops, err = h.showsService.EpisodeOperations(id, season, episode, h.fulfillmentControl != nil, h.downloadHealth())
	if err != nil {
		http.Error(w, "Failed to refresh episode operations", http.StatusInternalServerError)
		return
	}
	if ops == nil {
		http.Error(w, "Episode not found", http.StatusNotFound)
		return
	}
	renderJSON(w, ops)
}

// renderEpisodeOperationConflict renders the current episode operations view so
// the client can reconcile a conflicting (or no-op) operation.
func renderEpisodeOperationConflict(w http.ResponseWriter, ops *shows.EpisodeOperations) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(ops)
}

func (h *Handler) handleCancelShow(w http.ResponseWriter, r *http.Request) {
	if h.showsService == nil {
		http.Error(w, "Shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid show ID", http.StatusBadRequest)
		return
	}
	if err := h.showsService.Cancel(id); err != nil {
		if errors.Is(err, shows.ErrShowNotFound) {
			http.Error(w, "Show not found", http.StatusNotFound)
			return
		}
		http.Error(w, "Failed to cancel show", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleCancelSeason(w http.ResponseWriter, r *http.Request) {
	if h.showsService == nil {
		http.Error(w, "Shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid show ID", http.StatusBadRequest)
		return
	}
	season, err := strconv.Atoi(chi.URLParam(r, "season"))
	if err != nil {
		http.Error(w, "Invalid season number", http.StatusBadRequest)
		return
	}
	if err := h.showsService.CancelSeason(id, season); err != nil {
		if errors.Is(err, shows.ErrShowNotFound) {
			http.Error(w, "Show or season not found", http.StatusNotFound)
			return
		}
		http.Error(w, "Failed to cancel season", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleDeleteShow(w http.ResponseWriter, r *http.Request) {
	if h.showsService == nil {
		http.Error(w, "Shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid show ID", http.StatusBadRequest)
		return
	}
	query := r.URL.Query()
	result, err := h.showsService.Remove(r.Context(), id, shows.RemoveOptions{
		DeleteFiles: query.Get("deleteFiles") == "true",
		CancelSeerr: query.Get("cancelSeerr") == "true",
	})
	if err != nil {
		if errors.Is(err, shows.ErrShowNotFound) {
			http.Error(w, "Show not found", http.StatusNotFound)
			return
		}
		http.Error(w, "Failed to delete show", http.StatusInternalServerError)
		return
	}
	if result.Warnings == nil {
		result.Warnings = []string{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

// handleMonitorShowEpisodes picks episodes by ID or by a season range
// ("episodes 1-10"), whatever the show's season layout.
func (h *Handler) handleMonitorShowEpisodes(w http.ResponseWriter, r *http.Request) {
	if h.showsService == nil {
		http.Error(w, "Shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid show ID", http.StatusBadRequest)
		return
	}
	var req struct {
		EpisodeIDs []int `json:"episodeIds"`
		Season     *int  `json:"season"`
		From       int   `json:"from"`
		To         int   `json:"to"`
		Monitored  bool  `json:"monitored"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	episodes, err := h.showsService.Repo().Episodes(id)
	if err != nil {
		http.Error(w, "Failed to list episodes", http.StatusInternalServerError)
		return
	}
	owned := make(map[int]bool, len(episodes))
	for _, ep := range episodes {
		owned[ep.ID] = true
	}
	var ids []int
	for _, epID := range req.EpisodeIDs {
		if !owned[epID] {
			http.Error(w, "Episode does not belong to this show", http.StatusBadRequest)
			return
		}
		ids = append(ids, epID)
	}
	if req.Season != nil {
		if req.From < 1 || req.To < req.From {
			http.Error(w, "Invalid episode range", http.StatusBadRequest)
			return
		}
		for _, ep := range episodes {
			if ep.SeasonNumber == *req.Season && ep.EpisodeNumber >= req.From && ep.EpisodeNumber <= req.To {
				ids = append(ids, ep.ID)
			}
		}
	}
	if len(ids) == 0 {
		http.Error(w, "No episodes selected", http.StatusBadRequest)
		return
	}
	if err := h.showsService.SetEpisodesMonitored(ids, req.Monitored); err != nil {
		http.Error(w, "Failed to update episodes", http.StatusInternalServerError)
		return
	}
	detail, err := h.showsService.Get(id)
	if err != nil {
		http.Error(w, "Failed to get show", http.StatusInternalServerError)
		return
	}
	renderJSON(w, detail)
}

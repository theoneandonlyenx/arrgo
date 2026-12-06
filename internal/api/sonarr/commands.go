package sonarr

import (
	"encoding/json"
	"errors"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
)

// Command is Sonarr's CommandResource. Seerr issues a SeriesSearch command after
// requesting a show so ArrGo starts fetching.
type Command = arrcommon.CommandResource

// commandNames maps the lowercase form to the canonical name: Sonarr matches
// command names case-insensitively.
var commandNames = func() map[string]string {
	m := map[string]string{}
	for _, name := range []string{
		"SeriesSearch", "SeasonSearch", "EpisodeSearch", "MissingEpisodeSearch", "RefreshSeries",
		"RescanSeries", "RssSync", "RefreshMonitoredDownloads",
	} {
		m[strings.ToLower(name)] = name
	}
	return m
}()

type commandRequest struct {
	Name         string `json:"name"`
	SeriesID     *int   `json:"seriesId"`
	SeasonNumber *int   `json:"seasonNumber"`
	EpisodeIDs   []int  `json:"episodeIds"`
}

func (h *Handler) handleCommand(w http.ResponseWriter, r *http.Request) {
	var raw map[string]any
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		http.Error(w, "invalid command body", http.StatusBadRequest)
		return
	}
	var req commandRequest
	if data, err := json.Marshal(raw); err != nil || json.Unmarshal(data, &req) != nil {
		http.Error(w, "invalid command body", http.StatusBadRequest)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		http.Error(w, "command name is required", http.StatusBadRequest)
		return
	}
	name, ok := commandNames[strings.ToLower(req.Name)]
	if !ok {
		http.Error(w, "unsupported command: "+req.Name, http.StatusBadRequest)
		return
	}
	if status, message := h.validateCommand(name, req); status != http.StatusOK {
		http.Error(w, message, status)
		return
	}
	// A search command runs the show's check now, which searches every wanted episode; without it
	// newly wanted episodes wait for the next refresh. RefreshMonitoredDownloads changes nothing.
	if err := h.searchNow(name, req); err != nil {
		http.Error(w, "failed to start search", http.StatusInternalServerError)
		return
	}
	arrcommon.WriteJSON(w, http.StatusCreated, arrcommon.NewCommand(name, raw, time.Now()))
}

func (h *Handler) validateCommand(name string, req commandRequest) (int, string) {
	switch name {
	case "SeriesSearch", "SeasonSearch":
		if req.SeriesID == nil || *req.SeriesID < 1 {
			return http.StatusBadRequest, "seriesId is required"
		}
		if name == "SeasonSearch" && (req.SeasonNumber == nil || *req.SeasonNumber < 0) {
			return http.StatusBadRequest, "seasonNumber is required"
		}
	case "EpisodeSearch":
		if len(req.EpisodeIDs) == 0 {
			return http.StatusBadRequest, "episodeIds are required"
		}
	}
	switch name {
	case "SeriesSearch", "SeasonSearch", "EpisodeSearch", "MissingEpisodeSearch", "RefreshSeries", "RescanSeries":
	default:
		return http.StatusOK, ""
	}
	if h.showService == nil {
		return http.StatusServiceUnavailable, "shows service unavailable"
	}
	if req.SeriesID != nil {
		detail, err := h.showService.Get(*req.SeriesID)
		if err != nil {
			return http.StatusInternalServerError, "failed to get series"
		}
		if detail == nil {
			return http.StatusNotFound, "series not found"
		}
		if name == "SeasonSearch" {
			found := false
			for _, season := range detail.Seasons {
				found = found || season.Season.SeasonNumber == *req.SeasonNumber
			}
			if !found {
				return http.StatusNotFound, "season not found"
			}
		}
	}
	if len(req.EpisodeIDs) > 0 {
		missing, err := h.missingEpisodes(req.EpisodeIDs)
		if err != nil {
			return http.StatusInternalServerError, "failed to list episodes"
		}
		if missing {
			return http.StatusNotFound, "episode not found"
		}
	}
	return http.StatusOK, ""
}

// missingEpisodes reports whether any id is not an existing episode.
func (h *Handler) missingEpisodes(ids []int) (bool, error) {
	want := make(map[int]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	list, err := h.showService.List()
	if err != nil {
		return false, err
	}
	for _, show := range list {
		episodes, err := h.showService.Repo().Episodes(show.ID)
		if err != nil {
			return false, err
		}
		for _, episode := range episodes {
			delete(want, episode.ID)
		}
	}
	return len(want) > 0, nil
}

func (h *Handler) handleListCommands(w http.ResponseWriter, r *http.Request) {
	arrcommon.WriteJSON(w, http.StatusOK, []arrcommon.CommandResource{})
}

func (h *Handler) handleGetCommand(w http.ResponseWriter, r *http.Request) {
	cmd, ok := arrcommon.CommandByID(chi.URLParam(r, "id"), time.Now())
	if !ok {
		http.Error(w, "invalid command id", http.StatusBadRequest)
		return
	}
	arrcommon.WriteJSON(w, http.StatusOK, cmd)
}

func (h *Handler) searchNow(name string, req commandRequest) error {
	switch name {
	case "SeriesSearch", "SeasonSearch", "EpisodeSearch", "MissingEpisodeSearch":
	default:
		return nil
	}
	var showIDs []int
	if req.SeriesID != nil {
		showIDs = append(showIDs, *req.SeriesID)
	}
	if len(req.EpisodeIDs) > 0 {
		owners, err := h.showService.ShowIDsForEpisodes(req.EpisodeIDs)
		if err != nil {
			return err
		}
		showIDs = append(showIDs, owners...)
	}
	if name == "MissingEpisodeSearch" && len(showIDs) == 0 {
		list, err := h.showService.List()
		if err != nil {
			return err
		}
		for _, show := range list {
			showIDs = append(showIDs, show.ID)
		}
	}
	for _, id := range showIDs {
		if err := h.showService.SearchNow(id); err != nil && !errors.Is(err, shows.ErrSearchUnavailable) {
			return err
		}
	}
	return nil
}

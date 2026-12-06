package sonarr

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/shows"

	"github.com/go-chi/chi/v5"
)

func (h *Handler) handleListEpisodes(w http.ResponseWriter, r *http.Request) {
	if h.showService == nil {
		http.Error(w, "shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid series ID", http.StatusBadRequest)
		return
	}
	detail, err := h.showService.Get(id)
	if err != nil {
		http.Error(w, "Failed to get series", http.StatusInternalServerError)
		return
	}
	if detail == nil {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, h.episodeResources(detail, r.URL.Query().Get("includeEpisodeFile") == "true"))
}

// EpisodeResource adds the file link Sonarr clients read when they ask for includeEpisodeFile.
type EpisodeResource struct {
	SonarrEpisode
	EpisodeFileID int          `json:"episodeFileId"`
	EpisodeFile   *EpisodeFile `json:"episodeFile,omitempty"`
}

func (h *Handler) episodeResources(detail *shows.ShowDetail, includeFile bool) []EpisodeResource {
	eps := h.projectEpisodes(detail)
	out := make([]EpisodeResource, 0, len(eps))
	byEpisode := map[int]EpisodeFile{}
	if includeFile {
		for _, f := range h.seriesEpisodeFiles(detail.Show.ID) {
			for _, id := range f.EpisodeIds {
				byEpisode[id] = f
			}
		}
	}
	for _, ep := range eps {
		res := EpisodeResource{SonarrEpisode: ep}
		if f, ok := byEpisode[ep.ID]; ok {
			f := f
			res.EpisodeFileID, res.EpisodeFile, res.HasFile = f.ID, &f, true
		}
		out = append(out, res)
	}
	return out
}

// handleListEpisodesAll lists episodes of one series (seriesId, optionally one seasonNumber),
// of the given episodeIds, or of every series when neither is set.
func (h *Handler) handleListEpisodesAll(w http.ResponseWriter, r *http.Request) {
	if h.showService == nil {
		http.Error(w, "shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	q := r.URL.Query()
	includeFile := q.Get("includeEpisodeFile") == "true"
	wantIDs := map[int]bool{}
	for _, v := range q["episodeIds"] {
		for _, part := range strings.Split(v, ",") {
			id, err := strconv.Atoi(strings.TrimSpace(part))
			if err != nil {
				http.Error(w, "Invalid episodeIds", http.StatusBadRequest)
				return
			}
			wantIDs[id] = true
		}
	}
	season := -1
	if raw := q.Get("seasonNumber"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			http.Error(w, "Invalid seasonNumber", http.StatusBadRequest)
			return
		}
		season = n
	}
	var seriesIDs []int
	if raw := q.Get("seriesId"); raw != "" {
		id, err := strconv.Atoi(raw)
		if err != nil {
			http.Error(w, "Invalid seriesId", http.StatusBadRequest)
			return
		}
		seriesIDs = []int{id}
	} else {
		list, err := h.showService.List()
		if err != nil {
			http.Error(w, "Failed to list shows", http.StatusInternalServerError)
			return
		}
		for i := range list {
			seriesIDs = append(seriesIDs, list[i].ID)
		}
	}
	out := make([]EpisodeResource, 0)
	for _, id := range seriesIDs {
		detail, err := h.showService.Get(id)
		if err != nil || detail == nil {
			continue
		}
		for _, ep := range h.episodeResources(detail, includeFile) {
			if (season >= 0 && ep.SeasonNumber != season) || (len(wantIDs) > 0 && !wantIDs[ep.ID]) {
				continue
			}
			out = append(out, ep)
		}
	}
	writeJSON(w, out)
}

func (h *Handler) projectEpisodes(detail *shows.ShowDetail) []SonarrEpisode {
	out := make([]SonarrEpisode, 0)
	covered := make(map[string]bool)
	if h.showService != nil {
		episodes, err := h.showService.FulfilledEpisodes(detail.Show.ID)
		if err != nil {
			return nil
		}
		for _, ep := range episodes {
			covered[fmt.Sprintf("%d:%d", ep.SeasonNumber, ep.EpisodeNumber)] = true
		}
	}
	for _, sd := range detail.Seasons {
		for _, ep := range sd.Episodes {
			out = append(out, SonarrEpisode{
				ID:            ep.ID,
				SeriesID:      detail.Show.ID,
				SeasonNumber:  ep.SeasonNumber,
				EpisodeNumber: ep.EpisodeNumber,
				Title:         ep.Title,
				AirDate:       ep.AirDate,
				Monitored:     ep.Monitored,
				HasFile:       covered[fmt.Sprintf("%d:%d", ep.SeasonNumber, ep.EpisodeNumber)],
			})
		}
	}
	return out
}

func (h *Handler) handleGetEpisode(w http.ResponseWriter, r *http.Request) {
	if h.showService == nil {
		http.Error(w, "shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid episode ID", http.StatusBadRequest)
		return
	}
	// Linear scan: episodes are not indexed by ID.
	list, err := h.showService.List()
	if err != nil {
		http.Error(w, "Failed to list shows", http.StatusInternalServerError)
		return
	}
	for i := range list {
		detail, err := h.showService.Get(list[i].ID)
		if err != nil || detail == nil {
			continue
		}
		for _, ep := range h.projectEpisodes(detail) {
			if ep.ID == id {
				writeJSON(w, ep)
				return
			}
		}
	}
	http.NotFound(w, r)
}

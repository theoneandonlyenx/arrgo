package admin

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
)

type sceneMappingBody struct {
	EpisodeOffset int `json:"episodeOffset"`
}

type sceneMappingView struct {
	SceneSeason   int `json:"sceneSeason"`
	EpisodeOffset int `json:"episodeOffset"`
}

func (h *Handler) sceneMappingTarget(w http.ResponseWriter, r *http.Request) (int, int, bool) {
	if h.showsService == nil {
		http.Error(w, "Shows service unavailable", http.StatusServiceUnavailable)
		return 0, 0, false
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid show ID", http.StatusBadRequest)
		return 0, 0, false
	}
	seasonParam := chi.URLParam(r, "season")
	if seasonParam == "" {
		return id, 0, true
	}
	season, err := strconv.Atoi(seasonParam)
	if err != nil || season < 1 {
		http.Error(w, "Invalid scene season", http.StatusBadRequest)
		return 0, 0, false
	}
	return id, season, true
}

func (h *Handler) handleListSceneMappings(w http.ResponseWriter, r *http.Request) {
	id, _, ok := h.sceneMappingTarget(w, r)
	if !ok {
		return
	}
	mappings, err := h.showsService.Repo().ListSceneMappings(id)
	if err != nil {
		http.Error(w, "Failed to list scene mappings", http.StatusInternalServerError)
		return
	}
	out := make([]sceneMappingView, 0, len(mappings))
	for _, m := range mappings {
		out = append(out, sceneMappingView{SceneSeason: m.SceneSeason, EpisodeOffset: m.EpisodeOffset})
	}
	renderJSON(w, out)
}

func (h *Handler) handleSetSceneMapping(w http.ResponseWriter, r *http.Request) {
	id, season, ok := h.sceneMappingTarget(w, r)
	if !ok {
		return
	}
	var body sceneMappingBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if body.EpisodeOffset < 0 {
		http.Error(w, "Episode offset must not be negative", http.StatusBadRequest)
		return
	}
	if err := h.showsService.SetSceneMapping(id, season, body.EpisodeOffset, time.Now()); err != nil {
		http.Error(w, "Failed to save scene mapping", http.StatusInternalServerError)
		return
	}
	renderJSON(w, sceneMappingView{SceneSeason: season, EpisodeOffset: body.EpisodeOffset})
}

func (h *Handler) handleDeleteSceneMapping(w http.ResponseWriter, r *http.Request) {
	id, season, ok := h.sceneMappingTarget(w, r)
	if !ok {
		return
	}
	if err := h.showsService.DeleteSceneMapping(id, season); err != nil {
		http.Error(w, "Failed to delete scene mapping", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

package sonarr

import (
	"encoding/json"
	"net/http"
)

// handlePutEpisode serves PUT /episode, which Ombi uses to toggle one episode's monitoring.
func (h *Handler) handlePutEpisode(w http.ResponseWriter, r *http.Request) {
	if h.showService == nil {
		http.Error(w, "shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	var ep struct {
		ID        int  `json:"id"`
		Monitored bool `json:"monitored"`
	}
	raw := map[string]any{}
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	b, _ := json.Marshal(raw)
	_ = json.Unmarshal(b, &ep)
	if ep.ID <= 0 {
		http.Error(w, "episode id is required", http.StatusBadRequest)
		return
	}
	if err := h.showService.SetEpisodesMonitored([]int{ep.ID}, ep.Monitored); err != nil {
		http.Error(w, "Failed to monitor episode", http.StatusInternalServerError)
		return
	}
	writeJSONStatus(w, http.StatusAccepted, raw)
}

// handleSeasonPass serves POST /seasonpass: Ombi sends series with their season flags and
// requires the plain text body "ok".
func (h *Handler) handleSeasonPass(w http.ResponseWriter, r *http.Request) {
	if h.showService == nil {
		http.Error(w, "shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		Series []struct {
			ID      int            `json:"id"`
			Seasons []SonarrSeason `json:"seasons"`
		} `json:"series"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	for _, s := range req.Series {
		if detail, err := h.showService.Get(s.ID); err != nil || detail == nil {
			http.Error(w, "Series not found", http.StatusNotFound)
			return
		}
	}
	for _, s := range req.Series {
		if err := h.applySeasonSelection(s.ID, s.Seasons); err != nil {
			http.Error(w, "Failed to apply season pass", http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte("ok"))
}

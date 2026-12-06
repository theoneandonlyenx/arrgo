package radarr

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
)

// handleListReleases runs a manual search for the movie's fulfillment intent and lists the
// candidate reservoir. Movies without an intent have nothing to search.
func (h *Handler) handleListReleases(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.URL.Query().Get("movieId"))
	if err != nil || id <= 0 {
		http.Error(w, "movieId is required", http.StatusBadRequest)
		return
	}
	out := []arrcommon.ReleaseResource{}
	if h.movieService == nil {
		arrcommon.WriteJSON(w, http.StatusOK, out)
		return
	}
	movie, err := h.movieService.Get(id)
	if err != nil {
		http.Error(w, "Failed to get movie", http.StatusInternalServerError)
		return
	}
	if movie == nil {
		http.NotFound(w, r)
		return
	}
	now := time.Now()
	for _, e := range h.services.ReleaseEntries(r.Context(), movie.FulfillmentIntentID, "radarr", true) {
		rel := arrcommon.ProjectRelease(e, true, now)
		rel.MovieID = movie.ID
		out = append(out, rel)
	}
	arrcommon.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) handleGrabRelease(w http.ResponseWriter, r *http.Request) {
	var req struct {
		GUID      string `json:"guid"`
		IndexerID int    `json:"indexerId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil || req.GUID == "" {
		http.Error(w, "guid is required", http.StatusBadRequest)
		return
	}
	entry, err := h.services.GrabRelease(r.Context(), "radarr", req.GUID)
	if err != nil {
		arrcommon.WriteGrabError(w, err)
		return
	}
	rel := arrcommon.ProjectRelease(entry, true, time.Now())
	if movie := h.movieForIntent(entry.IntentID); movie != nil {
		rel.MovieID = movie.ID
	}
	arrcommon.WriteJSON(w, http.StatusOK, rel)
}

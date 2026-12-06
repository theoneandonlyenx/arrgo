package sonarr

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
)

// episodeIntentID returns the fulfillment intent of one episode, or 0 when it has none.
func (h *Handler) episodeIntentID(show *shows.Show, ep shows.Episode) int64 {
	if h.services.Fulfillment == nil {
		return 0
	}
	key := fmt.Sprintf("tmdb:%d:s%de%d", show.TmdbID, ep.SeasonNumber, ep.EpisodeNumber)
	intent, err := h.services.Fulfillment.GetIntentByExternalKey(fulfillment.MediaTypeEpisode, key)
	if err != nil {
		return 0
	}
	return intent.ID
}

// findEpisode scans for an episode id: episodes are not indexed by id.
func (h *Handler) findEpisode(id int) (*shows.Show, *shows.Episode) {
	list, err := h.showService.List()
	if err != nil {
		return nil, nil
	}
	for i := range list {
		eps, err := h.showService.Repo().Episodes(list[i].ID)
		if err != nil {
			continue
		}
		for j := range eps {
			if eps[j].ID == id {
				return &list[i], &eps[j]
			}
		}
	}
	return nil, nil
}

// handleListReleases serves manual search for one episode (episodeId) or one season
// (seriesId and seasonNumber). A season lists the candidates the season's episode intents
// already hold, deduplicated by info hash, and searches only the first episode when none hold
// any: ArrGo searches per episode intent, so a season-wide fan-out search is not run.
func (h *Handler) handleListReleases(w http.ResponseWriter, r *http.Request) {
	if h.showService == nil {
		http.Error(w, "shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	q := r.URL.Query()
	now := time.Now()
	out := []arrcommon.ReleaseResource{}
	if raw := q.Get("episodeId"); raw != "" {
		id, err := strconv.Atoi(raw)
		if err != nil || id <= 0 {
			http.Error(w, "Invalid episodeId", http.StatusBadRequest)
			return
		}
		show, ep := h.findEpisode(id)
		if ep == nil {
			http.NotFound(w, r)
			return
		}
		for _, e := range h.services.ReleaseEntries(r.Context(), h.episodeIntentID(show, *ep), "sonarr", true) {
			rel := arrcommon.ProjectRelease(e, false, now)
			season := ep.SeasonNumber
			rel.SeriesID, rel.SeasonNumber, rel.EpisodeIDs = show.ID, &season, []int{ep.ID}
			out = append(out, rel)
		}
		writeJSON(w, out)
		return
	}
	seriesID, err1 := strconv.Atoi(q.Get("seriesId"))
	season, err2 := strconv.Atoi(q.Get("seasonNumber"))
	if err1 != nil || err2 != nil || seriesID <= 0 {
		http.Error(w, "episodeId, or seriesId and seasonNumber, is required", http.StatusBadRequest)
		return
	}
	show, err := h.showService.Repo().Get(seriesID)
	if err != nil {
		http.Error(w, "Failed to get series", http.StatusInternalServerError)
		return
	}
	if show == nil {
		http.NotFound(w, r)
		return
	}
	eps, err := h.showService.Repo().Episodes(seriesID)
	if err != nil {
		http.Error(w, "Failed to list episodes", http.StatusInternalServerError)
		return
	}
	byHash := map[string]int{}
	gather := func(search bool) {
		for _, ep := range eps {
			if ep.SeasonNumber != season {
				continue
			}
			for _, e := range h.services.ReleaseEntries(r.Context(), h.episodeIntentID(show, ep), "sonarr", search) {
				if i, seen := byHash[e.InfoHash]; seen {
					out[i].EpisodeIDs = append(out[i].EpisodeIDs, ep.ID)
					continue
				}
				rel := arrcommon.ProjectRelease(e, false, now)
				rel.SeriesID, rel.SeasonNumber, rel.EpisodeIDs = seriesID, &season, []int{ep.ID}
				byHash[e.InfoHash] = len(out)
				out = append(out, rel)
			}
			if search {
				return
			}
		}
	}
	gather(false)
	if len(out) == 0 {
		gather(true)
	}
	writeJSON(w, out)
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
	entry, err := h.services.GrabRelease(r.Context(), "sonarr", req.GUID)
	if err != nil {
		arrcommon.WriteGrabError(w, err)
		return
	}
	rel := arrcommon.ProjectRelease(entry, false, time.Now())
	if h.showService != nil {
		if intent, err := h.services.Fulfillment.GetIntent(entry.IntentID); err == nil && intent.MediaType == fulfillment.MediaTypeEpisode {
			if tmdb, season, episode, ok := shows.ParseEpisodeKey(intent.ExternalKey); ok {
				show, _ := h.showService.GetByTmdbID(tmdb)
				var ep *shows.Episode
				if show != nil {
					ep, _ = h.showService.Repo().Episode(show.ID, season, episode)
				}
				if ep != nil {
					rel.SeriesID, rel.SeasonNumber, rel.EpisodeIDs = show.ID, &season, []int{ep.ID}
				}
			}
		} else if err != nil && !errors.Is(err, fulfillment.ErrNotFound) {
			http.Error(w, "Failed to read intent", http.StatusInternalServerError)
			return
		}
	}
	writeJSON(w, rel)
}

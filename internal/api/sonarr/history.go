package sonarr

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

// intentRefs maps an external key "tmdb:<show>[:s<season>e<episode>]" to its show and episode.
func intentRefs(key string) (tmdbID int, ref *parser.EpisodeRef) {
	parts := strings.Split(strings.TrimPrefix(key, "tmdb:"), ":")
	tmdbID, _ = strconv.Atoi(parts[0])
	if len(parts) == 2 {
		var s, e int
		if _, err := fmt.Sscanf(parts[1], "s%de%d", &s, &e); err == nil {
			ref = &parser.EpisodeRef{Season: s, Episode: e}
		}
	}
	return tmdbID, ref
}

// seriesHistory builds records newest first from durable fulfillment events, filtered by
// eventType, seriesId and seasonNumber. Sonarr's file-deleted event is episodeFileDeleted (5).
// A grab of a whole season has no per-episode data, so it is one record without an episodeId.
func (h *Handler) seriesHistory(r *http.Request) ([]arrcommon.HistoryRecord, error) {
	records := []arrcommon.HistoryRecord{}
	if h.services.Fulfillment == nil || h.showService == nil {
		return records, nil
	}
	q := r.URL.Query()
	wantSeries, _ := strconv.Atoi(q.Get("seriesId"))
	wantSeason, seasonSet := 0, false
	if n, err := strconv.Atoi(q.Get("seasonNumber")); err == nil {
		wantSeason, seasonSet = n, true
	}
	matches := arrcommon.EventTypeFilter(r, "episodeFileDeleted", 5)
	list, err := h.showService.List()
	if err != nil {
		return nil, err
	}
	showByTmdb := map[int]int{}
	for _, s := range list {
		showByTmdb[s.TmdbID] = s.ID
	}
	episodeIDs := map[int]map[parser.EpisodeRef]int{}
	episodeID := func(showID int, ref parser.EpisodeRef) int {
		m, ok := episodeIDs[showID]
		if !ok {
			m = map[parser.EpisodeRef]int{}
			if detail, err := h.showService.Get(showID); err == nil && detail != nil {
				for _, ep := range h.projectEpisodes(detail) {
					m[parser.EpisodeRef{Season: ep.SeasonNumber, Episode: ep.EpisodeNumber}] = ep.ID
				}
			}
			episodeIDs[showID] = m
		}
		return m[ref]
	}
	events, err := h.services.Fulfillment.HistoryEvents()
	if err != nil {
		return nil, err
	}
	for _, e := range events {
		if e.MediaType != fulfillment.MediaTypeShow && e.MediaType != fulfillment.MediaTypeEpisode {
			continue
		}
		tmdbID, ref := intentRefs(e.ExternalKey)
		showID, ok := showByTmdb[tmdbID]
		name := arrcommon.HistoryEventName(e.Kind, "episodeFileDeleted")
		if !ok || (wantSeries != 0 && showID != wantSeries) || !matches(name) {
			continue
		}
		refs := e.Episodes
		if len(refs) == 0 && ref != nil {
			refs = []parser.EpisodeRef{*ref}
		}
		if len(refs) == 0 {
			if seasonSet {
				continue
			}
			rec := arrcommon.NewHistoryRecord(arrcommon.HistoryID(e.RowID, e.Kind, 0), e.Title, e.Hash, name, e.Date)
			rec.SeriesID = showID
			records = append(records, rec)
			continue
		}
		for i, er := range refs {
			if seasonSet && er.Season != wantSeason {
				continue
			}
			rec := arrcommon.NewHistoryRecord(arrcommon.HistoryID(e.RowID, e.Kind, i), e.Title, e.Hash, name, e.Date)
			rec.SeriesID, rec.EpisodeID = showID, episodeID(showID, er)
			records = append(records, rec)
		}
	}
	sort.SliceStable(records, func(i, j int) bool { return records[i].Date.After(records[j].Date) })
	return records, nil
}

func (h *Handler) handleHistory(w http.ResponseWriter, r *http.Request) {
	records, err := h.seriesHistory(r)
	if err != nil {
		http.Error(w, "Failed to read history", http.StatusInternalServerError)
		return
	}
	writeJSON(w, arrcommon.Paginate(r, records, "date", "descending", 10))
}

func (h *Handler) handleSeriesHistory(w http.ResponseWriter, r *http.Request) {
	records, err := h.seriesHistory(r)
	if err != nil {
		http.Error(w, "Failed to read history", http.StatusInternalServerError)
		return
	}
	writeJSON(w, records)
}

package radarr

import (
	"net/http"
	"sort"
	"strconv"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// movieHistory builds records newest first from durable fulfillment events, filtered by the
// request's eventType and movieId. Radarr's file-deleted event is movieFileDeleted (6).
func (h *Handler) movieHistory(r *http.Request) ([]arrcommon.HistoryRecord, error) {
	records := []arrcommon.HistoryRecord{}
	if h.services.Fulfillment == nil || h.movieService == nil {
		return records, nil
	}
	wantMovie, _ := strconv.Atoi(r.URL.Query().Get("movieId"))
	matches := arrcommon.EventTypeFilter(r, "movieFileDeleted", 6)
	list, err := h.movieService.List()
	if err != nil {
		return nil, err
	}
	byIntent := map[int64]int{}
	for _, m := range list {
		if m.FulfillmentIntentID != 0 {
			byIntent[m.FulfillmentIntentID] = m.ID
		}
	}
	events, err := h.services.Fulfillment.HistoryEvents()
	if err != nil {
		return nil, err
	}
	for _, e := range events {
		movieID, ok := byIntent[e.IntentID]
		name := arrcommon.HistoryEventName(e.Kind, "movieFileDeleted")
		if !ok || e.MediaType != fulfillment.MediaTypeMovie || (wantMovie != 0 && movieID != wantMovie) || !matches(name) {
			continue
		}
		rec := arrcommon.NewHistoryRecord(arrcommon.HistoryID(e.RowID, e.Kind, 0), e.Title, e.Hash, name, e.Date)
		rec.MovieID = movieID
		records = append(records, rec)
	}
	sort.SliceStable(records, func(i, j int) bool { return records[i].Date.After(records[j].Date) })
	return records, nil
}

func (h *Handler) handleHistory(w http.ResponseWriter, r *http.Request) {
	records, err := h.movieHistory(r)
	if err != nil {
		http.Error(w, "Failed to read history", http.StatusInternalServerError)
		return
	}
	arrcommon.WriteJSON(w, http.StatusOK, arrcommon.Paginate(r, records, "date", "descending", 10))
}

func (h *Handler) handleMovieHistory(w http.ResponseWriter, r *http.Request) {
	records, err := h.movieHistory(r)
	if err != nil {
		http.Error(w, "Failed to read history", http.StatusInternalServerError)
		return
	}
	arrcommon.WriteJSON(w, http.StatusOK, records)
}

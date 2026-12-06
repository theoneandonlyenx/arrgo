package sonarr

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
)

// wantedPage serves one /wanted/* list of episodes that keep accepts, as Sonarr's paged
// resource (default page size 10, default order newest air date first).
func (h *Handler) wantedPage(w http.ResponseWriter, r *http.Request, keep func(dashEpisode) bool) {
	if h.showService == nil {
		http.Error(w, "shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	q := r.URL.Query()
	episodes, err := h.allEpisodes(strings.EqualFold(q.Get("includeSeries"), "true"))
	if err != nil {
		http.Error(w, "Failed to list shows", http.StatusInternalServerError)
		return
	}
	// Sonarr's monitored filter defaults to true: unmonitored episodes and series are hidden.
	monitoredOnly := !strings.EqualFold(q.Get("monitored"), "false")
	records := []dashEpisode{}
	for _, ep := range episodes {
		if monitoredOnly && (!ep.Monitored || !ep.showMonitor) {
			continue
		}
		if keep(ep) {
			records = append(records, ep)
		}
	}
	key := q.Get("sortKey")
	if key == "" {
		key = "airDateUtc"
	}
	desc := !strings.EqualFold(q.Get("sortDirection"), "ascending")
	bySeries := strings.Contains(strings.ToLower(key), "series")
	sort.SliceStable(records, func(i, j int) bool {
		a, b := records[i], records[j]
		var cmp int
		if bySeries {
			cmp = strings.Compare(strings.ToLower(a.seriesTitle), strings.ToLower(b.seriesTitle))
		}
		if cmp == 0 {
			switch {
			case a.airTime.Before(b.airTime):
				cmp = -1
			case a.airTime.After(b.airTime):
				cmp = 1
			}
		}
		if desc {
			return cmp > 0
		}
		return cmp < 0
	})
	direction := "ascending"
	if desc {
		direction = "descending"
	}
	writeJSON(w, arrcommon.Paginate(r, records, key, direction, 10))
}

// handleWantedMissing lists episodes that have aired and have no verified file.
func (h *Handler) handleWantedMissing(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	h.wantedPage(w, r, func(ep dashEpisode) bool {
		return !ep.HasFile && !ep.airTime.IsZero() && !ep.airTime.After(now)
	})
}

func (h *Handler) handleWantedImport(w http.ResponseWriter, r *http.Request) {
	// No-op: ArrGo's scheduler imports automatically.
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleWantedCutoff(w http.ResponseWriter, r *http.Request) {
	ids := map[int]bool{}
	if h.services.Cutoff != nil {
		got, err := h.services.Cutoff.CutoffUnmetEpisodeIDs(r.Context())
		if err != nil {
			http.Error(w, "Failed to read cutoff state", http.StatusInternalServerError)
			return
		}
		for _, id := range got {
			ids[id] = true
		}
	}
	h.wantedPage(w, r, func(ep dashEpisode) bool { return ids[ep.ID] })
}

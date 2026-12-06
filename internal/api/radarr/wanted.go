package radarr

import (
	"net/http"
	"sort"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
)

// wantedPage serves one /wanted/* list of monitored movies that keep accepts. Radarr's default
// page size is 10.
func (h *Handler) wantedPage(w http.ResponseWriter, r *http.Request, keep func(RadarrMovie) bool) {
	if h.movieService == nil {
		http.Error(w, "movies service unavailable", http.StatusServiceUnavailable)
		return
	}
	list, err := h.movieService.List()
	if err != nil {
		http.Error(w, "Failed to list movies", http.StatusInternalServerError)
		return
	}
	records := []releaseMovie{}
	for i := range list {
		if !list[i].Monitored {
			continue
		}
		rm := h.releaseMovie(&list[i])
		if keep(rm.RadarrMovie) {
			records = append(records, rm)
		}
	}
	key := r.URL.Query().Get("sortKey")
	if key == "" {
		key = "movieMetadata.sortTitle"
	}
	desc := strings.EqualFold(r.URL.Query().Get("sortDirection"), "descending")
	byRelease := strings.Contains(strings.ToLower(key), "release") || strings.Contains(strings.ToLower(key), "incinemas")
	releaseUnix := func(m releaseMovie) int64 {
		if m.InCinemas == nil {
			return 0
		}
		return m.InCinemas.Unix()
	}
	sort.SliceStable(records, func(i, j int) bool {
		a, b := records[i], records[j]
		var cmp int
		if byRelease {
			switch ai, bi := releaseUnix(a), releaseUnix(b); {
			case ai < bi:
				cmp = -1
			case ai > bi:
				cmp = 1
			}
		} else {
			cmp = strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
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
	arrcommon.WriteJSON(w, http.StatusOK, arrcommon.Paginate(r, records, key, direction, 10))
}

func (h *Handler) handleWantedMissing(w http.ResponseWriter, r *http.Request) {
	h.wantedPage(w, r, func(m RadarrMovie) bool { return !m.HasFile })
}

func (h *Handler) handleWantedCutoff(w http.ResponseWriter, r *http.Request) {
	ids := map[int]bool{}
	if h.services.Cutoff != nil {
		got, err := h.services.Cutoff.CutoffUnmetMovieIDs(r.Context())
		if err != nil {
			http.Error(w, "Failed to read cutoff state", http.StatusInternalServerError)
			return
		}
		for _, id := range got {
			ids[id] = true
		}
	}
	h.wantedPage(w, r, func(m RadarrMovie) bool { return ids[m.ID] })
}

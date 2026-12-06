package radarr

import (
	"net/http"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

// releaseMovie is a movie resource plus the release dates Radarr clients read. ArrGo keeps one
// release date per movie; it is reported as both the cinema and the digital release.
type releaseMovie struct {
	RadarrMovie
	InCinemas      *time.Time `json:"inCinemas,omitempty"`
	DigitalRelease *time.Time `json:"digitalRelease,omitempty"`
}

func (h *Handler) releaseMovie(m *movies.Movie) releaseMovie {
	out := releaseMovie{RadarrMovie: h.toRadarrMovie(m)}
	if !m.ReleaseAt.IsZero() {
		t := m.ReleaseAt.UTC()
		out.InCinemas, out.DigitalRelease = &t, &t
	}
	return out
}

func parseCalendarTime(raw string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, strings.TrimSpace(raw)); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// calendarWindow reads start and end; the default is today through two days ahead, as in Radarr.
func calendarWindow(r *http.Request, now time.Time) (time.Time, time.Time) {
	now = now.UTC()
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 2)
	if t, ok := parseCalendarTime(r.URL.Query().Get("start")); ok {
		start = t
	}
	if t, ok := parseCalendarTime(r.URL.Query().Get("end")); ok {
		end = t
	}
	return start, end
}

func (h *Handler) handleCalendar(w http.ResponseWriter, r *http.Request) {
	if h.movieService == nil {
		http.Error(w, "movies service unavailable", http.StatusServiceUnavailable)
		return
	}
	start, end := calendarWindow(r, time.Now())
	unmonitored := strings.EqualFold(r.URL.Query().Get("unmonitored"), "true")
	list, err := h.movieService.List()
	if err != nil {
		http.Error(w, "Failed to list movies", http.StatusInternalServerError)
		return
	}
	out := []releaseMovie{}
	for i := range list {
		m := &list[i]
		if m.ReleaseAt.IsZero() || m.ReleaseAt.Before(start) || m.ReleaseAt.After(end) || (!m.Monitored && !unmonitored) {
			continue
		}
		out = append(out, h.releaseMovie(m))
	}
	arrcommon.WriteJSON(w, http.StatusOK, out)
}

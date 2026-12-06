package sonarr

import (
	"net/http"
	"sort"
	"strings"
	"time"
)

// dashEpisode is an episode resource with the air date fields and optional series that
// dashboards and phone apps read.
type dashEpisode struct {
	SonarrEpisode
	AirDate    string        `json:"airDate,omitempty"`
	AirDateUTC string        `json:"airDateUtc,omitempty"`
	Series     *SonarrSeries `json:"series,omitempty"`

	airTime     time.Time
	seriesTitle string
	showMonitor bool
}

func parseAirDate(s string) (time.Time, bool) {
	if len(s) >= 10 {
		if t, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// allEpisodes lists every episode of every show, with the series resource when asked.
func (h *Handler) allEpisodes(includeSeries bool) ([]dashEpisode, error) {
	list, err := h.showService.List()
	if err != nil {
		return nil, err
	}
	out := []dashEpisode{}
	for i := range list {
		detail, err := h.showService.Get(list[i].ID)
		if err != nil || detail == nil {
			continue
		}
		var series *SonarrSeries
		if includeSeries {
			s := h.projectSeries(&list[i], detail)
			series = &s
		}
		for _, ep := range h.projectEpisodes(detail) {
			d := dashEpisode{SonarrEpisode: ep, Series: series, seriesTitle: list[i].Title, showMonitor: list[i].Monitored}
			if t, ok := parseAirDate(ep.AirDate); ok {
				d.airTime = t
				d.AirDate = t.Format("2006-01-02")
				d.AirDateUTC = t.Format(time.RFC3339)
			}
			out = append(out, d)
		}
	}
	return out, nil
}

func parseCalendarTime(raw string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, strings.TrimSpace(raw)); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// calendarWindow reads start and end; the default is today through two days ahead, as in Sonarr.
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
	if h.showService == nil {
		http.Error(w, "shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	start, end := calendarWindow(r, time.Now())
	q := r.URL.Query()
	unmonitored := strings.EqualFold(q.Get("unmonitored"), "true")
	episodes, err := h.allEpisodes(strings.EqualFold(q.Get("includeSeries"), "true"))
	if err != nil {
		http.Error(w, "Failed to list shows", http.StatusInternalServerError)
		return
	}
	out := []dashEpisode{}
	for _, ep := range episodes {
		if ep.airTime.IsZero() || ep.airTime.Before(start) || ep.airTime.After(end) || (!ep.Monitored && !unmonitored) {
			continue
		}
		out = append(out, ep)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].airTime.Before(out[j].airTime) })
	writeJSON(w, out)
}

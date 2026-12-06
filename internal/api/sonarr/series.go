package sonarr

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/shows"

	"github.com/go-chi/chi/v5"
)

type SonarrSeries struct {
	ID                  int            `json:"id"`
	Title               string         `json:"title"`
	TvdbID              int            `json:"tvdbId"`
	TmdbID              int            `json:"tmdbId"`
	Year                int            `json:"year"`
	Overview            string         `json:"overview,omitempty"`
	Images              []any          `json:"images"`
	Monitored           bool           `json:"monitored"`
	Status              string         `json:"status"`
	QualityProfileID    int            `json:"qualityProfileId"`
	RootFolderPath      string         `json:"rootFolderPath"`
	Added               time.Time      `json:"added"`
	SeasonCount         int            `json:"seasonCount"`
	EpisodeCount        int            `json:"episodeCount"`
	EpisodeFileCount    int            `json:"episodeFileCount"`
	Monitor             string         `json:"monitor"`
	Tags                []int          `json:"tags"`
	SeriesType          string         `json:"seriesType"`
	Path                string         `json:"path"`
	Seasons             []SonarrSeason `json:"seasons"`
	TitleSlug           string         `json:"titleSlug"`
	FulfillmentIntentID int64          `json:"fulfillmentIntentId,omitempty"`
}

type SonarrSeason struct {
	SeasonNumber int  `json:"seasonNumber"`
	Monitored    bool `json:"monitored"`
}

type SonarrEpisode struct {
	ID            int    `json:"id"`
	SeriesID      int    `json:"seriesId"`
	SeasonNumber  int    `json:"seasonNumber"`
	EpisodeNumber int    `json:"episodeNumber"`
	Title         string `json:"title,omitempty"`
	AirDate       string `json:"airDateUtc,omitempty"`
	Monitored     bool   `json:"monitored"`
	HasFile       bool   `json:"hasFile"`
}

type AddSeriesRequest struct {
	ID               int            `json:"id"`
	Tags             *[]int         `json:"tags"`
	Title            string         `json:"title"`
	TmdbID           int            `json:"tmdbId"`
	TvdbID           int            `json:"tvdbId"`
	Year             int            `json:"year"`
	QualityProfileID int            `json:"qualityProfileId"`
	RootFolderPath   string         `json:"rootFolderPath"`
	Monitor          string         `json:"monitor"`
	Monitored        *bool          `json:"monitored"`
	Seasons          []SonarrSeason `json:"seasons"`
}

// projectSeries leaves season and episode counts empty when detail is nil.
func (h *Handler) projectSeries(s *shows.Show, detail *shows.ShowDetail) SonarrSeries {
	out := SonarrSeries{
		ID:                  s.ID,
		Title:               s.Title,
		TmdbID:              s.TmdbID,
		TvdbID:              s.TvdbID,
		Year:                s.Year,
		Overview:            s.Overview,
		Images:              []any{},
		Monitored:           s.Monitored,
		Status:              s.Status,
		QualityProfileID:    s.QualityProfileID,
		RootFolderPath:      s.RootFolderPath,
		Added:               s.AddedAt,
		Monitor:             string(s.MonitoringMode),
		SeriesType:          string(s.SeriesType),
		Path:                filepath.Join(s.RootFolderPath, s.Title),
		TitleSlug:           slugify(s.Title),
		FulfillmentIntentID: s.FulfillmentIntentID,
	}
	out.Seasons = []SonarrSeason{}
	out.Tags = []int{}
	if h.services.Tags != nil && s.ID != 0 {
		if ids, err := h.services.Tags.ShowTags(s.ID); err == nil {
			out.Tags = ids
		}
	}
	if detail != nil {
		for _, sd := range detail.Seasons {
			out.Seasons = append(out.Seasons, SonarrSeason{SeasonNumber: sd.Season.SeasonNumber, Monitored: sd.Season.Monitored})
			out.EpisodeCount += len(sd.Episodes)
		}
		out.SeasonCount = len(out.Seasons)
	}
	if h.showService != nil {
		if n, err := h.showService.Coverage(s.ID); err == nil {
			out.EpisodeFileCount = n
		}
	}
	return out
}

func slugify(title string) string {
	s := strings.ToLower(strings.TrimSpace(title))
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ', r == '-', r == '.', r == '_':
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

func (h *Handler) handleListSeries(w http.ResponseWriter, r *http.Request) {
	if h.showService == nil {
		http.Error(w, "shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	list, err := h.showService.List()
	if err != nil {
		http.Error(w, "Failed to list shows", http.StatusInternalServerError)
		return
	}
	tvdbFilter := r.URL.Query().Get("tvdbId")
	out := make([]SonarrSeries, 0, len(list))
	for i := range list {
		if tvdbFilter != "" && strconv.Itoa(list[i].TvdbID) != tvdbFilter {
			continue
		}
		out = append(out, h.projectSeries(&list[i], nil))
	}
	writeJSON(w, out)
}

func (h *Handler) handleSeriesLookup(w http.ResponseWriter, r *http.Request) {
	if h.showService == nil {
		http.Error(w, "shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("term"))
	var results []shows.Show
	var err error
	if strings.HasPrefix(strings.ToLower(query), "tvdb:") {
		id, parseErr := strconv.Atoi(strings.TrimSpace(query[len("tvdb:"):]))
		if parseErr != nil || id <= 0 {
			writeJSON(w, []SonarrSeries{})
			return
		}
		results, err = h.showService.LookupTVDB(r.Context(), id)
	} else {
		results, err = h.showService.Lookup(r.Context(), query)
	}
	if err != nil {
		// TMDb unavailable is a soft failure for lookup (Sonarr returns empty).
		writeJSON(w, []SonarrSeries{})
		return
	}
	byTvdb := strings.HasPrefix(strings.ToLower(query), "tvdb:")
	out := make([]SonarrSeries, 0, len(results))
	for i := range results {
		out = append(out, h.lookupSeries(r.Context(), &results[i], byTvdb))
	}
	writeJSON(w, out)
}

// lookupSeries projects a TMDb result. A show ArrGo already holds comes back with its id, flags
// and stored seasons, so Seerr updates it instead of adding it. A new show gets its TMDb seasons
// unmonitored, but only for tvdb lookups (one per request) to spare free-text searches a TMDb
// call per result; Seerr builds its season selection from this list.
func (h *Handler) lookupSeries(ctx context.Context, result *shows.Show, withSeasons bool) SonarrSeries {
	if existing, err := h.showService.GetByTmdbID(result.TmdbID); err == nil && existing != nil {
		if detail, err := h.showService.Get(existing.ID); err == nil && detail != nil {
			out := h.projectSeries(&detail.Show, detail)
			if out.TvdbID == 0 {
				out.TvdbID = result.TvdbID
			}
			return out
		}
	}
	out := h.projectSeries(result, nil)
	if withSeasons {
		if seasons, err := h.showService.CatalogSeasons(ctx, result.TmdbID); err == nil {
			for _, s := range seasons {
				out.Seasons = append(out.Seasons, SonarrSeason{SeasonNumber: s.SeasonNumber})
			}
			out.SeasonCount = len(out.Seasons)
		}
	}
	return out
}

func (h *Handler) handleGetSeries(w http.ResponseWriter, r *http.Request) {
	if h.showService == nil {
		http.Error(w, "shows service unavailable", http.StatusServiceUnavailable)
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid series ID", http.StatusBadRequest)
		return
	}
	detail, err := h.showService.Get(id)
	if err != nil {
		http.Error(w, "Failed to get series", http.StatusInternalServerError)
		return
	}
	if detail == nil {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, h.projectSeries(&detail.Show, detail))
}

func writeJSON(w http.ResponseWriter, v any) {
	writeJSONStatus(w, http.StatusOK, v)
}

func writeJSONStatus(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

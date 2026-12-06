package sonarr

import (
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
)

// EpisodeFile mirrors the Sonarr episode file object, built only from verified imported
// media. Seerr counts hasFile via /episodefile/{id} while polling.
type EpisodeFile struct {
	ID                  int                       `json:"id"`
	SeriesID            int                       `json:"seriesId"`
	SeasonNumber        int                       `json:"seasonNumber"`
	RelativePath        string                    `json:"relativePath"`
	Path                string                    `json:"path"`
	Quality             arrcommon.QualityResource `json:"quality"`
	Languages           []any                     `json:"languages"`
	Size                int64                     `json:"size"`
	DateAdded           time.Time                 `json:"dateAdded"`
	EpisodeIds          []int                     `json:"episodeIds"`
	QualityCutoffNotMet bool                      `json:"qualityCutoffNotMet"`
}

// episodeFile resolves an imported file to its series and episodes. A single-episode intent
// names its episode in its key; a pack's files carry their episode refs.
func (h *Handler) episodeFile(f *fulfillment.ImportedMediaFile, intents map[int64]*fulfillment.Intent) (EpisodeFile, bool) {
	if h.showService == nil || h.services.Fulfillment == nil || !f.RemovedAt.IsZero() {
		return EpisodeFile{}, false
	}
	intent, seen := intents[f.IntentID]
	if !seen {
		intent, _ = h.services.Fulfillment.GetIntent(f.IntentID)
		intents[f.IntentID] = intent
	}
	if intent == nil {
		return EpisodeFile{}, false
	}
	var tmdbID int
	type ref struct{ season, episode int }
	var refs []ref
	for _, e := range f.Episodes {
		refs = append(refs, ref{e.Season, e.Episode})
	}
	switch intent.MediaType {
	case fulfillment.MediaTypeEpisode:
		id, season, episode, ok := shows.ParseEpisodeKey(intent.ExternalKey)
		if !ok {
			return EpisodeFile{}, false
		}
		tmdbID = id
		if len(refs) == 0 {
			refs = append(refs, ref{season, episode})
		}
	case fulfillment.MediaTypeShow:
		id, err := strconv.Atoi(strings.TrimPrefix(intent.ExternalKey, "tmdb:"))
		if err != nil {
			return EpisodeFile{}, false
		}
		tmdbID = id
	default:
		return EpisodeFile{}, false
	}
	if len(refs) == 0 {
		return EpisodeFile{}, false
	}
	show, err := h.showService.GetByTmdbID(tmdbID)
	if err != nil || show == nil {
		return EpisodeFile{}, false
	}
	out := EpisodeFile{
		ID: int(f.ID), SeriesID: show.ID, SeasonNumber: refs[0].season, Path: f.Path, Size: f.SizeBytes, DateAdded: f.ImportedAt,
		Quality: arrcommon.QualityFromFileName(f.Path, false), Languages: []any{}, EpisodeIds: []int{},
	}
	for _, r := range refs {
		if ep, err := h.showService.Repo().Episode(show.ID, r.season, r.episode); err == nil && ep != nil {
			out.EpisodeIds = append(out.EpisodeIds, ep.ID)
		}
	}
	// Sonarr's relativePath starts below the series folder, whose name ArrGo does not store.
	rel, err := filepath.Rel(show.RootFolderPath, f.Path)
	if err != nil || strings.HasPrefix(rel, "..") {
		rel = filepath.Base(f.Path)
	} else if _, below, found := strings.Cut(rel, string(filepath.Separator)); found {
		rel = below
	}
	out.RelativePath = rel
	return out, true
}

func (h *Handler) seriesEpisodeFiles(seriesID int) []EpisodeFile {
	out := []EpisodeFile{}
	if h.showService == nil || h.services.Fulfillment == nil {
		return out
	}
	files, err := h.services.Fulfillment.ListImportedMediaFiles()
	if err != nil {
		return out
	}
	intents := map[int64]*fulfillment.Intent{}
	for _, f := range files {
		if ef, ok := h.episodeFile(f, intents); ok && ef.SeriesID == seriesID {
			out = append(out, ef)
		}
	}
	return out
}

func (h *Handler) handleEpisodeFiles(w http.ResponseWriter, r *http.Request) {
	out := []EpisodeFile{}
	q := r.URL.Query()
	if raw := q.Get("seriesId"); raw != "" {
		id, err := strconv.Atoi(raw)
		if err != nil || id <= 0 {
			http.Error(w, "Invalid seriesId", http.StatusBadRequest)
			return
		}
		writeJSON(w, h.seriesEpisodeFiles(id))
		return
	}
	intents := map[int64]*fulfillment.Intent{}
	for _, v := range q["episodeFileIds"] {
		for _, part := range strings.Split(v, ",") {
			id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if err != nil {
				http.Error(w, "Invalid episodeFileIds", http.StatusBadRequest)
				return
			}
			if ef, ok := h.episodeFileByID(id, intents); ok {
				out = append(out, ef)
			}
		}
	}
	writeJSON(w, out)
}

func (h *Handler) episodeFileByID(id int64, intents map[int64]*fulfillment.Intent) (EpisodeFile, bool) {
	if h.services.Fulfillment == nil || id <= 0 {
		return EpisodeFile{}, false
	}
	f, err := h.services.Fulfillment.GetImportedMedia(id)
	if err != nil || f == nil {
		return EpisodeFile{}, false
	}
	return h.episodeFile(f, intents)
}

func (h *Handler) handleGetEpisodeFile(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid episode file ID", http.StatusBadRequest)
		return
	}
	ef, ok := h.episodeFileByID(id, map[int64]*fulfillment.Intent{})
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, ef)
}

func (h *Handler) handleDeleteEpisodeFile(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "Unsupported", http.StatusMethodNotAllowed)
}

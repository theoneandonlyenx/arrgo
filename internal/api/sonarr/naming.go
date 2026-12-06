package sonarr

import (
	"net/http"

	"github.com/theoneandonlyenx/arrgo/internal/naming"
)

// SetNaming supplies the stored naming config for GET /config/naming; without
// it the defaults are served.
func (h *Handler) SetNaming(get func() (naming.Config, error)) { h.naming = get }

func (h *Handler) handleNamingConfig(w http.ResponseWriter, r *http.Request) {
	cfg := naming.Default()
	if h.naming != nil {
		if c, err := h.naming(); err == nil {
			cfg = c
		}
	}
	writeJSON(w, map[string]any{
		"id":                       1,
		"renameEpisodes":           true,
		"replaceIllegalCharacters": true,
		"colonReplacementFormat":   "delete",
		"standardEpisodeFormat":    cfg.StandardEpisode,
		"dailyEpisodeFormat":       cfg.DailyEpisode,
		"animeEpisodeFormat":       cfg.AnimeEpisode,
		"seriesFolderFormat":       cfg.SeriesFolder,
		"seasonFolderFormat":       cfg.SeasonFolder,
	})
}

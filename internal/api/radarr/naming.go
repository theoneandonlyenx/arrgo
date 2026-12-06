package radarr

import (
	"encoding/json"
	"net/http"

	"github.com/theoneandonlyenx/arrgo/internal/naming"
)

// handleNamingConfig serves GET /config/naming from the stored naming config,
// or the defaults when none is wired or it cannot be read.
func (h *Handler) handleNamingConfig(w http.ResponseWriter, r *http.Request) {
	cfg := naming.Default()
	if h.config != nil && h.config.LiveNaming != nil {
		if c, err := h.config.LiveNaming(); err == nil {
			cfg = c
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":                       1,
		"renameMovies":             true,
		"replaceIllegalCharacters": true,
		"colonReplacementFormat":   "delete",
		"standardMovieFormat":      cfg.MovieFile,
		"movieFolderFormat":        cfg.MovieFolder,
	})
}

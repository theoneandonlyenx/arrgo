package sonarr

import (
	"net/http"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
)

func (h *Handler) handleHealth(w http.ResponseWriter, r *http.Request) {
	checks := []arrcommon.HealthCheck{}
	if h.services.Health != nil {
		if got := h.services.Health(r.Context()); got != nil {
			checks = got
		}
	}
	arrcommon.WriteJSON(w, http.StatusOK, checks)
}

func (h *Handler) handleDiskSpace(w http.ResponseWriter, r *http.Request) {
	var paths []arrcommon.LabeledPath
	if h.cfg != nil {
		media := h.cfg.MediaPaths()
		paths = []arrcommon.LabeledPath{{Path: media.ShowsPath, Label: "Shows"}, {Path: media.MoviesPath, Label: "Movies"}}
	}
	arrcommon.WriteJSON(w, http.StatusOK, arrcommon.DiskSpace(paths))
}

func (h *Handler) handleConfigHost(w http.ResponseWriter, r *http.Request) {
	var info arrcommon.HostInfo
	if h.services.Host != nil {
		info = h.services.Host()
	}
	arrcommon.WriteJSON(w, http.StatusOK, arrcommon.HostConfig(info))
}

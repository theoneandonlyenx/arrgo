package radarr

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
	paths := []arrcommon.LabeledPath{{Path: h.moviesPath(), Label: "Movies"}}
	if h.services.Host != nil {
		paths = append(paths, arrcommon.LabeledPath{Path: h.services.Host().ShowsPath, Label: "Shows"})
	}
	arrcommon.WriteJSON(w, http.StatusOK, arrcommon.DiskSpace(paths))
}

func (h *Handler) handleConfigHost(w http.ResponseWriter, r *http.Request) {
	var info arrcommon.HostInfo
	if h.services.Host != nil {
		info = h.services.Host()
	}
	if info.APIKey == "" {
		info.APIKey = h.config.APIKey
		if h.config.LiveAPIKey != nil {
			info.APIKey = h.config.LiveAPIKey()
		}
	}
	arrcommon.WriteJSON(w, http.StatusOK, arrcommon.HostConfig(info))
}

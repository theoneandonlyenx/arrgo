package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

type pathMappingsBody struct {
	Mappings []downloader.PathMapping `json:"mappings"`
}

func (h *Handler) handleListPathMappings(w http.ResponseWriter, _ *http.Request) {
	if h.qbittorrent == nil {
		http.Error(w, "download client connection is unavailable", http.StatusServiceUnavailable)
		return
	}
	list, err := h.qbittorrent.ListRemotePathMappings()
	if err != nil {
		http.Error(w, "path mappings unavailable", http.StatusInternalServerError)
		return
	}
	renderJSON(w, pathMappingsBody{Mappings: list})
}

func (h *Handler) handleReplacePathMappings(w http.ResponseWriter, r *http.Request) {
	if h.qbittorrent == nil {
		http.Error(w, "download client connection is unavailable", http.StatusServiceUnavailable)
		return
	}
	var body pathMappingsBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid path mappings", http.StatusBadRequest)
		return
	}
	if _, err := downloader.NormalizePathMappings(body.Mappings); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	saved, err := h.qbittorrent.ReplaceRemotePathMappings(body.Mappings)
	if err != nil {
		http.Error(w, "path mappings update failed", http.StatusInternalServerError)
		return
	}
	if !h.applyLiveDownloader(w) {
		return
	}
	renderJSON(w, pathMappingsBody{Mappings: saved})
}

type pathCheckResponse struct {
	State      string                  `json:"state"`
	RemotePath string                  `json:"remotePath"`
	LocalPath  string                  `json:"localPath"`
	Message    string                  `json:"message"`
	Suggestion *downloader.PathMapping `json:"suggestion,omitempty"`
}

// handlePathCheck asks the live client for its default download folder and
// checks ArrGo can see that folder after path mappings.
func (h *Handler) handlePathCheck(w http.ResponseWriter, r *http.Request) {
	live, ok := h.downloader.(*downloader.Switchable)
	if !ok || !live.Configured() {
		renderJSON(w, pathCheckResponse{State: "not_configured", Message: "No download client is connected"})
		return
	}
	remote, local, err := live.SavePaths(r.Context())
	var derr *downloader.Error
	if errors.As(err, &derr) && derr.Kind == downloader.ErrKindRejected {
		renderJSON(w, pathCheckResponse{State: "unsupported", Message: live.Name() + " cannot report its download folder"})
		return
	}
	if err != nil {
		renderJSON(w, pathCheckResponse{State: "unreachable", Message: live.Name() + " could not be reached: " + err.Error()})
		return
	}
	stat := h.statPath
	if stat == nil {
		stat = func(p string) error { _, err := os.Stat(p); return err }
	}
	if stat(local) == nil {
		renderJSON(w, pathCheckResponse{State: "ok", RemotePath: remote, LocalPath: local, Message: "ArrGo can see the client's download folder"})
		return
	}
	resp := pathCheckResponse{State: "not_visible", RemotePath: remote, LocalPath: local,
		Message: "ArrGo cannot see " + local + "; add a remote path mapping"}
	host := ""
	if h.qbittorrent != nil {
		if cfg, err := h.qbittorrent.QbittorrentConnectionRuntimeConfig(); err == nil {
			host = downloader.MappingHost(cfg.Host)
		}
	}
	resp.Suggestion = suggestMapping(host, remote, h.candidateBases(), stat)
	renderJSON(w, resp)
}

func (h *Handler) candidateBases() []string {
	bases := []string{"/", "/data", "/downloads", "/mnt", "/media"}
	if h.config != nil {
		m := h.config.MediaPaths()
		for _, p := range []string{m.MoviesPath, m.ShowsPath} {
			if p != "" {
				bases = append(bases, filepath.Dir(p))
			}
		}
	}
	return bases
}

// suggestMapping drops leading components of the remote folder and looks for
// the remainder under each base. With no match it still suggests the remote
// side so the operator only has to fill in the local folder.
func suggestMapping(host, remote string, bases []string, stat func(string) error) *downloader.PathMapping {
	win := len(remote) >= 3 && remote[1] == ':'
	drive, body := "", remote
	if win {
		drive, body = remote[:2], remote[2:]
	}
	comps := strings.FieldsFunc(body, func(r rune) bool { return r == '/' || r == '\\' })
	prefix := func(n int) string {
		if win {
			if n == 0 {
				return drive + `\`
			}
			return drive + `\` + strings.Join(comps[:n], `\`)
		}
		return "/" + strings.Join(comps[:n], "/")
	}
	for i := 0; i < len(comps); i++ {
		rest := path.Join(comps[i:]...)
		for _, base := range bases {
			if stat(filepath.Join(base, filepath.FromSlash(rest))) == nil {
				return &downloader.PathMapping{Host: host, RemotePath: prefix(i), LocalPath: base}
			}
		}
	}
	return &downloader.PathMapping{Host: host, RemotePath: remote}
}

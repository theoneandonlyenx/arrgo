package radarr

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/rootfolders"
)

type RootFolder struct {
	ID            int    `json:"id"`
	Path          string `json:"path"`
	FreeSpace     int64  `json:"freeSpace"`
	TotalSpace    int64  `json:"totalSpace"`
	Accessible    bool   `json:"accessible"`
	UnmappedItems []any  `json:"unmappedFolders"`
}

func (h *Handler) rootFolders(r *http.Request) ([]RootFolder, error) {
	if h.config.RootFolders == nil {
		path := filepath.Clean(h.moviesPath())
		_, err := os.Stat(path)
		accessible := err == nil
		free, total := int64(0), int64(0)
		if accessible {
			free, total = getDiskSpace(path)
		}
		return []RootFolder{{ID: 1, Path: path, FreeSpace: free, TotalSpace: total, Accessible: accessible, UnmappedItems: []any{}}}, nil
	}
	roots, err := h.config.RootFolders.List(r.Context(), rootfolders.Movie)
	if err != nil {
		return nil, err
	}
	folders := make([]RootFolder, 0, len(roots))
	for _, root := range roots {
		folders = append(folders, RootFolder{ID: int(root.ID), Path: root.Path, FreeSpace: root.FreeSpace, TotalSpace: root.TotalSpace, Accessible: root.Accessible, UnmappedItems: []any{}})
	}
	return folders, nil
}

func (h *Handler) handleRootFolders(w http.ResponseWriter, r *http.Request) {
	folders, err := h.rootFolders(r)
	if err != nil {
		http.Error(w, "root folders unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(folders)
}

func (h *Handler) handleGetRootFolder(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid root folder id", http.StatusBadRequest)
		return
	}
	folders, err := h.rootFolders(r)
	if err != nil {
		http.Error(w, "root folders unavailable", http.StatusInternalServerError)
		return
	}
	for _, folder := range folders {
		if folder.ID == id {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(folder)
			return
		}
	}
	http.Error(w, "root folder not found", http.StatusNotFound)
}

func getDiskSpace(path string) (free, total int64) {
	if path == "" {
		return 0, 0
	}

	if _, err := os.Stat(path); os.IsNotExist(err) {
		path = filepath.Dir(path)
	}

	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, 0
	}

	free = int64(stat.Bavail) * int64(stat.Bsize)
	total = int64(stat.Blocks) * int64(stat.Bsize)
	return free, total
}

func (h *Handler) handleSystemStatus(w http.ResponseWriter, r *http.Request) {
	arrcommon.WriteJSON(w, http.StatusOK, arrcommon.Status("Radarr", arrcommon.RadarrVersion))
}

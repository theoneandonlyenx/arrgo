package arrcommon

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// Cutoff reports which items still miss their quality profile's cutoff. It is owned by the
// quality-upgrade logic; a nil Services.Cutoff means none are known and /wanted/cutoff is empty.
type Cutoff interface {
	CutoffUnmetMovieIDs(context.Context) ([]int, error)
	CutoffUnmetEpisodeIDs(context.Context) ([]int, error)
}

// HostInfo is what /config/host and /diskspace need from the running server.
type HostInfo struct {
	BindAddress string
	Port        int
	APIKey      string
	ShowsPath   string
}

// HistoryRecord is a /history item. MovieID is set for Radarr, SeriesID and EpisodeID for Sonarr.
type HistoryRecord struct {
	ID                  int            `json:"id"`
	MovieID             int            `json:"movieId,omitempty"`
	SeriesID            int            `json:"seriesId,omitempty"`
	EpisodeID           int            `json:"episodeId,omitempty"`
	SourceTitle         string         `json:"sourceTitle"`
	Quality             map[string]any `json:"quality"`
	CustomFormats       []any          `json:"customFormats"`
	CustomFormatScore   int            `json:"customFormatScore"`
	QualityCutoffNotMet bool           `json:"qualityCutoffNotMet"`
	Languages           []any          `json:"languages"`
	Date                time.Time      `json:"date"`
	DownloadID          string         `json:"downloadId"`
	EventType           string         `json:"eventType"`
	Data                map[string]any `json:"data"`
}

// NewHistoryRecord fills the fields every record shares.
func NewHistoryRecord(id int, title, hash, eventType string, date time.Time) HistoryRecord {
	return HistoryRecord{
		ID: id, SourceTitle: title, DownloadID: hash, EventType: eventType, Date: date,
		Quality: map[string]any{
			"quality":  map[string]any{"id": 0, "name": "Unknown", "source": "unknown", "resolution": 0},
			"revision": map[string]any{"version": 1, "real": 0, "isRepack": false},
		},
		CustomFormats: []any{}, Languages: []any{}, Data: map[string]any{},
	}
}

// EventTypeFilter parses the eventType query value, which Radarr and Sonarr accept as the enum
// name or its number. removedName/removedID are the app's file-deleted event. Absent means all.
func EventTypeFilter(r *http.Request, removedName string, removedID int) func(name string) bool {
	raw := strings.TrimSpace(r.URL.Query().Get("eventType"))
	if raw == "" {
		return func(string) bool { return true }
	}
	names := map[int]string{1: "grabbed", 3: "downloadFolderImported", 4: "downloadFailed", removedID: removedName}
	if n, err := strconv.Atoi(raw); err == nil {
		raw = names[n]
	}
	return func(name string) bool { return strings.EqualFold(name, raw) }
}

// DiskSpaceEntry is a /diskspace item.
type DiskSpaceEntry struct {
	ID         int    `json:"id"`
	Path       string `json:"path"`
	Label      string `json:"label"`
	FreeSpace  int64  `json:"freeSpace"`
	TotalSpace int64  `json:"totalSpace"`
}

// LabeledPath names a directory whose filesystem /diskspace should report.
type LabeledPath struct{ Path, Label string }

// DiskSpace reports one entry per distinct filesystem behind paths. Paths that do not exist
// fall back to their nearest existing parent; unreadable ones are skipped.
func DiskSpace(paths []LabeledPath) []DiskSpaceEntry {
	out := []DiskSpaceEntry{}
	seen := map[uint64]bool{}
	for _, p := range paths {
		if p.Path == "" {
			continue
		}
		dir := filepath.Clean(p.Path)
		for {
			if _, err := os.Stat(dir); err == nil || filepath.Dir(dir) == dir {
				break
			}
			dir = filepath.Dir(dir)
		}
		var fs syscall.Statfs_t
		var st syscall.Stat_t
		if syscall.Statfs(dir, &fs) != nil || syscall.Stat(dir, &st) != nil || seen[uint64(st.Dev)] {
			continue
		}
		seen[uint64(st.Dev)] = true
		out = append(out, DiskSpaceEntry{
			ID: len(out) + 1, Path: filepath.Clean(p.Path), Label: p.Label,
			FreeSpace: int64(fs.Bavail) * int64(fs.Bsize), TotalSpace: int64(fs.Blocks) * int64(fs.Bsize),
		})
	}
	return out
}

// HostConfig is Radarr's and Sonarr's read-only /config/host resource.
func HostConfig(info HostInfo) map[string]any {
	bind := info.BindAddress
	if bind == "" || bind == "0.0.0.0" {
		bind = "*"
	}
	port := info.Port
	if port == 0 {
		port = 8090
	}
	return map[string]any{
		"id": 1, "bindAddress": bind, "port": port, "sslPort": 0, "enableSsl": false,
		"launchBrowser": false, "authenticationMethod": "external", "authenticationRequired": "enabled",
		"analyticsEnabled": false, "username": "", "password": "", "passwordConfirmation": "",
		"logLevel": "info", "consoleLogLevel": "", "branch": "main", "apiKey": info.APIKey,
		"sslCertPath": "", "sslCertPassword": "", "urlBase": "", "instanceName": "ArrGo",
		"applicationUrl": "", "updateAutomatically": false, "updateMechanism": "docker",
		"updateScriptPath": "", "proxyEnabled": false, "proxyType": "http", "proxyHostname": "",
		"proxyPort": 8080, "proxyUsername": "", "proxyPassword": "", "proxyBypassFilter": "",
		"proxyBypassLocalAddresses": true, "certificateValidation": "enabled", "backupFolder": "",
		"backupInterval": 7, "backupRetention": 28, "trustCgnatIpAddresses": false,
	}
}

// HistoryEventName maps a fulfillment history kind to the Radarr/Sonarr eventType name;
// removedName is the app's file-deleted event.
func HistoryEventName(kind, removedName string) string {
	switch kind {
	case fulfillment.HistoryGrabbed:
		return "grabbed"
	case fulfillment.HistoryImported:
		return "downloadFolderImported"
	case fulfillment.HistoryFailed:
		return "downloadFailed"
	}
	return removedName
}

// HistoryID is a stable record id from the source row, the event kind and the episode's
// position within the event (0 for movies).
func HistoryID(rowID int64, kind string, sub int) int {
	code := map[string]int{fulfillment.HistoryGrabbed: 1, fulfillment.HistoryImported: 2, fulfillment.HistoryFailed: 3, fulfillment.HistoryRemoved: 4}[kind]
	return (int(rowID)*10+code)*100 + min(sub, 99)
}

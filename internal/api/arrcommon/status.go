package arrcommon

import (
	"net/http"
	"os"
	"runtime"
	"time"
)

// Versions reported to clients. They must pass the version checks real clients run:
// Prowlarr needs at least Radarr 4.0.4 and Sonarr 3.0.5, Ruddarr and Recyclarr expect
// Radarr 5 and Sonarr 4.
const (
	RadarrVersion = "5.26.2.10099"
	SonarrVersion = "4.0.15.2941"
)

var startTime = time.Now().UTC()

// SystemStatus is the shared shape of Radarr's and Sonarr's /system/status.
type SystemStatus struct {
	AppName                string    `json:"appName"`
	InstanceName           string    `json:"instanceName"`
	Version                string    `json:"version"`
	BuildTime              time.Time `json:"buildTime"`
	IsDebug                bool      `json:"isDebug"`
	IsProduction           bool      `json:"isProduction"`
	IsAdmin                bool      `json:"isAdmin"`
	IsUserInteractive      bool      `json:"isUserInteractive"`
	StartupPath            string    `json:"startupPath"`
	AppData                string    `json:"appData"`
	OsName                 string    `json:"osName"`
	OsVersion              string    `json:"osVersion"`
	IsNetCore              bool      `json:"isNetCore"`
	IsMono                 bool      `json:"isMono"`
	IsLinux                bool      `json:"isLinux"`
	IsOsx                  bool      `json:"isOsx"`
	IsWindows              bool      `json:"isWindows"`
	IsDocker               bool      `json:"isDocker"`
	Mode                   string    `json:"mode"`
	Branch                 string    `json:"branch"`
	Authentication         string    `json:"authentication"`
	DatabaseType           string    `json:"databaseType"`
	URLBase                string    `json:"urlBase"`
	RuntimeVersion         string    `json:"runtimeVersion"`
	RuntimeName            string    `json:"runtimeName"`
	StartTime              time.Time `json:"startTime"`
	PackageUpdateMechanism string    `json:"packageUpdateMechanism"`
}

func Status(appName, version string) SystemStatus {
	_, docker := os.Stat("/.dockerenv")
	return SystemStatus{
		AppName:                appName,
		InstanceName:           "ArrGo",
		Version:                version,
		BuildTime:              startTime,
		IsProduction:           true,
		IsAdmin:                false,
		StartupPath:            "/app",
		AppData:                "/config",
		OsName:                 runtime.GOOS,
		IsNetCore:              true,
		IsLinux:                runtime.GOOS == "linux",
		IsOsx:                  runtime.GOOS == "darwin",
		IsWindows:              runtime.GOOS == "windows",
		IsDocker:               docker == nil,
		Mode:                   "console",
		Branch:                 "main",
		Authentication:         "external",
		DatabaseType:           "sqLite",
		RuntimeVersion:         runtime.Version(),
		RuntimeName:            "go",
		StartTime:              startTime,
		PackageUpdateMechanism: "docker",
	}
}

// VersionHeader sets X-Application-Version, which Prowlarr checks before syncing indexers.
func VersionHeader(version string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Application-Version", version)
			next.ServeHTTP(w, r)
		})
	}
}

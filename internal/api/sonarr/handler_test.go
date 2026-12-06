package sonarr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
)

func TestSystemStatus(t *testing.T) {
	h := &Handler{cfg: &config.Config{}}
	req := httptest.NewRequest(http.MethodGet, "/api/v3/system/status", nil)
	rr := httptest.NewRecorder()
	h.handleSystemStatus(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200", rr.Code)
	}
	var status arrcommon.SystemStatus
	if err := json.NewDecoder(rr.Body).Decode(&status); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if status.AppName != "Sonarr" || status.InstanceName != "ArrGo" || !strings.HasPrefix(status.Version, "4.") {
		t.Fatalf("status = %+v, want Sonarr 4.x named ArrGo", status)
	}
}

func TestQualityProfiles(t *testing.T) {
	h := &Handler{cfg: &config.Config{}}
	req := httptest.NewRequest(http.MethodGet, "/api/v3/qualityprofile", nil)
	rr := httptest.NewRecorder()
	h.handleQualityProfiles(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200", rr.Code)
	}
	var profiles []QualityProfile
	if err := json.NewDecoder(rr.Body).Decode(&profiles); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(profiles) != 1 {
		t.Fatalf("len=%d, want 1", len(profiles))
	}
}

func TestCommandRejectsMalformedAndUnsupportedRequests(t *testing.T) {
	h := &Handler{}
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "malformed", body: "{"},
		{name: "missing name", body: `{}`},
		{name: "unsupported", body: `{"name":"DeleteEverything"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/command", strings.NewReader(tc.body))
			rr := httptest.NewRecorder()
			h.handleCommand(rr, req)
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("status=%d, want 400", rr.Code)
			}
		})
	}
}

func TestLanguageProfiles(t *testing.T) {
	h := &Handler{cfg: &config.Config{}}
	for _, handler := range []func(http.ResponseWriter, *http.Request){h.handleLanguageProfiles, h.handleGetLanguageProfile} {
		req := httptest.NewRequest(http.MethodGet, "/api/v3/languageprofile", nil)
		rr := httptest.NewRecorder()
		handler(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("status=%d, want 200", rr.Code)
		}
		if !strings.Contains(rr.Body.String(), `"name":"English"`) {
			t.Fatalf("profile=%s, want English", rr.Body.String())
		}
	}
}

func TestRootFoldersUsesShowsPath(t *testing.T) {
	cfg := &config.Config{}
	cfg.Media.ShowsPath = "/data/shows"
	h := &Handler{cfg: cfg}
	req := httptest.NewRequest(http.MethodGet, "/api/v3/rootfolder", nil)
	rr := httptest.NewRecorder()
	h.handleRootFolders(rr, req)
	var folders []RootFolder
	if err := json.NewDecoder(rr.Body).Decode(&folders); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(folders) != 1 || folders[0].Path != "/data/shows" {
		t.Fatalf("root folder path=%+v, want /data/shows", folders)
	}
}

func TestTags(t *testing.T) {
	h := &Handler{cfg: &config.Config{}}
	req := httptest.NewRequest(http.MethodGet, "/api/v3/tag", nil)
	rr := httptest.NewRecorder()
	h.handleTags(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200", rr.Code)
	}
}

func TestMonitoringModeFromSonarr(t *testing.T) {
	cases := []struct {
		monitor string
		want    string
	}{
		{"all", "all"},
		{"future", "future"},
		{"missing", "missing"},
		{"none", "seasons"},
		{"pilot", "all"},
		{"recent", "future"},
	}
	for _, c := range cases {
		got := monitoringModeFromSonarr(c.monitor, nil)
		if string(got) != c.want {
			t.Errorf("monitor=%q: got %q, want %q", c.monitor, got, c.want)
		}
	}
	if got := monitoringModeFromSonarr("all", []SonarrSeason{{SeasonNumber: 1, Monitored: true}}); got != shows.MonitoringModeAll {
		t.Fatalf("explicit all monitor must remain all, got %q", got)
	}
}

func TestSlugify(t *testing.T) {
	if got := slugify("Breaking Bad"); got != "breaking-bad" {
		t.Fatalf("got %q, want breaking-bad", got)
	}
	if got := slugify("  Mr. Robot  "); got != "mr--robot" {
		t.Fatalf("got %q, want mr--robot", got)
	}
}

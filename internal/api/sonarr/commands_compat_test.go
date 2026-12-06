package sonarr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
)

func TestCommandNamesAreCaseInsensitiveAndCanonical(t *testing.T) {
	f := newSonarrFixture(t)
	rr := f.do(http.MethodPost, "/command", `{"name":"seriesSEARCH","seriesId":`+strconv.Itoa(f.show.ID)+`}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
	}
	var cmd map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &cmd); err != nil {
		t.Fatal(err)
	}
	id, _ := cmd["id"].(float64)
	if cmd["name"] != "SeriesSearch" || cmd["commandName"] != "SeriesSearch" || cmd["status"] != "completed" || cmd["trigger"] != "manual" || id < 1 || id > 1<<31-1 {
		t.Fatalf("command=%v", cmd)
	}
	for _, key := range []string{"message", "body", "priority", "result", "queued", "started", "ended", "stateChangeTime", "sendUpdatesToClient", "updateScheduledTask"} {
		if _, ok := cmd[key]; !ok {
			t.Fatalf("command lacks %q", key)
		}
	}
}

func TestCommandValidation(t *testing.T) {
	f := newSonarrFixture(t)
	series := strconv.Itoa(f.show.ID)
	episode := strconv.Itoa(f.episodes[1].ID)
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"series search", `{"name":"SeriesSearch","seriesId":` + series + `}`, http.StatusCreated},
		{"series search without id", `{"name":"SeriesSearch"}`, http.StatusBadRequest},
		{"series search unknown", `{"name":"SeriesSearch","seriesId":999}`, http.StatusNotFound},
		{"season search", `{"name":"SeasonSearch","seriesId":` + series + `,"seasonNumber":2}`, http.StatusCreated},
		{"season search specials", `{"name":"SeasonSearch","seriesId":` + series + `,"seasonNumber":0}`, http.StatusNotFound},
		{"season search without season", `{"name":"SeasonSearch","seriesId":` + series + `}`, http.StatusBadRequest},
		{"season search unknown season", `{"name":"SeasonSearch","seriesId":` + series + `,"seasonNumber":9}`, http.StatusNotFound},
		{"episode search", `{"name":"EpisodeSearch","episodeIds":[` + episode + `]}`, http.StatusCreated},
		{"episode search without ids", `{"name":"EpisodeSearch"}`, http.StatusBadRequest},
		{"episode search unknown", `{"name":"EpisodeSearch","episodeIds":[` + episode + `,99999]}`, http.StatusNotFound},
		{"missing episode search", `{"name":"MissingEpisodeSearch"}`, http.StatusCreated},
		{"missing episode search for series", `{"name":"MissingEpisodeSearch","seriesId":` + series + `}`, http.StatusCreated},
		{"refresh series", `{"name":"RefreshSeries"}`, http.StatusCreated},
		{"rescan unknown series", `{"name":"RescanSeries","seriesId":999}`, http.StatusNotFound},
		{"rss sync", `{"name":"rssSync"}`, http.StatusCreated},
		{"refresh downloads", `{"name":"RefreshMonitoredDownloads"}`, http.StatusCreated},
		{"unknown command", `{"name":"DeleteEverything"}`, http.StatusBadRequest},
		{"wrong id type", `{"name":"EpisodeSearch","episodeIds":"1"}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if rr := f.do(http.MethodPost, "/command", tc.body); rr.Code != tc.want {
				t.Fatalf("status=%d, want %d (%s)", rr.Code, tc.want, rr.Body)
			}
		})
	}
}

func TestSearchCommandsNeedShowService(t *testing.T) {
	h := &Handler{}
	for body, want := range map[string]int{
		`{"name":"SeriesSearch","seriesId":1}`: http.StatusServiceUnavailable,
		`{"name":"RefreshSeries"}`:             http.StatusServiceUnavailable,
		`{"name":"RssSync"}`:                   http.StatusCreated,
	} {
		rr := httptest.NewRecorder()
		h.handleCommand(rr, httptest.NewRequest(http.MethodPost, "/command", strings.NewReader(body)))
		if rr.Code != want {
			t.Fatalf("%s status=%d, want %d", body, rr.Code, want)
		}
	}
}

func TestCommandIDsFitInt32AndAreUnique(t *testing.T) {
	f := newSonarrFixture(t)
	seen := map[int]bool{}
	for range 5 {
		var cmd arrcommon.CommandResource
		_ = json.Unmarshal(f.do(http.MethodPost, "/command", `{"name":"RssSync"}`).Body.Bytes(), &cmd)
		if cmd.ID < 1 || cmd.ID > 1<<31-1 || seen[cmd.ID] {
			t.Fatalf("bad or duplicate id %d", cmd.ID)
		}
		seen[cmd.ID] = true
	}
}

func TestCommandListAndPoll(t *testing.T) {
	f := newSonarrFixture(t)
	if rr := f.do(http.MethodGet, "/command", ""); rr.Code != http.StatusOK || strings.TrimSpace(rr.Body.String()) != "[]" {
		t.Fatalf("list=%d %q", rr.Code, rr.Body)
	}
	var cmd arrcommon.CommandResource
	rr := f.do(http.MethodGet, "/command/7", "")
	if err := json.Unmarshal(rr.Body.Bytes(), &cmd); err != nil || rr.Code != http.StatusOK || cmd.ID != 7 || cmd.Status != "completed" {
		t.Fatalf("poll=%d %s", rr.Code, rr.Body)
	}
	for _, bad := range []string{"0", "-1", "abc", "2147483648"} {
		if rr := f.do(http.MethodGet, "/command/"+bad, ""); rr.Code != http.StatusBadRequest {
			t.Fatalf("/command/%s status=%d, want 400", bad, rr.Code)
		}
	}
}

package notifications

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var arrNow = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func arrMoviePayload() *NotificationPayload {
	return &NotificationPayload{
		MovieID: 7, MovieTitle: "Heat", MovieYear: 1995, MoviePath: "/movies/Heat (1995)",
		TmdbID: 949, ImdbID: "tt0113277", PosterURL: "https://img.example/heat.jpg",
		Quality: "Bluray-2160p", Release: "Heat.1995.2160p.UHD.BluRay.x265-GRP",
		DownloadClient: "qBittorrent", DownloadID: "ABC123",
		Files: []FileInfo{{ID: 12, Path: "/movies/Heat (1995)/Heat (1995) Bluray-2160p.mkv", SizeBytes: 48318382080}},
	}
}

func arrSeriesPayload(episodes int) *NotificationPayload {
	p := &NotificationPayload{
		SeriesID: 3, SeriesTitle: "Breaking Bad", SeriesYear: 2008, SeriesPath: "/tv/Breaking Bad",
		TvdbID: 81189, TmdbID: 1396, ImdbID: "tt0903747", PosterURL: "https://img.example/bb.jpg",
		Quality: "Bluray-1080p", Release: "Breaking.Bad.S01.1080p.BluRay.x264-GRP",
		DownloadClient: "qBittorrent", DownloadID: "DEF456", SeasonNumber: 1,
	}
	for i := 1; i <= episodes; i++ {
		p.Episodes = append(p.Episodes, EpisodeInfo{ID: 100 + i, SeasonNumber: 1, EpisodeNumber: i, Title: "Ep"})
		p.Files = append(p.Files, FileInfo{ID: int64(200 + i),
			Path: "/tv/Breaking Bad/Season 01/Breaking Bad - S01E0" + string(rune('0'+i)) + ".mkv", SizeBytes: 2 << 30})
	}
	return p
}

func arrBuild(t *testing.T, ev Event) map[string]any {
	t.Helper()
	body, err := arrPayload(ev, arrNow)
	if err != nil || body == nil {
		t.Fatalf("arrPayload(%s) = %v, %v", ev.Type, body, err)
	}
	raw, _ := json.Marshal(body)
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func arrFixture(t *testing.T, name string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "arr", name))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return out
}

func arrKind(v any) string {
	switch v.(type) {
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "bool"
	}
	return "null"
}

// arrUnknowable lists the fixture fields ArrGo cannot fill because it has no
// such data (metadata Radarr/Sonarr keep, media info, indexer details, health
// check ids). Omitting them is deliberate: nothing is made up. Paths use "[]"
// for array elements; a path also covers everything below it.
var arrUnknowable = map[string]bool{
	"movie.releaseDate": true, "movie.overview": true, "movie.originalLanguage": true,
	"movie.images[].url": true,
	"series.titleSlug":   true, "series.originalLanguage": true, "series.originalCountry": true,
	"series.images[].url": true,
	"episodes[].overview": true, "episodes[].airDate": true, "episodes[].airDateUtc": true,
	"movieFile.releaseGroup": true, "movieFile.mediaInfo": true, "movieFile.sourcePath": true,
	"episodeFile.releaseGroup": true, "episodeFile.mediaInfo": true, "episodeFile.sourcePath": true,
	"episodeFiles[].releaseGroup": true, "episodeFiles[].mediaInfo": true, "episodeFiles[].sourcePath": true,
	"deletedFiles":       true, // Radarr's upgrade Download lists replaced files; ArrGo reports them via MovieFileDelete
	"downloadClientType": true,
	"release.indexer":    true, "release.size": true,
	"sourcePath": true, "destinationPath": true,
	"customFormatInfo.customFormats":           true,
	"renamedMovieFiles[].previousRelativePath": true, "renamedMovieFiles[].previousPath": true,
	"renamedEpisodeFiles[].previousRelativePath": true, "renamedEpisodeFiles[].previousPath": true,
	"renamedMovieFiles[].releaseGroup": true, "renamedEpisodeFiles[].releaseGroup": true,
	"renamedMovieFiles[].mediaInfo": true, "renamedEpisodeFiles[].mediaInfo": true,
	"movieFile.recycleBinPath": true, "episodeFile.recycleBinPath": true,
	"type": true, "wikiUrl": true, // health check id and its docs link
	"previousVersion": true, "newVersion": true, "version": true,
	"movie.collection":                  true,
	"downloadStatusMessages[].messages": true,
	"release.releaseGroup":              true,
	// dateAdded is only known for a file imported just now.
	"renamedMovieFiles[].dateAdded": true, "renamedEpisodeFiles[].dateAdded": true,
	"movieFile.dateAdded": true, "episodeFile.dateAdded": true,
}

func arrCovered(path string) bool {
	for p := path; p != ""; {
		if arrUnknowable[p] {
			return true
		}
		i := strings.LastIndexAny(p, ".")
		if i < 0 {
			break
		}
		p = p[:i]
	}
	return false
}

// arrCompare checks ours against want: every key ArrGo sends must exist in a
// fixture (known) at the same place with the same JSON type, and every
// fixture key must be sent unless arrUnknowable covers it.
func arrCompare(path string, ours, want any, known []any, problems *[]string) {
	if arrKind(ours) != arrKind(want) {
		*problems = append(*problems, path+": type "+arrKind(ours)+", want "+arrKind(want))
		return
	}
	switch o := ours.(type) {
	case map[string]any:
		w := want.(map[string]any)
		for k, v := range o {
			p := strings.TrimPrefix(path+"."+k, ".")
			var kn []any
			for _, kk := range known {
				if m, ok := kk.(map[string]any); ok {
					if c, ok := m[k]; ok {
						kn = append(kn, c)
					}
				}
			}
			if len(kn) == 0 {
				*problems = append(*problems, p+": sent but not in upstream payload")
				continue
			}
			if wv, ok := w[k]; ok {
				arrCompare(p, v, wv, kn, problems)
			}
		}
		for k := range w {
			p := strings.TrimPrefix(path+"."+k, ".")
			if _, ok := o[k]; !ok && !arrCovered(p) {
				*problems = append(*problems, p+": upstream field missing")
			}
		}
	case []any:
		w := want.([]any)
		if len(o) == 0 || len(w) == 0 {
			return
		}
		var kn []any
		for _, kk := range known {
			if a, ok := kk.([]any); ok && len(a) > 0 {
				kn = append(kn, a[0])
			}
		}
		arrCompare(path+"[]", o[0], w[0], kn, problems)
	}
}

func TestArrWebhook_MatchesUpstreamShapes(t *testing.T) {
	cases := []struct {
		name     string
		ev       Event
		fixtures []string // first is compared strictly, the rest only widen what may be sent
	}{
		{"radarr grab", Event{Type: EventTypeGrab, Payload: arrMoviePayload()}, []string{"radarr/grab.json"}},
		{"radarr import", Event{Type: EventTypeImport, Payload: arrMoviePayload()}, []string{"radarr/download.json"}},
		{"radarr upgrade", Event{Type: EventTypeUpgrade, Payload: arrMoviePayload()}, []string{"radarr/download.json"}},
		{"radarr rename", Event{Type: EventTypeRename, Payload: arrMoviePayload()}, []string{"radarr/rename.json"}},
		{"radarr added", Event{Type: EventTypeMovieAdded, Payload: arrMoviePayload()}, []string{"radarr/movieAdded.json"}},
		{"radarr delete", Event{Type: EventTypeMovieDelete, Payload: func() *NotificationPayload {
			p := arrMoviePayload()
			p.DeletedFiles = true
			return p
		}()}, []string{"radarr/movieDelete.json"}},
		{"radarr file delete", Event{Type: EventTypeMovieFileDeleteUpgrade, Payload: arrMoviePayload()}, []string{"radarr/movieFileDelete.json"}},
		{"radarr manual interaction", Event{Type: EventTypeManualInteraction, Payload: func() *NotificationPayload {
			p := arrMoviePayload()
			p.Reason = "stuck"
			return p
		}()}, []string{"radarr/manualInteractionRequired.json"}},
		{"health", Event{Type: EventTypeHealthIssue, Message: "x", Payload: &NotificationPayload{HealthLevel: "warning"}}, []string{"radarr/health.json"}},
		{"application update", Event{Type: EventTypeApplicationUpdate, Message: "x"}, []string{"radarr/applicationUpdate.json"}},
		{"test", Event{Type: EventTypeTest}, []string{"radarr/test.json"}},

		{"sonarr grab", Event{Type: EventTypeGrab, Payload: arrSeriesPayload(1)}, []string{"sonarr/grab.json"}},
		{"sonarr import", Event{Type: EventTypeImport, Payload: arrSeriesPayload(1)}, []string{"sonarr/download.json", "sonarr/downloadImportComplete.json"}},
		{"sonarr season pack", Event{Type: EventTypeImport, Payload: arrSeriesPayload(3)}, []string{"sonarr/downloadImportComplete.json", "sonarr/download.json"}},
		{"sonarr rename", Event{Type: EventTypeRename, Payload: arrSeriesPayload(1)}, []string{"sonarr/rename.json"}},
		{"sonarr added", Event{Type: EventTypeMovieAdded, Payload: arrSeriesPayload(0)}, []string{"sonarr/seriesAdd.json"}},
		{"sonarr delete", Event{Type: EventTypeMovieDelete, Payload: arrSeriesPayload(0)}, []string{"sonarr/seriesDelete.json"}},
		{"sonarr file delete", Event{Type: EventTypeMovieFileDeleteUpgrade, Payload: arrSeriesPayload(1)}, []string{"sonarr/episodeFileDelete.json"}},
		{"sonarr manual interaction", Event{Type: EventTypeManualInteraction, Payload: func() *NotificationPayload {
			p := arrSeriesPayload(1)
			p.Reason = "stuck"
			return p
		}()}, []string{"sonarr/manualInteractionRequired.json"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ours := arrBuild(t, tc.ev)
			var known []any
			for _, f := range tc.fixtures {
				known = append(known, arrFixture(t, f))
			}
			var problems []string
			arrCompare("", ours, known[0], known, &problems)
			if ours["eventType"] != known[0].(map[string]any)["eventType"] {
				problems = append(problems, "eventType differs")
			}
			if len(problems) > 0 {
				t.Errorf("payload differs from upstream:\n  %s", strings.Join(problems, "\n  "))
			}
		})
	}
}

func arrGet(t *testing.T, v any, path ...any) any {
	t.Helper()
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				t.Fatalf("no object at %q", k)
			}
			v = m[k]
		case int:
			a, ok := v.([]any)
			if !ok || k >= len(a) {
				t.Fatalf("no element %d", k)
			}
			v = a[k]
		}
	}
	return v
}

func TestArrWebhook_Values(t *testing.T) {
	t.Run("movie ids and upgrade flag", func(t *testing.T) {
		for _, tc := range []struct {
			typ     EventType
			upgrade bool
		}{{EventTypeImport, false}, {EventTypeUpgrade, true}} {
			b := arrBuild(t, Event{Type: tc.typ, Payload: arrMoviePayload()})
			if b["eventType"] != "Download" || b["isUpgrade"] != tc.upgrade {
				t.Errorf("%s: eventType=%v isUpgrade=%v", tc.typ, b["eventType"], b["isUpgrade"])
			}
			if id := arrGet(t, b, "movieFile", "id"); id != float64(12) {
				t.Errorf("movieFile.id = %v, want 12", id)
			}
			if id := arrGet(t, b, "movie", "id"); id != float64(7) {
				t.Errorf("movie.id = %v, want 7", id)
			}
		}
	})
	t.Run("season pack is one event", func(t *testing.T) {
		b := arrBuild(t, Event{Type: EventTypeImport, Payload: arrSeriesPayload(3)})
		eps, files := b["episodes"].([]any), b["episodeFiles"].([]any)
		if len(eps) != 3 || len(files) != 3 || b["fileCount"] != float64(3) {
			t.Fatalf("episodes=%d episodeFiles=%d fileCount=%v", len(eps), len(files), b["fileCount"])
		}
		for i := range 3 {
			if arrGet(t, eps, i, "id") != float64(101+i) || arrGet(t, files, i, "id") != float64(201+i) {
				t.Errorf("ids at %d: episode %v file %v", i, arrGet(t, eps, i, "id"), arrGet(t, files, i, "id"))
			}
		}
		if arrGet(t, b, "series", "id") != float64(3) || arrGet(t, b, "episodeFile", "id") != float64(201) {
			t.Errorf("series.id / episodeFile.id wrong: %v", b)
		}
	})
	t.Run("delete reason and deletedFiles", func(t *testing.T) {
		b := arrBuild(t, Event{Type: EventTypeMovieFileDeleteUpgrade, Payload: arrMoviePayload()})
		if b["eventType"] != "MovieFileDelete" || b["deleteReason"] != "upgrade" {
			t.Errorf("got %v / %v", b["eventType"], b["deleteReason"])
		}
		b = arrBuild(t, Event{Type: EventTypeMovieFileDelete, Payload: arrSeriesPayload(1)})
		if b["eventType"] != "EpisodeFileDelete" || b["deleteReason"] != "manual" || arrGet(t, b, "episodeFile", "id") != float64(201) {
			t.Errorf("got %v", b)
		}
		p := arrMoviePayload()
		p.DeletedFiles = true
		b = arrBuild(t, Event{Type: EventTypeMovieDelete, Payload: p})
		if b["deletedFiles"] != true {
			t.Errorf("deletedFiles = %v", b["deletedFiles"])
		}
		p = arrSeriesPayload(0)
		b = arrBuild(t, Event{Type: EventTypeSeriesDelete, Payload: p})
		if b["eventType"] != "SeriesDelete" || b["deletedFiles"] != false {
			t.Errorf("got %v / %v", b["eventType"], b["deletedFiles"])
		}
	})
	t.Run("download failure sends nothing", func(t *testing.T) {
		body, err := arrPayload(Event{Type: EventTypeDownloadFailure, Payload: arrMoviePayload()}, arrNow)
		if body != nil || err != nil {
			t.Errorf("got %v, %v", body, err)
		}
	})
}

type arrRequest struct {
	method, auth, ctype string
	body                map[string]any
}

func arrServer(t *testing.T, status int) (*httptest.Server, *[]arrRequest) {
	t.Helper()
	var got []arrRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		got = append(got, arrRequest{r.Method, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), body})
		w.WriteHeader(status)
		_, _ = w.Write([]byte("nope"))
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func arrChannel(t *testing.T, cfg ArrWebhookConfig) *Notification {
	t.Helper()
	raw, _ := json.Marshal(cfg)
	return &Notification{Implementation: "ArrWebhook", Config: raw}
}

func TestArrWebhook_Delivery(t *testing.T) {
	srv, got := arrServer(t, http.StatusOK)
	n := arrChannel(t, ArrWebhookConfig{URL: srv.URL, Method: "put", Username: "bazarr", Password: "s3cret"})
	p := &ArrWebhookProvider{}

	if err := p.Send(context.Background(), n, Event{Type: EventTypeTest}); err != nil {
		t.Fatal(err)
	}
	if err := p.Send(context.Background(), n, Event{Type: EventTypeImport, Payload: arrMoviePayload()}); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 2 {
		t.Fatalf("got %d requests", len(*got))
	}
	r := (*got)[0]
	if r.method != http.MethodPut || r.ctype != "application/json" || r.body["eventType"] != "Test" {
		t.Errorf("test request = %+v", r)
	}
	req, _ := http.NewRequest("GET", srv.URL, nil)
	req.SetBasicAuth("bazarr", "s3cret")
	if r.auth != req.Header.Get("Authorization") {
		t.Errorf("auth = %q", r.auth)
	}
	if (*got)[1].body["eventType"] != "Download" {
		t.Errorf("second body = %v", (*got)[1].body)
	}

	if err := p.Send(context.Background(), n, Event{Type: EventTypeDownloadFailure, Payload: arrMoviePayload()}); err != nil || len(*got) != 2 {
		t.Errorf("download failure must send nothing: err=%v requests=%d", err, len(*got))
	}
}

func TestArrWebhook_NoAuthDefaultsToPOST(t *testing.T) {
	srv, got := arrServer(t, http.StatusOK)
	if err := (&ArrWebhookProvider{}).Send(context.Background(), arrChannel(t, ArrWebhookConfig{URL: srv.URL}), Event{Type: EventTypeTest}); err != nil {
		t.Fatal(err)
	}
	if r := (*got)[0]; r.method != http.MethodPost || r.auth != "" {
		t.Errorf("request = %+v", r)
	}
}

func TestArrWebhook_ErrorsLeakNothing(t *testing.T) {
	srv, _ := arrServer(t, http.StatusInternalServerError)
	n := arrChannel(t, ArrWebhookConfig{URL: srv.URL + "/hook?apikey=URLSECRET", Username: "bazarr", Password: "s3cret"})
	err := (&ArrWebhookProvider{}).Send(context.Background(), n, Event{Type: EventTypeTest})
	if err == nil {
		t.Fatal("expected an error for a 500")
	}
	for _, leak := range []string{"s3cret", "URLSECRET", "apikey", "/hook"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("error leaks %q: %v", leak, err)
		}
	}

	// Transport failure: the closed server's URL must not appear either.
	dead := httptest.NewServer(http.NotFoundHandler())
	url := dead.URL + "/hook?apikey=URLSECRET"
	dead.Close()
	err = (&ArrWebhookProvider{}).Send(context.Background(), arrChannel(t, ArrWebhookConfig{URL: url, Password: "s3cret"}), Event{Type: EventTypeTest})
	if err == nil {
		t.Fatal("expected a transport error")
	}
	for _, leak := range []string{"s3cret", "URLSECRET", "apikey", "/hook", dead.URL} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("transport error leaks %q: %v", leak, err)
		}
	}
}

func TestArrWebhook_NeverFabricates(t *testing.T) {
	srv, got := arrServer(t, http.StatusOK)
	n := arrChannel(t, ArrWebhookConfig{URL: srv.URL})
	for _, typ := range []EventType{EventTypeGrab, EventTypeImport, EventTypeUpgrade, EventTypeRename,
		EventTypeMovieAdded, EventTypeMovieDelete, EventTypeMovieFileDelete, EventTypeManualInteraction} {
		if err := (&ArrWebhookProvider{}).Send(context.Background(), n, Event{Type: typ}); err == nil {
			t.Errorf("%s with nil payload: want error", typ)
		}
	}
	if len(*got) != 0 {
		t.Errorf("sent %d requests for payload-less events", len(*got))
	}

	// An import without files must not invent a movieFile.
	p := arrMoviePayload()
	p.Files = nil
	b := arrBuild(t, Event{Type: EventTypeImport, Payload: p})
	if _, ok := b["movieFile"]; ok {
		t.Errorf("fabricated movieFile: %v", b["movieFile"])
	}
}

func TestArrWebhook_ValidatesConfig(t *testing.T) {
	p := &ArrWebhookProvider{}
	if err := p.Send(context.Background(), arrChannel(t, ArrWebhookConfig{}), Event{Type: EventTypeTest}); err == nil {
		t.Error("empty url: want error")
	}
	if err := p.Send(context.Background(), arrChannel(t, ArrWebhookConfig{URL: "http://x", Method: "GET"}), Event{Type: EventTypeTest}); err == nil {
		t.Error("GET: want error")
	}
}

func TestSeriesDeleteFollowsTheDeleteToggleAndRefreshesTheShowFolder(t *testing.T) {
	if !(&Notification{Enabled: true, OnMovieDelete: true}).Wants(Event{Type: EventTypeSeriesDelete}) || (&Notification{Enabled: true}).Wants(Event{Type: EventTypeSeriesDelete}) {
		t.Fatal("OnSeriesDelete should follow the shared on-delete toggle")
	}
	changes, ok := mediaChanges(Event{Type: EventTypeSeriesDelete, Payload: arrSeriesPayload(0)})
	if !ok || len(changes) != 1 || changes[0].UpdateType != "Deleted" {
		t.Fatalf("media server changes = %#v ok=%v, want the series folder marked deleted", changes, ok)
	}
}

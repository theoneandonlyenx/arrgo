package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// pathQBit is a minimal qBittorrent: a save path and one torrent whose
// reported folder is held in torrentPath.
type pathQBit struct {
	*httptest.Server
	savePath    string
	torrentPath string
}

func newPathQBit(t *testing.T) *pathQBit {
	t.Helper()
	q := &pathQBit{}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v2/app/preferences", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"save_path": q.savePath})
	})
	mux.HandleFunc("/api/v2/torrents/info", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{"hash": "aa", "name": "n", "save_path": q.torrentPath, "content_path": q.torrentPath + "/n", "state": "pausedUP"}})
	})
	q.Server = httptest.NewServer(mux)
	t.Cleanup(q.Close)
	return q
}

func (q *pathQBit) URL() string { return q.Server.URL }

type stubClient struct{ downloader.Client }

func (stubClient) Name() string { return "Stub" }

func pathHandler(t *testing.T, source *fakeQbittorrentSource, live *downloader.Switchable, stat func(string) error) http.Handler {
	t.Helper()
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, live)
	h.SetQbittorrentConnection(source)
	h.statPath = stat
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	return r
}

func do(r http.Handler, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(method, path, bytes.NewReader([]byte(body))))
	return rec
}

func TestPathCheckStatesAndSuggestion(t *testing.T) {
	qbt := newPathQBit(t)
	qbt.savePath = "/remote/downloads"
	source := &fakeQbittorrentSource{config: &fulfillment.QbittorrentConnectionRuntimeConfig{
		QbittorrentConnection: fulfillment.QbittorrentConnection{Host: qbt.URL(), Enabled: true}, APIKey: "key",
	}}
	live := downloader.NewSwitchable()
	check := func(stat func(string) error) pathCheckResponse {
		t.Helper()
		rec := do(pathHandler(t, source, live, stat), http.MethodGet, "/downloader/path-check", "")
		var out pathCheckResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	visible := func(allowed ...string) func(string) error {
		return func(p string) error {
			for _, a := range allowed {
				if p == a {
					return nil
				}
			}
			return errors.New("missing")
		}
	}

	if got := check(visible()); got.State != "not_configured" {
		t.Fatalf("disconnected state = %q", got.State)
	}
	if err := ConnectDownloader(source, live); err != nil || !live.Configured() {
		t.Fatalf("connect: %v", err)
	}
	if got := check(visible("/remote/downloads")); got.State != "ok" || got.RemotePath != "/remote/downloads" {
		t.Fatalf("ok = %#v", got)
	}
	got := check(visible("/data/downloads"))
	want := downloader.PathMapping{Host: downloader.MappingHost(qbt.URL()), RemotePath: "/remote", LocalPath: "/data"}
	if got.State != "not_visible" || got.Suggestion == nil || *got.Suggestion != want {
		t.Fatalf("not_visible = %#v suggestion=%#v", got, got.Suggestion)
	}
	got = check(visible())
	if got.State != "not_visible" || got.Suggestion == nil || got.Suggestion.LocalPath != "" || got.Suggestion.RemotePath != "/remote/downloads" {
		t.Fatalf("no match suggestion = %#v", got.Suggestion)
	}

	qbt.Close()
	if got := check(visible()); got.State != "unreachable" {
		t.Fatalf("unreachable = %#v", got)
	}
}

func TestPathCheckUnsupportedClient(t *testing.T) {
	live := downloader.NewSwitchable()
	live.Set(stubClient{}, "http://x", nil)
	rec := do(pathHandler(t, &fakeQbittorrentSource{}, live, nil), http.MethodGet, "/downloader/path-check", "")
	var out pathCheckResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.State != "unsupported" {
		t.Fatalf("state = %q", out.State)
	}
}

func TestPutPathMappingsValidatesAndReappliesLiveClient(t *testing.T) {
	qbt := newPathQBit(t)
	source := &fakeQbittorrentSource{config: &fulfillment.QbittorrentConnectionRuntimeConfig{
		QbittorrentConnection: fulfillment.QbittorrentConnection{Host: qbt.URL(), Enabled: true}, APIKey: "key",
	}}
	live := downloader.NewSwitchable()
	if err := ConnectDownloader(source, live); err != nil {
		t.Fatal(err)
	}
	r := pathHandler(t, source, live, nil)

	if rec := do(r, http.MethodPut, "/downloader/path-mappings", `{"mappings":[{"host":"h","remotePath":"rel","localPath":"/x"}]}`); rec.Code != http.StatusBadRequest || rec.Body.Len() == 0 {
		t.Fatalf("invalid mapping: %d %q", rec.Code, rec.Body.String())
	}
	host := downloader.MappingHost(qbt.URL())
	rec := do(r, http.MethodPut, "/downloader/path-mappings", `{"mappings":[{"host":"`+host+`","remotePath":"/remote/dl/","localPath":"/data/dl"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rec.Code, rec.Body.String())
	}
	var saved pathMappingsBody
	_ = json.Unmarshal(rec.Body.Bytes(), &saved)
	if len(saved.Mappings) != 1 || saved.Mappings[0].RemotePath != "/remote/dl" {
		t.Fatalf("saved = %#v", saved)
	}
	qbt.torrentPath = "/remote/dl/n"
	list, err := live.List(context.Background(), downloader.ListFilter{})
	if err != nil || len(list) != 1 || list[0].SavePath != "/data/dl/n" {
		t.Fatalf("live client not remapped: %#v %v", list, err)
	}
	if rec := do(r, http.MethodGet, "/downloader/path-mappings", ""); rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("/data/dl")) {
		t.Fatalf("get: %d %s", rec.Code, rec.Body.String())
	}
}

func TestConnectDownloaderPerType(t *testing.T) {
	cases := []struct {
		name      string
		typ, key  string
		connected bool
		wantErr   bool
	}{
		{"qbittorrent", "qbittorrent", "k", true, false},
		{"qbittorrent without secret", "qbittorrent", "", false, false},
		{"deluge without secret", "deluge", "", false, false},
		{"transmission without secret builds", "transmission", "", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &fulfillment.QbittorrentConnectionRuntimeConfig{APIKey: tc.key}
			cfg.ClientType, cfg.Host, cfg.Enabled = tc.typ, "http://client:8080", true
			live := downloader.NewSwitchable()
			err := ConnectDownloader(&fakeQbittorrentSource{config: cfg}, live)
			if (err != nil) != tc.wantErr || live.Configured() != tc.connected {
				t.Fatalf("err=%v configured=%v", err, live.Configured())
			}
		})
	}
}

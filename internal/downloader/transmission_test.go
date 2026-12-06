package downloader

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
)

// trServer answers every call with arguments from reply, recording requests.
func trServer(t *testing.T, reply func(method string, args map[string]any) map[string]any) (*httptest.Server, *[]string) {
	t.Helper()
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method    string         `json:"method"`
			Arguments map[string]any `json:"arguments"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		methods = append(methods, req.Method)
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "arguments": reply(req.Method, req.Arguments)})
	}))
	t.Cleanup(srv.Close)
	return srv, &methods
}

func TestTransmissionSessionIDRetriedOnceAndReused(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("X-Transmission-Session-Id") != "sid" {
			w.Header().Set("X-Transmission-Session-Id", "sid")
			w.WriteHeader(http.StatusConflict)
			return
		}
		_, _ = w.Write([]byte(`{"result":"success","arguments":{}}`))
	}))
	defer srv.Close()
	c, _ := NewTransmissionClient(srv.URL, "", "")
	for range 2 {
		if err := c.Probe(context.Background()); err != nil {
			t.Fatalf("probe: %v", err)
		}
	}
	if got := requests.Load(); got != 3 {
		t.Fatalf("requests = %d, want 3 (one 409, then the stored id is reused)", got)
	}

	requests.Store(0)
	always := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("X-Transmission-Session-Id", "rotating")
		w.WriteHeader(http.StatusConflict)
	}))
	defer always.Close()
	c, _ = NewTransmissionClient(always.URL, "", "")
	if err := c.Probe(context.Background()); KindOf(err) != ErrKindUnavailable {
		t.Fatalf("endless 409 = %v, want unavailable", err)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("requests = %d, want exactly one retry", got)
	}
}

func TestTransmissionStateMapping(t *testing.T) {
	cases := []struct {
		name     string
		in       trTorrent
		state    TorrentState
		raw      string
		complete bool
	}{
		{"stopped", trTorrent{Status: 0, PercentDone: 0.5, MetadataPercentComplete: 1}, StatePaused, "stopped", false},
		{"check wait", trTorrent{Status: 1, MetadataPercentComplete: 1}, StateChecking, "check-wait", false},
		{"checking", trTorrent{Status: 2, MetadataPercentComplete: 1}, StateChecking, "checking", false},
		{"queued", trTorrent{Status: 3, MetadataPercentComplete: 1}, StateQueued, "download-wait", false},
		{"downloading", trTorrent{Status: 4, MetadataPercentComplete: 1, RateDownload: 10, PeersSendingToUs: 1}, StateDownloading, "downloading", false},
		{"metadata", trTorrent{Status: 4, MetadataPercentComplete: 0.2, RateDownload: 10}, StateMetadata, "downloading", false},
		{"stalled", trTorrent{Status: 4, MetadataPercentComplete: 1}, StateStalled, "downloading", false},
		{"seed wait", trTorrent{Status: 5, PercentDone: 1, MetadataPercentComplete: 1}, StateSeeding, "seed-wait", true},
		{"seeding", trTorrent{Status: 6, PercentDone: 1, MetadataPercentComplete: 1}, StateSeeding, "seeding", true},
		{"tracker error keeps state", trTorrent{Status: 6, PercentDone: 1, Error: 2, ErrorString: "unregistered", MetadataPercentComplete: 1},
			StateSeeding, "seeding (tracker error: unregistered)", true},
		{"local error never complete", trTorrent{Status: 6, PercentDone: 1, Error: 3, ErrorString: "No data found", MetadataPercentComplete: 1},
			StateError, "local error: No data found", false},
		{"unknown status", trTorrent{Status: 9, MetadataPercentComplete: 1}, StateUnknown, "status 9", false},
	}
	for _, tc := range cases {
		got := normalizeTransmissionTorrent(tc.in)
		if got.State != tc.state || got.RawState != tc.raw || got.IsComplete() != tc.complete {
			t.Errorf("%s: state=%q raw=%q complete=%v, want %q %q %v", tc.name, got.State, got.RawState, got.IsComplete(), tc.state, tc.raw, tc.complete)
		}
	}
}

func TestTransmissionAddLabelsWithTorrentSet(t *testing.T) {
	var addArgs, setArgs map[string]any
	duplicate := false
	srv, methods := trServer(t, func(method string, args map[string]any) map[string]any {
		switch method {
		case "torrent-add":
			addArgs = args
			if duplicate {
				return map[string]any{"torrent-duplicate": map[string]any{"hashString": "abc"}}
			}
			return map[string]any{"torrent-added": map[string]any{"hashString": "abc"}}
		case "torrent-set":
			setArgs = args
		}
		return nil
	})
	c, _ := NewTransmissionClient(srv.URL, "", "")
	ctx := context.Background()
	opts := AddOptions{Tags: []string{"arrgo"}, Category: "movies"}
	if err := c.Add(ctx, "magnet:?xt=urn:btih:abc", opts); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, ok := addArgs["labels"]; ok {
		t.Errorf("torrent-add carried labels, which Transmission 3.x ignores: %v", addArgs)
	}
	if !slices.Equal(setArgs["ids"].([]any), []any{"abc"}) || !slices.Equal(setArgs["labels"].([]any), []any{"arrgo", "movies"}) {
		t.Fatalf("torrent-set args = %v", setArgs)
	}

	duplicate = true
	*methods = nil
	if err := c.Add(ctx, "magnet:?xt=urn:btih:abc", opts); KindOf(err) != ErrKindRejected {
		t.Fatalf("duplicate add = %v, want rejected", err)
	}
	if !slices.Equal(*methods, []string{"torrent-add"}) {
		t.Fatalf("duplicate add sent %v", *methods)
	}
}

func TestTransmissionAddSucceedsWhenLabellingFails(t *testing.T) {
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		methods = append(methods, req.Method)
		if req.Method == "torrent-set" {
			_, _ = w.Write([]byte(`{"result":"invalid argument"}`))
			return
		}
		_, _ = w.Write([]byte(`{"result":"success","arguments":{"torrent-added":{"hashString":"abc"}}}`))
	}))
	defer srv.Close()
	c, _ := NewTransmissionClient(srv.URL, "", "")
	if err := c.Add(context.Background(), "magnet:?xt=urn:btih:abc", AddOptions{Tags: []string{"arrgo"}}); err != nil {
		t.Fatalf("add after a failed torrent-set = %v, want nil", err)
	}
	if !slices.Equal(methods, []string{"torrent-add", "torrent-set"}) {
		t.Fatalf("sent %v", methods)
	}
}

// Transmission skips unknown ids and still answers success.
func TestTransmissionSingleHashSettersReportMissingTorrent(t *testing.T) {
	srv, methods := trServer(t, func(string, map[string]any) map[string]any {
		return map[string]any{"torrents": []any{}}
	})
	c, _ := NewTransmissionClient(srv.URL, "", "")
	ctx := context.Background()
	if err := c.SetQueuePriority(ctx, "abc", QueuePriorityTop); KindOf(err) != ErrKindNotFound {
		t.Errorf("queue priority on a missing torrent = %v", err)
	}
	if err := c.SetFilePriority(ctx, "abc", []int{0}, FilePrioritySkip); KindOf(err) != ErrKindNotFound {
		t.Errorf("file priority on a missing torrent = %v", err)
	}
	if !slices.Equal(*methods, []string{"torrent-get", "torrent-get"}) {
		t.Fatalf("sent %v", *methods)
	}
}

func TestTransmissionDefaultSavePath(t *testing.T) {
	srv, _ := trServer(t, func(string, map[string]any) map[string]any {
		return map[string]any{"download-dir": "/data/torrents"}
	})
	c, _ := NewTransmissionClient(srv.URL+"/", "", "")
	got, err := c.DefaultSavePath(context.Background())
	if err != nil || got != "/data/torrents" {
		t.Fatalf("DefaultSavePath = %q, %v", got, err)
	}
}

// Transmission applies a call without ids to every torrent, so blank hashes
// must never reach the server.
func TestTransmissionControlsRequireHashes(t *testing.T) {
	srv, methods := trServer(t, func(string, map[string]any) map[string]any { return nil })
	c, _ := NewTransmissionClient(srv.URL, "", "")
	ctx := context.Background()
	for name, err := range map[string]error{
		"pause":   c.Pause(ctx),
		"resume":  c.Resume(ctx, ""),
		"remove":  c.Remove(ctx, "", RemoveOptions{DeleteFiles: true}),
		"queue":   c.SetQueuePriority(ctx, "", QueuePriorityTop),
		"files":   c.SetFilePriority(ctx, " ", []int{0}, FilePrioritySkip),
		"inspect": func() error { _, err := c.Inspect(ctx, ""); return err }(),
		"list":    func() error { _, err := c.List(ctx, ListFilter{Hashes: []string{""}}); return err }(),
	} {
		if KindOf(err) != ErrKindRejected {
			t.Errorf("%s: %v, want rejected", name, err)
		}
	}
	if len(*methods) != 0 {
		t.Fatalf("sent %v to the server", *methods)
	}
}

func TestTransmissionRPCURL(t *testing.T) {
	for host, want := range map[string]string{
		"http://tr:9091":                   "http://tr:9091/transmission/rpc",
		"http://tr:9091/":                  "http://tr:9091/transmission/rpc",
		"http://tr:9091/transmission/rpc":  "http://tr:9091/transmission/rpc",
		"https://example.test/custom/rpc/": "https://example.test/custom/rpc",
		"http://tr:9091/transmission/web/": "http://tr:9091/transmission/rpc",
		"http://tr:9091/transmission/web":  "http://tr:9091/transmission/rpc",
		"http://tr:9091/transmission":      "http://tr:9091/transmission/rpc",
		"http://tr:9091/web/":              "http://tr:9091/transmission/rpc",
	} {
		c, err := NewTransmissionClient(host, "", "")
		if err != nil || c.rpcURL != want {
			t.Errorf("%s: %q, %v; want %q", host, c.rpcURL, err, want)
		}
	}
}

func TestTransmissionFilesAndTrackers(t *testing.T) {
	srv, _ := trServer(t, func(string, map[string]any) map[string]any {
		return map[string]any{"torrents": []map[string]any{{
			"files": []map[string]any{
				{"name": "Show/e1.mkv", "length": 100, "bytesCompleted": 100},
				{"name": "Show/e2.mkv", "length": 200, "bytesCompleted": 50},
			},
			"fileStats": []map[string]any{{"wanted": true, "priority": 1}, {"wanted": false, "priority": 0}},
			"trackerStats": []map[string]any{
				{"announce": "udp://a", "tier": 0, "announceState": 1, "hasAnnounced": true, "lastAnnounceSucceeded": true, "seederCount": 5},
				{"announce": "udp://b", "tier": 1, "announceState": 1, "hasAnnounced": true, "lastAnnounceResult": "unregistered torrent"},
				{"announce": "udp://c", "tier": 2, "announceState": 0},
			},
		}}}
	})
	c, _ := NewTransmissionClient(srv.URL, "", "")
	files, err := c.GetFiles(context.Background(), "abc")
	if err != nil {
		t.Fatalf("files: %v", err)
	}
	want := []FileInfo{
		{Index: 0, Name: "Show/e1.mkv", Size: 100, Progress: 1, Priority: FilePriorityHigh, IsSeed: true},
		{Index: 1, Name: "Show/e2.mkv", Size: 200, Progress: 0.25, Priority: FilePrioritySkip},
	}
	if !slices.Equal(files, want) {
		t.Fatalf("files = %+v", files)
	}
	trackers, err := c.Trackers(context.Background(), "abc")
	if err != nil {
		t.Fatalf("trackers: %v", err)
	}
	states := []TrackerState{trackers[0].State, trackers[1].State, trackers[2].State}
	if !slices.Equal(states, []TrackerState{TrackerWorking, TrackerNotWorking, TrackerNotContacted}) || trackers[1].Message != "unregistered torrent" {
		t.Fatalf("trackers = %+v", trackers)
	}
}

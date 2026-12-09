package downloader

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type authServer struct {
	t      *testing.T
	mu     sync.Mutex
	paths  map[string]http.HandlerFunc
	apiKey string
	logins atomic.Int32
}

func newAuthServer(t *testing.T) *authServer {
	return &authServer{t: t, paths: map[string]http.HandlerFunc{}, apiKey: "test-api-key"}
}

func (s *authServer) handle(path string, h http.HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paths[path] = h
}

func (s *authServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/v2/auth/login" {
		s.logins.Add(1)
		http.NotFound(w, r)
		return
	}
	if got, want := r.Header.Values("Authorization"), []string{"Bearer " + s.apiKey}; !reflect.DeepEqual(got, want) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	h := s.paths[r.URL.Path]
	s.mu.Unlock()
	if h == nil {
		http.NotFound(w, r)
		return
	}
	h(w, r)
}

func (s *authServer) start(t *testing.T) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	return ts
}

func mustClient(t *testing.T, url, apiKey string) *QBittorrentClient {
	t.Helper()
	c, err := NewQBittorrentClient(url, apiKey)
	if err != nil {
		t.Fatalf("NewQBittorrentClient: %v", err)
	}
	return c
}

func TestQBittorrentClient_ConstructionIsLazy(t *testing.T) {
	if _, err := NewQBittorrentClient("", "test-api-key"); err == nil {
		t.Error("empty host must be a configuration error")
	}
	if _, err := NewQBittorrentClient("http://qbit", " \t "); err == nil {
		t.Error("empty API key must be a configuration error")
	}
	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closed.Close()
	c, err := NewQBittorrentClient(closed.URL, "test-api-key")
	if err != nil {
		t.Fatalf("construction must not contact the server: %v", err)
	}
	if err := c.Probe(context.Background()); KindOf(err) != ErrKindUnavailable {
		t.Errorf("Probe against a dead server must be unavailable, got %v", err)
	}
}

func TestQBittorrentClient_Capabilities(t *testing.T) {
	s := newAuthServer(t)
	ts := s.start(t)
	c := mustClient(t, ts.URL, "test-api-key")
	got := c.Capabilities().All()
	want := []Capability{
		CapabilityAdd, CapabilityGetFiles, CapabilityInspect, CapabilityList,
		CapabilityPause, CapabilityReannounce, CapabilityRecheck, CapabilityRemove,
		CapabilityResume, CapabilitySetFilePriority, CapabilitySetQueuePriority,
		CapabilitySetTrackers, CapabilityTrackers,
	}
	if len(got) != len(want) {
		t.Fatalf("Capabilities() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Capabilities()[%d] = %s, want %s", i, got[i], want[i])
		}
	}
}

func TestQBittorrentClient_CapabilitiesAreCopies(t *testing.T) {
	s := newAuthServer(t)
	ts := s.start(t)
	c := mustClient(t, ts.URL, "test-api-key")

	caps := c.Capabilities()
	caps.Add(Capability("bogus"))
	if c.Capabilities().Has(Capability("bogus")) {
		t.Error("mutating a returned capability set leaked into the adapter")
	}
}

func TestQBittorrentClient_UsesV5StopStartFallbacks(t *testing.T) {
	s := newAuthServer(t)
	var stopped, started bool
	s.handle("/api/v2/torrents/stop", func(w http.ResponseWriter, r *http.Request) {
		stopped = true
		if r.Method != http.MethodPost {
			t.Errorf("stop method = %s, want POST", r.Method)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if got := r.Form.Get("hashes"); got != "a|b" {
			t.Errorf("stop hashes = %q, want a|b", got)
		}
	})
	s.handle("/api/v2/torrents/start", func(w http.ResponseWriter, r *http.Request) {
		started = true
		if r.Method != http.MethodPost {
			t.Errorf("start method = %s, want POST", r.Method)
		}
	})
	ts := s.start(t)
	c := mustClient(t, ts.URL, "test-api-key")
	if err := c.Pause(context.Background(), "a", "b"); err != nil {
		t.Fatalf("Pause fallback: %v", err)
	}
	if err := c.Resume(context.Background(), "a", "b"); err != nil {
		t.Fatalf("Resume fallback: %v", err)
	}
	if !stopped || !started {
		t.Fatalf("fallback calls stop=%t start=%t, want both", stopped, started)
	}
}

func TestQBittorrentClient_Probe(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		s := newAuthServer(t)
		s.handle("/api/v2/app/preferences", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{}`))
		})
		ts := s.start(t)
		if err := mustClient(t, ts.URL, "test-api-key").Probe(context.Background()); err != nil {
			t.Fatalf("Probe failed: %v", err)
		}
	})
	t.Run("invalid API key", func(t *testing.T) {
		s := newAuthServer(t)
		s.handle("/api/v2/app/preferences", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{}`))
		})
		ts := s.start(t)
		err := mustClient(t, ts.URL, "wrong-api-key").Probe(context.Background())
		if KindOf(err) != ErrKindUnauthorized {
			t.Errorf("Probe with invalid API key = %v, want unauthorized", err)
		}
	})
}

func TestQBittorrentClient_UsesAPIKeyWithoutLogin(t *testing.T) {
	var requests atomic.Int32
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if got, want := r.Header.Values("Authorization"), []string{"Bearer test-api-key"}; !reflect.DeepEqual(got, want) {
			t.Errorf("Authorization headers = %q, want %q", got, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	})
	ts := s.start(t)
	if _, err := mustClient(t, ts.URL, "test-api-key").List(context.Background(), ListFilter{}); err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("API requests = %d, want 1", got)
	}
	if got := s.logins.Load(); got != 0 {
		t.Errorf("login requests = %d, want 0", got)
	}
}

func TestQBittorrentClient_Add(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/add", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("Add must POST, got %s", r.Method)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("multipart parse: %v", err)
			return
		}
		if r.FormValue("urls") != "magnet:?xt=urn:btih:abc123&dn=Test" {
			t.Errorf("urls = %q", r.FormValue("urls"))
		}
		if r.FormValue("savepath") != "/downloads" {
			t.Errorf("savepath = %q", r.FormValue("savepath"))
		}
		if r.FormValue("category") != "movies" {
			t.Errorf("category = %q", r.FormValue("category"))
		}
		if r.FormValue("tags") != "arrgo,test" {
			t.Errorf("tags = %q", r.FormValue("tags"))
		}
		if r.FormValue("paused") != "true" {
			t.Errorf("paused = %q", r.FormValue("paused"))
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("Ok."))
	})
	ts := s.start(t)
	c := mustClient(t, ts.URL, "test-api-key")
	err := c.Add(context.Background(), "magnet:?xt=urn:btih:abc123&dn=Test", AddOptions{
		SavePath: "/downloads", Category: "movies", Tags: []string{"arrgo", "test"}, Paused: true,
	})
	if err != nil {
		t.Fatalf("Add failed: %v", err)
	}
}

func TestQBittorrentClient_AddDuplicate(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/add", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Torrent is already in the list.", http.StatusConflict)
	})
	ts := s.start(t)
	err := mustClient(t, ts.URL, "test-api-key").Add(context.Background(), "magnet:?xt=urn:btih:abc123", AddOptions{})
	if KindOf(err) != ErrKindRejected {
		t.Errorf("duplicate add = %v, want rejected", err)
	}
}

func TestQBittorrentClient_AddBadRequest(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/add", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid magnet", http.StatusBadRequest)
	})
	ts := s.start(t)
	err := mustClient(t, ts.URL, "test-api-key").Add(context.Background(), "not-a-magnet", AddOptions{})
	if KindOf(err) != ErrKindRejected {
		t.Errorf("bad-request add = %v, want rejected", err)
	}
}

func TestQBittorrentClient_AddAccepts2xx(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/add", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"success_count":1,"failure_count":0,"pending_count":0}`))
	})
	ts := s.start(t)
	if err := mustClient(t, ts.URL, "test-api-key").Add(context.Background(), "magnet:?xt=urn:btih:abc123", AddOptions{}); err != nil {
		t.Fatalf("202 add = %v, want nil", err)
	}
}

func TestQBittorrentClient_Forbidden(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Forbidden", http.StatusForbidden)
	})
	ts := s.start(t)
	_, err := mustClient(t, ts.URL, "test-api-key").List(context.Background(), ListFilter{})
	if KindOf(err) != ErrKindUnauthorized {
		t.Errorf("403 list = %v, want unauthorized", err)
	}
}

func TestQBittorrentClient_GetFilesNotFound(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/files", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	})
	ts := s.start(t)
	_, err := mustClient(t, ts.URL, "test-api-key").GetFiles(context.Background(), "nope")
	if KindOf(err) != ErrKindNotFound {
		t.Errorf("404 files = %v, want not_found", err)
	}
}

// A 404 is a misrouted request (wrong base URL, restarting proxy), not proof
// a torrent is gone: /torrents/info answers [] for an unknown hash.
func TestQBittorrentClient_404IsUnavailableUnlessInfoConfirmsAbsence(t *testing.T) {
	t.Run("info 404", func(t *testing.T) {
		s := newAuthServer(t)
		s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
		ts := s.start(t)
		c := mustClient(t, ts.URL, "test-api-key")
		if _, err := c.Inspect(context.Background(), "abc123"); KindOf(err) != ErrKindUnavailable {
			t.Errorf("inspect via 404 = %v, want unavailable", err)
		}
		if _, err := c.List(context.Background(), ListFilter{}); KindOf(err) != ErrKindUnavailable {
			t.Errorf("list via 404 = %v, want unavailable", err)
		}
		if _, err := c.GetFiles(context.Background(), "abc123"); KindOf(err) != ErrKindUnavailable {
			t.Errorf("files via 404 = %v, want unavailable", err)
		}
	})
	t.Run("files 404 for a listed torrent", func(t *testing.T) {
		s := newAuthServer(t)
		s.handle("/api/v2/torrents/files", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
		s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[{"hash":"abc123","state":"uploading","progress":1}]`))
		})
		ts := s.start(t)
		if _, err := mustClient(t, ts.URL, "test-api-key").GetFiles(context.Background(), "abc123"); KindOf(err) != ErrKindUnavailable {
			t.Errorf("files 404 of a present torrent = %v, want unavailable", err)
		}
	})
}

func TestQBittorrentClient_Inspect(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("hashes") != "abc123" {
			t.Errorf("hashes = %q", r.URL.Query().Get("hashes"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"hash":"abc123","name":"Test.Movie.2023.1080p","progress":0.4,"state":"stalledDL",
			 "category":"movies","save_path":"/downloads","size":2048,"dlspeed":512,"eta":300}
		]`))
	})
	ts := s.start(t)
	torrent, err := mustClient(t, ts.URL, "test-api-key").Inspect(context.Background(), "abc123")
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if torrent.State != StateStalled || torrent.RawState != "stalledDL" {
		t.Errorf("state = %s (raw %q), want stalled (stalledDL)", torrent.State, torrent.RawState)
	}
	if torrent.Name != "Test.Movie.2023.1080p" || torrent.Progress != 0.4 || torrent.Size != 2048 ||
		torrent.Speed != 512 || torrent.ETA != 300 || torrent.Category != "movies" || torrent.SavePath != "/downloads" {
		t.Errorf("torrent = %+v", torrent)
	}
	if torrent.IsComplete() {
		t.Error("a 40% stalled torrent must not be complete")
	}
}

func TestQBittorrentClient_InspectNotFound(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	})
	ts := s.start(t)
	_, err := mustClient(t, ts.URL, "test-api-key").Inspect(context.Background(), "nope")
	if KindOf(err) != ErrKindNotFound {
		t.Errorf("Inspect of absent torrent = %v, want not_found", err)
	}
}

func TestQBittorrentClient_InspectRich(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"hash":"abc123","name":"Rich.Movie.2023.2160p","progress":0.6,"state":"downloading",
			 "category":"movies","save_path":"/downloads","size":1000,"dlspeed":500,"eta":120,
			 "amount_left":400,"total_size":1000,"upspeed":10,
			 "num_seeds":3,"num_leechs":2,"num_complete":40,"num_incomplete":12,
			 "availability":0.8,"ratio":0.05,"magnet_uri":"magnet:?xt=urn:btih:abc123",
			 "tracker":"http://tracker.example/announce","trackers_count":2,
			 "content_path":"/downloads/Rich.Movie.2023.2160p",
			 "tags":"arrgo, test",
			 "added_on":1700000000,"completion_on":1700000600,"last_activity":1700000600,
			 "time_active":600,"seeding_time":42}
		]`))
	})
	ts := s.start(t)
	torrent, err := mustClient(t, ts.URL, "test-api-key").Inspect(context.Background(), "abc123")
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	want := &Torrent{
		Hash: "abc123", Name: "Rich.Movie.2023.2160p",
		State: StateDownloading, RawState: "downloading",
		Progress: 0.6, Size: 1000, Speed: 500, ETA: 120,
		Category: "movies", SavePath: "/downloads",
		AmountLeft: 400, TotalSize: 1000, UploadSpeed: 10,
		ConnectedSeeds: 3, ConnectedPeers: 2, SwarmSeeds: 40, SwarmPeers: 12,
		Availability: 0.8, Ratio: 0.05, MagnetURI: "magnet:?xt=urn:btih:abc123",
		PrimaryTracker: "http://tracker.example/announce", TrackerCount: 2,
		ContentPath:  "/downloads/Rich.Movie.2023.2160p",
		Tags:         []string{"arrgo", "test"},
		AddedAt:      time.Unix(1700000000, 0).UTC(),
		CompletedAt:  time.Unix(1700000600, 0).UTC(),
		LastActivity: time.Unix(1700000600, 0).UTC(),
		ActiveTime:   600,
		SeedingTime:  42,
	}
	if !reflect.DeepEqual(*torrent, *want) {
		t.Errorf("rich torrent mismatch:\n got %+v\nwant %+v", *torrent, *want)
	}
}

func TestQBittorrentClient_MetadataPending(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"hash":"magnet1","name":"Magnet","progress":0,"state":"metaDL",
			 "size":0,"total_size":0,"dlspeed":0,"eta":8640000,
			 "num_seeds":0,"num_leechs":0,"num_complete":-1,"num_incomplete":-1,
			 "availability":-1,"tags":""}
		]`))
	})
	ts := s.start(t)
	torrent, err := mustClient(t, ts.URL, "test-api-key").Inspect(context.Background(), "magnet1")
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if torrent.State != StateMetadata || torrent.RawState != "metaDL" {
		t.Errorf("state = %s (raw %q), want metadata_waiting (metaDL)", torrent.State, torrent.RawState)
	}
	if torrent.TotalSize != 0 || torrent.Size != 0 {
		t.Errorf("metadata pending must report zero sizes, got size=%d total=%d", torrent.Size, torrent.TotalSize)
	}
	if torrent.IsComplete() {
		t.Error("a metadata-pending magnet must never be complete")
	}
	if torrent.State.Label() != "Metadata pending" {
		t.Errorf("label = %q", torrent.State.Label())
	}
	if len(torrent.Tags) != 0 || torrent.Tags == nil {
		t.Errorf("empty tags must normalize to empty slice, got %#v", torrent.Tags)
	}
}

func TestQBittorrentClient_Sentinels(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"hash":"s1","name":"Sentinels","progress":0.5,"state":"downloading",
			 "eta":-1,"completion_on":-1,"last_activity":-1,
			 "availability":-1,"num_complete":-1,"num_incomplete":-1,
			 "tags":"b,a,c"}
		]`))
	})
	ts := s.start(t)
	torrent, err := mustClient(t, ts.URL, "test-api-key").Inspect(context.Background(), "s1")
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if torrent.ETA != 0 {
		t.Errorf("negative ETA must normalize to 0, got %d", torrent.ETA)
	}
	if !torrent.CompletedAt.IsZero() || !torrent.LastActivity.IsZero() {
		t.Errorf("negative times must normalize to zero, got completed=%v last=%v", torrent.CompletedAt, torrent.LastActivity)
	}
	if torrent.Availability != -1 || torrent.SwarmSeeds != -1 || torrent.SwarmPeers != -1 {
		t.Errorf("unknown evidence must be retained raw: availability=%v seeds=%d peers=%d",
			torrent.Availability, torrent.SwarmSeeds, torrent.SwarmPeers)
	}
	if len(torrent.Tags) != 3 || torrent.Tags[0] != "a" || torrent.Tags[1] != "b" || torrent.Tags[2] != "c" {
		t.Errorf("tags must be sorted, got %v", torrent.Tags)
	}
}

func TestQBittorrentClient_HugeETA_SentinelRetained(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"hash":"h","name":"H","progress":0.1,"state":"downloading","eta":8640000}]`))
	})
	ts := s.start(t)
	torrent, err := mustClient(t, ts.URL, "test-api-key").Inspect(context.Background(), "h")
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if torrent.ETA != 8640000 {
		t.Errorf("huge ETA sentinel must be retained as evidence, got %d", torrent.ETA)
	}
}

func TestQBittorrentClient_GetFilesRich(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/files", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"index":0,"name":"movie.mkv","size":1000,"progress":1.0,"priority":7,"is_seed":true},
			{"index":1,"name":"sample.mkv","size":50,"progress":0.0,"priority":0,"is_seed":false},
			{"index":2,"name":"extra.mkv","size":10,"progress":0.5,"priority":99,"is_seed":false}
		]`))
	})
	ts := s.start(t)
	files, err := mustClient(t, ts.URL, "test-api-key").GetFiles(context.Background(), "abc123")
	if err != nil {
		t.Fatalf("GetFiles failed: %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("files = %+v", files)
	}
	if files[0].Priority != FilePriorityMaximum || !files[0].IsSeed {
		t.Errorf("file 0 = %+v, want Maximum priority + seed", files[0])
	}
	if files[1].Priority != FilePrioritySkip || files[1].IsSeed {
		t.Errorf("file 1 = %+v, want Skip priority + not seed", files[1])
	}
	if files[2].Priority != FilePriorityNormal {
		t.Errorf("file 2 unmapped priority must normalize to Normal, got %d", files[2].Priority)
	}
}

func TestQBittorrentClient_List(t *testing.T) {
	t.Run("maps and retains raw state", func(t *testing.T) {
		s := newAuthServer(t)
		s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[
				{"hash":"1","name":"A","progress":1.0,"state":"uploading"},
				{"hash":"2","name":"B","progress":0.1,"state":"metaDL"}
			]`))
		})
		ts := s.start(t)
		list, err := mustClient(t, ts.URL, "test-api-key").List(context.Background(), ListFilter{})
		if err != nil {
			t.Fatalf("List failed: %v", err)
		}
		if len(list) != 2 || !list[0].IsComplete() || list[1].State != StateMetadata {
			t.Errorf("list = %+v", list)
		}
	})
	t.Run("empty list is success", func(t *testing.T) {
		s := newAuthServer(t)
		s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		})
		ts := s.start(t)
		list, err := mustClient(t, ts.URL, "test-api-key").List(context.Background(), ListFilter{})
		if err != nil || len(list) != 0 {
			t.Fatalf("empty list must be success, got %v %v", list, err)
		}
	})
	t.Run("malformed response is typed", func(t *testing.T) {
		s := newAuthServer(t)
		s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{invalid`))
		})
		ts := s.start(t)
		_, err := mustClient(t, ts.URL, "test-api-key").List(context.Background(), ListFilter{})
		if KindOf(err) != ErrKindMalformed {
			t.Errorf("malformed list = %v, want malformed", err)
		}
	})
	t.Run("server error is unavailable", func(t *testing.T) {
		s := newAuthServer(t)
		s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "down", http.StatusServiceUnavailable)
		})
		ts := s.start(t)
		_, err := mustClient(t, ts.URL, "test-api-key").List(context.Background(), ListFilter{})
		if KindOf(err) != ErrKindUnavailable {
			t.Errorf("503 list = %v, want unavailable", err)
		}
	})
	t.Run("hashes filter forwarded", func(t *testing.T) {
		s := newAuthServer(t)
		s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("hashes") != "a|b" {
				t.Errorf("hashes = %q", r.URL.Query().Get("hashes"))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		})
		ts := s.start(t)
		_, err := mustClient(t, ts.URL, "test-api-key").List(context.Background(), ListFilter{Hashes: []string{"a", "b"}})
		if err != nil {
			t.Fatalf("List failed: %v", err)
		}
	})
}

func TestQBittorrentClient_GetFiles(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/files", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("hash") != "abc123" {
			t.Errorf("hash = %q", r.URL.Query().Get("hash"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"index":0,"name":"movie.mkv","size":1000,"progress":1.0},
			{"index":1,"name":"sample.mkv","size":50,"progress":0.5}
		]`))
	})
	ts := s.start(t)
	files, err := mustClient(t, ts.URL, "test-api-key").GetFiles(context.Background(), "abc123")
	if err != nil {
		t.Fatalf("GetFiles failed: %v", err)
	}
	if len(files) != 2 || files[0].Index != 0 || files[0].Name != "movie.mkv" || files[0].Size != 1000 || files[0].Progress != 1.0 {
		t.Errorf("files = %+v", files)
	}
}

func TestQBittorrentClient_Remove(t *testing.T) {
	var mu sync.Mutex
	var deleteFiles []string
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/delete", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("form parse: %v", err)
			return
		}
		mu.Lock()
		deleteFiles = append(deleteFiles, r.FormValue("deleteFiles"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	ts := s.start(t)
	c := mustClient(t, ts.URL, "test-api-key")
	ctx := context.Background()
	if err := c.Remove(ctx, "abc123", RemoveOptions{DeleteFiles: true}); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	if err := c.Remove(ctx, "abc123", RemoveOptions{DeleteFiles: false}); err != nil {
		t.Fatalf("second Remove failed: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(deleteFiles) != 2 || deleteFiles[0] != "true" || deleteFiles[1] != "false" {
		t.Errorf("deleteFiles = %v", deleteFiles)
	}
}

func TestQBittorrentClient_UnauthorizedDoesNotRetry(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{
		{name: "401", status: http.StatusUnauthorized},
		{name: "403", status: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var listCalls atomic.Int32
			s := newAuthServer(t)
			s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
				listCalls.Add(1)
				http.Error(w, http.StatusText(tc.status), tc.status)
			})
			ts := s.start(t)
			_, err := mustClient(t, ts.URL, "test-api-key").List(context.Background(), ListFilter{})
			if KindOf(err) != ErrKindUnauthorized {
				t.Fatalf("List after rejected API key = %v, want unauthorized", err)
			}
			if got := listCalls.Load(); got != 1 {
				t.Fatalf("list calls = %d, want 1", got)
			}
			if got := s.logins.Load(); got != 0 {
				t.Fatalf("login calls = %d, want 0", got)
			}
		})
	}
}

func TestQBittorrentClient_TimeoutClassified(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		<-block
	})
	ts := s.start(t)
	c := mustClient(t, ts.URL, "test-api-key")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := c.List(ctx, ListFilter{})
	if KindOf(err) != ErrKindUnavailable {
		t.Errorf("timeout = %v, want unavailable", err)
	}
}

func TestQBittorrentClient_Trackers(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/trackers", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("hash") != "abc123" {
			t.Errorf("hash = %q", r.URL.Query().Get("hash"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"url":"http://a.example/announce","status":2,"num_seeds":10,"num_peers":5,"msg":"OK","tier":0},
			{"url":"http://b.example/announce","status":4,"num_seeds":0,"num_peers":0,"msg":"unregistered torrent","tier":0},
			{"url":"http://c.example/announce","status":7,"num_seeds":0,"num_peers":0,"msg":"","tier":1}
		]`))
	})
	ts := s.start(t)
	trackers, err := mustClient(t, ts.URL, "test-api-key").Trackers(context.Background(), "abc123")
	if err != nil {
		t.Fatalf("Trackers failed: %v", err)
	}
	if len(trackers) != 3 {
		t.Fatalf("trackers = %+v", trackers)
	}
	if trackers[0].State != TrackerWorking || trackers[0].Seeds != 10 || trackers[0].Peers != 5 || trackers[0].Message != "OK" {
		t.Errorf("tracker 0 = %+v", trackers[0])
	}
	if trackers[1].State != TrackerNotWorking || trackers[1].Message != "unregistered torrent" {
		t.Errorf("tracker 1 = %+v", trackers[1])
	}
	if trackers[2].State != TrackerUnknown || trackers[2].Tier != 1 {
		t.Errorf("tracker 2 = %+v", trackers[2])
	}
}

func TestQBittorrentClient_Trackers_EmptyAndErrors(t *testing.T) {
	t.Run("empty is success", func(t *testing.T) {
		s := newAuthServer(t)
		s.handle("/api/v2/torrents/trackers", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		})
		ts := s.start(t)
		trackers, err := mustClient(t, ts.URL, "test-api-key").Trackers(context.Background(), "abc123")
		if err != nil || len(trackers) != 0 {
			t.Fatalf("empty trackers must be success, got %v %v", trackers, err)
		}
	})
	t.Run("malformed is typed", func(t *testing.T) {
		s := newAuthServer(t)
		s.handle("/api/v2/torrents/trackers", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{oops`))
		})
		ts := s.start(t)
		_, err := mustClient(t, ts.URL, "test-api-key").Trackers(context.Background(), "abc123")
		if KindOf(err) != ErrKindMalformed {
			t.Errorf("malformed trackers = %v, want malformed", err)
		}
	})
	t.Run("not found is typed", func(t *testing.T) {
		s := newAuthServer(t)
		s.handle("/api/v2/torrents/trackers", func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		})
		s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[]`))
		})
		ts := s.start(t)
		_, err := mustClient(t, ts.URL, "test-api-key").Trackers(context.Background(), "nope")
		if KindOf(err) != ErrKindNotFound {
			t.Errorf("404 trackers = %v, want not_found", err)
		}
	})
}

func TestQBittorrentClient_ControlOps(t *testing.T) {
	cases := []struct {
		name string
		path string
		call func(c *QBittorrentClient) error
	}{
		{"pause", "/api/v2/torrents/pause", func(c *QBittorrentClient) error { return c.Pause(context.Background(), "a", "b") }},
		{"resume", "/api/v2/torrents/resume", func(c *QBittorrentClient) error { return c.Resume(context.Background(), "a", "b") }},
		{"recheck", "/api/v2/torrents/recheck", func(c *QBittorrentClient) error { return c.Recheck(context.Background(), "a", "b") }},
		{"reannounce", "/api/v2/torrents/reannounce", func(c *QBittorrentClient) error { return c.Reannounce(context.Background(), "a", "b") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			s := newAuthServer(t)
			s.handle(tc.path, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodPost {
					t.Errorf("must POST, got %s", r.Method)
				}
				if err := r.ParseForm(); err != nil {
					t.Errorf("form parse: %v", err)
					return
				}
				if r.FormValue("hashes") != "a|b" {
					t.Errorf("hashes = %q, want a|b", r.FormValue("hashes"))
				}
				w.WriteHeader(http.StatusOK)
			})
			ts := s.start(t)
			c := mustClient(t, ts.URL, "test-api-key")
			if err := tc.call(c); err != nil {
				t.Fatalf("first %s failed: %v", tc.name, err)
			}
			if err := tc.call(c); err != nil {
				t.Fatalf("repeated %s failed: %v", tc.name, err)
			}
			if calls != 2 {
				t.Errorf("expected 2 calls, got %d", calls)
			}
		})
	}
}

func TestQBittorrentClient_QueuePriority(t *testing.T) {
	cases := []struct {
		prio QueuePriority
		path string
	}{
		{QueuePriorityTop, "/api/v2/torrents/topPrio"},
		{QueuePriorityBottom, "/api/v2/torrents/bottomPrio"},
		{QueuePriorityIncrease, "/api/v2/torrents/increasePrio"},
		{QueuePriorityDecrease, "/api/v2/torrents/decreasePrio"},
	}
	for _, tc := range cases {
		t.Run(string(tc.prio), func(t *testing.T) {
			s := newAuthServer(t)
			s.handle(tc.path, func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseForm(); err != nil {
					t.Errorf("form parse: %v", err)
					return
				}
				if r.FormValue("hashes") != "abc123" {
					t.Errorf("hashes = %q", r.FormValue("hashes"))
				}
				w.WriteHeader(http.StatusOK)
			})
			ts := s.start(t)
			if err := mustClient(t, ts.URL, "test-api-key").SetQueuePriority(context.Background(), "abc123", tc.prio); err != nil {
				t.Fatalf("SetQueuePriority(%s) failed: %v", tc.prio, err)
			}
		})
	}
}

func TestQBittorrentClient_SetFilePriority(t *testing.T) {
	priorities := []struct {
		prio FilePriority
		wire string
	}{
		{FilePrioritySkip, "0"},
		{FilePriorityNormal, "1"},
		{FilePriorityHigh, "6"},
		{FilePriorityMaximum, "7"},
	}
	for _, tc := range priorities {
		t.Run(tc.wire, func(t *testing.T) {
			s := newAuthServer(t)
			s.handle("/api/v2/torrents/filePrio", func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseForm(); err != nil {
					t.Errorf("form parse: %v", err)
					return
				}
				if r.FormValue("hash") != "abc123" || r.FormValue("id") != "0|2" || r.FormValue("priority") != tc.wire {
					t.Errorf("filePrio params = hash:%q id:%q priority:%q, want priority %s", r.FormValue("hash"), r.FormValue("id"), r.FormValue("priority"), tc.wire)
				}
				w.WriteHeader(http.StatusOK)
			})
			ts := s.start(t)
			err := mustClient(t, ts.URL, "test-api-key").SetFilePriority(context.Background(), "abc123", []int{0, 2}, tc.prio)
			if err != nil {
				t.Fatalf("SetFilePriority(%s) failed: %v", tc.wire, err)
			}
		})
	}
}

func TestQBittorrentClient_ControlRemoteEffect(t *testing.T) {
	var mu sync.Mutex
	state := "downloading"
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/pause", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		state = "pausedDL"
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		st := state
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"hash":"abc123","name":"M","progress":0.5,"state":"` + st + `"}]`))
	})
	ts := s.start(t)
	c := mustClient(t, ts.URL, "test-api-key")
	ctx := context.Background()
	if err := c.Pause(ctx, "abc123"); err != nil {
		t.Fatalf("Pause failed: %v", err)
	}
	torrent, err := c.Inspect(ctx, "abc123")
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}
	if torrent.State != StatePaused || torrent.RawState != "pausedDL" {
		t.Errorf("state after pause = %s (raw %q), want paused (pausedDL)", torrent.State, torrent.RawState)
	}
}

func TestQBittorrentClient_ControlTimeout(t *testing.T) {
	block := make(chan struct{})
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/pause", func(w http.ResponseWriter, r *http.Request) {
		<-block
	})
	s.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"hash":"abc123","name":"M","progress":0.5,"state":"downloading"}]`))
	})
	ts := s.start(t)
	c := mustClient(t, ts.URL, "test-api-key")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := c.Pause(ctx, "abc123"); KindOf(err) != ErrKindUnavailable {
		t.Fatalf("timed-out Pause = %v, want unavailable", err)
	}
	close(block)
	// Reconciliation: re-read client truth after the lost command.
	torrent, err := c.Inspect(context.Background(), "abc123")
	if err != nil {
		t.Fatalf("Inspect after timeout failed: %v", err)
	}
	if torrent.State != StateDownloading {
		t.Errorf("state after lost command = %s, want downloading (unchanged)", torrent.State)
	}
}

// qBittorrent answers 200 to control commands for unknown hashes, so a 404 on
// both the v4 and v5 paths means the endpoint is unreachable, not the torrent.
func TestQBittorrentClient_ControlEndpointMissingIsUnavailable(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/torrents/pause", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	ts := s.start(t)
	err := mustClient(t, ts.URL, "test-api-key").Pause(context.Background(), "nope")
	if KindOf(err) != ErrKindUnavailable {
		t.Errorf("pause with no control endpoint = %v, want unavailable", err)
	}
}

func TestQBittorrentClient_ControlRejected(t *testing.T) {
	s := newAuthServer(t)
	ts := s.start(t)
	c := mustClient(t, ts.URL, "test-api-key")
	ctx := context.Background()
	if err := c.Pause(ctx); KindOf(err) != ErrKindRejected {
		t.Errorf("pause with no hashes = %v, want rejected", err)
	}
	if err := c.SetQueuePriority(ctx, "abc123", QueuePriority("sideways")); KindOf(err) != ErrKindRejected {
		t.Errorf("invalid queue priority = %v, want rejected", err)
	}
	if err := c.SetFilePriority(ctx, "abc123", []int{0}, FilePriority(3)); KindOf(err) != ErrKindRejected {
		t.Errorf("invalid file priority = %v, want rejected", err)
	}
	if err := c.SetFilePriority(ctx, "abc123", nil, FilePriorityHigh); KindOf(err) != ErrKindRejected {
		t.Errorf("empty file indices = %v, want rejected", err)
	}
	if err := c.SetFilePriority(ctx, "abc123", []int{-1}, FilePriorityHigh); KindOf(err) != ErrKindRejected {
		t.Errorf("negative file index = %v, want rejected", err)
	}
	if err := c.SetFilePriority(ctx, "", []int{0}, FilePriorityHigh); KindOf(err) != ErrKindRejected {
		t.Errorf("empty hash file priority = %v, want rejected", err)
	}
	if err := c.SetQueuePriority(ctx, "", QueuePriorityTop); KindOf(err) != ErrKindRejected {
		t.Errorf("empty hash queue priority = %v, want rejected", err)
	}
}

func TestQBittorrentClient_SetTrackerList(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/app/setPreferences", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("SetTrackerList must POST, got %s", r.Method)
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("form parse: %v", err)
			return
		}
		var prefs struct {
			AddTrackers string `json:"add_trackers"`
		}
		if err := json.Unmarshal([]byte(r.FormValue("json")), &prefs); err != nil {
			t.Errorf("preferences json: %v", err)
			return
		}
		if prefs.AddTrackers != "udp://a.example:1337\nhttps://b.example/announce\nwss://c.example/ws" {
			t.Errorf("add_trackers = %q", prefs.AddTrackers)
		}
		w.WriteHeader(http.StatusOK)
	})
	ts := s.start(t)
	c := mustClient(t, ts.URL, "test-api-key")
	err := c.SetTrackerList(context.Background(), []string{
		"udp://a.example:1337", "https://b.example/announce", "wss://c.example/ws",
	})
	if err != nil {
		t.Fatalf("SetTrackerList failed: %v", err)
	}
}

func TestQBittorrentClient_SetTrackerListRejects(t *testing.T) {
	s := newAuthServer(t)
	s.handle("/api/v2/app/setPreferences", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad json", http.StatusBadRequest)
	})
	ts := s.start(t)
	c := mustClient(t, ts.URL, "test-api-key")
	err := c.SetTrackerList(context.Background(), []string{"udp://a.example:1337"})
	if KindOf(err) != ErrKindRejected {
		t.Errorf("bad setPreferences response = %v, want rejected", err)
	}
}

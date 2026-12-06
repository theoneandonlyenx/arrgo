package downloader

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
)

var _ Client = (*Switchable)(nil)

func TestSwitchableSwapsWithoutRestart(t *testing.T) {
	srv := newAuthServer(t)
	srv.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"hash":"abc","name":"x","state":"downloading"}]`))
	})
	ts := srv.start(t)
	ctx := context.Background()

	s := NewSwitchable()
	if s.Configured() {
		t.Fatal("new switchable must start unconfigured")
	}
	_, err := s.List(ctx, ListFilter{})
	if KindOf(err) != ErrKindUnavailable || !strings.Contains(err.Error(), "No download client is connected") {
		t.Fatalf("unconfigured List = %v, want unavailable (never an empty list)", err)
	}
	if len(s.Capabilities().All()) != 0 || s.Name() != "Download client" {
		t.Fatalf("disconnected identity = %q %v, want generic name and no capabilities", s.Name(), s.Capabilities().All())
	}

	s.Set(mustClient(t, ts.URL, "wrong-key"), ts.URL, nil)
	if _, err := s.List(ctx, ListFilter{}); KindOf(err) != ErrKindUnauthorized {
		t.Fatalf("wrong key kind = %q, want unauthorized", KindOf(err))
	}

	s.Set(mustClient(t, ts.URL, "test-api-key"), ts.URL, nil)
	got, err := s.List(ctx, ListFilter{})
	if err != nil || len(got) != 1 || got[0].Hash != "abc" {
		t.Fatalf("after swap List = %v, %v", got, err)
	}
	if s.Name() != "qBittorrent" || !s.Capabilities().Has(CapabilitySetTrackers) {
		t.Fatalf("connected identity = %q %v", s.Name(), s.Capabilities().All())
	}

	s.Set(nil, "", nil)
	if _, err := s.List(ctx, ListFilter{}); KindOf(err) != ErrKindUnavailable {
		t.Fatalf("disconnected List kind = %q, want unavailable", KindOf(err))
	}
}

func TestSwitchableMapsPathsBothWays(t *testing.T) {
	srv := newAuthServer(t)
	var mu sync.Mutex
	var addedSavePath string
	srv.handle("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"hash":"abc","name":"x","state":"uploading","save_path":"/remote/dl","content_path":"/remote/dl/Movie"}]`))
	})
	srv.handle("/api/v2/torrents/add", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(1 << 20)
		mu.Lock()
		addedSavePath = r.FormValue("savepath")
		mu.Unlock()
	})
	srv.handle("/api/v2/app/preferences", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"save_path":"/remote/dl/"}`))
	})
	ts := srv.start(t)
	ctx := context.Background()
	s := NewSwitchable()
	s.Set(mustClient(t, ts.URL, "test-api-key"), ts.URL, []PathMapping{{Host: "127.0.0.1", RemotePath: "/remote/dl", LocalPath: "/srv/dl"}})

	tor, err := s.Inspect(ctx, "abc")
	if err != nil || tor.SavePath != "/srv/dl" || tor.ContentPath != "/srv/dl/Movie" {
		t.Fatalf("Inspect paths = %+v, %v", tor, err)
	}
	list, err := s.List(ctx, ListFilter{})
	if err != nil || list[0].SavePath != "/srv/dl" || list[0].ContentPath != "/srv/dl/Movie" {
		t.Fatalf("List paths = %+v, %v", list, err)
	}
	if err := s.Add(ctx, "magnet:?xt=urn:btih:abc", AddOptions{SavePath: "/srv/dl/movies"}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if addedSavePath != "/remote/dl/movies" {
		t.Errorf("Add sent savepath %q, want /remote/dl/movies", addedSavePath)
	}
	mu.Unlock()
	remote, local, err := s.SavePaths(ctx)
	if err != nil || remote != "/remote/dl/" || local != "/srv/dl" {
		t.Fatalf("SavePaths = %q %q %v", remote, local, err)
	}

	s.Set(mustClient(t, ts.URL, "test-api-key"), ts.URL, nil)
	if tor, _ := s.Inspect(ctx, "abc"); tor.SavePath != "/remote/dl" {
		t.Fatalf("without mappings SavePath = %q, want the raw client path", tor.SavePath)
	}
}

// plainClient hides every optional method of the wrapped client, standing in
// for an adapter without tracker lists or save-path reporting.
type plainClient struct{ Client }

func TestSwitchableOptionalFeaturesAreRejectedWhenMissing(t *testing.T) {
	s := NewSwitchable()
	ctx := context.Background()
	if err := s.SetTrackerList(ctx, nil); KindOf(err) != ErrKindUnavailable {
		t.Fatalf("disconnected tracker list = %v, want unavailable", err)
	}
	s.Set(plainClient{mustClient(t, "http://qbt:8080", "k")}, "http://qbt:8080", nil)
	err := s.SetTrackerList(ctx, []string{"udp://a:1"})
	if KindOf(err) != ErrKindRejected || !strings.Contains(err.Error(), "qBittorrent does not support tracker lists") {
		t.Fatalf("tracker list on plain client = %v, want rejected", err)
	}
	if _, _, err := s.SavePaths(ctx); KindOf(err) != ErrKindRejected {
		t.Fatalf("save path on plain client = %v, want rejected", err)
	}
}

// namedClient answers Inspect with a torrent named after itself at a fixed
// client-side path.
type namedClient struct {
	Client
	name string
}

func (c namedClient) Inspect(context.Context, string) (*Torrent, error) {
	return &Torrent{Name: c.name, SavePath: "/remote/x"}, nil
}

func TestSwitchableSwapsClientHostAndMappingsTogether(t *testing.T) {
	s := NewSwitchable()
	a := namedClient{name: "a"}
	b := namedClient{name: "b"}
	mapA := []PathMapping{{Host: "host-a", RemotePath: "/remote", LocalPath: "/a"}}
	mapB := []PathMapping{{Host: "host-b", RemotePath: "/remote", LocalPath: "/b"}}
	s.Set(a, "http://host-a:1", mapA)

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if i%2 == 0 {
				s.Set(b, "http://host-b:1", mapB)
			} else {
				s.Set(a, "http://host-a:1", mapA)
			}
		}
	}()
	for range 5000 {
		tor, err := s.Inspect(context.Background(), "h")
		if err != nil {
			t.Fatal(err)
		}
		if want := "/" + tor.Name + "/x"; tor.SavePath != want {
			close(stop)
			wg.Wait()
			t.Fatalf("client %s mapped to %q, want %q: swap was torn", tor.Name, tor.SavePath, want)
		}
	}
	close(stop)
	wg.Wait()
}

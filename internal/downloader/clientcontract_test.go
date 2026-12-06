package downloader_test

import (
	"context"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

// The client contract every adapter must honour. Each adapter test supplies a
// clientHarness: a fake server speaking its protocol over a shared
// contractStore, and a constructor. The suite only goes through
// downloader.Client, so it checks behaviour, not wire details.

const contractSecret = "contract-secret"

type contractFile struct {
	Name     string
	Size     int64
	Progress float64
}

type contractTorrent struct {
	Hash     string // lowercase hex info hash
	Name     string
	SavePath string // directory the client downloads into
	Progress float64
	Paused   bool
	Files    []contractFile
	Tags     []string
}

type contractRemoval struct {
	Hash        string
	DeleteFiles bool
}

// contractStore is the fake client's state. Fakes must lock mu around every
// access, accept only contractSecret, add a magnet's torrent with Name
// "added", one file "added.mkv" of 1000 bytes and Progress 0, and reject a
// duplicate add. With Malformed set, read endpoints answer with a body that
// is not valid for the protocol.
type contractStore struct {
	mu         sync.Mutex
	Torrents   map[string]*contractTorrent
	Removals   []contractRemoval
	Rechecks   []string
	Reannounce []string
	Malformed  bool
}

func newContractStore() *contractStore {
	return &contractStore{Torrents: map[string]*contractTorrent{}}
}

func (s *contractStore) put(t contractTorrent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Torrents[t.Hash] = &t
}

func (s *contractStore) get(hash string) (contractTorrent, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.Torrents[hash]
	if !ok {
		return contractTorrent{}, false
	}
	return *t, true
}

type clientHarness struct {
	name string
	// serve starts a fake server over store; the suite closes it.
	serve func(t *testing.T, store *contractStore) *httptest.Server
	// connect builds the adapter. It must not contact the server.
	connect func(url, secret string) (downloader.Client, error)
}

const (
	hashA       = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hashB       = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	magnetC     = "magnet:?xt=urn:btih:cccccccccccccccccccccccccccccccccccccccc&dn=added"
	hashC       = "cccccccccccccccccccccccccccccccccccccccc"
	missingHash = "dddddddddddddddddddddddddddddddddddddddd"
)

func seedContract(store *contractStore) {
	store.put(contractTorrent{Hash: hashA, Name: "Movie.2020.1080p", SavePath: "/downloads", Progress: 1,
		Files: []contractFile{{Name: "Movie.2020.1080p/movie.mkv", Size: 4000, Progress: 1}, {Name: "Movie.2020.1080p/sample.mkv", Size: 50, Progress: 1}}})
	store.put(contractTorrent{Hash: hashB, Name: "Show.S01E01", SavePath: "/downloads/tv", Progress: 0.25,
		Files: []contractFile{{Name: "Show.S01E01.mkv", Size: 2000, Progress: 0.25}}})
}

func runClientContract(t *testing.T, h clientHarness) {
	ctx := context.Background()
	setup := func(t *testing.T) (*contractStore, downloader.Client) {
		t.Helper()
		store := newContractStore()
		seedContract(store)
		srv := h.serve(t, store)
		t.Cleanup(srv.Close)
		c, err := h.connect(srv.URL, contractSecret)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		return store, c
	}
	wantKind := func(t *testing.T, err error, kind downloader.ErrorKind) {
		t.Helper()
		if got := downloader.KindOf(err); got != kind {
			t.Fatalf("error kind = %q (%v), want %q", got, err, kind)
		}
	}

	t.Run("construction is lazy and rejects blanks", func(t *testing.T) {
		srv := httptest.NewServer(nil)
		url := srv.URL
		srv.Close()
		c, err := h.connect(url, contractSecret)
		if err != nil {
			t.Fatalf("connect to a down server must not fail: %v", err)
		}
		if c.Name() == "" {
			t.Fatal("adapter must report a name")
		}
		wantKind(t, c.Probe(ctx), downloader.ErrKindUnavailable)
		if _, err := h.connect("", contractSecret); err == nil {
			t.Fatal("blank host must be rejected")
		}
	})

	t.Run("core capabilities", func(t *testing.T) {
		_, c := setup(t)
		for _, cap := range []downloader.Capability{downloader.CapabilityAdd, downloader.CapabilityInspect,
			downloader.CapabilityList, downloader.CapabilityGetFiles, downloader.CapabilityRemove} {
			if !c.Capabilities().Has(cap) {
				t.Errorf("missing core capability %s", cap)
			}
		}
	})

	t.Run("probe", func(t *testing.T) {
		store, c := setup(t)
		if err := c.Probe(ctx); err != nil {
			t.Fatalf("probe: %v", err)
		}
		srv := h.serve(t, store)
		defer srv.Close()
		bad, err := h.connect(srv.URL, "wrong-secret")
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		wantKind(t, bad.Probe(ctx), downloader.ErrKindUnauthorized)
	})

	t.Run("wrong secret is unauthorized everywhere", func(t *testing.T) {
		store := newContractStore()
		seedContract(store)
		srv := h.serve(t, store)
		defer srv.Close()
		bad, _ := h.connect(srv.URL, "wrong-secret")
		_, err := bad.List(ctx, downloader.ListFilter{})
		wantKind(t, err, downloader.ErrKindUnauthorized)
		wantKind(t, bad.Add(ctx, magnetC, downloader.AddOptions{}), downloader.ErrKindUnauthorized)
		if _, ok := store.get(hashC); ok {
			t.Fatal("an unauthorized add must not add")
		}
	})

	t.Run("cancelled context fails", func(t *testing.T) {
		_, c := setup(t)
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := c.List(cctx, downloader.ListFilter{}); err == nil {
			t.Fatal("a cancelled context must fail")
		}
	})

	t.Run("add with save path and tags", func(t *testing.T) {
		store, c := setup(t)
		if err := c.Add(ctx, magnetC, downloader.AddOptions{SavePath: "/downloads/arrgo", Tags: []string{"arrgo"}}); err != nil {
			t.Fatalf("add: %v", err)
		}
		got, ok := store.get(hashC)
		if !ok {
			t.Fatal("added torrent missing from the client")
		}
		if got.SavePath != "/downloads/arrgo" {
			t.Errorf("save path = %q", got.SavePath)
		}
		tor, err := c.Inspect(ctx, hashC)
		if err != nil {
			t.Fatalf("inspect added: %v", err)
		}
		if tor.Hash != hashC || tor.SavePath != "/downloads/arrgo" || !slices.Contains(tor.Tags, "arrgo") {
			t.Errorf("inspect added = %+v", tor)
		}
		if tor.IsComplete() {
			t.Error("a fresh add must not be complete")
		}
		if err := c.Add(ctx, magnetC, downloader.AddOptions{}); err == nil {
			t.Error("a duplicate add must fail")
		} else {
			wantKind(t, err, downloader.ErrKindRejected)
		}
	})

	t.Run("inspect", func(t *testing.T) {
		_, c := setup(t)
		done, err := c.Inspect(ctx, hashA)
		if err != nil {
			t.Fatalf("inspect: %v", err)
		}
		if done.Hash != hashA || done.Name != "Movie.2020.1080p" || done.SavePath != "/downloads" || !done.IsComplete() {
			t.Errorf("complete torrent = %+v", done)
		}
		if done.State == downloader.StateError || done.State == downloader.StateUnknown {
			t.Errorf("healthy torrent state = %q", done.State)
		}
		partial, err := c.Inspect(ctx, hashB)
		if err != nil {
			t.Fatalf("inspect partial: %v", err)
		}
		if partial.IsComplete() || partial.Progress < 0.24 || partial.Progress > 0.26 {
			t.Errorf("partial torrent = %+v", partial)
		}
		_, err = c.Inspect(ctx, missingHash)
		wantKind(t, err, downloader.ErrKindNotFound)
	})

	t.Run("list", func(t *testing.T) {
		_, c := setup(t)
		all, err := c.List(ctx, downloader.ListFilter{})
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(all) != 2 {
			t.Fatalf("list all = %d torrents, want 2", len(all))
		}
		one, err := c.List(ctx, downloader.ListFilter{Hashes: []string{hashB}})
		if err != nil {
			t.Fatalf("list filtered: %v", err)
		}
		if len(one) != 1 || one[0].Hash != hashB {
			t.Fatalf("list filtered = %+v", one)
		}
		none, err := c.List(ctx, downloader.ListFilter{Hashes: []string{missingHash}})
		if err != nil || len(none) != 0 {
			t.Fatalf("list of a missing hash = %+v, %v; want empty", none, err)
		}
	})

	t.Run("files", func(t *testing.T) {
		_, c := setup(t)
		files, err := c.GetFiles(ctx, hashA)
		if err != nil {
			t.Fatalf("files: %v", err)
		}
		if len(files) != 2 || files[0].Name != "Movie.2020.1080p/movie.mkv" || files[0].Size != 4000 || files[0].Progress != 1 {
			t.Fatalf("files = %+v", files)
		}
		_, err = c.GetFiles(ctx, missingHash)
		wantKind(t, err, downloader.ErrKindNotFound)
	})

	t.Run("remove keeps files unless asked", func(t *testing.T) {
		store, c := setup(t)
		if err := c.Remove(ctx, hashA, downloader.RemoveOptions{}); err != nil {
			t.Fatalf("remove: %v", err)
		}
		if err := c.Remove(ctx, hashB, downloader.RemoveOptions{DeleteFiles: true}); err != nil {
			t.Fatalf("remove with files: %v", err)
		}
		want := []contractRemoval{{hashA, false}, {hashB, true}}
		if !slices.Equal(store.Removals, want) {
			t.Fatalf("removals = %+v, want %+v", store.Removals, want)
		}
		if _, err := c.Inspect(ctx, hashA); downloader.KindOf(err) != downloader.ErrKindNotFound {
			t.Fatalf("removed torrent still inspectable: %v", err)
		}
	})

	t.Run("controls follow capabilities", func(t *testing.T) {
		store, c := setup(t)
		caps := c.Capabilities()
		if caps.Has(downloader.CapabilityPause) {
			if err := c.Pause(ctx, hashB); err != nil {
				t.Fatalf("pause: %v", err)
			}
			if got, _ := store.get(hashB); !got.Paused {
				t.Error("pause had no effect")
			}
			if tor, _ := c.Inspect(ctx, hashB); tor == nil || tor.State != downloader.StatePaused {
				t.Errorf("paused torrent state = %+v", tor)
			}
		}
		if caps.Has(downloader.CapabilityResume) {
			if err := c.Resume(ctx, hashB); err != nil {
				t.Fatalf("resume: %v", err)
			}
			if got, _ := store.get(hashB); got.Paused {
				t.Error("resume had no effect")
			}
		}
		if caps.Has(downloader.CapabilityRecheck) {
			if err := c.Recheck(ctx, hashA); err != nil {
				t.Fatalf("recheck: %v", err)
			}
			if !slices.Contains(store.Rechecks, hashA) {
				t.Error("recheck had no effect")
			}
		}
		if caps.Has(downloader.CapabilityReannounce) {
			if err := c.Reannounce(ctx, hashA); err != nil {
				t.Fatalf("reannounce: %v", err)
			}
			if !slices.Contains(store.Reannounce, hashA) {
				t.Error("reannounce had no effect")
			}
		}
	})

	t.Run("default save path", func(t *testing.T) {
		_, c := setup(t)
		r, ok := c.(downloader.SavePathReporter)
		if !ok {
			t.Fatal("adapter must report its default save path for the path check")
		}
		if p, err := r.DefaultSavePath(ctx); err != nil || p == "" {
			t.Fatalf("DefaultSavePath = %q, %v", p, err)
		}
	})

	t.Run("malformed responses", func(t *testing.T) {
		store, c := setup(t)
		store.mu.Lock()
		store.Malformed = true
		store.mu.Unlock()
		_, err := c.List(ctx, downloader.ListFilter{})
		wantKind(t, err, downloader.ErrKindMalformed)
	})
}

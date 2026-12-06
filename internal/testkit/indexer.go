package testkit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

type FakeIndexer struct {
	name    string
	enabled bool
	mu      sync.RWMutex
	results map[string][]indexer.Torrent
	err     error
	hold    <-chan struct{}
}

func NewFakeIndexer(name string, enabled bool) *FakeIndexer {
	return &FakeIndexer{name: name, enabled: enabled, results: make(map[string][]indexer.Torrent)}
}

func (f *FakeIndexer) Descriptor() indexer.Descriptor { return indexer.Descriptor{Kind: f.name} }

func (f *FakeIndexer) IsEnabled() bool { return f.enabled }

func (f *FakeIndexer) SetResults(query string, results []indexer.Torrent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.results[query] = results
}

func (f *FakeIndexer) SetErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// SetHold makes Search block until the channel is closed (hanging request).
func (f *FakeIndexer) SetHold(hold <-chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hold = hold
}

func (f *FakeIndexer) Search(ctx context.Context, query string, opts indexer.SearchOptions) ([]indexer.Torrent, error) {
	f.mu.RLock()
	hold := f.hold
	err := f.err
	f.mu.RUnlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err != nil {
		return nil, err
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.results[query], nil
}

func (f *FakeIndexer) Probe(context.Context) error { return nil }

// HTTPIndexer serves fixture bodies per path for scraper boundary tests.
type HTTPIndexer struct {
	t      *testing.T
	Server *httptest.Server
	mu     sync.RWMutex
	bodies map[string]string
	errs   map[string]bool
	holds  map[string]<-chan struct{}
}

// NewHTTPIndexer starts a fixture server, closed via t.Cleanup.
func NewHTTPIndexer(t *testing.T) *HTTPIndexer {
	t.Helper()
	h := &HTTPIndexer{
		t:      t,
		bodies: make(map[string]string),
		errs:   make(map[string]bool),
		holds:  make(map[string]<-chan struct{}),
	}
	h.Server = httptest.NewServer(http.HandlerFunc(h.handle))
	t.Cleanup(h.Server.Close)
	return h
}

func (h *HTTPIndexer) SetBody(path, body string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.bodies[path] = body
}

// SetErr makes the path respond 500 (outage).
func (h *HTTPIndexer) SetErr(path string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.errs[path] = true
}

// SetHold makes the path block until the channel is closed (hanging request).
func (h *HTTPIndexer) SetHold(path string, hold <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.holds[path] = hold
}

func (h *HTTPIndexer) handle(w http.ResponseWriter, r *http.Request) {
	key := r.URL.RequestURI()
	h.mu.RLock()
	hold := h.holds[key]
	isErr := h.errs[key]
	body := h.bodies[key]
	h.mu.RUnlock()

	if hold != nil {
		// Escape on request cancellation so a failed test cannot hang
		// httptest.Server.Close.
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
	}
	if isErr {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("indexer unavailable"))
		return
	}
	if body == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	_, _ = w.Write([]byte(body))
}

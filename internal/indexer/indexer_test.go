package indexer_test

import (
	"context"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

func TestManager_SearchAll(t *testing.T) {
	adapter := &serviceAdapter{
		descriptor: indexer.Descriptor{Kind: "test-indexer", Categories: []string{indexer.CategoryMovies}},
		search: func(ctx context.Context, query string, options indexer.SearchOptions) ([]indexer.Torrent, error) {
			return []indexer.Torrent{{Name: "Test Release", Size: "1GB", Magnet: "magnet:?xt=urn:btih:123"}}, nil
		},
	}
	harness := newServiceHarness(t, newServiceClock(), serviceEntry{name: "Test", kind: "test-indexer", adapter: adapter})
	mgr := indexer.NewManagedManager(harness.service)

	results, err := mgr.SearchAll("test", indexer.SearchOptions{})
	if err != nil {
		t.Fatalf("SearchAll failed: %v", err)
	}
	if len(results) != 1 || results[0].Name != "Test Release" {
		t.Errorf("results = %+v, want the one Test Release", results)
	}
}

func TestManager_SearchHasOverallTimeout(t *testing.T) {
	if indexer.DefaultSearchTimeout != 60*time.Second {
		t.Fatalf("default search timeout = %s, want 60s", indexer.DefaultSearchTimeout)
	}
	adapter := &serviceAdapter{
		descriptor: indexer.Descriptor{Kind: "slow", Categories: []string{indexer.CategoryMovies}},
		search: func(ctx context.Context, _ string, _ indexer.SearchOptions) ([]indexer.Torrent, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	// The per-indexer timeout is far longer than the manager's, so only the overall bound can end the search.
	harness := newServiceHarness(t, newServiceClock(), serviceEntry{name: "Slow", kind: "slow", adapter: adapter, timeout: time.Minute})
	mgr := indexer.NewManagedManager(harness.service)
	mgr.SetSearchTimeout(50 * time.Millisecond)

	done := make(chan error, 1)
	go func() {
		_, err := mgr.SearchAllRaw(context.Background(), "movie", indexer.SearchOptions{})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("search past the overall timeout returned no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("search was not bounded by the overall timeout")
	}
}

func TestTorrent_Model(t *testing.T) {
	torrent := indexer.Torrent{
		Name:    "Linux ISO",
		Size:    "2GB",
		Seeds:   100,
		Leeches: 10,
		Magnet:  "magnet:?",
		Source:  "test",
	}

	if torrent.Name != "Linux ISO" {
		t.Errorf("Expected Name 'Linux ISO', got %s", torrent.Name)
	}
}

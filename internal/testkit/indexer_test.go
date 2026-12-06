package testkit

import (
	"context"
	"errors"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

func TestFakeIndexer_PerQueryResults(t *testing.T) {
	f := NewFakeIndexer("test", true)
	f.SetResults("The Matrix 1999", []indexer.Torrent{{Name: "A", Seeds: 5}})
	f.SetResults("Inception 2010", []indexer.Torrent{{Name: "B", Seeds: 8}})

	res, err := f.Search(context.Background(), "The Matrix 1999", indexer.SearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Name != "A" {
		t.Errorf("unexpected results for query: %+v", res)
	}
	res, _ = f.Search(context.Background(), "Inception 2010", indexer.SearchOptions{})
	if len(res) != 1 || res[0].Seeds != 8 {
		t.Errorf("unexpected results for second query: %+v", res)
	}
	if !f.IsEnabled() || f.Descriptor().Kind != "test" {
		t.Error("metadata mismatch")
	}
}

func TestFakeIndexer_ErrAndHold(t *testing.T) {
	f := NewFakeIndexer("test", true)

	f.SetErr(errors.New("indexer down"))
	if _, err := f.Search(context.Background(), "q", indexer.SearchOptions{}); err == nil {
		t.Fatal("Search must propagate the injected error")
	}
	f.SetErr(nil)

	release := make(chan struct{})
	f.SetHold(release)
	done := make(chan error, 1)
	go func() {
		_, err := f.Search(context.Background(), "q", indexer.SearchOptions{})
		done <- err
	}()
	select {
	case <-done:
		t.Fatal("Search returned while held")
	default:
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("Search failed after release: %v", err)
	}
}

func TestHTTPIndexer_FixtureAndOutage(t *testing.T) {
	h := NewHTTPIndexer(t)
	h.SetBody("/search?q=matrix", "<html>fixture</html>")

	resp, err := h.Server.Client().Get(h.Server.URL + "/search?q=matrix")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}

	h.SetErr("/search?q=matrix")
	resp, _ = h.Server.Client().Get(h.Server.URL + "/search?q=matrix")
	resp.Body.Close()
	if resp.StatusCode != 500 {
		t.Errorf("expected 500 during outage, got %d", resp.StatusCode)
	}

	resp, _ = h.Server.Client().Get(h.Server.URL + "/missing")
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Errorf("expected 404 for unknown path, got %d", resp.StatusCode)
	}
}

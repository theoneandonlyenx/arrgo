package scrapers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

func TestNyaaNormalizesFeed(t *testing.T) {
	body, err := os.ReadFile("testdata/nyaa.xml")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var request *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request = r
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write(body)
	}))
	defer server.Close()

	adapter, err := NewNyaa(indexer.Configuration{Kind: "nyaa", BaseURL: server.URL, Timeout: time.Second})
	if err != nil {
		t.Fatalf("new adapter: %v", err)
	}
	results, err := adapter.Search(context.Background(), "example show", indexer.SearchOptions{Category: indexer.CategoryTV})
	if err != nil {
		t.Fatalf("search: %v", err)
	}

	if request.URL.Path != "/" || request.URL.Query().Get("page") != "rss" || request.URL.Query().Get("q") != "example show" || request.URL.Query().Get("c") != "1_0" {
		t.Errorf("search request = %s", request.URL.RequestURI())
	}

	// The third item has no infoHash and must be skipped; the first two share
	// a hash and must both be retained (duplicate hashes are not deduped here).
	if len(results) != 2 {
		t.Fatalf("result count = %d, want 2 (missing info hash must be skipped)", len(results))
	}
	first, second := results[0], results[1]

	if !strings.Contains(first.Magnet, "xt=urn:btih:0123456789abcdef0123456789abcdef01234567") {
		t.Errorf("magnet missing info hash: %q", first.Magnet)
	}
	for _, tracker := range nyaaTrackers {
		if !strings.Contains(first.Magnet, "tr="+url.QueryEscape(tracker)) {
			t.Errorf("magnet missing tracker %q: %q", tracker, first.Magnet)
		}
	}
	if !indexer.ValidMagnet(first.Magnet) {
		t.Errorf("invalid magnet: %q", first.Magnet)
	}
	if first.SizeBytes <= 0 {
		t.Errorf("first result lost size evidence: %#v", first)
	}
	if first.Seeds != 12 || first.ReportedSeeds == nil || *first.ReportedSeeds != 12 {
		t.Errorf("first result lost seed evidence: %#v", first)
	}
	if first.Leeches != 4 || first.ReportedLeeches == nil || *first.ReportedLeeches != 4 {
		t.Errorf("first result lost leech evidence: %#v", first)
	}
	if first.Verified == nil || !*first.Verified {
		t.Errorf("first result lost trusted evidence: %#v", first)
	}
	if first.PublishedAt == nil {
		t.Errorf("first result lost publish date: %#v", first)
	}
	if !strings.HasSuffix(first.SourceURL, "/view/1789051") {
		t.Errorf("source URL = %q", first.SourceURL)
	}

	if second.SizeBytes != 0 {
		t.Errorf("invalid size %q was not normalized: %#v", "N/A", second)
	}
	if second.Seeds != 0 || second.ReportedSeeds == nil || *second.ReportedSeeds != 0 {
		t.Errorf("negative seed claim was not normalized: %#v", second)
	}
	if second.Leeches != 0 || second.ReportedLeeches == nil || *second.ReportedLeeches != 0 {
		t.Errorf("negative leech claim was not normalized: %#v", second)
	}
	if second.Verified == nil || *second.Verified {
		t.Errorf("second result lost untrusted evidence: %#v", second)
	}
	if second.PublishedAt != nil {
		t.Errorf("invalid publish date was not normalized: %#v", second)
	}
}

func TestNyaaRequiresExplicitBaseURL(t *testing.T) {
	if _, err := NewNyaa(indexer.Configuration{Kind: "nyaa", Timeout: time.Second}); indexer.KindOf(err) != indexer.ErrKindInvalidConfiguration {
		t.Fatalf("build error = %v, want invalid_configuration", err)
	}
}

func TestNyaaRejectsUnsupportedCategoryBeforeRequest(t *testing.T) {
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer server.Close()
	adapter, err := NewNyaa(indexer.Configuration{Kind: "nyaa", BaseURL: server.URL, Timeout: time.Second})
	if err != nil {
		t.Fatalf("new adapter: %v", err)
	}
	_, err = adapter.Search(context.Background(), "example", indexer.SearchOptions{Category: "unsupported"})
	if indexer.KindOf(err) != indexer.ErrKindMalformed || called {
		t.Errorf("unsupported category error = %v, request called = %v", err, called)
	}
}

func TestNyaaDoesNotFollowRedirects(t *testing.T) {
	targetCalled := make(chan *http.Request, 1)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetCalled <- r
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", target.URL+"/redirect-target")
		w.WriteHeader(http.StatusFound)
	}))
	defer source.Close()

	adapter, err := NewNyaa(indexer.Configuration{Kind: "nyaa", BaseURL: source.URL, Timeout: time.Second})
	if err != nil {
		t.Fatalf("new adapter: %v", err)
	}
	_, err = adapter.Search(context.Background(), "example", indexer.SearchOptions{})
	if indexer.KindOf(err) != indexer.ErrKindUnavailable {
		t.Errorf("redirect error kind = %q, want unavailable; err = %v", indexer.KindOf(err), err)
	}
	select {
	case request := <-targetCalled:
		t.Errorf("redirect target received %s", request.URL)
	default:
	}
}

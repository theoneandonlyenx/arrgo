package indexer_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/scrapers"
)

func managedRegistry() indexer.Registry {
	return indexer.NewRegistry(map[string]indexer.Factory{
		"bitsearch":       scrapers.NewBitSearch,
		"torrentdownload": scrapers.NewTorrentDownload,
		"eztv":            scrapers.NewEZTV,
		"torznab":         scrapers.NewTorznab,
	})
}

func TestRegistryRejectsUnknownAndUnsafeConfiguration(t *testing.T) {
	factoryCalls := 0
	registry := indexer.NewRegistry(map[string]indexer.Factory{
		"bitsearch": func(indexer.Configuration) (indexer.Indexer, error) {
			factoryCalls++
			return nil, errors.New("factory must not be called")
		},
	})
	for _, configuration := range []indexer.Configuration{
		{Kind: "bitsearch", Timeout: time.Second},
		{Kind: "unknown", BaseURL: "https://indexer.example", Timeout: time.Second},
		{Kind: "bitsearch", BaseURL: "ftp://indexer.example", Timeout: time.Second},
		{Kind: "bitsearch", BaseURL: "https://key:secret@indexer.example/?token=secret", APIKey: "secret", Timeout: time.Second},
		{Kind: "bitsearch", BaseURL: "https://indexer.example", Timeout: 0},
	} {
		_, err := registry.Build(configuration)
		if indexer.KindOf(err) != indexer.ErrKindInvalidConfiguration {
			t.Errorf("Build(%q) kind = %q, want invalid_configuration; err = %v", configuration.Kind, indexer.KindOf(err), err)
		}
		if strings.Contains(err.Error(), "secret") {
			t.Errorf("Build(%q) leaked a credential: %v", configuration.Kind, err)
		}
		if factoryCalls != 0 {
			t.Errorf("Build(%q) invoked the factory %d times", configuration.Kind, factoryCalls)
		}
	}
}

func TestBitSearchUsesConfigurationAndContext(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "secret" {
			t.Errorf("x-api-key = %q, want configured key", r.Header.Get("x-api-key"))
		}
		<-r.Context().Done()
	}))
	defer server.Close()

	idx, err := managedRegistry().Build(indexer.Configuration{
		Kind: "bitsearch", BaseURL: server.URL, APIKey: "secret", Timeout: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("build indexer: %v", err)
	}
	_, err = idx.Search(context.Background(), "movie", indexer.SearchOptions{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Search error = %v, want context deadline exceeded", err)
	}
	if indexer.KindOf(err) != indexer.ErrKindTimeout {
		t.Errorf("Search error kind = %q, want timeout", indexer.KindOf(err))
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("Search error leaked API key: %v", err)
	}
}

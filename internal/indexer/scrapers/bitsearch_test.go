package scrapers

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBitSearch_Search(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/search" {
			t.Errorf("Expected path '/api/v1/search', got '%s'", r.URL.Path)
		}

		q := r.URL.Query()
		if q.Get("q") != "ubuntu" {
			t.Errorf("Expected query 'ubuntu', got '%s'", q.Get("q"))
		}
		if q.Get("sort") != "seeders" {
			t.Errorf("Expected sort 'seeders', got '%s'", q.Get("sort"))
		}
		if q.Get("page") != "1" {
			t.Errorf("Expected page '1', got '%s'", q.Get("page"))
		}
		if q.Get("category") != "2" {
			t.Errorf("Expected category '2', got '%s'", q.Get("category"))
		}

		if r.Header.Get("User-Agent") != "ArrGo/1.0" {
			t.Errorf("Expected User-Agent 'ArrGo/1.0', got '%s'", r.Header.Get("User-Agent"))
		}

		response := map[string]interface{}{
			"success": true,
			"query":   "ubuntu",
			"results": []map[string]interface{}{
				{
					"id":        "507f1f77bcf86cd799439011",
					"infohash":  "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2",
					"title":     "Ubuntu 22.04 LTS Desktop",
					"size":      3221225472, // 3 GB
					"category":  5,          // Numeric category matching real API
					"seeders":   1234,
					"leechers":  56,
					"verified":  true,
					"createdAt": "2024-01-15T10:30:00Z",
				},
				{
					"id":        "507f1f77bcf86cd799439012",
					"infohash":  "b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3",
					"title":     "Ubuntu 20.04 Server",
					"size":      1073741824, // 1 GB
					"category":  5,          // Numeric category matching real API
					"seeders":   567,
					"leechers":  23,
					"verified":  true,
					"createdAt": "2024-01-14T08:00:00Z",
				},
			},
			"pagination": map[string]interface{}{
				"page":       1,
				"perPage":    20,
				"total":      150,
				"totalPages": 8,
				"hasNext":    true,
				"hasPrev":    false,
			},
			"took": 23,
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(response)
	}))
	defer ts.Close()

	scraper, err := NewBitSearch(indexer.Configuration{Kind: "bitsearch", BaseURL: ts.URL, Timeout: time.Second})
	if err != nil {
		t.Fatalf("new scraper: %v", err)
	}

	results, err := scraper.Search(context.Background(), "ubuntu", indexer.SearchOptions{
		Category: indexer.CategoryMovies,
	})
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}

	if len(results) != 2 {
		t.Fatalf("Expected 2 results, got %d", len(results))
	}

	r1 := results[0]
	expectedName := "Ubuntu 22.04 LTS Desktop"
	if r1.Name != expectedName {
		t.Errorf("Expected Name '%s', got '%s'", expectedName, r1.Name)
	}
	if r1.Size != "3.00 GB" {
		t.Errorf("Expected Size '3.00 GB', got '%s'", r1.Size)
	}
	if r1.Seeds != 1234 {
		t.Errorf("Expected Seeds 1234, got %d", r1.Seeds)
	}
	if r1.Leeches != 56 {
		t.Errorf("Expected Leeches 56, got %d", r1.Leeches)
	}
	if r1.Magnet == "" {
		t.Error("Expected magnet link, got empty")
	}
	if r1.Source != "bitsearch" {
		t.Errorf("Expected Source 'bitsearch', got '%s'", r1.Source)
	}

	r2 := results[1]
	if r2.Name != "Ubuntu 20.04 Server" {
		t.Errorf("Expected Name 'Ubuntu 20.04 Server', got '%s'", r2.Name)
	}
	if r2.Size != "1.00 GB" {
		t.Errorf("Expected Size '1.00 GB', got '%s'", r2.Size)
	}
	if r2.Seeds != 567 {
		t.Errorf("Expected Seeds 567, got %d", r2.Seeds)
	}
}

func TestBitSearch_SearchWithAPIKey(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiKey := r.Header.Get("x-api-key")
		if apiKey != "test-api-key-123" {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}

		response := map[string]interface{}{
			"success": true,
			"query":   "test",
			"results": []map[string]interface{}{},
			"pagination": map[string]interface{}{
				"page":       1,
				"perPage":    20,
				"total":      0,
				"totalPages": 0,
				"hasNext":    false,
				"hasPrev":    false,
			},
			"took": 10,
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(response)
	}))
	defer ts.Close()

	scraper, err := NewBitSearch(indexer.Configuration{
		Kind: "bitsearch", BaseURL: ts.URL, APIKey: "test-api-key-123", Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("new scraper: %v", err)
	}

	results, err := scraper.Search(context.Background(), "test", indexer.SearchOptions{})
	if err != nil {
		t.Fatalf("Search with API key failed: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("empty response returned %d results", len(results))
	}
}

func TestBitSearchClassifiesProtocolFailures(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		contentType string
		body        string
		want        indexer.ErrorKind
	}{
		{name: "unauthorized", status: http.StatusUnauthorized, want: indexer.ErrKindUnauthorized},
		{name: "rate limited", status: http.StatusTooManyRequests, want: indexer.ErrKindRateLimited},
		{name: "malformed JSON", status: http.StatusOK, contentType: "application/json", body: "{", want: indexer.ErrKindMalformed},
		{name: "wrong content type", status: http.StatusOK, contentType: "text/html", body: "blocked", want: indexer.ErrKindMalformed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.contentType != "" {
					w.Header().Set("Content-Type", tt.contentType)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()

			idx, err := NewBitSearch(indexer.Configuration{Kind: "bitsearch", BaseURL: server.URL, APIKey: "secret", Timeout: time.Second})
			if err != nil {
				t.Fatalf("new scraper: %v", err)
			}
			_, err = idx.Search(context.Background(), "movie", indexer.SearchOptions{})
			if indexer.KindOf(err) != tt.want {
				t.Errorf("Search error kind = %q, want %q; err = %v", indexer.KindOf(err), tt.want, err)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Errorf("Search error leaked API key: %v", err)
			}
		})
	}
}

func TestBitSearchPropagatesCancellationAndProbeHeader(t *testing.T) {
	started := make(chan struct{}, 2)
	requestCancelled := make(chan struct{}, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "secret" {
			t.Errorf("x-api-key = %q, want configured key", r.Header.Get("x-api-key"))
		}
		started <- struct{}{}
		<-r.Context().Done()
		requestCancelled <- struct{}{}
	}))
	defer server.Close()

	idx, err := NewBitSearch(indexer.Configuration{Kind: "bitsearch", BaseURL: server.URL, APIKey: "secret", Timeout: time.Second})
	if err != nil {
		t.Fatalf("new scraper: %v", err)
	}
	assertBitSearchCancellation(t, started, requestCancelled, func(ctx context.Context) error {
		_, err := idx.Search(ctx, "movie", indexer.SearchOptions{})
		return err
	})
	assertBitSearchCancellation(t, started, requestCancelled, idx.Probe)
}

func assertBitSearchCancellation(t *testing.T, started, requestCancelled <-chan struct{}, request func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errs := make(chan error, 1)
	go func() { errs <- request(ctx) }()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request did not reach the server")
	}
	cancel()

	select {
	case err := <-errs:
		if !errors.Is(err, context.Canceled) || indexer.KindOf(err) != indexer.ErrKindCancelled {
			t.Errorf("request cancellation = %v, kind = %q", err, indexer.KindOf(err))
		}
	case <-time.After(time.Second):
		t.Fatal("request did not return after cancellation")
	}
	select {
	case <-requestCancelled:
	case <-time.After(time.Second):
		t.Fatal("server request context was not cancelled")
	}
}

func TestBitSearchRejectsDifferentAdapterKind(t *testing.T) {
	_, err := NewBitSearch(indexer.Configuration{
		Kind: "torrentdownload", BaseURL: "https://indexer.example", Timeout: time.Second,
	})
	if indexer.KindOf(err) != indexer.ErrKindInvalidConfiguration {
		t.Errorf("NewBitSearch error kind = %q, want invalid_configuration; err = %v", indexer.KindOf(err), err)
	}
}

func TestBitSearchCategoryFilter(t *testing.T) {
	for _, test := range []struct {
		category string
		want     string
		sent     bool
	}{
		{indexer.CategoryMovies, "2", true},
		{indexer.CategoryTV, "", false},
	} {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got, sent := r.URL.Query()["category"]
			if sent != test.sent || sent && got[0] != test.want {
				t.Errorf("%s search sent category %v, want %q (sent=%v)", test.category, got, test.want, test.sent)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"results":[]}`))
		}))
		scraper, err := NewBitSearch(indexer.Configuration{Kind: "bitsearch", BaseURL: ts.URL, Timeout: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := scraper.Search(context.Background(), "Running Man 829", indexer.SearchOptions{Category: test.category}); err != nil {
			t.Fatal(err)
		}
		ts.Close()
	}
}

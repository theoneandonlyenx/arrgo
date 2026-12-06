package scrapers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

const emptyTorznabFeed = `<?xml version="1.0"?><rss version="2.0"><channel></channel></rss>`

func readTorznabFixture(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return string(body)
}

func newTorznabFixture(t *testing.T, caps string, feed func(url.Values) string) (indexer.Indexer, func() []url.Values) {
	t.Helper()
	var mu sync.Mutex
	var requests []url.Values
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		query := request.URL.Query()
		mu.Lock()
		requests = append(requests, query)
		mu.Unlock()
		body := caps
		if query.Get("t") != "caps" {
			body = feed(query)
		}
		if body == "" {
			writer.WriteHeader(http.StatusInternalServerError)
			return
		}
		writer.Header().Set("Content-Type", "application/xml")
		_, _ = writer.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	adapter, err := NewTorznab(indexer.Configuration{Kind: "torznab", BaseURL: server.URL + "/api", APIKey: "secret", Timeout: time.Second})
	if err != nil {
		t.Fatalf("new adapter: %v", err)
	}
	return adapter, func() []url.Values {
		mu.Lock()
		defer mu.Unlock()
		return append([]url.Values(nil), requests...)
	}
}

func countTorznabRequests(requests []url.Values, kind string) int {
	count := 0
	for _, request := range requests {
		if request.Get("t") == kind {
			count++
		}
	}
	return count
}

func TestTorznabBuildsStructuredRequestsFromCapabilities(t *testing.T) {
	withIDs := readTorznabFixture(t, "testdata/torznab_caps_ids.xml")
	textOnly := readTorznabFixture(t, "testdata/torznab_caps_text.xml")
	feed := readTorznabFixture(t, "testdata/torznab_ids.xml")
	tests := []struct {
		name    string
		caps    string
		query   string
		options indexer.SearchOptions
		want    map[string]string
	}{
		{
			name: "movie by IMDb ID", caps: withIDs, query: "Fixture Film 1999",
			options: indexer.SearchOptions{Category: indexer.CategoryMovies, MediaKind: "movie", ImdbID: "tt0133093", TmdbID: 603},
			want:    map[string]string{"t": "movie", "imdbid": "0133093", "cat": "2000"},
		},
		{
			name: "movie by TMDb ID", caps: withIDs, query: "Fixture Film 1999",
			options: indexer.SearchOptions{Category: indexer.CategoryMovies, MediaKind: "movie", TmdbID: 603},
			want:    map[string]string{"t": "movie", "tmdbid": "603", "cat": "2000"},
		},
		{
			name: "movie without ID support", caps: textOnly, query: "Fixture Film 1999",
			options: indexer.SearchOptions{Category: indexer.CategoryMovies, MediaKind: "movie", ImdbID: "tt0133093"},
			want:    map[string]string{"t": "search", "q": "Fixture Film 1999", "cat": "2000"},
		},
		{
			name: "episode prefers TVDB ID", caps: withIDs, query: "Fixture Show S02E05",
			options: indexer.SearchOptions{Category: indexer.CategoryTV, MediaKind: "episode", ImdbID: "tt0386676", TvdbID: 73244, Season: 2, Episode: 5},
			want:    map[string]string{"t": "tvsearch", "tvdbid": "73244", "season": "2", "ep": "5", "cat": "5000"},
		},
		{
			name: "episode by IMDb ID", caps: withIDs, query: "Fixture Show S02E05",
			options: indexer.SearchOptions{Category: indexer.CategoryTV, MediaKind: "episode", ImdbID: "tt0386676", TmdbID: 2316, Season: 2, Episode: 5},
			want:    map[string]string{"t": "tvsearch", "imdbid": "0386676", "season": "2", "ep": "5", "cat": "5000"},
		},
		{
			name: "episode text without usable ID", caps: textOnly, query: "Fixture Show S02E05",
			options: indexer.SearchOptions{Category: indexer.CategoryTV, MediaKind: "episode", TvdbID: 73244, Season: 2, Episode: 5},
			want:    map[string]string{"t": "tvsearch", "q": "Fixture Show", "season": "2", "ep": "5", "cat": "5000"},
		},
		{
			name: "season without episode", caps: withIDs, query: "Fixture Show S02",
			options: indexer.SearchOptions{Category: indexer.CategoryTV, MediaKind: "episode", TvdbID: 73244, Season: 2},
			want:    map[string]string{"t": "tvsearch", "tvdbid": "73244", "season": "2", "cat": "5000"},
		},
		{
			name: "bare title without season or episode", caps: withIDs, query: "Fixture Show",
			options: indexer.SearchOptions{Category: indexer.CategoryTV, MediaKind: "episode", TvdbID: 73244},
			want:    map[string]string{"t": "search", "q": "Fixture Show", "cat": "5000"},
		},
		{
			name: "special keeps season zero", caps: withIDs, query: "Fixture Show S00E02",
			options: indexer.SearchOptions{Category: indexer.CategoryTV, MediaKind: "episode", TvdbID: 73244, Episode: 2},
			want:    map[string]string{"t": "tvsearch", "tvdbid": "73244", "season": "0", "ep": "2", "cat": "5000"},
		},
		{
			name: "no media kind", caps: withIDs, query: "Fixture Film",
			options: indexer.SearchOptions{Category: indexer.CategoryMovies, ImdbID: "tt0133093"},
			want:    map[string]string{"t": "search", "q": "Fixture Film", "cat": "2000"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			adapter, requests := newTorznabFixture(t, test.caps, func(url.Values) string { return feed })
			results, err := adapter.Search(context.Background(), test.query, test.options)
			if err != nil || len(results) != 2 {
				t.Fatalf("results=%#v err=%v", results, err)
			}
			got := requests()
			wantCaps := 0
			if test.options.MediaKind != "" {
				wantCaps = 1
			}
			if len(got) != wantCaps+1 || countTorznabRequests(got, "caps") != wantCaps {
				t.Fatalf("requests = %v", got)
			}
			search := got[len(got)-1]
			test.want["limit"] = "100"
			test.want["offset"] = "0"
			test.want["apikey"] = "secret"
			for _, key := range []string{"t", "q", "imdbid", "tmdbid", "tvdbid", "season", "ep", "cat", "limit", "offset", "apikey"} {
				if search.Get(key) != test.want[key] || search.Has(key) != (test.want[key] != "") {
					t.Errorf("%s = %q, want %q (request %v)", key, search.Get(key), test.want[key], search)
				}
			}
		})
	}
}

func TestTorznabMapsInfoHashOnlyItemsAndExternalIDs(t *testing.T) {
	feed := readTorznabFixture(t, "testdata/torznab_ids.xml")
	adapter, _ := newTorznabFixture(t, "", func(url.Values) string { return feed })
	results, err := adapter.Search(context.Background(), "Fixture", indexer.SearchOptions{Category: indexer.CategoryMovies})
	if err != nil || len(results) != 2 {
		t.Fatalf("results=%#v err=%v", results, err)
	}
	hashOnly, magnetItem := results[0], results[1]
	if !indexer.ValidMagnet(hashOnly.Magnet) || !strings.Contains(hashOnly.Magnet, "urn:btih:89abcdef0123456789abcdef0123456789abcdef") || !strings.Contains(hashOnly.Magnet, "dn=Fixture+Film") {
		t.Errorf("info-hash magnet = %q", hashOnly.Magnet)
	}
	if hashOnly.ImdbID != "tt0133093" || hashOnly.TmdbID != 603 || hashOnly.TvdbID != 0 || hashOnly.Seeds != 7 {
		t.Errorf("info-hash item = %#v", hashOnly)
	}
	if !strings.Contains(magnetItem.Magnet, "fedcba9876543210fedcba9876543210fedcba98") || magnetItem.ImdbID != "tt0386676" || magnetItem.TvdbID != 73244 || magnetItem.TmdbID != 0 {
		t.Errorf("magnet item = %#v", magnetItem)
	}
}

func TestTorznabStructuredSearchWithoutResultsFallsBackToText(t *testing.T) {
	caps := readTorznabFixture(t, "testdata/torznab_caps_ids.xml")
	feed := readTorznabFixture(t, "testdata/torznab_ids.xml")
	adapter, requests := newTorznabFixture(t, caps, func(query url.Values) string {
		if query.Get("t") == "search" {
			return feed
		}
		return emptyTorznabFeed
	})
	results, err := adapter.Search(context.Background(), "Fixture Film 1999", indexer.SearchOptions{Category: indexer.CategoryMovies, MediaKind: "movie", ImdbID: "tt0133093", Page: 2})
	if err != nil || len(results) != 2 {
		t.Fatalf("results=%#v err=%v", results, err)
	}
	got := requests()
	if len(got) != 3 || got[1].Get("t") != "movie" || got[2].Get("t") != "search" || got[2].Get("q") != "Fixture Film 1999" {
		t.Fatalf("requests = %v", got)
	}
	for _, request := range got[1:] {
		if request.Get("offset") != "100" || request.Get("limit") != "100" || request.Get("cat") != "2000" {
			t.Errorf("paged request = %v", request)
		}
	}
}

func TestTorznabPagesByHundred(t *testing.T) {
	adapter, requests := newTorznabFixture(t, "", func(url.Values) string { return emptyTorznabFeed })
	for _, page := range []int{1, 2, 3} {
		if _, err := adapter.Search(context.Background(), "Fixture", indexer.SearchOptions{Category: indexer.CategoryTV, Page: page, Limit: 25}); err != nil {
			t.Fatalf("page %d: %v", page, err)
		}
	}
	got := requests()
	for i, want := range []string{"0", "100", "200"} {
		if got[i].Get("offset") != want || got[i].Get("limit") != "100" {
			t.Errorf("page %d request = %v", i+1, got[i])
		}
	}
}

func TestTorznabCapabilitiesFailureFallsBackToText(t *testing.T) {
	feed := readTorznabFixture(t, "testdata/torznab_ids.xml")
	adapter, requests := newTorznabFixture(t, "", func(url.Values) string { return feed })
	results, err := adapter.Search(context.Background(), "Fixture Show S02E05", indexer.SearchOptions{Category: indexer.CategoryTV, MediaKind: "episode", TvdbID: 73244, Season: 2, Episode: 5})
	if err != nil || len(results) != 2 {
		t.Fatalf("results=%#v err=%v", results, err)
	}
	got := requests()
	if len(got) != 2 || got[0].Get("t") != "caps" || got[1].Get("t") != "search" || got[1].Get("q") != "Fixture Show S02E05" {
		t.Fatalf("requests = %v", got)
	}
}

func TestTorznabHangingCapabilitiesStillAllowTextFallback(t *testing.T) {
	feed := readTorznabFixture(t, "testdata/torznab_ids.xml")
	var mu sync.Mutex
	capsRequests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Query().Get("t") == "caps" {
			mu.Lock()
			capsRequests++
			mu.Unlock()
			<-request.Context().Done()
			return
		}
		writer.Header().Set("Content-Type", "application/xml")
		_, _ = writer.Write([]byte(feed))
	}))
	defer server.Close()
	timeout := 400 * time.Millisecond
	adapter, err := NewTorznab(indexer.Configuration{Kind: "torznab", BaseURL: server.URL, APIKey: "secret", Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	options := indexer.SearchOptions{Category: indexer.CategoryMovies, MediaKind: "movie", ImdbID: "tt0133093"}
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		results, err := adapter.Search(ctx, "Fixture Film 1999", options)
		cancel()
		if err != nil || len(results) != 2 {
			t.Fatalf("search %d results=%#v err=%v", i+1, results, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if capsRequests != 1 {
		t.Fatalf("caps requests = %d, want 1", capsRequests)
	}
}

func TestTorznabTreatsNonCapsDocumentAsFailure(t *testing.T) {
	feed := readTorznabFixture(t, "testdata/torznab_ids.xml")
	adapter, requests := newTorznabFixture(t, `<?xml version="1.0"?><error code="100" description="Incorrect user credentials"/>`, func(url.Values) string { return feed })
	options := indexer.SearchOptions{Category: indexer.CategoryTV, MediaKind: "episode", TvdbID: 73244, Season: 2, Episode: 5}
	for i := 0; i < 2; i++ {
		if results, err := adapter.Search(context.Background(), "Fixture Show S02E05", options); err != nil || len(results) != 2 {
			t.Fatalf("search %d results=%#v err=%v", i+1, results, err)
		}
	}
	got := requests()
	if countTorznabRequests(got, "caps") != 1 || countTorznabRequests(got, "search") != 2 || countTorznabRequests(got, "tvsearch") != 0 {
		t.Fatalf("requests = %v", got)
	}
}

func TestTorznabParsesTextSearchCapability(t *testing.T) {
	adapter, _ := newTorznabFixture(t, readTorznabFixture(t, "testdata/torznab_caps_ids.xml"), func(url.Values) string { return emptyTorznabFeed })
	caps, ok := adapter.(*Torznab).capabilities(context.Background())
	if !ok || !caps.Searching.Search.supports("q") || caps.Searching.Search.supports("imdbid") || !caps.Searching.Movie.supports("tmdbid") {
		t.Fatalf("caps = %#v, ok = %v", caps, ok)
	}
}

func TestTorznabCachesCapabilities(t *testing.T) {
	caps := readTorznabFixture(t, "testdata/torznab_caps_ids.xml")
	feed := readTorznabFixture(t, "testdata/torznab_ids.xml")
	adapter, requests := newTorznabFixture(t, caps, func(url.Values) string { return feed })
	options := indexer.SearchOptions{Category: indexer.CategoryMovies, MediaKind: "movie", ImdbID: "tt0133093"}
	for i := 0; i < 2; i++ {
		if _, err := adapter.Search(context.Background(), "Fixture Film 1999", options); err != nil {
			t.Fatal(err)
		}
	}
	if got := requests(); countTorznabRequests(got, "caps") != 1 || countTorznabRequests(got, "movie") != 2 {
		t.Fatalf("requests = %v", got)
	}
}

func TestTorznabMapsIndexerFlags(t *testing.T) {
	const hash = "89abcdef0123456789abcdef0123456789abcdef"
	feed := `<?xml version="1.0"?><rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel>` +
		`<item><title>Flagged</title><guid>g1</guid><torznab:attr name="infohash" value="` + hash + `"/><torznab:attr name="downloadvolumefactor" value="0.750"/><torznab:attr name="uploadvolumefactor" value="2.0"/><torznab:attr name="tag" value="Internal"/></item>` +
		`<item><title>Plain</title><guid>g2</guid><torznab:attr name="infohash" value="fedcba9876543210fedcba9876543210fedcba98"/><torznab:attr name="downloadvolumefactor" value="1"/></item>` +
		`</channel></rss>`
	adapter, _ := newTorznabFixture(t, "", func(url.Values) string { return feed })
	results, err := adapter.Search(context.Background(), "Fixture", indexer.SearchOptions{Category: indexer.CategoryMovies})
	if err != nil || len(results) != 2 {
		t.Fatalf("results=%#v err=%v", results, err)
	}
	if got := strings.Join(results[0].IndexerFlags, ","); got != "freeleech25,doubleupload,internal" || results[1].IndexerFlags != nil {
		t.Errorf("flags = %q / %v", got, results[1].IndexerFlags)
	}
}

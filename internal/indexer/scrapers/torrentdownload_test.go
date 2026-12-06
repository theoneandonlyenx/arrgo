package scrapers

import (
	"context"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTorrentDownload_Search(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("search") != "final destination" {
			t.Errorf("Expected query 'final destination', got '%s'", q.Get("search"))
		}
		if r.URL.Path != "/rss.xml" || q.Get("type") != "search" || q.Get("cid") != "4" {
			t.Errorf("Expected /rss.xml?type=search&cid=4, got %s", r.URL.RequestURI())
		}

		w.Header().Set("Content-Type", "text/html; charset=UTF-8")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="iso-8859-1"?>
<rss version="2.0"><channel>
  <item>
    <title>The.Final.Destination.Thrill-Ogy[2006]DvDrip-aXXo</title>
    <pubDate>Thu, 02 Jan 2025 03:04:05 +0200</pubDate>
    <link>/torrent/99</link>
    <size>2202009600</size>
    <seeders>155</seeders>
    <leechers>97</leechers>
    <info_hash>ED3D8E7F4847C757887B3CD51DB79C681D5FBF3B</info_hash>
  </item>
</channel></rss>`))
	}))
	defer ts.Close()

	scraper, err := NewTorrentDownload(indexer.Configuration{Kind: "torrentdownload", BaseURL: ts.URL, Timeout: time.Second})
	if err != nil {
		t.Fatalf("new scraper: %v", err)
	}

	results, err := scraper.Search(context.Background(), "final destination", indexer.SearchOptions{})
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}

	if len(results) != 1 {
		t.Fatalf("Expected 1 result, got %d", len(results))
	}
	r1 := results[0]
	expectedName := "The.Final.Destination.Thrill-Ogy[2006]DvDrip-aXXo"
	if r1.Name != expectedName {
		t.Errorf("Expected Name '%s', got '%s'", expectedName, r1.Name)
	}
	if r1.SizeBytes != 2202009600 {
		t.Errorf("Expected SizeBytes 2202009600, got %d", r1.SizeBytes)
	}
	if r1.Size == "" {
		t.Error("Expected a formatted size label, got empty")
	}
	if r1.Seeds != 155 {
		t.Errorf("Expected Seeds 155, got %d", r1.Seeds)
	}
	if r1.Leeches != 97 {
		t.Errorf("Expected Leeches 97, got %d", r1.Leeches)
	}
	if !strings.HasSuffix(r1.SourceURL, "/torrent/99") {
		t.Errorf("Expected relative link resolved against the base, got %q", r1.SourceURL)
	}

	expectedHash := "ED3D8E7F4847C757887B3CD51DB79C681D5FBF3B"
	if r1.Magnet != "magnet:?xt=urn:btih:"+expectedHash+"&dn=The.Final.Destination.Thrill-Ogy%5B2006%5DDvDrip-aXXo" {
		t.Errorf("Unexpected Magnet link: %s", r1.Magnet)
	}
}

func TestTorrentDownload_CategoryMapsToRSSID(t *testing.T) {
	tests := []struct {
		category string
		cid      string
	}{
		{indexer.CategoryMovies, "4"},
		{indexer.CategoryTV, "8"},
	}
	for _, tt := range tests {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got := r.URL.Query().Get("cid"); got != tt.cid {
				t.Errorf("For category %s, expected cid '%s', got '%s'", tt.category, tt.cid, got)
			}
			if r.URL.Path != "/rss.xml" || r.URL.Query().Get("type") != "search" {
				t.Errorf("request = %s, want /rss.xml?type=search", r.URL.RequestURI())
			}
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = w.Write([]byte("<rss><channel></channel></rss>"))
		}))

		scraper, err := NewTorrentDownload(indexer.Configuration{Kind: "torrentdownload", BaseURL: ts.URL, Timeout: time.Second})
		if err != nil {
			t.Fatalf("new scraper: %v", err)
		}

		_, _ = scraper.Search(context.Background(), "test", indexer.SearchOptions{Category: tt.category})
		ts.Close()
	}
}

func TestTorrentDownloadParsesEvidenceFromDescription(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(`<rss version="2.0"><channel>
  <item>
    <title>Legacy Item</title>
    <link>https://torrentdownload.example/torrent/7</link>
    <description><![CDATA[Size: 1.5 GiB Seeds: 12, Peers: 4 Hash: 0123456789abcdef0123456789abcdef01234567]]></description>
  </item>
</channel></rss>`))
	}))
	defer ts.Close()

	scraper, err := NewTorrentDownload(indexer.Configuration{Kind: "torrentdownload", BaseURL: ts.URL, Timeout: time.Second})
	if err != nil {
		t.Fatalf("new scraper: %v", err)
	}
	results, err := scraper.Search(context.Background(), "legacy", indexer.SearchOptions{})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 1 || results[0].Seeds != 12 || results[0].Leeches != 4 || !strings.Contains(results[0].Magnet, "0123456789abcdef0123456789abcdef01234567") {
		t.Fatalf("description evidence not parsed: %#v", results)
	}
}

func TestTorrentDownloadUsesCookieAndReturnsValidEmpty(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "session=secret" {
			t.Errorf("Cookie = %q, want configured cookie", r.Header.Get("Cookie"))
		}
		if r.Header.Get("User-Agent") == "" {
			t.Error("missing user agent")
		}
		if r.Method != http.MethodGet || r.URL.Path != "/rss.xml" {
			t.Fatalf("Search request = %s %s, want GET /rss.xml", r.Method, r.URL.RequestURI())
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte("<rss><channel></channel></rss>"))
	}))
	defer server.Close()

	idx, err := NewTorrentDownload(indexer.Configuration{Kind: "torrentdownload", BaseURL: server.URL, Cookie: "session=secret", Timeout: time.Second})
	if err != nil {
		t.Fatalf("new scraper: %v", err)
	}
	results, err := idx.Search(context.Background(), "movie", indexer.SearchOptions{})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("empty response returned %d results", len(results))
	}
}

func TestTorrentDownloadProbeUsesSearchProtocol(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "session=secret" {
			t.Errorf("Cookie = %q, want configured cookie", r.Header.Get("Cookie"))
		}
		if r.Method != http.MethodGet {
			t.Fatalf("Probe request method = %s, want GET", r.Method)
		}
		if r.URL.Path != "/rss.xml" || r.URL.Query().Get("type") != "search" || r.URL.Query().Get("cid") != "4" || r.URL.Query().Get("search") != "arrgo-healthcheck" {
			t.Fatalf("Probe target = %s, want /rss.xml?type=search&cid=4&search=arrgo-healthcheck", r.URL.RequestURI())
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte("<rss><channel></channel></rss>"))
	}))
	defer server.Close()

	idx, err := NewTorrentDownload(indexer.Configuration{Kind: "torrentdownload", BaseURL: server.URL, Cookie: "session=secret", Timeout: time.Second})
	if err != nil {
		t.Fatalf("new scraper: %v", err)
	}
	if err := idx.Probe(context.Background()); err != nil {
		t.Fatalf("Probe: %v", err)
	}
}

func TestTorrentDownloadAcceptsMislabeledRSSAndRejectsUnrelatedHTML(t *testing.T) {
	for _, test := range []struct {
		name, body string
		wantErr    indexer.ErrorKind
	}{
		{name: "mislabeled RSS", body: "<rss><channel></channel></rss>"},
		{name: "unrelated HTML", body: "<html><body>landing page</body></html>", wantErr: indexer.ErrKindMalformed},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte(test.body))
			}))
			defer server.Close()
			idx, err := NewTorrentDownload(indexer.Configuration{Kind: "torrentdownload", BaseURL: server.URL, Timeout: time.Second})
			if err != nil {
				t.Fatalf("new scraper: %v", err)
			}
			_, err = idx.Search(context.Background(), "movie", indexer.SearchOptions{})
			if indexer.KindOf(err) != test.wantErr {
				t.Errorf("Search error kind = %q, want %q; err = %v", indexer.KindOf(err), test.wantErr, err)
			}
		})
	}
}

func TestTorrentDownloadClassifiesProtocolFailuresAndCancellation(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		contentType string
		body        string
		want        indexer.ErrorKind
	}{
		{name: "unauthorized", status: http.StatusForbidden, want: indexer.ErrKindUnauthorized},
		{name: "rate limited", status: http.StatusTooManyRequests, want: indexer.ErrKindRateLimited},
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

			idx, err := NewTorrentDownload(indexer.Configuration{Kind: "torrentdownload", BaseURL: server.URL, Cookie: "session=secret", Timeout: time.Second})
			if err != nil {
				t.Fatalf("new scraper: %v", err)
			}
			_, err = idx.Search(context.Background(), "movie", indexer.SearchOptions{})
			if indexer.KindOf(err) != tt.want {
				t.Errorf("Search error kind = %q, want %q; err = %v", indexer.KindOf(err), tt.want, err)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Errorf("Search error leaked cookie: %v", err)
			}
		})
	}

	started := make(chan struct{}, 2)
	requestCancelled := make(chan struct{}, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
		requestCancelled <- struct{}{}
	}))
	defer server.Close()
	idx, err := NewTorrentDownload(indexer.Configuration{Kind: "torrentdownload", BaseURL: server.URL, Timeout: time.Second})
	if err != nil {
		t.Fatalf("new scraper: %v", err)
	}
	assertTorrentDownloadCancellation(t, started, requestCancelled, func(ctx context.Context) error {
		_, err := idx.Search(ctx, "movie", indexer.SearchOptions{})
		return err
	})
	assertTorrentDownloadCancellation(t, started, requestCancelled, idx.Probe)
}

func assertTorrentDownloadCancellation(t *testing.T, started, requestCancelled <-chan struct{}, request func(context.Context) error) {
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
		if indexer.KindOf(err) != indexer.ErrKindCancelled {
			t.Errorf("request cancellation kind = %q, err = %v", indexer.KindOf(err), err)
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

func TestTorrentDownloadRejectsDifferentAdapterKind(t *testing.T) {
	_, err := NewTorrentDownload(indexer.Configuration{
		Kind: "bitsearch", BaseURL: "https://indexer.example", Timeout: time.Second,
	})
	if indexer.KindOf(err) != indexer.ErrKindInvalidConfiguration {
		t.Errorf("NewTorrentDownload error kind = %q, want invalid_configuration; err = %v", indexer.KindOf(err), err)
	}
}

func TestTorrentDownloadDecodesTitlesInTheirRealCharset(t *testing.T) {
	for _, test := range []struct {
		name  string
		title []byte
		want  string
	}{
		{"UTF-8 despite the iso-8859-1 label", []byte("런닝맨 Running Man E829 中字"), "런닝맨 Running Man E829 中字"},
		{"real Latin-1", []byte{'A', 'm', 0xE9, 'l', 'i', 'e', '.', '2', '0', '0', '1'}, "Amélie.2001"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/xml")
				body := append([]byte(`<?xml version="1.0" encoding="iso-8859-1"?><rss version="2.0"><channel><item><title>`), test.title...)
				body = append(body, []byte(`</title><size>1000</size><seeders>1</seeders><info_hash>ED3D8E7F4847C757887B3CD51DB79C681D5FBF3B</info_hash></item></channel></rss>`)...)
				_, _ = w.Write(body)
			}))
			defer ts.Close()
			scraper, err := NewTorrentDownload(indexer.Configuration{Kind: "torrentdownload", BaseURL: ts.URL, Timeout: time.Second})
			if err != nil {
				t.Fatal(err)
			}
			results, err := scraper.Search(context.Background(), "x", indexer.SearchOptions{Category: indexer.CategoryTV})
			if err != nil || len(results) != 1 {
				t.Fatalf("results = %v, %v", results, err)
			}
			if results[0].Name != test.want {
				t.Fatalf("name = %q, want %q", results[0].Name, test.want)
			}
		})
	}
}

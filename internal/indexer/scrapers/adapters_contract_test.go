package scrapers

import (
	"context"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestAdapterFixturesNormalizeCandidates(t *testing.T) {
	tests := []struct {
		name        string
		fixture     string
		contentType string
		category    string
		sourcePath  string
		newAdapter  func(string) (indexer.Indexer, error)
		check       func(*testing.T, *http.Request)
	}{
		{
			name: "BitSearch", fixture: "testdata/bitsearch.json", contentType: "application/json", category: indexer.CategoryMovies, sourcePath: "/torrent/1",
			newAdapter: func(endpoint string) (indexer.Indexer, error) {
				return NewBitSearch(indexer.Configuration{Kind: "bitsearch", BaseURL: endpoint, Timeout: time.Second})
			},
			check: func(t *testing.T, request *http.Request) {
				if request.URL.Path != "/api/v1/search" || request.URL.Query().Get("category") != "2" || request.URL.Query().Get("page") != "2" || request.URL.Query().Get("limit") != "25" {
					t.Errorf("search request = %s", request.URL.RequestURI())
				}
			},
		},
		{
			name: "TorrentDownload", fixture: "testdata/torrentdownload.xml", contentType: "application/rss+xml", category: indexer.CategoryMovies, sourcePath: "/torrent/1",
			newAdapter: func(endpoint string) (indexer.Indexer, error) {
				return NewTorrentDownload(indexer.Configuration{Kind: "torrentdownload", BaseURL: endpoint, Timeout: time.Second})
			},
			check: func(t *testing.T, request *http.Request) {
				if request.URL.Path != "/rss.xml" || request.URL.Query().Get("type") != "search" || request.URL.Query().Get("cid") != "4" || request.URL.Query().Get("search") != "example" {
					t.Errorf("search request = %s", request.URL.RequestURI())
				}
			},
		},
		{
			name: "EZTV", fixture: "testdata/eztv.html", contentType: "text/html", category: indexer.CategoryTV, sourcePath: "/shows/1",
			newAdapter: func(endpoint string) (indexer.Indexer, error) {
				return NewEZTV(indexer.Configuration{Kind: "eztv", BaseURL: endpoint, Timeout: time.Second})
			},
			check: func(t *testing.T, request *http.Request) {
				if request.URL.Path != "/search/example" || request.URL.Query().Get("page") != "2" || request.URL.Query().Get("limit") != "25" {
					t.Errorf("search request = %s", request.URL.RequestURI())
				}
			},
		},
		{
			name: "Torznab", fixture: "testdata/torznab.xml", contentType: "application/xml", category: indexer.CategoryTV, sourcePath: "/torrent/1",
			newAdapter: func(endpoint string) (indexer.Indexer, error) {
				return NewTorznab(indexer.Configuration{Kind: "torznab", BaseURL: endpoint + "/api", APIKey: "secret", Timeout: time.Second})
			},
			check: func(t *testing.T, request *http.Request) {
				if request.URL.Path != "/api" || request.URL.Query().Get("cat") != "5000" || request.URL.Query().Get("t") != "search" || request.URL.Query().Get("offset") != "100" || request.URL.Query().Get("limit") != "100" || request.URL.Query().Get("apikey") != "secret" {
					t.Errorf("search request = %s", request.URL.RequestURI())
				}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body, err := os.ReadFile(test.fixture)
			if err != nil {
				t.Fatalf("read fixture: %v", err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				test.check(t, request)
				writer.Header().Set("Content-Type", test.contentType)
				_, _ = writer.Write(body)
			}))
			defer server.Close()
			adapter, err := test.newAdapter(server.URL)
			if err != nil {
				t.Fatalf("new adapter: %v", err)
			}
			results, err := adapter.Search(context.Background(), "example", indexer.SearchOptions{Category: test.category, Page: 2, Limit: 25})
			if err != nil {
				t.Fatalf("search: %v", err)
			}
			if len(results) != 2 {
				t.Fatalf("result count = %d, want 2; missing magnets must be skipped and duplicate hashes retained", len(results))
			}
			for _, result := range results {
				if result.Source == "" || result.SourceURL == "" || result.Category != test.category || !indexer.ValidMagnet(result.Magnet) || result.PublishedAt == nil || result.Tracker != "public" || result.Uploader != "release-group" || result.ReportedSeeds == nil {
					t.Errorf("incomplete normalized candidate: %#v", result)
				}
			}
			first, second := results[0], results[1]
			if strings.Contains(first.SourceURL, "secret") || strings.Contains(first.SourceURL, "?") || !strings.HasSuffix(first.SourceURL, test.sourcePath) {
				t.Errorf("credential-bearing provenance = %q", first.SourceURL)
			}
			if !strings.Contains(first.Magnet, "0123456789abcdef0123456789abcdef01234567") || !strings.Contains(second.Magnet, "0123456789abcdef0123456789abcdef01234567") {
				t.Errorf("duplicate hash was not preserved: %q, %q", first.Magnet, second.Magnet)
			}
			if first.SizeBytes <= 0 || first.Seeds != 12 {
				t.Errorf("first result lost evidence: %#v", first)
			}
			if test.name == "TorrentDownload" && first.Verified != nil {
				t.Errorf("TorrentDownload invented verification evidence: %#v", first)
			} else if test.name != "TorrentDownload" && (first.Verified == nil || !*first.Verified) {
				t.Errorf("first result lost verification evidence: %#v", first)
			}
			if test.name != "EZTV" && (first.Leeches != 4 || first.ReportedLeeches == nil || *first.ReportedLeeches != 4) {
				t.Errorf("first result lost leech evidence: %#v", first)
			}
			if (test.name == "BitSearch" || test.name == "Torznab") && second.SizeBytes != 0 {
				t.Errorf("invalid source size was not normalized: %#v", second)
			}
			if (test.name == "TorrentDownload" || test.name == "EZTV") && second.SizeBytes <= 0 {
				t.Errorf("valid source size was not normalized: %#v", second)
			}
			if second.Seeds != 0 || second.ReportedSeeds == nil || *second.ReportedSeeds != 0 {
				t.Errorf("invalid source claims were not normalized: %#v", second)
			}
			if test.name == "TorrentDownload" && second.Verified != nil {
				t.Errorf("TorrentDownload invented verification evidence: %#v", second)
			} else if test.name != "TorrentDownload" && (second.Verified == nil || *second.Verified) {
				t.Errorf("invalid source verification was not normalized: %#v", second)
			}
			if test.name != "EZTV" && (second.Leeches != 0 || second.ReportedLeeches == nil || *second.ReportedLeeches != 0) {
				t.Errorf("invalid source leech claim was not normalized: %#v", second)
			}
		})
	}
}

func TestTorznabDoesNotFollowRedirects(t *testing.T) {
	targetCalled := make(chan *http.Request, 1)
	target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		targetCalled <- request
		writer.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Query().Get("apikey") != "secret" {
			t.Errorf("source API key = %q", request.URL.Query().Get("apikey"))
		}
		writer.Header().Set("Location", target.URL+"/redirect-target")
		writer.WriteHeader(http.StatusFound)
	}))
	defer source.Close()

	adapter, err := NewTorznab(indexer.Configuration{Kind: "torznab", BaseURL: source.URL, APIKey: "secret", Timeout: time.Second})
	if err != nil {
		t.Fatalf("new adapter: %v", err)
	}
	_, err = adapter.Search(context.Background(), "example", indexer.SearchOptions{})
	if indexer.KindOf(err) != indexer.ErrKindUnavailable {
		t.Errorf("redirect error kind = %q, want unavailable; err = %v", indexer.KindOf(err), err)
	}
	select {
	case request := <-targetCalled:
		t.Errorf("redirect target received %s with API key %q", request.URL, request.URL.Query().Get("apikey"))
	default:
	}
}

func TestCredentialedAdaptersDoNotFollowRedirects(t *testing.T) {
	tests := []struct {
		name       string
		newAdapter func(string) (indexer.Indexer, error)
		assertAuth func(*testing.T, *http.Request)
	}{
		{
			name: "BitSearch API key",
			newAdapter: func(endpoint string) (indexer.Indexer, error) {
				return NewBitSearch(indexer.Configuration{Kind: "bitsearch", BaseURL: endpoint, APIKey: "secret", Timeout: time.Second})
			},
			assertAuth: func(t *testing.T, request *http.Request) {
				if request.Header.Get("x-api-key") != "secret" {
					t.Errorf("source API key = %q", request.Header.Get("x-api-key"))
				}
			},
		},
		{
			name: "TorrentDownload cookie",
			newAdapter: func(endpoint string) (indexer.Indexer, error) {
				return NewTorrentDownload(indexer.Configuration{Kind: "torrentdownload", BaseURL: endpoint, Cookie: "session=secret", Timeout: time.Second})
			},
			assertAuth: func(t *testing.T, request *http.Request) {
				if request.Header.Get("Cookie") != "session=secret" {
					t.Errorf("source cookie = %q", request.Header.Get("Cookie"))
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			targetCalled := make(chan *http.Request, 1)
			target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				targetCalled <- request
				writer.WriteHeader(http.StatusOK)
			}))
			defer target.Close()
			source := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				test.assertAuth(t, request)
				writer.Header().Set("Location", target.URL+"/redirect-target")
				writer.WriteHeader(http.StatusFound)
			}))
			defer source.Close()

			adapter, err := test.newAdapter(source.URL)
			if err != nil {
				t.Fatalf("new adapter: %v", err)
			}
			err = adapter.Probe(context.Background())
			if indexer.KindOf(err) != indexer.ErrKindUnavailable {
				t.Errorf("redirect error kind = %q, want unavailable; err = %v", indexer.KindOf(err), err)
			}
			select {
			case request := <-targetCalled:
				t.Errorf("redirect target received %s with headers %#v", request.URL, request.Header)
			default:
			}
		})
	}
}

func TestBuiltInAdaptersRequireExplicitBaseURL(t *testing.T) {
	for name, build := range map[string]func() (indexer.Indexer, error){
		"BitSearch": func() (indexer.Indexer, error) {
			return NewBitSearch(indexer.Configuration{Kind: "bitsearch", Timeout: time.Second})
		},
		"TorrentDownload": func() (indexer.Indexer, error) {
			return NewTorrentDownload(indexer.Configuration{Kind: "torrentdownload", Timeout: time.Second})
		},
		"EZTV": func() (indexer.Indexer, error) {
			return NewEZTV(indexer.Configuration{Kind: "eztv", Timeout: time.Second})
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := build(); indexer.KindOf(err) != indexer.ErrKindInvalidConfiguration {
				t.Fatalf("build error = %v, want invalid_configuration", err)
			}
		})
	}
}

func TestBuiltInProbesValidateSearchResponses(t *testing.T) {
	tests := []struct {
		name, contentType, validBody, invalidBody string
		newAdapter                                func(string) (indexer.Indexer, error)
		checkProbe                                func(t *testing.T, request *http.Request)
	}{
		{"BitSearch", "application/json", `{"success":true,"results":[]}`, `{`, func(endpoint string) (indexer.Indexer, error) {
			return NewBitSearch(indexer.Configuration{Kind: "bitsearch", BaseURL: endpoint, Timeout: time.Second})
		}, func(t *testing.T, request *http.Request) {
			if request.URL.Query().Get("limit") != "1" {
				t.Errorf("probe request = %s", request.URL.RequestURI())
			}
		}},
		{"TorrentDownload", "application/rss+xml", `<rss><channel></channel></rss>`, `<html></html>`, func(endpoint string) (indexer.Indexer, error) {
			return NewTorrentDownload(indexer.Configuration{Kind: "torrentdownload", BaseURL: endpoint, Timeout: time.Second})
		}, func(t *testing.T, request *http.Request) {
			if request.URL.Path != "/rss.xml" || request.URL.Query().Get("type") != "search" || request.URL.Query().Get("cid") != "4" || request.URL.Query().Get("search") != "arrgo-healthcheck" {
				t.Errorf("probe request = %s", request.URL.RequestURI())
			}
		}},
		{"EZTV", "text/html", `<html><table></table></html>`, `{`, func(endpoint string) (indexer.Indexer, error) {
			return NewEZTV(indexer.Configuration{Kind: "eztv", BaseURL: endpoint, Timeout: time.Second})
		}, func(t *testing.T, request *http.Request) {
			if request.URL.Query().Get("limit") != "1" {
				t.Errorf("probe request = %s", request.URL.RequestURI())
			}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := test.validBody
			status := http.StatusOK
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.Method != http.MethodGet {
					t.Errorf("probe method = %s", request.Method)
				}
				test.checkProbe(t, request)
				writer.Header().Set("Content-Type", test.contentType)
				writer.WriteHeader(status)
				_, _ = writer.Write([]byte(body))
			}))
			defer server.Close()
			adapter, err := test.newAdapter(server.URL)
			if err != nil {
				t.Fatalf("new adapter: %v", err)
			}
			if err := adapter.Probe(context.Background()); err != nil {
				t.Errorf("valid empty probe: %v", err)
			}
			body = test.invalidBody
			if err := adapter.Probe(context.Background()); indexer.KindOf(err) != indexer.ErrKindMalformed {
				t.Errorf("invalid probe kind = %q, want malformed; err = %v", indexer.KindOf(err), err)
			}
			status = http.StatusForbidden
			if err := adapter.Probe(context.Background()); indexer.KindOf(err) != indexer.ErrKindUnauthorized {
				t.Errorf("forbidden probe kind = %q, want unauthorized; err = %v", indexer.KindOf(err), err)
			}
		})
	}
}

func TestAdaptersRejectUnsupportedCategoryBeforeRequest(t *testing.T) {
	for _, newAdapter := range []func(string) (indexer.Indexer, error){
		func(endpoint string) (indexer.Indexer, error) {
			return NewBitSearch(indexer.Configuration{Kind: "bitsearch", BaseURL: endpoint, Timeout: time.Second})
		},
		func(endpoint string) (indexer.Indexer, error) {
			return NewTorrentDownload(indexer.Configuration{Kind: "torrentdownload", BaseURL: endpoint, Timeout: time.Second})
		},
		func(endpoint string) (indexer.Indexer, error) {
			return NewEZTV(indexer.Configuration{Kind: "eztv", BaseURL: endpoint, Timeout: time.Second})
		},
		func(endpoint string) (indexer.Indexer, error) {
			return NewTorznab(indexer.Configuration{Kind: "torznab", BaseURL: endpoint, APIKey: "secret", Timeout: time.Second})
		},
	} {
		called := false
		server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
		adapter, err := newAdapter(server.URL)
		if err != nil {
			t.Fatalf("new adapter: %v", err)
		}
		_, err = adapter.Search(context.Background(), "example", indexer.SearchOptions{Category: "books"})
		server.Close()
		if indexer.KindOf(err) != indexer.ErrKindMalformed || called {
			t.Errorf("unsupported category error = %v, request called = %v", err, called)
		}
	}
}

func TestTorznabClassifiesExpiredCredentials(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Query().Get("apikey") == "secret" {
			writer.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer server.Close()
	adapter, err := NewTorznab(indexer.Configuration{Kind: "torznab", BaseURL: server.URL, APIKey: "secret", Timeout: time.Second})
	if err != nil {
		t.Fatalf("new adapter: %v", err)
	}
	_, err = adapter.Search(context.Background(), "example", indexer.SearchOptions{})
	if indexer.KindOf(err) != indexer.ErrKindUnauthorized || strings.Contains(err.Error(), "secret") {
		t.Errorf("auth failure = %v, kind = %q", err, indexer.KindOf(err))
	}
}

package scrapers

import (
	"context"
	"encoding/json"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

const (
	bitSearchUserAgent = "ArrGo/1.0"
)

type BitSearch struct {
	baseURL    string
	apiKey     string
	categories []string
	timeout    time.Duration
	client     *http.Client
}

func NewBitSearch(configuration indexer.Configuration) (indexer.Indexer, error) {
	if err := indexer.ValidateAdapterConfiguration(configuration); err != nil {
		return nil, err
	}
	if configuration.Kind != "bitsearch" {
		return nil, &indexer.Error{Kind: indexer.ErrKindInvalidConfiguration, Op: "build", Msg: "invalid BitSearch configuration"}
	}
	if configuration.Cookie != "" {
		return nil, &indexer.Error{Kind: indexer.ErrKindInvalidConfiguration, Op: "build", Msg: "BitSearch does not support cookies"}
	}
	return &BitSearch{
		baseURL:    strings.TrimRight(configuration.BaseURL, "/"),
		apiKey:     configuration.APIKey,
		categories: append([]string(nil), configuration.Categories...),
		timeout:    configuration.Timeout,
		client:     newManagedHTTPClient(configuration.Timeout),
	}, nil
}

func (b *BitSearch) Descriptor() indexer.Descriptor {
	return indexer.Descriptor{
		Kind:       "bitsearch",
		Categories: []string{indexer.CategoryMovies, indexer.CategoryTV},
		Paged:      true,
	}
}

type bitSearchAPIResponse struct {
	Success bool              `json:"success"`
	Query   string            `json:"query"`
	Results []bitSearchResult `json:"results"`
}

type bitSearchResult struct {
	ID        string      `json:"id"`
	Infohash  string      `json:"infohash"`
	Title     string      `json:"title"`
	Size      int64       `json:"size"`
	Category  interface{} `json:"category"`
	Seeders   *int        `json:"seeders"`
	Leechers  *int        `json:"leechers"`
	Verified  *bool       `json:"verified"`
	CreatedAt string      `json:"createdAt"`
	Tracker   string      `json:"tracker"`
	Uploader  string      `json:"uploader"`
	URL       string      `json:"url"`
}

func (b *BitSearch) Search(ctx context.Context, query string, options indexer.SearchOptions) ([]indexer.Torrent, error) {
	options, err := indexer.NormalizeSearchOptions(options, indexer.CategoryMovies, indexer.CategoryMovies, indexer.CategoryTV)
	if err != nil {
		return nil, err
	}
	sortBy := options.SortBy
	if sortBy == "" {
		sortBy = "seeders"
	}
	params := url.Values{}
	params.Set("q", query)
	params.Set("sort", sortBy)
	params.Set("page", strconv.Itoa(options.Page))
	if category := bitSearchCategory(options.Category); category != "" {
		params.Set("category", category)
	}
	params.Set("limit", strconv.Itoa(options.Limit))

	resp, err := b.do(ctx, http.MethodGet, b.baseURL+"/api/v1/search?"+params.Encode())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := requireSuccess("search", resp); err != nil {
		return nil, err
	}
	if !isJSON(resp.Header.Get("Content-Type")) {
		return nil, &indexer.Error{Kind: indexer.ErrKindMalformed, Op: "search", Msg: "unexpected response content type"}
	}

	var response bitSearchAPIResponse
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return nil, &indexer.Error{Kind: indexer.ErrKindMalformed, Op: "search", Msg: "malformed response", Err: err}
	}
	if !response.Success {
		return nil, &indexer.Error{Kind: indexer.ErrKindMalformed, Op: "search", Msg: "unsuccessful response"}
	}

	results := make([]indexer.Torrent, 0, len(response.Results))
	for _, result := range response.Results {
		magnet := indexer.MagnetForInfoHash(result.Infohash, result.Title)
		if !indexer.ValidMagnet(magnet) {
			continue
		}
		reportedSeeds, seeds := indexer.NormalizeSwarm(result.Seeders)
		reportedLeeches, leeches := indexer.NormalizeSwarm(result.Leechers)
		sizeBytes, size := indexer.NormalizeByteSize(result.Size)
		sourceURL := indexer.SafeProvenanceURL(result.URL, b.baseURL)
		results = append(results, indexer.Torrent{
			Source:          b.Descriptor().Kind,
			Name:            result.Title,
			Size:            size,
			SizeBytes:       sizeBytes,
			Seeds:           seeds,
			Leeches:         leeches,
			Magnet:          magnet,
			Category:        options.Category,
			SourceURL:       sourceURL,
			PublishedAt:     indexer.ParsePublication(result.CreatedAt),
			Verified:        result.Verified,
			Tracker:         result.Tracker,
			Uploader:        result.Uploader,
			ReportedSeeds:   reportedSeeds,
			ReportedLeeches: reportedLeeches,
		})
	}
	return results, nil
}

// bitSearchCategory leaves TV searches unfiltered: BitSearch files many episode
// uploads under Other, so its TV category (3) hides them. The release parser
// rejects whatever is not an episode.
func bitSearchCategory(category string) string {
	if category == indexer.CategoryTV {
		return ""
	}
	return "2"
}

// Probe validates the real search protocol with a harmless low-limit query.
func (b *BitSearch) Probe(ctx context.Context) error {
	_, err := b.Search(ctx, "arrgo-healthcheck", indexer.SearchOptions{Category: indexer.CategoryMovies, Limit: 1})
	return err
}

func (b *BitSearch) do(ctx context.Context, method, target string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, indexer.ClassifyTransportError(method, err)
	}
	req.Header.Set("User-Agent", bitSearchUserAgent)
	if b.apiKey != "" {
		req.Header.Set("x-api-key", b.apiKey)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, indexer.ClassifyTransportError(method, err)
	}
	return resp, nil
}

func requireSuccess(op string, response *http.Response) error {
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return &indexer.Error{Kind: indexer.ErrKindUnauthorized, Op: op, Msg: "authorization failed"}
	case http.StatusTooManyRequests:
		return &indexer.Error{Kind: indexer.ErrKindRateLimited, Op: op, Msg: "rate limited"}
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return &indexer.Error{Kind: indexer.ErrKindUnavailable, Op: op, Msg: "unexpected response status"}
	}
	return nil
}

func isJSON(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && mediaType == "application/json"
}

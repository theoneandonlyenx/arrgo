package scrapers

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"

	"github.com/PuerkitoBio/goquery"
)

type EZTV struct {
	baseURL string
	timeout time.Duration
	client  *http.Client
}

func NewEZTV(configuration indexer.Configuration) (indexer.Indexer, error) {
	if err := indexer.ValidateAdapterConfiguration(configuration); err != nil {
		return nil, err
	}
	if configuration.Kind != "eztv" || configuration.APIKey != "" || configuration.Cookie != "" {
		return nil, &indexer.Error{Kind: indexer.ErrKindInvalidConfiguration, Op: "build", Msg: "invalid EZTV configuration"}
	}
	return &EZTV{baseURL: strings.TrimRight(configuration.BaseURL, "/"), timeout: configuration.Timeout, client: newManagedHTTPClient(configuration.Timeout)}, nil
}

func (e *EZTV) Descriptor() indexer.Descriptor {
	return indexer.Descriptor{Kind: "eztv", Categories: []string{indexer.CategoryTV}, Paged: true}
}

func (e *EZTV) Search(ctx context.Context, query string, options indexer.SearchOptions) ([]indexer.Torrent, error) {
	options, err := indexer.NormalizeSearchOptions(options, indexer.CategoryTV, indexer.CategoryTV)
	if err != nil {
		return nil, err
	}
	params := url.Values{}
	params.Set("page", strconv.Itoa(options.Page))
	params.Set("limit", strconv.Itoa(options.Limit))
	target := e.baseURL + "/search/" + url.PathEscape(query) + "?" + params.Encode()
	resp, err := e.do(ctx, http.MethodGet, target)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := requireSuccess("search", resp); err != nil {
		return nil, err
	}
	if !isHTML(resp.Header.Get("Content-Type")) {
		return nil, &indexer.Error{Kind: indexer.ErrKindMalformed, Op: "search", Msg: "unexpected response content type"}
	}
	document, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, &indexer.Error{Kind: indexer.ErrKindMalformed, Op: "search", Msg: "malformed response", Err: err}
	}
	if document.Find("table").Length() == 0 {
		return nil, &indexer.Error{Kind: indexer.ErrKindMalformed, Op: "search", Msg: "malformed response"}
	}
	results := make([]indexer.Torrent, 0)
	document.Find("tr").Each(func(_ int, row *goquery.Selection) {
		magnet, ok := row.Find(`a[href^="magnet:"]`).First().Attr("href")
		if !ok || !indexer.ValidMagnet(magnet) {
			return
		}
		name := strings.TrimSpace(row.Find("a.epinfo").First().Text())
		var sourceURL string
		if name == "" {
			row.Find("a[href]").EachWithBreak(func(_ int, link *goquery.Selection) bool {
				href, _ := link.Attr("href")
				if strings.HasPrefix(strings.ToLower(href), "magnet:") {
					return true
				}
				name = strings.TrimSpace(link.Text())
				sourceURL = e.absoluteURL(href)
				return false
			})
		} else if href, ok := row.Find("a.epinfo").First().Attr("href"); ok {
			sourceURL = e.absoluteURL(href)
		}
		if name == "" {
			return
		}
		sourceURL = indexer.SafeProvenanceURL(sourceURL, e.baseURL)
		size := firstHTMLField(row, "data-size", ".size")
		if size == "" {
			row.Find("td").EachWithBreak(func(_ int, cell *goquery.Selection) bool {
				candidate := strings.TrimSpace(cell.Text())
				if _, ok := indexer.ParseSizeBytes(candidate); ok {
					size = candidate
					return false
				}
				return true
			})
		}
		sizeBytes, _ := indexer.ParseSizeBytes(size)
		seedClaim := parseHTMLInt(firstHTMLField(row, "data-seeds", ".seeds"))
		if seedClaim == nil {
			cells := row.Find("td")
			if cells.Length() >= 6 {
				seedClaim = parseHTMLInt(cells.Eq(5).Text())
			}
		}
		reportedSeeds, seeds := indexer.NormalizeSwarm(seedClaim)
		verified := parseHTMLBool(firstHTMLField(row, "data-verified", ".verified"))
		results = append(results, indexer.Torrent{
			Source:        e.Descriptor().Kind,
			Name:          name,
			Size:          size,
			SizeBytes:     sizeBytes,
			Seeds:         seeds,
			Magnet:        magnet,
			Category:      options.Category,
			SourceURL:     sourceURL,
			PublishedAt:   indexer.ParsePublication(firstHTMLField(row, "data-date", "time, .date")),
			Verified:      verified,
			Tracker:       firstHTMLField(row, "data-tracker", ".tracker"),
			Uploader:      firstHTMLField(row, "data-uploader", ".uploader, .group"),
			ReportedSeeds: reportedSeeds,
		})
	})
	return results, nil
}

func (e *EZTV) Probe(ctx context.Context) error {
	_, err := e.Search(ctx, "arrgo-healthcheck", indexer.SearchOptions{Category: indexer.CategoryTV, Limit: 1})
	return err
}

func (e *EZTV) do(ctx context.Context, method, target string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, indexer.ClassifyTransportError(method, err)
	}
	req.Header.Set("User-Agent", bitSearchUserAgent)
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, indexer.ClassifyTransportError(method, err)
	}
	return resp, nil
}

func (e *EZTV) absoluteURL(value string) string {
	parsed, err := url.Parse(value)
	if err != nil {
		return ""
	}
	base, _ := url.Parse(e.baseURL)
	return base.ResolveReference(parsed).String()
}

func isHTML(contentType string) bool {
	return strings.HasPrefix(strings.ToLower(contentType), "text/html")
}

func firstHTMLField(row *goquery.Selection, attribute, selector string) string {
	if value, ok := row.Attr(attribute); ok {
		return strings.TrimSpace(value)
	}
	selection := row.Find(selector).First()
	if value, ok := selection.Attr("datetime"); ok {
		return strings.TrimSpace(value)
	}
	return strings.TrimSpace(selection.Text())
}

func parseHTMLInt(value string) *int {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return nil
	}
	return &parsed
}

func parseHTMLBool(value string) *bool {
	parsed, err := strconv.ParseBool(strings.TrimSpace(value))
	if err != nil {
		return nil
	}
	return &parsed
}

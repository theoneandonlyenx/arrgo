package scrapers

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

// nyaaTrackers are added to every magnet: the feed gives only a hash, and a
// bare magnet relies on DHT/PEX alone, which fails for less-popular releases.
var nyaaTrackers = []string{
	"udp://tracker.opentrackr.org:1337/announce",
	"udp://open.stealth.si:80/announce",
	"udp://tracker.torrent.eu.org:451/announce",
	"udp://exodus.desync.com:6969/announce",
	"udp://tracker.tiny-vps.com:6969/announce",
	"udp://open.demonii.com:1337/announce",
}

type Nyaa struct {
	baseURL string
	timeout time.Duration
	client  *http.Client
}

func NewNyaa(configuration indexer.Configuration) (indexer.Indexer, error) {
	if err := indexer.ValidateAdapterConfiguration(configuration); err != nil {
		return nil, err
	}
	if configuration.Kind != "nyaa" || configuration.APIKey != "" || configuration.Cookie != "" {
		return nil, &indexer.Error{Kind: indexer.ErrKindInvalidConfiguration, Op: "build", Msg: "invalid Nyaa configuration"}
	}
	return &Nyaa{baseURL: strings.TrimRight(configuration.BaseURL, "/"), timeout: configuration.Timeout, client: newManagedHTTPClient(configuration.Timeout)}, nil
}

func (n *Nyaa) Descriptor() indexer.Descriptor {
	return indexer.Descriptor{Kind: "nyaa", Categories: []string{indexer.CategoryTV, indexer.CategoryMovies}}
}

func (n *Nyaa) Search(ctx context.Context, query string, options indexer.SearchOptions) ([]indexer.Torrent, error) {
	options, err := indexer.NormalizeSearchOptions(options, indexer.CategoryTV, indexer.CategoryTV, indexer.CategoryMovies)
	if err != nil {
		return nil, err
	}
	params := url.Values{}
	params.Set("page", "rss")
	params.Set("q", query)
	params.Set("c", "1_0") // Anime, all subcategories.
	params.Set("f", "0")   // No trust/remake filter.
	resp, err := n.do(ctx, http.MethodGet, n.baseURL+"/?"+params.Encode())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := requireSuccess("search", resp); err != nil {
		return nil, err
	}
	if !isRSS(resp.Header.Get("Content-Type")) {
		return nil, &indexer.Error{Kind: indexer.ErrKindMalformed, Op: "search", Msg: "unexpected response content type"}
	}
	var feed nyaaFeed
	if err := xml.NewDecoder(resp.Body).Decode(&feed); err != nil {
		return nil, &indexer.Error{Kind: indexer.ErrKindMalformed, Op: "search", Msg: "malformed response", Err: err}
	}
	results := make([]indexer.Torrent, 0, len(feed.Channel.Items))
	for _, item := range feed.Channel.Items {
		hash, ok := indexer.CanonicalInfoHash(item.InfoHash)
		if !ok {
			continue
		}
		magnet := buildNyaaMagnet(hash, item.Title)
		if !indexer.ValidMagnet(magnet) {
			continue
		}
		sizeBytes, _ := indexer.ParseSizeBytes(item.Size)
		reportedSeeds, seeds := indexer.NormalizeSwarm(item.Seeders)
		reportedLeeches, leeches := indexer.NormalizeSwarm(item.Leechers)
		verified := item.Trusted == "Yes"
		results = append(results, indexer.Torrent{
			Source:          n.Descriptor().Kind,
			Name:            item.Title,
			Size:            item.Size,
			SizeBytes:       sizeBytes,
			Seeds:           seeds,
			Leeches:         leeches,
			Magnet:          magnet,
			Category:        options.Category,
			SourceURL:       indexer.SafeProvenanceURL(item.GUID.Value, n.baseURL),
			PublishedAt:     indexer.ParsePublication(item.PubDate),
			Verified:        &verified,
			ReportedSeeds:   reportedSeeds,
			ReportedLeeches: reportedLeeches,
		})
	}
	return results, nil
}

func (n *Nyaa) Probe(ctx context.Context) error {
	_, err := n.Search(ctx, "arrgo-healthcheck", indexer.SearchOptions{Category: indexer.CategoryTV, Limit: 1})
	return err
}

func (n *Nyaa) do(ctx context.Context, method, target string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, indexer.ClassifyTransportError(method, err)
	}
	resp, err := n.client.Do(req)
	if err != nil {
		return nil, indexer.ClassifyTransportError(method, err)
	}
	return resp, nil
}

func buildNyaaMagnet(infoHash, name string) string {
	values := url.Values{"dn": {name}}
	magnet := "magnet:?xt=urn:btih:" + infoHash + "&" + values.Encode()
	for _, tracker := range nyaaTrackers {
		magnet += "&tr=" + url.QueryEscape(tracker)
	}
	return magnet
}

type nyaaFeed struct {
	Channel struct {
		Items []nyaaItem `xml:"item"`
	} `xml:"channel"`
}

type nyaaItem struct {
	Title   string `xml:"title"`
	PubDate string `xml:"pubDate"`
	GUID    struct {
		Value string `xml:",chardata"`
	} `xml:"guid"`
	Seeders  *int   `xml:"seeders"`
	Leechers *int   `xml:"leechers"`
	InfoHash string `xml:"infoHash"`
	Size     string `xml:"size"`
	Trusted  string `xml:"trusted"`
}

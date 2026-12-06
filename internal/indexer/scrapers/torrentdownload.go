package scrapers

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html/charset"
)

const (
	torrentDownloadUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/91.0.4472.124 Safari/537.36"
)

var torrentDownloadDescriptionRE = regexp.MustCompile(`(?i)Size:\s*([^\r\n]+?)\s+Seeds:\s*(-?\d+)\s*,\s*Peers:\s*(-?\d+)\s+Hash:\s*([A-Za-z0-9]+)`)

type TorrentDownload struct {
	baseURL    string
	cookie     string
	categories []string
	timeout    time.Duration
	client     *http.Client
}

func NewTorrentDownload(configuration indexer.Configuration) (indexer.Indexer, error) {
	if err := indexer.ValidateAdapterConfiguration(configuration); err != nil {
		return nil, err
	}
	if configuration.Kind != "torrentdownload" {
		return nil, &indexer.Error{Kind: indexer.ErrKindInvalidConfiguration, Op: "build", Msg: "invalid TorrentDownload configuration"}
	}
	if configuration.APIKey != "" {
		return nil, &indexer.Error{Kind: indexer.ErrKindInvalidConfiguration, Op: "build", Msg: "TorrentDownload does not support API keys"}
	}
	return &TorrentDownload{
		baseURL:    strings.TrimRight(configuration.BaseURL, "/"),
		cookie:     configuration.Cookie,
		categories: append([]string(nil), configuration.Categories...),
		timeout:    configuration.Timeout,
		client:     newManagedHTTPClient(configuration.Timeout),
	}, nil
}

func (t *TorrentDownload) Descriptor() indexer.Descriptor {
	return indexer.Descriptor{
		Kind:           "torrentdownload",
		Categories:     []string{indexer.CategoryMovies, indexer.CategoryTV},
		SupportsCookie: true,
	}
}

func (t *TorrentDownload) Search(ctx context.Context, query string, options indexer.SearchOptions) ([]indexer.Torrent, error) {
	options, err := indexer.NormalizeSearchOptions(options, indexer.CategoryMovies, indexer.CategoryMovies, indexer.CategoryTV)
	if err != nil {
		return nil, err
	}
	// The current site serves its results through rss.xml with a numeric
	// category id and the query in the "search" parameter.
	params := url.Values{}
	params.Set("type", "search")
	params.Set("cid", rssCategoryID(options.Category))
	params.Set("search", query)
	resp, err := t.do(ctx, http.MethodGet, fmt.Sprintf("%s/rss.xml?%s", t.baseURL, params.Encode()))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := requireSuccess("search", resp); err != nil {
		return nil, err
	}
	if !isRSSMediaType(resp.Header.Get("Content-Type")) {
		return nil, &indexer.Error{Kind: indexer.ErrKindMalformed, Op: "search", Msg: "unexpected response content type"}
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, &indexer.Error{Kind: indexer.ErrKindMalformed, Op: "search", Msg: "malformed response", Err: err}
	}
	results := make([]indexer.Torrent, 0)
	var feed torrentDownloadFeed
	// The site declares its feed as iso-8859-1; without a CharsetReader Go's
	// xml decoder rejects the document and the feed falls into the HTML path
	// where the structured size/hash elements are lost.
	decoder := xml.NewDecoder(bytes.NewReader(body))
	decoder.CharsetReader = func(label string, input io.Reader) (io.Reader, error) {
		// The feed says iso-8859-1 but carries UTF-8 titles; reading those as
		// Latin-1 garbles every non-ASCII name.
		if utf8.Valid(body) {
			return input, nil
		}
		return charset.NewReaderLabel(label, input)
	}
	if decoder.Decode(&feed) == nil && feed.Channel != nil {
		for _, item := range feed.Channel.Items {
			if result, ok := t.normalizeItem(options, item); ok {
				results = append(results, result)
			}
		}
		return results, nil
	}
	document, err := goquery.NewDocumentFromReader(strings.NewReader(string(body)))
	if err != nil {
		return nil, &indexer.Error{Kind: indexer.ErrKindMalformed, Op: "search", Msg: "malformed response", Err: err}
	}
	if document.Find("channel").Length() == 0 {
		return nil, &indexer.Error{Kind: indexer.ErrKindMalformed, Op: "search", Msg: "malformed response"}
	}
	document.Find("item").Each(func(_ int, element *goquery.Selection) {
		item := torrentDownloadItem{
			Title:       element.Find("title").First().Text(),
			Link:        element.Find("link").First().Text(),
			GUID:        element.Find("guid").First().Text(),
			PubDate:     element.Find("pubdate").First().Text(),
			Description: element.Find("description").Text(),
			Tracker:     element.Find("tracker").First().Text(),
			Uploader:    element.Find("author, creator").First().Text(),
			Size:        element.Find("size").First().Text(),
			Seeders:     element.Find("seeders").First().Text(),
			Leeches:     element.Find("leechers").First().Text(),
			InfoHash:    element.Find("info_hash").First().Text(),
		}
		if result, ok := t.normalizeItem(options, item); ok {
			results = append(results, result)
		}
	})
	return results, nil
}

type torrentDownloadFeed struct {
	XMLName xml.Name `xml:"rss"`
	Channel *struct {
		Items []torrentDownloadItem `xml:"item"`
	} `xml:"channel"`
}

// torrentDownloadItem covers both the rss.xml format (structured
// size/seeders/leechers/info_hash elements) and the older feed format that
// embedded the same evidence in the description.
type torrentDownloadItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	GUID        string `xml:"guid"`
	PubDate     string `xml:"pubDate"`
	Description string `xml:"description"`
	Tracker     string `xml:"tracker"`
	Uploader    string `xml:"author"`
	Size        string `xml:"size"`
	Seeders     string `xml:"seeders"`
	Leeches     string `xml:"leechers"`
	InfoHash    string `xml:"info_hash"`
}

// rssCategoryID maps ArrGo categories to torrentdownloads.pro RSS category
// ids: Movies = 4, TV = 8.
func rssCategoryID(category string) string {
	if category == indexer.CategoryTV {
		return "8"
	}
	return "4"
}

func (t *TorrentDownload) normalizeItem(options indexer.SearchOptions, item torrentDownloadItem) (indexer.Torrent, bool) {
	name := strings.TrimSpace(item.Title)
	if name == "" {
		return indexer.Torrent{}, false
	}
	var infoHash string
	var sizeText string
	seedClaim, leechClaim := 0, 0
	if strings.TrimSpace(item.InfoHash) != "" {
		infoHash = strings.TrimSpace(item.InfoHash)
		sizeText = strings.TrimSpace(item.Size)
		if parsed, err := strconv.Atoi(strings.TrimSpace(item.Seeders)); err == nil {
			seedClaim = parsed
		}
		if parsed, err := strconv.Atoi(strings.TrimSpace(item.Leeches)); err == nil {
			leechClaim = parsed
		}
	} else {
		// Older feed format: Size/Seeds/Peers/Hash inside the description.
		matches := torrentDownloadDescriptionRE.FindStringSubmatch(item.Description)
		if len(matches) != 5 {
			return indexer.Torrent{}, false
		}
		infoHash = matches[4]
		sizeText = strings.TrimSpace(matches[1])
		seedClaim, _ = strconv.Atoi(matches[2])
		leechClaim, _ = strconv.Atoi(matches[3])
	}
	magnet := indexer.MagnetForInfoHash(infoHash, name)
	if !indexer.ValidMagnet(magnet) {
		return indexer.Torrent{}, false
	}
	reportedSeeds, seeds := indexer.NormalizeSwarm(&seedClaim)
	reportedLeeches, leeches := indexer.NormalizeSwarm(&leechClaim)
	sizeBytes := int64(0)
	if raw, err := strconv.ParseInt(sizeText, 10, 64); err == nil {
		sizeBytes = raw
	} else if parsed, ok := indexer.ParseSizeBytes(sizeText); ok {
		sizeBytes = parsed
	}
	size := ""
	if sizeBytes > 0 {
		_, size = indexer.NormalizeByteSize(sizeBytes)
	}
	sourceURL := t.resolveLink(item.Link)
	return indexer.Torrent{
		Source:          t.Descriptor().Kind,
		Name:            name,
		Size:            size,
		SizeBytes:       sizeBytes,
		Seeds:           seeds,
		Leeches:         leeches,
		Magnet:          magnet,
		Category:        options.Category,
		SourceURL:       sourceURL,
		PublishedAt:     indexer.ParsePublication(item.PubDate),
		Tracker:         strings.TrimSpace(item.Tracker),
		Uploader:        strings.TrimSpace(item.Uploader),
		ReportedSeeds:   reportedSeeds,
		ReportedLeeches: reportedLeeches,
	}, true
}

// resolveLink turns the site's relative /torrent/... links into safe absolute
// provenance URLs.
func (t *TorrentDownload) resolveLink(link string) string {
	trimmed := strings.TrimSpace(link)
	if base, err := url.Parse(t.baseURL); err == nil {
		if relative, err := url.Parse(trimmed); err == nil {
			if resolved := base.ResolveReference(relative); resolved != nil && resolved.Host != "" {
				return indexer.SafeProvenanceURL(resolved.String(), t.baseURL)
			}
		}
	}
	return indexer.SafeProvenanceURL(trimmed, t.baseURL)
}

// Probe validates the real feed protocol with a harmless low-limit query.
func (t *TorrentDownload) Probe(ctx context.Context) error {
	_, err := t.Search(ctx, "arrgo-healthcheck", indexer.SearchOptions{Category: indexer.CategoryMovies, Limit: 1})
	return err
}

func (t *TorrentDownload) do(ctx context.Context, method, target string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, indexer.ClassifyTransportError(method, err)
	}
	req.Header.Set("User-Agent", torrentDownloadUserAgent)
	if t.cookie != "" {
		req.Header.Set("Cookie", t.cookie)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, indexer.ClassifyTransportError(method, err)
	}
	return resp, nil
}

func isRSSMediaType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && (isRSS(contentType) || mediaType == "text/html")
}

func isRSS(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && (mediaType == "application/rss+xml" || mediaType == "application/xml" || mediaType == "text/xml")
}

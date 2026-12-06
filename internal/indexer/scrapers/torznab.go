package scrapers

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

const (
	torznabPageSize       = 100
	torznabCapsTTL        = 24 * time.Hour
	torznabCapsFailureTTL = 10 * time.Minute
)

var episodeSuffixRE = regexp.MustCompile(`(?i)\s+S\d+(?:E\d+)?\s*$`)

type Torznab struct {
	baseURL string
	apiKey  string
	timeout time.Duration
	client  *http.Client

	capsMu    sync.Mutex
	caps      torznabCaps
	capsOK    bool
	capsUntil time.Time
}

// NewTorznab builds a managed-only Torznab bridge. It has no default endpoint.
func NewTorznab(configuration indexer.Configuration) (indexer.Indexer, error) {
	if err := indexer.ValidateAdapterConfiguration(configuration); err != nil {
		return nil, err
	}
	if configuration.Kind != "torznab" || configuration.BaseURL == "" || configuration.APIKey == "" || configuration.Cookie != "" {
		return nil, &indexer.Error{Kind: indexer.ErrKindInvalidConfiguration, Op: "build", Msg: "invalid Torznab configuration"}
	}
	return &Torznab{
		baseURL: strings.TrimRight(configuration.BaseURL, "/"),
		apiKey:  configuration.APIKey,
		timeout: configuration.Timeout,
		client:  newManagedHTTPClient(configuration.Timeout),
	}, nil
}

func (t *Torznab) Descriptor() indexer.Descriptor {
	return indexer.Descriptor{Kind: "torznab", Categories: []string{indexer.CategoryMovies, indexer.CategoryTV}, RequiresAPIKey: true, Paged: true}
}

func (t *Torznab) Search(ctx context.Context, query string, options indexer.SearchOptions) ([]indexer.Torrent, error) {
	options, err := indexer.NormalizeSearchOptions(options, indexer.CategoryMovies, indexer.CategoryMovies, indexer.CategoryTV)
	if err != nil {
		return nil, err
	}
	if params := t.structuredParams(ctx, query, options); params != nil {
		results, err := t.fetch(ctx, params, options)
		if err != nil || len(results) > 0 {
			return results, err
		}
	}
	return t.fetch(ctx, url.Values{"t": {"search"}, "q": {query}}, options)
}

func (t *Torznab) structuredParams(ctx context.Context, query string, options indexer.SearchOptions) url.Values {
	if options.MediaKind != "movie" && options.MediaKind != "episode" {
		return nil
	}
	caps, ok := t.capabilities(ctx)
	if !ok {
		return nil
	}
	imdbID := imdbDigits(options.ImdbID)
	if options.MediaKind == "movie" {
		switch {
		case imdbID != "" && caps.Searching.Movie.supports("imdbid"):
			return url.Values{"t": {"movie"}, "imdbid": {imdbID}}
		case options.TmdbID > 0 && caps.Searching.Movie.supports("tmdbid"):
			return url.Values{"t": {"movie"}, "tmdbid": {strconv.Itoa(options.TmdbID)}}
		}
		return nil
	}
	if options.Season == 0 && options.Episode == 0 {
		return nil
	}
	tv := caps.Searching.TV
	params := url.Values{"t": {"tvsearch"}, "season": {strconv.Itoa(options.Season)}}
	if options.Episode > 0 {
		params.Set("ep", strconv.Itoa(options.Episode))
	}
	switch {
	case options.TvdbID > 0 && tv.supports("tvdbid"):
		params.Set("tvdbid", strconv.Itoa(options.TvdbID))
	case imdbID != "" && tv.supports("imdbid"):
		params.Set("imdbid", imdbID)
	case options.TmdbID > 0 && tv.supports("tmdbid"):
		params.Set("tmdbid", strconv.Itoa(options.TmdbID))
	case tv.supports("q"):
		params.Set("q", strings.TrimSpace(episodeSuffixRE.ReplaceAllString(query, "")))
	default:
		return nil
	}
	return params
}

func (t *Torznab) capabilities(ctx context.Context) (torznabCaps, bool) {
	t.capsMu.Lock()
	defer t.capsMu.Unlock()
	if time.Now().Before(t.capsUntil) {
		return t.caps, t.capsOK
	}
	capsCtx, cancel := context.WithTimeout(ctx, t.timeout/2)
	caps, err := t.fetchCapabilities(capsCtx)
	cancel()
	if ctx.Err() != nil {
		return torznabCaps{}, false
	}
	if err != nil {
		t.caps, t.capsOK, t.capsUntil = torznabCaps{}, false, time.Now().Add(torznabCapsFailureTTL)
		return t.caps, false
	}
	t.caps, t.capsOK, t.capsUntil = caps, true, time.Now().Add(torznabCapsTTL)
	return caps, true
}

func (t *Torznab) fetchCapabilities(ctx context.Context) (torznabCaps, error) {
	params := url.Values{"t": {"caps"}, "apikey": {t.apiKey}}
	resp, err := t.do(ctx, http.MethodGet, t.baseURL+"?"+params.Encode())
	if err != nil {
		return torznabCaps{}, err
	}
	defer resp.Body.Close()
	if err := requireSuccess("caps", resp); err != nil {
		return torznabCaps{}, err
	}
	var caps torznabCaps
	if err := xml.NewDecoder(resp.Body).Decode(&caps); err != nil {
		return torznabCaps{}, err
	}
	if caps.XMLName.Local != "caps" {
		return torznabCaps{}, &indexer.Error{Kind: indexer.ErrKindMalformed, Op: "caps", Msg: "unexpected capabilities document"}
	}
	return caps, nil
}

func (t *Torznab) fetch(ctx context.Context, params url.Values, options indexer.SearchOptions) ([]indexer.Torrent, error) {
	params.Set("cat", torznabCategory(options.Category))
	params.Set("offset", strconv.Itoa((options.Page-1)*torznabPageSize))
	params.Set("limit", strconv.Itoa(torznabPageSize))
	params.Set("apikey", t.apiKey)
	resp, err := t.do(ctx, http.MethodGet, t.baseURL+"?"+params.Encode())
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
	var feed torznabFeed
	if err := xml.NewDecoder(resp.Body).Decode(&feed); err != nil {
		return nil, &indexer.Error{Kind: indexer.ErrKindMalformed, Op: "search", Msg: "malformed response", Err: err}
	}
	results := make([]indexer.Torrent, 0, len(feed.Channel.Items))
	for _, item := range feed.Channel.Items {
		attrs := item.attributes()
		magnet := attrs["magneturl"]
		if magnet == "" && strings.HasPrefix(strings.ToLower(item.Enclosure.URL), "magnet:") {
			magnet = item.Enclosure.URL
		}
		if magnet == "" && strings.HasPrefix(strings.ToLower(item.Link), "magnet:") {
			magnet = item.Link
		}
		if magnet == "" {
			magnet = indexer.MagnetForInfoHash(attrs["infohash"], item.Title)
		}
		if !indexer.ValidMagnet(magnet) {
			continue
		}
		sizeBytes, _ := strconv.ParseInt(attrs["size"], 10, 64)
		if sizeBytes <= 0 {
			sizeBytes, _ = strconv.ParseInt(item.Enclosure.Length, 10, 64)
		}
		sizeBytes, size := indexer.NormalizeByteSize(sizeBytes)
		seedClaim := parseTorznabInt(attrs["seeders"])
		leechClaim := parseTorznabInt(attrs["leechers"])
		reportedSeeds, seeds := indexer.NormalizeSwarm(seedClaim)
		reportedLeeches, leeches := indexer.NormalizeSwarm(leechClaim)
		sourceURL := indexer.SafeProvenanceURL(item.GUID, item.Link)
		sourceURL = indexer.SafeProvenanceURL(sourceURL, t.baseURL)
		results = append(results, indexer.Torrent{
			Source:          t.Descriptor().Kind,
			Name:            item.Title,
			Size:            size,
			SizeBytes:       sizeBytes,
			Seeds:           seeds,
			Leeches:         leeches,
			Magnet:          magnet,
			Category:        options.Category,
			SourceURL:       sourceURL,
			PublishedAt:     indexer.ParsePublication(item.PubDate),
			Verified:        parseTorznabBool(attrs["verified"]),
			Tracker:         firstAttribute(attrs, "tracker", "trackername", "trackerurl"),
			Uploader:        firstAttribute(attrs, "uploader", "group"),
			ReportedSeeds:   reportedSeeds,
			ReportedLeeches: reportedLeeches,
			ImdbID:          normalizeImdbID(firstAttribute(attrs, "imdbid", "imdb")),
			TmdbID:          positiveInt(firstAttribute(attrs, "tmdbid", "tmdb")),
			TvdbID:          positiveInt(attrs["tvdbid"]),
			IndexerFlags:    item.indexerFlags(attrs),
		})
	}
	return results, nil
}

func (t *Torznab) Probe(ctx context.Context) error {
	params := url.Values{"t": {"caps"}, "apikey": {t.apiKey}}
	resp, err := t.do(ctx, http.MethodGet, t.baseURL+"?"+params.Encode())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return requireSuccess("probe", resp)
}

func (t *Torznab) do(ctx context.Context, method, target string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, indexer.ClassifyTransportError(method, err)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, indexer.ClassifyTransportError(method, err)
	}
	return resp, nil
}

func torznabCategory(category string) string {
	switch category {
	case indexer.CategoryTV:
		return "5000"
	}
	return "2000"
}

type torznabCaps struct {
	XMLName   xml.Name
	Searching struct {
		Search torznabSearchCap `xml:"search"`
		TV     torznabSearchCap `xml:"tv-search"`
		Movie  torznabSearchCap `xml:"movie-search"`
	} `xml:"searching"`
}

type torznabSearchCap struct {
	Available       string `xml:"available,attr"`
	SupportedParams string `xml:"supportedParams,attr"`
}

func (c torznabSearchCap) supports(param string) bool {
	if !strings.EqualFold(strings.TrimSpace(c.Available), "yes") {
		return false
	}
	for _, supported := range strings.Split(c.SupportedParams, ",") {
		if strings.EqualFold(strings.TrimSpace(supported), param) {
			return true
		}
	}
	return false
}

func imdbDigits(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && strings.EqualFold(value[:2], "tt") {
		value = value[2:]
	}
	if value == "" || strings.Trim(value, "0123456789") != "" {
		return ""
	}
	return value
}

func normalizeImdbID(value string) string {
	digits, err := strconv.Atoi(imdbDigits(value))
	if err != nil || digits <= 0 {
		return ""
	}
	return fmt.Sprintf("tt%07d", digits)
}

func positiveInt(value string) int {
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || parsed <= 0 {
		return 0
	}
	return parsed
}

type torznabFeed struct {
	Channel struct {
		Items []torznabItem `xml:"item"`
	} `xml:"channel"`
}

type torznabItem struct {
	Title     string `xml:"title"`
	Link      string `xml:"link"`
	GUID      string `xml:"guid"`
	PubDate   string `xml:"pubDate"`
	Enclosure struct {
		URL    string `xml:"url,attr"`
		Length string `xml:"length,attr"`
	} `xml:"enclosure"`
	Attrs []torznabAttr `xml:"attr"`
}

type torznabAttr struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

func (i torznabItem) attributes() map[string]string {
	attributes := make(map[string]string, len(i.Attrs))
	for _, attribute := range i.Attrs {
		attributes[strings.ToLower(attribute.Name)] = attribute.Value
	}
	return attributes
}

// indexerFlags reads the flags Prowlarr and Jackett publish, named as Radarr names them: a download
// volume factor of 0.75 means 25% off, so it is freeleech25.
func (i torznabItem) indexerFlags(attrs map[string]string) []string {
	flags := []string{}
	if factor, err := strconv.ParseFloat(attrs["downloadvolumefactor"], 64); err == nil {
		switch factor {
		case 0:
			flags = append(flags, "freeleech")
		case 0.25:
			flags = append(flags, "freeleech75")
		case 0.5:
			flags = append(flags, "halfleech")
		case 0.75:
			flags = append(flags, "freeleech25")
		}
	}
	if factor, err := strconv.ParseFloat(attrs["uploadvolumefactor"], 64); err == nil && factor == 2 {
		flags = append(flags, "doubleupload")
	}
	for _, attribute := range i.Attrs {
		tag := strings.ToLower(attribute.Value)
		if strings.EqualFold(attribute.Name, "tag") && (tag == "internal" || tag == "scene" || tag == "freeleech") && !slices.Contains(flags, tag) {
			flags = append(flags, tag)
		}
	}
	if len(flags) == 0 {
		return nil
	}
	return flags
}

func parseTorznabInt(value string) *int {
	if value == "" {
		return nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return nil
	}
	return &parsed
}

func parseTorznabBool(value string) *bool {
	if value == "" {
		return nil
	}
	switch strings.ToLower(value) {
	case "1", "yes":
		parsed := true
		return &parsed
	case "0", "no":
		parsed := false
		return &parsed
	default:
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return nil
		}
		return &parsed
	}
}

func firstAttribute(attributes map[string]string, names ...string) string {
	for _, name := range names {
		if value := attributes[name]; value != "" {
			return value
		}
	}
	return ""
}

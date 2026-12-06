// Package imdb imports public IMDb lists and watchlists from their CSV export.
package imdb

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/importlists"
)

const (
	DefaultBaseURL = "https://www.imdb.com"
	maxBody        = 10 << 20
	// IMDb serves a bot-check page to unknown agents.
	userAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"
)

var (
	sourcePattern = regexp.MustCompile(`^(ls|ur)[0-9]{1,12}$`)
	imdbIDPattern = regexp.MustCompile(`^tt[0-9]{1,12}$`)
	titleTypes    = map[importlists.MediaType][]string{
		importlists.MediaMovie: {"movie", "tvmovie", "video", "tv movie"},
		importlists.MediaShow:  {"tvseries", "tvminiseries", "tv series", "tv mini series"},
	}
)

type Provider struct {
	httpClient *http.Client
	baseURL    string
}

func New(httpClient *http.Client, baseURL string) *Provider {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Provider{httpClient: httpClient, baseURL: strings.TrimRight(baseURL, "/")}
}

func (p *Provider) Fetch(ctx context.Context, list importlists.List) ([]importlists.Item, error) {
	if list.Kind != importlists.KindIMDbList {
		return nil, fmt.Errorf("imdb provider cannot fetch %s lists", list.Kind)
	}
	if !sourcePattern.MatchString(list.Source) {
		return nil, fmt.Errorf("invalid IMDb list %q: use an ls… list or ur… user ID", list.Source)
	}
	u := p.baseURL + "/list/" + list.Source + "/export"
	if strings.HasPrefix(list.Source, "ur") {
		u = p.baseURL + "/user/" + list.Source + "/watchlist/export"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("build IMDb request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/csv")
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch IMDb list %s: %w", list.Source, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("IMDb did not return an export for list %s (status %d): it may be private, or IMDb may have blocked automated exports; Trakt lists are a more reliable alternative", list.Source, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("IMDb answered with status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("read IMDb list %s: %w", list.Source, err)
	}
	if len(body) > maxBody {
		return nil, fmt.Errorf("IMDb list %s export is larger than 10 MB", list.Source)
	}
	items, err := parseCSV(body, list.MediaType)
	if err != nil {
		return nil, fmt.Errorf("IMDb list %s: %w", list.Source, err)
	}
	return items, nil
}

func parseCSV(body []byte, mediaType importlists.MediaType) ([]importlists.Item, error) {
	body = bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))
	if trimmed := bytes.TrimSpace(body); len(trimmed) > 0 && trimmed[0] == '<' {
		return nil, errors.New("IMDb did not return an export for this list (it sent a web page): it may be private, or IMDb may have blocked automated exports; Trakt lists are a more reliable alternative")
	}
	r := csv.NewReader(bytes.NewReader(body))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	header, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("read CSV header: %w", err)
	}
	col := map[string]int{}
	for i, h := range header {
		col[strings.ToLower(strings.TrimSpace(h))] = i
	}
	constCol, ok := col["const"]
	titleCol, okTitle := col["title"]
	if !okTitle {
		titleCol, okTitle = col["original title"]
	}
	typeCol, okType := col["title type"]
	if !ok || !okTitle || !okType {
		return nil, errors.New("the export is not an IMDb list CSV (missing Const, Title or Title Type column)")
	}
	yearCol, okYear := col["year"]
	field := func(rec []string, i int) string {
		if i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	var items []importlists.Item
	for {
		rec, err := r.Read()
		if err == io.EOF {
			return items, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read CSV: %w", err)
		}
		id := field(rec, constCol)
		if !imdbIDPattern.MatchString(id) || !fits(field(rec, typeCol), mediaType) {
			continue
		}
		item := importlists.Item{ImdbID: id, Title: field(rec, titleCol)}
		if okYear {
			item.Year, _ = strconv.Atoi(field(rec, yearCol))
		}
		items = append(items, item)
	}
}

func fits(titleType string, mediaType importlists.MediaType) bool {
	for _, t := range titleTypes[mediaType] {
		if strings.EqualFold(titleType, t) {
			return true
		}
	}
	return false
}

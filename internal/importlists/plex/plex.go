// Package plex imports the Plex account watchlist.
package plex

import (
	"context"
	"encoding/json"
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
	DefaultBaseURL = "https://discover.provider.plex.tv"
	pageSize       = 100
	maxPages       = 20
)

var (
	ErrNoToken       = errors.New("add a Plex token in Settings first")
	ErrTokenRejected = errors.New("Plex rejected the token")
	imdbIDPattern    = regexp.MustCompile(`^tt[0-9]{1,12}$`)
)

type Provider struct {
	store      importlists.CredentialStore
	httpClient *http.Client
	baseURL    string
}

func New(store importlists.CredentialStore, httpClient *http.Client, baseURL string) *Provider {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Provider{store: store, httpClient: httpClient, baseURL: strings.TrimRight(baseURL, "/")}
}

type container struct {
	MediaContainer struct {
		TotalSize int `json:"totalSize"`
		Metadata  []struct {
			Type  string `json:"type"`
			Title string `json:"title"`
			Year  int    `json:"year"`
			Guid  []struct {
				ID string `json:"id"`
			} `json:"Guid"`
		} `json:"Metadata"`
	} `json:"MediaContainer"`
}

func (p *Provider) Fetch(ctx context.Context, list importlists.List) ([]importlists.Item, error) {
	if list.Kind != importlists.KindPlexWatchlist {
		return nil, fmt.Errorf("plex provider cannot fetch %s lists", list.Kind)
	}
	creds, err := p.store.GetCredentials(ctx, importlists.ProviderPlex)
	if err != nil {
		return nil, fmt.Errorf("load Plex token: %w", err)
	}
	if creds == nil || creds.AccessToken == "" {
		return nil, ErrNoToken
	}
	var items []importlists.Item
	for start, n := 0, 0; n < maxPages; n++ {
		c, err := p.page(ctx, creds.AccessToken, start)
		if err != nil {
			return nil, err
		}
		for _, m := range c.MediaContainer.Metadata {
			if m.Type != string(list.MediaType) {
				continue
			}
			item := importlists.Item{Title: m.Title, Year: m.Year}
			for _, g := range m.Guid {
				scheme, id, _ := strings.Cut(g.ID, "://")
				switch scheme {
				case "tmdb":
					item.TmdbID, _ = strconv.Atoi(id)
				case "tvdb":
					item.TvdbID, _ = strconv.Atoi(id)
				case "imdb":
					if imdbIDPattern.MatchString(id) {
						item.ImdbID = id
					}
				}
			}
			items = append(items, item)
		}
		start += len(c.MediaContainer.Metadata)
		if len(c.MediaContainer.Metadata) == 0 || start >= c.MediaContainer.TotalSize {
			break
		}
	}
	return items, nil
}

// page sends the token as a header so it never appears in a URL, log or error.
func (p *Provider) page(ctx context.Context, token string, start int) (*container, error) {
	u := fmt.Sprintf("%s/library/sections/watchlist/all?includeGuids=1&X-Plex-Container-Start=%d&X-Plex-Container-Size=%d",
		p.baseURL, start, pageSize)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("build Plex request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Plex-Token", token)
	req.Header.Set("X-Plex-Client-Identifier", "arrgo")
	req.Header.Set("X-Plex-Product", "ArrGo")
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch Plex watchlist: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, ErrTokenRejected
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("Plex answered with status %d", resp.StatusCode)
	}
	var c container
	if err := json.NewDecoder(io.LimitReader(resp.Body, 10<<20)).Decode(&c); err != nil {
		return nil, fmt.Errorf("decode Plex watchlist: %w", err)
	}
	return &c, nil
}

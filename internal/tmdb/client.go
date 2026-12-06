package tmdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"
)

const (
	DefaultBaseURL = "https://api.themoviedb.org/3"
	ImageBaseURL   = "https://image.tmdb.org/t/p/w500"
)

type Client struct {
	mu         sync.RWMutex
	apiKey     string
	baseURL    string
	httpClient *http.Client
}

func NewClient(apiKey string) *Client {
	return &Client{
		apiKey:  apiKey,
		baseURL: DefaultBaseURL,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

func (c *Client) get(ctx context.Context, u string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		// url.Error quotes the request URL, which carries the api_key.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = fmt.Errorf("%s: %w", urlErr.Op, urlErr.Err)
		}
	}
	return resp, err
}

func (c *Client) SetBaseURL(url string) {
	c.baseURL = url
}

// SetAPIKey replaces the key used by every later request, so a key saved in Settings applies without a restart.
func (c *Client) SetAPIKey(apiKey string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.apiKey = apiKey
}

func (c *Client) HasAPIKey() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.apiKey != ""
}

// key is query-escaped because it is user input placed in request URLs.
func (c *Client) key() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return url.QueryEscape(c.apiKey)
}

// ErrNotFound means TMDb has no title with the requested ID.
var ErrNotFound = errors.New("not found on TMDb")

func statusError(code int) error {
	if code == http.StatusNotFound {
		return fmt.Errorf("tmdb api request failed with status: %d: %w", code, ErrNotFound)
	}
	return fmt.Errorf("tmdb api request failed with status: %d", code)
}

// ErrInvalidAPIKey means TMDb rejected the key.
var ErrInvalidAPIKey = errors.New("TMDb rejected the API key")

// CheckAPIKey asks TMDb whether apiKey is valid without changing the client's own key.
func (c *Client) CheckAPIKey(ctx context.Context, apiKey string) error {
	resp, err := c.get(ctx, fmt.Sprintf("%s/configuration?api_key=%s", c.baseURL, url.QueryEscape(apiKey)))
	if err != nil {
		return fmt.Errorf("could not reach TMDb: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
		return nil
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrInvalidAPIKey
	default:
		return fmt.Errorf("TMDb answered with status %d", resp.StatusCode)
	}
}

func (c *Client) GetMovieDetails(id int) (*MovieDetails, error) {
	return c.GetMovieDetailsContext(context.Background(), id)
}

func (c *Client) GetMovieDetailsContext(ctx context.Context, id int) (*MovieDetails, error) {
	u := fmt.Sprintf("%s/movie/%d?api_key=%s&append_to_response=alternative_titles,translations,release_dates", c.baseURL, id, c.key())

	resp, err := c.get(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("failed to make request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, statusError(resp.StatusCode)
	}

	var details MovieDetails
	if err := json.NewDecoder(resp.Body).Decode(&details); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return &details, nil
}

func (c *Client) SearchMovies(query string) (*SearchResult, error) {
	encodedQuery := url.QueryEscape(query)
	u := fmt.Sprintf("%s/search/movie?api_key=%s&query=%s", c.baseURL, c.key(), encodedQuery)

	resp, err := c.get(context.Background(), u)
	if err != nil {
		return nil, fmt.Errorf("failed to make request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tmdb api request failed with status: %d", resp.StatusCode)
	}

	var result SearchResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return &result, nil
}

func (c *Client) SearchTV(query string) (*TVSearchResult, error) {
	encodedQuery := url.QueryEscape(query)
	u := fmt.Sprintf("%s/search/tv?api_key=%s&query=%s", c.baseURL, c.key(), encodedQuery)

	resp, err := c.get(context.Background(), u)
	if err != nil {
		return nil, fmt.Errorf("failed to make request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tmdb api request failed with status: %d", resp.StatusCode)
	}

	var result TVSearchResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return &result, nil
}

// FindTVByTVDBID returns nil, nil for a valid but unknown TVDB ID; transport and protocol failures stay errors.
func (c *Client) FindTVByTVDBID(id int) (*TVShowResult, error) {
	u := fmt.Sprintf("%s/find/%d?api_key=%s&external_source=tvdb_id", c.baseURL, id, c.key())
	resp, err := c.get(context.Background(), u)
	if err != nil {
		return nil, fmt.Errorf("failed to make request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tmdb api request failed with status: %d", resp.StatusCode)
	}
	var result TVFindResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}
	if len(result.TVResults) == 0 {
		return nil, nil
	}
	return &result.TVResults[0], nil
}

// FindByIMDbID returns the movies and shows TMDb links to an IMDb ID (tt…); both are empty when it knows none.
func (c *Client) FindByIMDbID(id string) (*FindResult, error) {
	u := fmt.Sprintf("%s/find/%s?api_key=%s&external_source=imdb_id", c.baseURL, url.PathEscape(id), c.key())
	resp, err := c.get(context.Background(), u)
	if err != nil {
		return nil, fmt.Errorf("failed to make request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tmdb api request failed with status: %d", resp.StatusCode)
	}
	var result FindResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}
	return &result, nil
}

func (c *Client) GetTVShowDetails(id int) (*TVShowDetails, error) {
	return c.GetTVShowDetailsContext(context.Background(), id)
}

func (c *Client) GetTVShowDetailsContext(ctx context.Context, id int) (*TVShowDetails, error) {
	u := fmt.Sprintf("%s/tv/%d?api_key=%s&append_to_response=alternative_titles,translations", c.baseURL, id, c.key())

	resp, err := c.get(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("failed to make request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, statusError(resp.StatusCode)
	}

	var details TVShowDetails
	if err := json.NewDecoder(resp.Body).Decode(&details); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return &details, nil
}

func (c *Client) GetTVExternalIDs(id int) (*TVExternalIDs, error) {
	u := fmt.Sprintf("%s/tv/%d/external_ids?api_key=%s", c.baseURL, id, c.key())

	resp, err := c.get(context.Background(), u)
	if err != nil {
		return nil, fmt.Errorf("failed to make request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tmdb api request failed with status: %d", resp.StatusCode)
	}

	var ids TVExternalIDs
	if err := json.NewDecoder(resp.Body).Decode(&ids); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return &ids, nil
}

func (c *Client) GetTVSeason(showID, seasonNumber int) (*TVSeasonDetails, error) {
	u := fmt.Sprintf("%s/tv/%d/season/%d?api_key=%s", c.baseURL, showID, seasonNumber, c.key())

	resp, err := c.get(context.Background(), u)
	if err != nil {
		return nil, fmt.Errorf("failed to make request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tmdb api request failed with status: %d", resp.StatusCode)
	}

	var details TVSeasonDetails
	if err := json.NewDecoder(resp.Body).Decode(&details); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return &details, nil
}

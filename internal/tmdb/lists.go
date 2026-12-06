package tmdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
)

// ListEntry is one title of a TMDb list, collection or discover result.
type ListEntry struct {
	ID        int
	MediaType string // "movie" or "tv"
	Title     string
	Year      int
}

type listResult struct {
	ID           int    `json:"id"`
	MediaType    string `json:"media_type"`
	Title        string `json:"title"`
	Name         string `json:"name"`
	ReleaseDate  string `json:"release_date"`
	FirstAirDate string `json:"first_air_date"`
}

func (r listResult) entry(mediaType string) ListEntry {
	if r.MediaType != "" {
		mediaType = r.MediaType
	}
	e := ListEntry{ID: r.ID, MediaType: mediaType, Title: r.Title}
	date := r.ReleaseDate
	if mediaType == "tv" {
		e.Title, date = r.Name, r.FirstAirDate
	}
	if len(date) >= 4 {
		e.Year, _ = strconv.Atoi(date[:4])
	}
	return e
}

type page struct {
	Page       int          `json:"page"`
	TotalPages int          `json:"total_pages"`
	Items      []listResult `json:"items"`
	Parts      []listResult `json:"parts"`
	Results    []listResult `json:"results"`
}

var imdbIDPattern = regexp.MustCompile(`^tt[0-9]{1,12}$`)

// getJSON adds the api key to query; errors never carry the request URL.
func (c *Client) getJSON(ctx context.Context, path string, query url.Values, out any) error {
	if query == nil {
		query = url.Values{}
	}
	u := fmt.Sprintf("%s%s?api_key=%s", c.baseURL, path, c.key())
	if q := query.Encode(); q != "" {
		u += "&" + q
	}
	resp, err := c.get(ctx, u)
	if err != nil {
		return fmt.Errorf("failed to make request: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		// TMDb also answers 401 for a private list; only status_code 7 means a bad key.
		var e struct {
			StatusCode int `json:"status_code"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&e) != nil || e.StatusCode == 7 {
			return ErrInvalidAPIKey
		}
		return errors.New("TMDb list is private or not accessible")
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("tmdb api request failed with status: %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 10<<20)).Decode(out); err != nil {
		return fmt.Errorf("failed to decode response: %w", err)
	}
	return nil
}

// pages fetches path page by page until total_pages or maxPages.
func (c *Client) pages(ctx context.Context, path string, query url.Values, mediaType string, maxPages int) ([]ListEntry, error) {
	var out []ListEntry
	for n := 1; n <= maxPages; n++ {
		query.Set("page", strconv.Itoa(n))
		var p page
		if err := c.getJSON(ctx, path, query, &p); err != nil {
			return nil, fmt.Errorf("page %d: %w", n, err)
		}
		for _, r := range append(append(p.Items, p.Parts...), p.Results...) {
			out = append(out, r.entry(mediaType))
		}
		if n >= p.TotalPages {
			break
		}
	}
	return out, nil
}

// GetList returns the titles of a public v3 TMDb list.
func (c *Client) GetList(ctx context.Context, id int) ([]ListEntry, error) {
	entries, err := c.pages(ctx, fmt.Sprintf("/list/%d", id), url.Values{}, "movie", 50)
	if err != nil {
		return nil, fmt.Errorf("tmdb list %d: %w", id, err)
	}
	return entries, nil
}

// GetCollection returns the movies of a TMDb collection.
func (c *Client) GetCollection(ctx context.Context, id int) ([]ListEntry, error) {
	var p page
	if err := c.getJSON(ctx, fmt.Sprintf("/collection/%d", id), nil, &p); err != nil {
		return nil, fmt.Errorf("tmdb collection %d: %w", id, err)
	}
	out := make([]ListEntry, 0, len(p.Parts))
	for _, r := range p.Parts {
		out = append(out, r.entry("movie"))
	}
	return out, nil
}

// Discover returns the most popular titles matching one discover filter,
// e.g. param "with_keywords" or "with_companies", capped at 25 pages.
func (c *Client) Discover(ctx context.Context, mediaType, param string, id int) ([]ListEntry, error) {
	if mediaType != "movie" && mediaType != "tv" {
		return nil, fmt.Errorf("tmdb discover: unknown media type %q", mediaType)
	}
	if param != "with_keywords" && param != "with_companies" {
		return nil, fmt.Errorf("tmdb discover: unsupported filter %q", param)
	}
	q := url.Values{param: {strconv.Itoa(id)}, "sort_by": {"popularity.desc"}}
	entries, err := c.pages(ctx, "/discover/"+mediaType, q, mediaType, 25)
	if err != nil {
		return nil, fmt.Errorf("tmdb discover %s %s=%d: %w", mediaType, param, id, err)
	}
	return entries, nil
}

// FindIDsByIMDbID returns the TMDb movie and TV IDs for an IMDb ID; 0 means none.
func (c *Client) FindIDsByIMDbID(ctx context.Context, imdbID string) (movieID, tvID int, err error) {
	if !imdbIDPattern.MatchString(imdbID) {
		return 0, 0, fmt.Errorf("invalid IMDb ID %q", imdbID)
	}
	var r struct {
		Movies []listResult `json:"movie_results"`
		TV     []listResult `json:"tv_results"`
	}
	if err := c.getJSON(ctx, "/find/"+imdbID, url.Values{"external_source": {"imdb_id"}}, &r); err != nil {
		return 0, 0, fmt.Errorf("tmdb find %s: %w", imdbID, err)
	}
	if len(r.Movies) > 0 {
		movieID = r.Movies[0].ID
	}
	if len(r.TV) > 0 {
		tvID = r.TV[0].ID
	}
	return movieID, tvID, nil
}

// FindByTVDBID returns the TMDb TV ID for a TVDB ID; 0 means none.
func (c *Client) FindByTVDBID(ctx context.Context, tvdbID int) (int, error) {
	var r struct {
		TV []listResult `json:"tv_results"`
	}
	if err := c.getJSON(ctx, "/find/"+strconv.Itoa(tvdbID), url.Values{"external_source": {"tvdb_id"}}, &r); err != nil {
		return 0, fmt.Errorf("tmdb find tvdb %d: %w", tvdbID, err)
	}
	if len(r.TV) == 0 {
		return 0, nil
	}
	return r.TV[0].ID, nil
}

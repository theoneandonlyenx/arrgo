// Package trakt fetches Trakt lists for import lists and runs the Trakt OAuth
// device flow, keeping all credentials in the import list credential store.
package trakt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/importlists"
)

const (
	DefaultBaseURL = "https://api.trakt.tv"
	maxBody        = 10 << 20
	maxPages       = 50
	pageSize       = 100
	refreshWindow  = 24 * time.Hour
)

var (
	_ importlists.Provider  = (*Client)(nil)
	_ importlists.TraktAuth = (*Client)(nil)
)

type sysClock struct{}

func (sysClock) Now() time.Time { return time.Now() }

// Client talks to the Trakt API v2.
type Client struct {
	store importlists.CredentialStore
	http  *http.Client
	base  string
	clock importlists.Clock
	// mu serialises credential read-modify-write: Trakt refresh tokens are
	// single-use, so two concurrent refreshes would log the user out.
	mu sync.Mutex
}

func New(store importlists.CredentialStore, httpClient *http.Client, baseURL string, clock importlists.Clock) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	if clock == nil {
		clock = sysClock{}
	}
	return &Client{store: store, http: httpClient, base: strings.TrimRight(baseURL, "/"), clock: clock}
}

// apiError carries only the status and path, never request headers or bodies,
// so tokens and secrets cannot reach logs or the UI.
type apiError struct {
	path   string
	status int
}

func (e *apiError) Error() string { return fmt.Sprintf("trakt %s: HTTP %d", e.path, e.status) }

func statusOf(err error) int {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.status
	}
	return 0
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, clientID, token string, body, out any) (http.Header, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode trakt %s: %w", path, err)
		}
		rd = bytes.NewReader(b)
	}
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, fmt.Errorf("build trakt %s: %w", path, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ArrGo")
	req.Header.Set("trakt-api-version", "2")
	req.Header.Set("trakt-api-key", clientID)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("trakt %s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &apiError{path: path, status: resp.StatusCode}
	}
	if out != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(out); err != nil {
			return nil, fmt.Errorf("decode trakt %s: %w", path, err)
		}
	}
	return resp.Header, nil
}

type media struct {
	Title string `json:"title"`
	Year  int    `json:"year"`
	IDs   struct {
		Tmdb int    `json:"tmdb"`
		Tvdb int    `json:"tvdb"`
		Imdb string `json:"imdb"`
	} `json:"ids"`
}

// entry covers list items ({type, movie|show}), trending ({watchers, movie|show})
// and popular (a bare movie or show, decoded into the embedded media).
type entry struct {
	Type  string `json:"type"`
	Movie *media `json:"movie"`
	Show  *media `json:"show"`
	media
}

// Fetch returns every title on a Trakt list of the given media type.
func (c *Client) Fetch(ctx context.Context, list importlists.List) ([]importlists.Item, error) {
	creds, err := c.store.GetCredentials(ctx, importlists.ProviderTrakt)
	if err != nil {
		return nil, err
	}
	if creds.ClientID == "" {
		return nil, importlists.ErrTraktClientMissing
	}
	var plural string
	switch list.MediaType {
	case importlists.MediaMovie:
		plural = "movies"
	case importlists.MediaShow:
		plural = "shows"
	default:
		return nil, fmt.Errorf("%w: media type %q", importlists.ErrInvalid, list.MediaType)
	}
	var path string
	auth := false
	switch list.Kind {
	case importlists.KindTraktWatchlist:
		if creds.AccessToken == "" {
			return nil, errors.New("connect Trakt first to sync a watchlist")
		}
		path, auth = "/users/me/watchlist/"+plural, true
	case importlists.KindTraktList:
		user, slug, ok := strings.Cut(list.Source, "/")
		if !ok || user == "" || slug == "" || strings.Contains(slug, "/") {
			return nil, fmt.Errorf("%w: Trakt list source must be user/slug", importlists.ErrInvalid)
		}
		path = "/users/" + url.PathEscape(user) + "/lists/" + url.PathEscape(slug) + "/items/" + plural
		auth = creds.AccessToken != ""
	case importlists.KindTraktPopular:
		path = "/" + plural + "/popular"
	case importlists.KindTraktTrending:
		path = "/" + plural + "/trending"
	default:
		return nil, fmt.Errorf("%w: %s is not a Trakt list kind", importlists.ErrInvalid, list.Kind)
	}
	token := ""
	if auth {
		if creds, err = c.freshCredentials(ctx); err != nil {
			return nil, err
		}
		token = creds.AccessToken
	}

	var items []importlists.Item
	for page := 1; page <= maxPages; page++ {
		var entries []entry
		q := url.Values{"page": {strconv.Itoa(page)}, "limit": {strconv.Itoa(pageSize)}}
		h, err := c.do(ctx, http.MethodGet, path, q, creds.ClientID, token, nil, &entries)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			m := e.Movie
			if list.MediaType == importlists.MediaShow {
				m = e.Show
			}
			if list.Kind == importlists.KindTraktPopular {
				m = &e.media
			}
			if m == nil || (e.Type != "" && e.Type != string(list.MediaType)) {
				continue
			}
			items = append(items, importlists.Item{TmdbID: m.IDs.Tmdb, TvdbID: m.IDs.Tvdb, ImdbID: m.IDs.Imdb, Title: m.Title, Year: m.Year})
		}
		if count, _ := strconv.Atoi(h.Get("X-Pagination-Page-Count")); page >= count {
			break
		}
	}
	return items, nil
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
}

func (c *Client) applyToken(creds *importlists.Credentials, tok tokenResponse) error {
	if tok.AccessToken == "" || tok.ExpiresIn <= 0 {
		return errors.New("trakt returned an invalid token response")
	}
	creds.AccessToken, creds.RefreshToken = tok.AccessToken, tok.RefreshToken
	creds.ExpiresAt = c.clock.Now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	return nil
}

// freshCredentials reloads the credentials and refreshes the access token when
// it expires within refreshWindow.
func (c *Client) freshCredentials(ctx context.Context) (*importlists.Credentials, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	creds, err := c.store.GetCredentials(ctx, importlists.ProviderTrakt)
	if err != nil {
		return nil, err
	}
	if creds.RefreshToken == "" || c.clock.Now().Add(refreshWindow).Before(creds.ExpiresAt) {
		return creds, nil
	}
	var tok tokenResponse
	_, err = c.do(ctx, http.MethodPost, "/oauth/token", nil, creds.ClientID, "", map[string]string{
		"refresh_token": creds.RefreshToken,
		"client_id":     creds.ClientID,
		"client_secret": creds.ClientSecret,
		"redirect_uri":  "urn:ietf:wg:oauth:2.0:oob",
		"grant_type":    "refresh_token",
	}, &tok)
	if s := statusOf(err); s == http.StatusBadRequest || s == http.StatusUnauthorized {
		// The refresh token is single-use and now dead; keeping it would show Connected forever.
		clearTokens(creds)
		if saveErr := c.store.SaveCredentials(ctx, creds); saveErr != nil {
			return nil, saveErr
		}
		return nil, fmt.Errorf("refresh Trakt token: %w; reconnect Trakt", err)
	}
	if err != nil {
		return nil, fmt.Errorf("refresh Trakt token: %w", err)
	}
	if err := c.applyToken(creds, tok); err != nil {
		return nil, err
	}
	if err := c.store.SaveCredentials(ctx, creds); err != nil {
		return nil, err
	}
	return creds, nil
}

func (c *Client) status(creds *importlists.Credentials) importlists.TraktStatus {
	return importlists.TraktStatus{
		ClientID:         creds.ClientID,
		SecretConfigured: creds.ClientSecret != "",
		Connected:        creds.AccessToken != "",
		ExpiresAt:        creds.ExpiresAt,
		Pending:          creds.DeviceCode != "" && c.clock.Now().Before(creds.DeviceExpiresAt),
		UserCode:         creds.UserCode,
		VerificationURL:  creds.VerificationURL,
		DeviceExpiresAt:  creds.DeviceExpiresAt,
		PollInterval:     creds.PollInterval,
	}
}

func clearTokens(c *importlists.Credentials) {
	c.AccessToken, c.RefreshToken, c.ExpiresAt = "", "", time.Time{}
}

func clearDevice(c *importlists.Credentials) {
	c.DeviceCode, c.UserCode, c.VerificationURL, c.DeviceExpiresAt, c.PollInterval = "", "", "", time.Time{}, 0
}

// update loads the credentials, applies fn and saves them under the lock. The
// save happens even when fn fails, so a cleared expired or denied device code
// persists; fn only mutates what it means to keep.
func (c *Client) update(ctx context.Context, fn func(*importlists.Credentials) error) (importlists.TraktStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	creds, err := c.store.GetCredentials(ctx, importlists.ProviderTrakt)
	if err != nil {
		return importlists.TraktStatus{}, err
	}
	before := *creds
	fnErr := fn(creds)
	// Skipping an unchanged save keeps a failed call on an empty store from creating a row.
	if *creds != before {
		if err := c.store.SaveCredentials(ctx, creds); err != nil {
			return importlists.TraktStatus{}, err
		}
	}
	return c.status(creds), fnErr
}

func (c *Client) TraktStatus(ctx context.Context) (importlists.TraktStatus, error) {
	creds, err := c.store.GetCredentials(ctx, importlists.ProviderTrakt)
	if err != nil {
		return importlists.TraktStatus{}, err
	}
	return c.status(creds), nil
}

func (c *Client) SaveClient(ctx context.Context, clientID, clientSecret string) (importlists.TraktStatus, error) {
	clientID, clientSecret = strings.TrimSpace(clientID), strings.TrimSpace(clientSecret)
	if clientID == "" || len(clientID) > 256 || len(clientSecret) > 256 {
		return importlists.TraktStatus{}, fmt.Errorf("%w: a Trakt client ID of at most 256 characters is required", importlists.ErrInvalid)
	}
	return c.update(ctx, func(creds *importlists.Credentials) error {
		if creds.ClientID != clientID {
			clearTokens(creds)
			clearDevice(creds)
		}
		creds.ClientID = clientID
		if clientSecret != "" {
			creds.ClientSecret = clientSecret
		}
		return nil
	})
}

func (c *Client) StartDevice(ctx context.Context) (importlists.TraktStatus, error) {
	return c.update(ctx, func(creds *importlists.Credentials) error {
		if creds.ClientID == "" || creds.ClientSecret == "" {
			return importlists.ErrTraktClientMissing
		}
		var dc struct {
			DeviceCode      string `json:"device_code"`
			UserCode        string `json:"user_code"`
			VerificationURL string `json:"verification_url"`
			ExpiresIn       int    `json:"expires_in"`
			Interval        int    `json:"interval"`
		}
		if _, err := c.do(ctx, http.MethodPost, "/oauth/device/code", nil, creds.ClientID, "",
			map[string]string{"client_id": creds.ClientID}, &dc); err != nil {
			return fmt.Errorf("start Trakt authorization: %w", err)
		}
		if dc.DeviceCode == "" || dc.UserCode == "" || dc.ExpiresIn <= 0 {
			return errors.New("trakt returned an invalid device code response")
		}
		if dc.Interval <= 0 {
			dc.Interval = 5
		}
		creds.DeviceCode, creds.UserCode, creds.VerificationURL = dc.DeviceCode, dc.UserCode, dc.VerificationURL
		creds.DeviceExpiresAt = c.clock.Now().Add(time.Duration(dc.ExpiresIn) * time.Second)
		creds.PollInterval = dc.Interval
		return nil
	})
}

func (c *Client) PollDevice(ctx context.Context) (importlists.TraktStatus, error) {
	return c.update(ctx, func(creds *importlists.Credentials) error {
		if creds.DeviceCode == "" {
			return importlists.ErrNoDevicePending
		}
		if !c.clock.Now().Before(creds.DeviceExpiresAt) {
			clearDevice(creds)
			return importlists.ErrDeviceExpired
		}
		if creds.ClientID == "" || creds.ClientSecret == "" {
			return importlists.ErrTraktClientMissing
		}
		var tok tokenResponse
		_, err := c.do(ctx, http.MethodPost, "/oauth/device/token", nil, creds.ClientID, "", map[string]string{
			"code":          creds.DeviceCode,
			"client_id":     creds.ClientID,
			"client_secret": creds.ClientSecret,
		}, &tok)
		switch statusOf(err) {
		case http.StatusBadRequest, http.StatusTooManyRequests:
			return nil
		case http.StatusNotFound, http.StatusConflict, http.StatusGone:
			clearDevice(creds)
			return importlists.ErrDeviceExpired
		case http.StatusTeapot:
			clearDevice(creds)
			return importlists.ErrDeviceDenied
		}
		if err != nil {
			return fmt.Errorf("poll Trakt authorization: %w", err)
		}
		if err := c.applyToken(creds, tok); err != nil {
			return err
		}
		clearDevice(creds)
		return nil
	})
}

func (c *Client) Disconnect(ctx context.Context) (importlists.TraktStatus, error) {
	return c.update(ctx, func(creds *importlists.Credentials) error {
		clearTokens(creds)
		clearDevice(creds)
		return nil
	})
}

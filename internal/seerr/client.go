// Package seerr implements the Seerr v3 request boundary.
package seerr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

type Client struct {
	httpClient    *http.Client
	token         string
	beforeRequest func() error
	afterResponse func(*http.Response)
}

// IntegrationSource supplies SQLite-owned settings and coordination state to
// the runtime adapter. It deliberately exposes no raw database access.
type IntegrationSource interface {
	SeerrIntegrationRuntimeConfig() (*fulfillment.SeerrIntegrationRuntimeConfig, error)
	AcquireSeerrIntegrationGate(time.Time, time.Duration) error
	ApplySeerrRetryAfter(time.Time, time.Duration) error
	RecordSeerrHealth(fulfillment.SeerrIntegrationHealth) error
}

// ManagedClient reloads the SQLite-owned configuration for every operation and acquires one
// durable rate-limit slot per logical operation (see gate).
type ManagedClient struct {
	source     IntegrationSource
	httpClient *http.Client
}

type managedOperationKey struct{}

func NewManagedClient(source IntegrationSource, httpClient *http.Client) *ManagedClient {
	return &ManagedClient{source: source, httpClient: httpClient}
}

// BeginOperation acquires one durable integration slot for a complete logical
// operation. Reconciliation reads and its resulting status writes must share a
// slot; they are one remote operation, not independent requests.
func (c *ManagedClient) BeginOperation(ctx context.Context) (context.Context, error) {
	_, _, config, err := c.client()
	if err != nil {
		c.record(config, err)
		return ctx, err
	}
	if err := c.gate(config); err != nil {
		c.record(config, err)
		return ctx, err
	}
	return context.WithValue(ctx, managedOperationKey{}, c), nil
}

func (c *ManagedClient) hasOperation(ctx context.Context) bool {
	owner, _ := ctx.Value(managedOperationKey{}).(*ManagedClient)
	return owner == c
}

func (c *ManagedClient) ListRequests(ctx context.Context, server fulfillment.ExternalServer) ([]fulfillment.ExternalRequest, error) {
	client, configuredServer, config, err := c.client()
	if err != nil {
		c.record(config, err)
		return nil, err
	}
	if !c.hasOperation(ctx) {
		if err := c.gate(config); err != nil {
			c.record(config, err)
			return nil, err
		}
	}
	version, err := client.TestConnection(ctx, config.BaseURL, config.MinimumVersionMajor)
	if err != nil {
		c.recordVersion(config, version, err)
		return nil, err
	}
	configuredServer.ID, configuredServer.ServerKey = server.ID, server.ServerKey
	requests, err := client.ListRequests(ctx, configuredServer)
	c.recordVersion(config, version, err)
	return requests, err
}

func (c *ManagedClient) CancelRequest(ctx context.Context, server fulfillment.ExternalServer, requestID string) error {
	client, configuredServer, config, err := c.client()
	if err != nil {
		c.record(config, err)
		return err
	}
	if !c.hasOperation(ctx) {
		if err := c.gate(config); err != nil {
			c.record(config, err)
			return err
		}
	}
	version, err := client.TestConnection(ctx, config.BaseURL, config.MinimumVersionMajor)
	if err != nil {
		c.recordVersion(config, version, err)
		return err
	}
	configuredServer.ID, configuredServer.ServerKey = server.ID, server.ServerKey
	err = client.CancelRequest(ctx, configuredServer, requestID)
	c.recordVersion(config, version, err)
	return err
}

// DeleteMedia clears a title from Seerr: its requests go and it becomes
// requestable again.
func (c *ManagedClient) DeleteMedia(ctx context.Context, server fulfillment.ExternalServer, mediaID string) error {
	client, configuredServer, config, err := c.client()
	if err != nil {
		c.record(config, err)
		return err
	}
	if !c.hasOperation(ctx) {
		if err := c.gate(config); err != nil {
			c.record(config, err)
			return err
		}
	}
	version, err := client.TestConnection(ctx, config.BaseURL, config.MinimumVersionMajor)
	if err != nil {
		c.recordVersion(config, version, err)
		return err
	}
	configuredServer.ID, configuredServer.ServerKey = server.ID, server.ServerKey
	err = client.DeleteMedia(ctx, configuredServer, mediaID)
	c.recordVersion(config, version, err)
	return err
}

func (c *ManagedClient) UpdateMediaStatus(ctx context.Context, server fulfillment.ExternalServer, mediaID, status string, is4k bool) error {
	client, configuredServer, config, err := c.client()
	if err != nil {
		c.record(config, err)
		return err
	}
	if !c.hasOperation(ctx) {
		if err := c.gate(config); err != nil {
			c.record(config, err)
			return err
		}
	}
	version, err := client.TestConnection(ctx, config.BaseURL, config.MinimumVersionMajor)
	if err != nil {
		c.recordVersion(config, version, err)
		return err
	}
	configuredServer.ID, configuredServer.ServerKey = server.ID, server.ServerKey
	err = client.UpdateMediaStatus(ctx, configuredServer, mediaID, status, is4k)
	c.recordVersion(config, version, err)
	return err
}

func (c *ManagedClient) TestConnection(ctx context.Context) (string, error) {
	client, _, config, err := c.client()
	if err != nil {
		c.record(config, err)
		return "", err
	}
	if err := c.gate(config); err != nil {
		c.record(config, err)
		return "", err
	}
	version, err := client.TestConnection(ctx, config.BaseURL, config.MinimumVersionMajor)
	c.recordVersion(config, version, err)
	return version, err
}

// gate acquires one durable rate-limit slot for a whole managed operation (probe, list pages, cancel).
// Gating each HTTP request would trip the default 1s spacing on the second request of every reconcile.
func (c *ManagedClient) gate(config *fulfillment.SeerrIntegrationRuntimeConfig) error {
	if c == nil || c.source == nil || config == nil {
		return fulfillment.ErrNotFound
	}
	err := c.source.AcquireSeerrIntegrationGate(time.Now().UTC(), time.Duration(config.RateLimitSeconds)*time.Second)
	if errors.Is(err, fulfillment.ErrRateLimited) {
		return &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestRateLimited, Op: "gate", Err: err}
	}
	return err
}

func (c *ManagedClient) client() (*Client, fulfillment.ExternalServer, *fulfillment.SeerrIntegrationRuntimeConfig, error) {
	if c == nil || c.source == nil {
		return nil, fulfillment.ExternalServer{}, nil, fulfillment.ErrNotFound
	}
	config, err := c.source.SeerrIntegrationRuntimeConfig()
	if err != nil {
		return nil, fulfillment.ExternalServer{}, nil, err
	}
	if !config.Enabled || config.BaseURL == "" {
		return nil, fulfillment.ExternalServer{}, config, fulfillment.ErrNotFound
	}
	httpClient := c.httpClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	timed := *httpClient
	timed.Timeout = time.Duration(config.TimeoutSeconds) * time.Second
	// Seerr's own 429 Retry-After windows are persisted durably.
	client := NewClient(config.APIKey, &timed).WithHooks(nil, func(response *http.Response) {
		if response.StatusCode == http.StatusTooManyRequests {
			_ = c.source.ApplySeerrRetryAfter(time.Now().UTC(), retryAfter(response.Header.Get("Retry-After")))
		}
	})
	return client, fulfillment.ExternalServer{Source: "seerr", BaseURL: config.BaseURL}, config, nil
}

func (c *ManagedClient) record(config *fulfillment.SeerrIntegrationRuntimeConfig, err error) {
	c.recordVersion(config, "", err)
}

func (c *ManagedClient) recordVersion(config *fulfillment.SeerrIntegrationRuntimeConfig, version string, err error) {
	if c == nil || c.source == nil || config == nil {
		return
	}
	health := fulfillment.SeerrIntegrationHealth{State: healthState(err), Version: version, UpdatedAt: time.Now().UTC()}
	if err == nil {
		health.LastContactAt = health.UpdatedAt
	} else {
		kind := fulfillment.ExternalRequestKindOf(err)
		health.Category = string(kind)
		if health.Category == "" {
			health.Category = "unavailable"
		}
		health.Message = seerrFailureMessage(kind)
	}
	_ = c.source.RecordSeerrHealth(health)
}

func seerrFailureMessage(kind fulfillment.ExternalRequestErrorKind) string {
	switch kind {
	case fulfillment.ExternalRequestUnauthorized:
		return "Seerr rejected the API token"
	case fulfillment.ExternalRequestRateLimited:
		return "Seerr rate limit is active"
	case fulfillment.ExternalRequestMalformed:
		return "Seerr configuration is invalid"
	case fulfillment.ExternalRequestNotFound:
		return "Seerr endpoint not found"
	case fulfillment.ExternalRequestUnavailable:
		return "Seerr is unreachable"
	case fulfillment.ExternalRequestRejected:
		return "Seerr rejected the request"
	default:
		return "Seerr coordination failed"
	}
}

func healthState(err error) string {
	if err == nil {
		return "healthy"
	}
	return "degraded"
}

// TestConnection reads only Seerr's status endpoint. It uses the supplied
// HTTP client unchanged, so callers cannot accidentally disable TLS checks.
func (c *Client) TestConnection(ctx context.Context, baseURL string, minimumMajor ...int) (string, error) {
	base, err := parseBaseURL(baseURL)
	if err != nil {
		return "", &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestMalformed, Op: "test", Err: fmt.Errorf("invalid Seerr base URL")}
	}
	base.RawQuery, base.Fragment = "", ""
	base.Path = strings.TrimSuffix(base.Path, "/") + "/api/v1/status"
	base.RawPath = ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String(), nil)
	if err != nil {
		return "", &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestMalformed, Op: "test", Err: err}
	}
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("X-Api-Key", c.token)
	}
	response, err := c.do(req)
	if err != nil {
		return "", requestError("test", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", externalRequestHTTPError("test", response)
	}
	var payload struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil || strings.TrimSpace(payload.Version) == "" {
		if err == nil {
			err = fmt.Errorf("status response has no version")
		}
		return "", &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestMalformed, Op: "test", Err: err}
	}
	if len(minimumMajor) > 0 && minimumMajor[0] > 0 {
		major, err := versionMajor(payload.Version)
		if err != nil || major < minimumMajor[0] {
			return "", &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestRejected, Op: "test", Err: fmt.Errorf("unsupported Seerr version")}
		}
	}
	return payload.Version, nil
}

func NewClient(token string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{httpClient: httpClient, token: token}
}

func (c *Client) WithHooks(before func() error, after func(*http.Response)) *Client {
	c.beforeRequest, c.afterResponse = before, after
	return c
}

func (c *Client) do(req *http.Request) (*http.Response, error) {
	if c.beforeRequest != nil {
		if err := c.beforeRequest(); err != nil {
			return nil, err
		}
	}
	response, err := c.httpClient.Do(req)
	if response != nil && c.afterResponse != nil {
		c.afterResponse(response)
	}
	return response, err
}

type requestPage struct {
	PageInfo struct {
		Page     int `json:"page"`
		Pages    int `json:"pages"`
		PageSize int `json:"pageSize"`
	} `json:"pageInfo"`
	Results []request `json:"results"`
}
type request struct {
	ID        json.RawMessage `json:"id"`
	Status    json.RawMessage `json:"status"`
	UpdatedAt string          `json:"updatedAt"`
	Is4k      bool            `json:"is4k"`
	Media     struct {
		ID        json.RawMessage `json:"id"`
		TMDbID    int             `json:"tmdbId"`
		MediaType string          `json:"mediaType"`
		Status    json.RawMessage `json:"status"`
		Status4k  json.RawMessage `json:"status4k"`
	} `json:"media"`
	RequestedBy struct {
		ID          json.RawMessage `json:"id"`
		DisplayName string          `json:"displayName"`
		Username    string          `json:"username"`
		Email       string          `json:"email"`
	} `json:"requestedBy"`
}

// ListRequests follows Seerr's pageInfo/results response and deliberately
// exposes no write operation. A malformed page fails the whole snapshot.
func (c *Client) ListRequests(ctx context.Context, server fulfillment.ExternalServer) ([]fulfillment.ExternalRequest, error) {
	base, err := parseBaseURL(server.BaseURL)
	if err != nil {
		return nil, &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestMalformed, Op: "list", Err: err}
	}
	base.RawQuery = ""
	base.Fragment = ""
	root := strings.TrimSuffix(base.String(), "/")
	var all []fulfillment.ExternalRequest
	for page := 1; ; page++ {
		u := *base
		u.Path = strings.TrimSuffix(u.Path, "/") + "/api/v1/request"
		u.RawPath = ""
		query := u.Query()
		query.Set("take", "100")
		query.Set("skip", strconv.Itoa((page-1)*100))
		u.RawQuery = query.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		if c.token != "" {
			req.Header.Set("X-Api-Key", c.token)
		}
		response, err := c.do(req)
		if err != nil {
			return all, requestError("list", err)
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			response.Body.Close()
			return all, externalRequestHTTPError("list", response)
		}
		var payload requestPage
		err = json.NewDecoder(response.Body).Decode(&payload)
		response.Body.Close()
		if err != nil {
			return all, &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestMalformed, Op: "list", Err: err}
		}
		for _, raw := range payload.Results {
			observed, err := normalize(raw, root)
			if err != nil {
				return all, err
			}
			all = append(all, observed)
		}
		if payload.PageInfo.Pages == 0 || page >= payload.PageInfo.Pages {
			return all, nil
		}
	}
}

// CancelRequest deletes one Seerr request. A successful response only
// proves command acceptance; callers must reconcile absence before completion.
func (c *Client) CancelRequest(ctx context.Context, server fulfillment.ExternalServer, requestID string) error {
	if requestID == "" {
		return &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestMalformed, Op: "delete", Err: fmt.Errorf("request ID is required")}
	}
	base, err := parseBaseURL(server.BaseURL)
	if err != nil {
		return &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestMalformed, Op: "delete", Err: fmt.Errorf("invalid Seerr base URL")}
	}
	base.RawQuery, base.Fragment = "", ""
	base.Path = strings.TrimSuffix(base.Path, "/") + "/api/v1/request/" + url.PathEscape(requestID)
	base.RawPath = ""
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, base.String(), nil)
	if err != nil {
		return &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestMalformed, Op: "delete", Err: err}
	}
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("X-Api-Key", c.token)
	}
	response, err := c.do(req)
	if err != nil {
		return requestError("delete", err)
	}
	response.Body.Close()
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return nil
	}
	return externalRequestHTTPError("delete", response)
}

// DeleteMedia removes a media item and its requests from Seerr. Seerr needs
// the main (admin) API key for this endpoint.
func (c *Client) DeleteMedia(ctx context.Context, server fulfillment.ExternalServer, mediaID string) error {
	if mediaID == "" {
		return &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestMalformed, Op: "delete-media", Err: fmt.Errorf("media ID is required")}
	}
	base, err := parseBaseURL(server.BaseURL)
	if err != nil {
		return &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestMalformed, Op: "delete-media", Err: fmt.Errorf("invalid Seerr base URL")}
	}
	base.RawQuery, base.Fragment = "", ""
	base.Path = strings.TrimSuffix(base.Path, "/") + "/api/v1/media/" + url.PathEscape(mediaID)
	base.RawPath = ""
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, base.String(), nil)
	if err != nil {
		return &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestMalformed, Op: "delete-media", Err: err}
	}
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("X-Api-Key", c.token)
	}
	response, err := c.do(req)
	if err != nil {
		return requestError("delete-media", err)
	}
	response.Body.Close()
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return nil
	}
	return externalRequestHTTPError("delete-media", response)
}

// UpdateMediaStatus takes a Seerr media status name ("processing", "available", ...). Seerr requires
// the main (admin) API key for this endpoint.
func (c *Client) UpdateMediaStatus(ctx context.Context, server fulfillment.ExternalServer, mediaID, status string, is4k bool) error {
	if mediaID == "" {
		return &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestMalformed, Op: "update", Err: fmt.Errorf("media ID is required")}
	}
	base, err := parseBaseURL(server.BaseURL)
	if err != nil {
		return &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestMalformed, Op: "update", Err: fmt.Errorf("invalid Seerr base URL")}
	}
	base.RawQuery, base.Fragment = "", ""
	base.Path = strings.TrimSuffix(base.Path, "/") + "/api/v1/media/" + url.PathEscape(mediaID) + "/" + url.PathEscape(status)
	base.RawPath = ""
	body := bytes.NewBufferString(fmt.Sprintf(`{"is4k":%t}`, is4k))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base.String(), body)
	if err != nil {
		return &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestMalformed, Op: "update", Err: err}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("X-Api-Key", c.token)
	}
	response, err := c.do(req)
	if err != nil {
		return requestError("update", err)
	}
	response.Body.Close()
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return nil
	}
	return externalRequestHTTPError("update", response)
}

func requestError(op string, err error) error {
	if fulfillment.ExternalRequestKindOf(err) != "" {
		return err
	}
	return &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestUnavailable, Op: op, Err: err}
}

func externalRequestHTTPError(op string, response *http.Response) error {
	status := response.StatusCode
	kind := fulfillment.ExternalRequestRejected
	switch status {
	case http.StatusNotFound:
		kind = fulfillment.ExternalRequestNotFound
	case http.StatusUnauthorized, http.StatusForbidden:
		kind = fulfillment.ExternalRequestUnauthorized
	case http.StatusRequestTimeout:
		kind = fulfillment.ExternalRequestUnavailable
	case http.StatusTooManyRequests:
		kind = fulfillment.ExternalRequestRateLimited
	default:
		if status >= 500 {
			kind = fulfillment.ExternalRequestUnavailable
		}
	}
	return &fulfillment.ExternalRequestError{Kind: kind, Op: op, RetryAfter: retryAfter(response.Header.Get("Retry-After")), Err: fmt.Errorf("HTTP %d", status)}
}

func parseBaseURL(raw string) (*url.URL, error) {
	base, err := url.Parse(raw)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, fmt.Errorf("invalid Seerr base URL")
	}
	return base, nil
}

func retryAfter(value string) time.Duration {
	seconds, err := strconv.Atoi(strings.TrimSpace(value))
	if err == nil {
		if seconds <= 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(time.Until(at), 0)
	}
	return 0
}

func versionMajor(version string) (int, error) {
	major := strings.Split(strings.TrimPrefix(strings.TrimSpace(version), "v"), ".")[0]
	return strconv.Atoi(major)
}

func normalize(raw request, root string) (fulfillment.ExternalRequest, error) {
	id := rawScalar(raw.ID)
	if id == "" {
		return fulfillment.ExternalRequest{}, fmt.Errorf("Seerr request has no id")
	}
	updated := time.Time{}
	if raw.UpdatedAt != "" {
		parsed, err := time.Parse(time.RFC3339, raw.UpdatedAt)
		if err != nil {
			return fulfillment.ExternalRequest{}, fmt.Errorf("invalid Seerr updatedAt: %w", err)
		}
		updated = parsed
	}
	payload, err := json.Marshal(raw)
	if err != nil {
		return fulfillment.ExternalRequest{}, err
	}
	return fulfillment.ExternalRequest{ID: id, MediaID: rawScalar(raw.Media.ID), MediaType: strings.ToLower(raw.Media.MediaType), TMDbID: raw.Media.TMDbID, UserID: rawScalar(raw.RequestedBy.ID), UserDisplayName: requesterName(raw), Status: remoteStatus(raw.Status), UpdatedAt: updated, URL: strings.TrimSuffix(root, "/") + "/request/" + id, Payload: payload}, nil
}

// requesterName prefers the display name, falling back to username, then
// email, then the raw id so operator-facing cards never show a bare "1".
func requesterName(raw request) string {
	for _, candidate := range []string{raw.RequestedBy.DisplayName, raw.RequestedBy.Username, raw.RequestedBy.Email} {
		if strings.TrimSpace(candidate) != "" {
			return strings.TrimSpace(candidate)
		}
	}
	return rawScalar(raw.RequestedBy.ID)
}
func rawScalar(value json.RawMessage) string {
	var stringValue string
	if json.Unmarshal(value, &stringValue) == nil {
		return stringValue
	}
	var number json.Number
	if json.Unmarshal(value, &number) == nil {
		return number.String()
	}
	return ""
}
func remoteStatus(value json.RawMessage) string {
	var text string
	if json.Unmarshal(value, &text) == nil {
		return strings.ToLower(text)
	}
	var status int
	if json.Unmarshal(value, &status) != nil {
		return "unknown"
	}
	switch status {
	case 1:
		return "pending"
	case 2:
		return "approved"
	case 3:
		return "declined"
	case 4, 5:
		return "available"
	default:
		return "unknown"
	}
}

package seerr

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

type managedSource struct {
	config     fulfillment.SeerrIntegrationRuntimeConfig
	gates      int
	gateErr    error
	gateErrors []error
	retryAfter time.Duration
	health     []fulfillment.SeerrIntegrationHealth
}

func (s *managedSource) SeerrIntegrationRuntimeConfig() (*fulfillment.SeerrIntegrationRuntimeConfig, error) {
	return &s.config, nil
}
func (s *managedSource) AcquireSeerrIntegrationGate(_ time.Time, _ time.Duration) error {
	s.gates++
	if index := s.gates - 1; index < len(s.gateErrors) {
		return s.gateErrors[index]
	}
	return s.gateErr
}
func (s *managedSource) ApplySeerrRetryAfter(_ time.Time, retryAfter time.Duration) error {
	s.retryAfter = retryAfter
	return nil
}
func (s *managedSource) RecordSeerrHealth(health fulfillment.SeerrIntegrationHealth) error {
	s.health = append(s.health, health)
	return nil
}

func TestManagedClientRecordsActionableFailureMessages(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The status probe 401s first: coordination then fails as
		// unauthorized, and the recorded message must say the token was
		// rejected instead of the generic "Seerr coordination failed".
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer server.Close()
	source := &managedSource{config: fulfillment.SeerrIntegrationRuntimeConfig{SeerrIntegration: fulfillment.SeerrIntegration{BaseURL: server.URL, Enabled: true, TimeoutSeconds: 3, MinimumVersionMajor: 3, RateLimitSeconds: 1}, APIKey: "wrong-token"}}
	client := NewManagedClient(source, server.Client())
	if _, err := client.ListRequests(context.Background(), fulfillment.ExternalServer{}); err == nil {
		t.Fatal("expected unauthorized error")
	}
	if len(source.health) != 1 {
		t.Fatalf("health records = %d, want 1", len(source.health))
	}
	h := source.health[0]
	if h.State != "degraded" || h.Category != "unauthorized" || h.Message != "Seerr rejected the API token" {
		t.Fatalf("health = %+v, want degraded/unauthorized with actionable message", h)
	}
}

func TestClientListsEveryPageWithoutRemoteMutation(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("method = %s, want GET", r.Method)
		}
		if r.Header.Get("X-Api-Key") != "secret" {
			t.Fatal("missing API key")
		}
		requests++
		if r.URL.Query().Get("skip") == "0" {
			_, _ = w.Write([]byte(`{"pageInfo":{"page":1,"pages":2},"results":[{"id":1,"status":2,"updatedAt":"2026-01-01T00:00:00Z","media":{"id":7,"tmdbId":42},"requestedBy":{"id":3}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"pageInfo":{"page":2,"pages":2},"results":[{"id":2,"status":4,"media":{"id":8,"tmdbId":43},"requestedBy":{"id":4}}]}`))
	}))
	defer server.Close()

	items, err := NewClient("secret", server.Client()).ListRequests(context.Background(), fulfillment.ExternalServer{BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if requests != 2 || len(items) != 2 || items[0].Status != "approved" || items[1].Status != "available" {
		t.Fatalf("unexpected normalized requests: %#v", items)
	}
}

func TestClientPreservesReverseProxyBasePathAndNormalizesMediaType(t *testing.T) {
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_, _ = w.Write([]byte(`{"pageInfo":{"page":1,"pages":1},"results":[{"id":1,"status":2,"media":{"id":7,"tmdbId":42,"mediaType":"movie"},"requestedBy":{"id":3}}]}`))
	}))
	defer server.Close()

	items, err := NewClient("", server.Client()).ListRequests(context.Background(), fulfillment.ExternalServer{BaseURL: server.URL + "/seerr"})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/seerr/api/v1/request" {
		t.Fatalf("request path = %q, want reverse-proxy base path retained", path)
	}
	if len(items) != 1 || items[0].MediaType != "movie" || items[0].URL != server.URL+"/seerr/request/1" {
		t.Fatalf("normalized request = %#v, want movie type and proxied URL", items)
	}
}

func TestClientCancelsRequestWithTypedResults(t *testing.T) {
	method, path, token := "", "", ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, token = r.Method, r.URL.Path, r.Header.Get("X-Api-Key")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	client := NewClient("secret", server.Client())
	if err := client.CancelRequest(context.Background(), fulfillment.ExternalServer{BaseURL: server.URL + "/seerr"}, "12"); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodDelete || path != "/seerr/api/v1/request/12" || token != "secret" {
		t.Fatalf("request = %s %s token=%q", method, path, token)
	}

	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer denied.Close()
	if got := fulfillment.ExternalRequestKindOf(NewClient("", denied.Client()).CancelRequest(context.Background(), fulfillment.ExternalServer{BaseURL: denied.URL}, "12")); got != fulfillment.ExternalRequestUnauthorized {
		t.Fatalf("error kind = %q, want unauthorized", got)
	}
}

func TestClientUpdatesMediaStatus(t *testing.T) {
	method, path, token, body := "", "", "", ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, token = r.Method, r.URL.Path, r.Header.Get("X-Api-Key")
		raw, _ := io.ReadAll(r.Body)
		body = string(raw)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := NewClient("secret", server.Client())
	if err := client.UpdateMediaStatus(context.Background(), fulfillment.ExternalServer{BaseURL: server.URL + "/seerr"}, "77", "available", false); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPost || path != "/seerr/api/v1/media/77/available" || token != "secret" {
		t.Fatalf("request = %s %s token=%q", method, path, token)
	}
	if !strings.Contains(body, `"is4k":false`) {
		t.Fatalf("body = %q, want is4k false", body)
	}

	// The 4K variant targets the status4k column.
	if err := client.UpdateMediaStatus(context.Background(), fulfillment.ExternalServer{BaseURL: server.URL}, "77", "processing", true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, `"is4k":true`) {
		t.Fatalf("body = %q, want is4k true", body)
	}

	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer denied.Close()
	if got := fulfillment.ExternalRequestKindOf(NewClient("", denied.Client()).UpdateMediaStatus(context.Background(), fulfillment.ExternalServer{BaseURL: denied.URL}, "77", "available", false)); got != fulfillment.ExternalRequestUnauthorized {
		t.Fatalf("error kind = %q, want unauthorized", got)
	}
}

func TestClientTestsVersionWithoutMutatingRemoteState(t *testing.T) {
	methods := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method+" "+r.URL.Path)
		if r.Header.Get("X-Api-Key") != "secret" {
			t.Fatal("missing API key")
		}
		_, _ = w.Write([]byte(`{"version":"1.7.0"}`))
	}))
	defer server.Close()

	version, err := NewClient("secret", server.Client()).TestConnection(context.Background(), server.URL)
	if err != nil || version != "1.7.0" {
		t.Fatalf("test result = %q, %v", version, err)
	}
	if len(methods) != 1 || methods[0] != "GET /api/v1/status" {
		t.Fatalf("remote operations = %#v", methods)
	}
}

func TestClientClassifiesRateLimitedConnectionTest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	_, err := NewClient("secret", server.Client()).TestConnection(context.Background(), server.URL)
	if got := fulfillment.ExternalRequestKindOf(err); got != fulfillment.ExternalRequestRateLimited {
		t.Fatalf("error kind = %q, want rate_limited", got)
	}
	if retryAfter := fulfillment.ExternalRequestRetryAfter(err); retryAfter != 2*time.Minute {
		t.Fatalf("retry after = %v, want 2m", retryAfter)
	}
}

func TestClientRejectsUserinfoURLsAndUnsupportedVersions(t *testing.T) {
	if _, err := NewClient("secret", nil).TestConnection(context.Background(), "https://token@seerr.example"); fulfillment.ExternalRequestKindOf(err) != fulfillment.ExternalRequestMalformed {
		t.Fatalf("userinfo error kind = %q, want malformed", fulfillment.ExternalRequestKindOf(err))
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"version":"1.9.0"}`)) }))
	defer server.Close()
	_, err := NewClient("secret", server.Client()).TestConnection(context.Background(), server.URL, 2)
	if got := fulfillment.ExternalRequestKindOf(err); got != fulfillment.ExternalRequestRejected {
		t.Fatalf("version error kind = %q, want rejected", got)
	}
}

func TestManagedClientUsesCurrentSQLiteConfigAndGatesOncePerOperation(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("X-Api-Key") != "sqlite-secret" {
			t.Fatal("runtime client did not use SQLite token")
		}
		if r.URL.Path == "/api/v1/status" {
			_, _ = w.Write([]byte(`{"version":"1.7.0"}`))
			return
		}
		if calls == 2 {
			_, _ = w.Write([]byte(`{"pageInfo":{"page":1,"pages":2},"results":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"pageInfo":{"page":2,"pages":2},"results":[]}`))
	}))
	defer server.Close()
	source := &managedSource{config: fulfillment.SeerrIntegrationRuntimeConfig{SeerrIntegration: fulfillment.SeerrIntegration{BaseURL: server.URL, Enabled: true, TimeoutSeconds: 3, RateLimitSeconds: 2}, APIKey: "sqlite-secret"}}
	client := NewManagedClient(source, server.Client())
	if _, err := client.ListRequests(context.Background(), fulfillment.ExternalServer{BaseURL: "https://legacy.example"}); err != nil {
		t.Fatal(err)
	}
	// The probe plus two list pages make three HTTP calls, but only one
	// durable rate-limit gate is acquired for the whole operation, gating
	// per request would trip the spacing on the second call.
	if calls != 3 || source.gates != 1 {
		t.Fatalf("calls=%d gates=%d, want 3 HTTP calls and one durable gate per operation", calls, source.gates)
	}
	if len(source.health) != 1 || source.health[0].State != "healthy" {
		t.Fatalf("health = %#v", source.health)
	}

	source.config.Enabled = false
	if err := client.CancelRequest(context.Background(), fulfillment.ExternalServer{}, "12"); !errors.Is(err, fulfillment.ErrNotFound) {
		t.Fatalf("disabled runtime error = %v, want ErrNotFound", err)
	}
	source.config.Enabled = true
	source.gateErr = fulfillment.ErrRateLimited
	if _, err := client.ListRequests(context.Background(), fulfillment.ExternalServer{}); fulfillment.ExternalRequestKindOf(err) != fulfillment.ExternalRequestRateLimited {
		t.Fatalf("blocked gate kind = %q, want rate_limited", fulfillment.ExternalRequestKindOf(err))
	}
}

func TestManagedClientOperationSharesGateAcrossReadAndStatusWrite(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/status":
			_, _ = w.Write([]byte(`{"version":"3.0.0"}`))
		case "/api/v1/request":
			_, _ = w.Write([]byte(`{"pageInfo":{"page":1,"pages":1},"results":[]}`))
		case "/api/v1/media/7/available":
			if r.Method != http.MethodPost {
				t.Fatalf("status method = %s, want POST", r.Method)
			}
			w.WriteHeader(http.StatusOK)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	source := &managedSource{config: fulfillment.SeerrIntegrationRuntimeConfig{SeerrIntegration: fulfillment.SeerrIntegration{BaseURL: server.URL, Enabled: true, TimeoutSeconds: 3, MinimumVersionMajor: 3, RateLimitSeconds: 1}, APIKey: "sqlite-secret"}}
	client := NewManagedClient(source, server.Client())
	ctx, err := client.BeginOperation(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListRequests(ctx, fulfillment.ExternalServer{}); err != nil {
		t.Fatal(err)
	}
	if err := client.UpdateMediaStatus(ctx, fulfillment.ExternalServer{}, "7", "available", false); err != nil {
		t.Fatal(err)
	}
	if source.gates != 1 {
		t.Fatalf("gate attempts = %d, want 1", source.gates)
	}
}

func TestClientDeletesMediaItem(t *testing.T) {
	method, path, token := "", "", ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, token = r.Method, r.URL.Path, r.Header.Get("X-Api-Key")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	if err := NewClient("secret", server.Client()).DeleteMedia(context.Background(), fulfillment.ExternalServer{BaseURL: server.URL}, "99"); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodDelete || path != "/api/v1/media/99" || token != "secret" {
		t.Fatalf("request = %s %s token=%q", method, path, token)
	}
}

func TestManagedClientCancellationSharesOneGate(t *testing.T) {
	deleted := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/status":
			_, _ = w.Write([]byte(`{"version":"3.0.0"}`))
		case r.URL.Path == "/api/v1/request" && deleted:
			_, _ = w.Write([]byte(`{"pageInfo":{"page":1,"pages":1},"results":[]}`))
		case r.URL.Path == "/api/v1/request":
			_, _ = w.Write([]byte(`{"pageInfo":{"page":1,"pages":1},"results":[{"id":12,"status":2,"media":{"id":99,"tmdbId":42}}]}`))
		case r.URL.Path == "/api/v1/media/99" && r.Method == http.MethodDelete:
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/api/v1/request/12" && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	// Every gate after the first lands inside the rate-limit spacing.
	source := &managedSource{config: fulfillment.SeerrIntegrationRuntimeConfig{SeerrIntegration: fulfillment.SeerrIntegration{BaseURL: server.URL, Enabled: true, TimeoutSeconds: 3, MinimumVersionMajor: 3, RateLimitSeconds: 1}, APIKey: "secret"},
		gateErrors: []error{nil, fulfillment.ErrRateLimited, fulfillment.ErrRateLimited, fulfillment.ErrRateLimited}}
	client := NewManagedClient(source, server.Client())
	ctx, err := client.BeginOperation(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListRequests(ctx, fulfillment.ExternalServer{}); err != nil {
		t.Fatal(err)
	}
	if err := client.DeleteMedia(ctx, fulfillment.ExternalServer{}, "99"); err != nil {
		t.Fatalf("delete inside the operation: %v", err)
	}
	if err := client.CancelRequest(ctx, fulfillment.ExternalServer{}, "12"); err != nil {
		t.Fatalf("cancel inside the operation: %v", err)
	}
	if _, err := client.ListRequests(ctx, fulfillment.ExternalServer{}); err != nil {
		t.Fatal(err)
	}
	if !deleted || source.gates != 1 {
		t.Fatalf("deleted=%v gates=%d, want the delete sent under one gate", deleted, source.gates)
	}
}

package subtitles

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestOpenSubtitlesSearchAndDownload(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/subtitles":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"attributes":{"subtitle_id":"70","language":"en","release":"cut","download_count":4,"ratings":8.5,"files":[{"file_id":7}]}}]}`))
		case "/api/v1/download":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"link":"https://` + r.Host + `/content"}`))
		case "/content":
			_, _ = w.Write([]byte("1\n00:00:00,000 --> 00:00:01,000\nsubtitle\n"))
		}
	}))
	defer srv.Close()
	p := &OpenSubtitles{BaseURL: srv.URL, APIKey: "secret", Client: srv.Client()}
	got, err := p.Search(context.Background(), SearchRequest{Languages: []string{"en"}, Title: "Film"})
	if err != nil || len(got) != 1 || got[0].ProviderID != "7" {
		t.Fatalf("got=%#v err=%v", got, err)
	}
	data, err := p.Download(context.Background(), got[0])
	if err != nil || !strings.Contains(string(data), "subtitle") {
		t.Fatalf("data=%q err=%v", data, err)
	}
}

func TestOpenSubtitlesAuthError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusUnauthorized) }))
	defer srv.Close()
	p := &OpenSubtitles{BaseURL: srv.URL, Client: srv.Client()}
	_, err := p.Search(context.Background(), SearchRequest{Languages: []string{"en"}, Title: "Film"})
	if !errors.Is(err, ErrProviderAuth) {
		t.Fatalf("err=%v", err)
	}
}

func TestOpenSubtitlesRefreshesExpiredToken(t *testing.T) {
	var loginCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/login" {
			loginCalls++
			_, _ = w.Write([]byte(`{"token":"fresh"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer fresh" {
			http.Error(w, "expired", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	p := &OpenSubtitles{BaseURL: srv.URL, APIKey: "key", Username: "user", Password: "password", Token: "expired", Client: srv.Client()}
	if _, err := p.Search(context.Background(), SearchRequest{Languages: []string{"en"}, Title: "Film"}); err != nil {
		t.Fatal(err)
	}
	if loginCalls != 1 {
		t.Fatalf("login calls=%d", loginCalls)
	}
}

func TestOpenSubtitlesPreservesRateLimitRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "slow down", http.StatusTooManyRequests)
	}))
	defer srv.Close()
	_, err := (&OpenSubtitles{BaseURL: srv.URL, APIKey: "key", Client: srv.Client()}).Search(context.Background(), SearchRequest{Languages: []string{"en"}, Title: "Film"})
	var retry *RetryAfterError
	if !errors.As(err, &retry) || retry.RetryAfter.IsZero() {
		t.Fatalf("rate error=%v", err)
	}
}

func TestOpenSubtitlesSearchIgnoresUndocumentedRuntime(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"attributes":{"subtitle_id":"7","language":"en","release":"cut","files":[{"file_id":7}],"feature_details":{"title":"Film","year":2020,"movie_runtime":148}}}]}`))
	}))
	defer srv.Close()
	p := &OpenSubtitles{BaseURL: srv.URL, APIKey: "secret", Client: srv.Client()}
	got, err := p.Search(context.Background(), SearchRequest{Languages: []string{"en"}, Title: "Film"})
	if err != nil || len(got) != 1 {
		t.Fatalf("got=%#v err=%v", got, err)
	}
	if got[0].RuntimeSeconds != 0 {
		t.Fatalf("provider runtime has no documented unit and must not be trusted: %d", got[0].RuntimeSeconds)
	}
}

func TestOpenSubtitlesAPIKeyOnlyHealthAndDownload(t *testing.T) {
	var paths []string
	var agents []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		agents = append(agents, r.Header.Get("User-Agent"))
		if r.Header.Get("Api-Key") != "only-key" {
			http.Error(w, "no key", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v1/infos/formats":
			w.Header().Set("ratelimit-remaining", "9")
			_, _ = w.Write([]byte(`{"data":{"output_formats":["srt"]}}`))
		case "/api/v1/download":
			http.Error(w, "download limit reached", http.StatusNotAcceptable)
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	p := &OpenSubtitles{BaseURL: srv.URL, APIKey: "only-key", Client: srv.Client()}

	health := p.Health(context.Background())
	if !health.Healthy {
		t.Fatalf("an API key alone must pass the health check, got %+v", health)
	}
	if health.QuotaRemaining == nil || *health.QuotaRemaining != 9 {
		t.Fatalf("quota must be read from the documented rate limit header, got %+v", health)
	}
	if !strings.Contains(health.Message, "anonymous") {
		t.Fatalf("health must explain the anonymous download limit, got %q", health.Message)
	}

	_, err := p.Download(context.Background(), Candidate{ProviderID: "7"})
	if !errors.Is(err, ErrProviderQuota) {
		t.Fatalf("an exhausted anonymous limit is a quota failure, got %v", err)
	}
	if !strings.Contains(err.Error(), "username and password") {
		t.Fatalf("quota error must say an account raises the limit, got %q", err)
	}
	for _, path := range paths {
		if path == "/api/v1/login" {
			t.Fatal("login must not be attempted without a username and password")
		}
	}
	for _, agent := range agents {
		if !strings.HasPrefix(agent, "ArrGo v") {
			t.Fatalf("every request must carry the mandatory User-Agent, got %q", agent)
		}
	}
}

func TestOpenSubtitlesHealthReportsUnexpectedStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer srv.Close()
	p := &OpenSubtitles{BaseURL: srv.URL, APIKey: "key", Client: srv.Client()}
	health := p.Health(context.Background())
	if health.Healthy || !strings.Contains(health.Message, "404") {
		t.Fatalf("an unexpected status must be reported, got %+v", health)
	}
}

func TestOpenSubtitlesReauthenticatesOnInvalidToken(t *testing.T) {
	var logins int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/login" {
			logins++
			_, _ = w.Write([]byte(`{"token":"fresh"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer fresh" {
			http.Error(w, `{"message":"invalid token"}`, http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	p := &OpenSubtitles{BaseURL: srv.URL, APIKey: "key", Username: "user", Password: "pass", Token: "stale", Client: srv.Client()}
	if _, err := p.Search(context.Background(), SearchRequest{Languages: []string{"en"}, Title: "Film"}); err != nil {
		t.Fatalf("an expired token must be refreshed, got %v", err)
	}
	if logins != 1 {
		t.Fatalf("expected one login, got %d", logins)
	}
}

func TestOpenSubtitlesLoginFailuresKeepTheAPIMessage(t *testing.T) {
	status := http.StatusUnauthorized
	message := `{"message":"Error, invalid username/password  ","status":401}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/login" {
			if r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Api-Key") != "key" || r.Header.Get("User-Agent") == "" {
				t.Errorf("login headers=%v", r.Header)
			}
			http.Error(w, message, status)
			return
		}
		http.Error(w, `{"message":"unauthorized"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()
	p := &OpenSubtitles{BaseURL: srv.URL, APIKey: "key", Username: "user", Password: "pass", Client: srv.Client()}

	health := p.Health(context.Background())
	if health.Healthy || !strings.Contains(health.Message, "invalid username/password") {
		t.Fatalf("health must carry the provider message, got %+v", health)
	}

	status = http.StatusTooManyRequests
	message = `{"message":"Login rate limit exceeded: 1 req/sec per IP"}`
	_, err := p.Search(context.Background(), SearchRequest{Languages: []string{"en"}, Title: "Film"})
	if errors.Is(err, ErrProviderAuth) || !errors.Is(err, ErrProviderRate) {
		t.Fatalf("a rate limited login is not an auth failure, got %v", err)
	}
	if !strings.Contains(err.Error(), "1 req/sec per IP") {
		t.Fatalf("rate limit error must carry the provider message, got %q", err)
	}
	rateLimited := p.Health(context.Background())
	if rateLimited.Healthy || !strings.Contains(rateLimited.Message, "Login rate limit exceeded") {
		t.Fatalf("health must report the login rate limit, got %+v", rateLimited)
	}
}

func TestOpenSubtitlesHealthNeverEchoesCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"bad key top-secret-key"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()
	p := &OpenSubtitles{BaseURL: srv.URL, APIKey: "top-secret-key", Client: srv.Client()}
	health := p.Health(context.Background())
	if strings.Contains(health.Message, "top-secret-key") {
		t.Fatalf("health message leaked a credential: %q", health.Message)
	}
	if !strings.Contains(health.Message, "[redacted]") || !strings.Contains(health.Message, "HTTP 401") {
		t.Fatalf("health must keep the redacted provider message and status, got %q", health.Message)
	}
}

func TestOpenSubtitlesHealthProbeValidatesTheAPIKey(t *testing.T) {
	var queries []string
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		queries = append(queries, r.URL.RawQuery)
		if r.Header.Get("Api-Key") != "good-key" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"You cannot consume this service","request_id":"abc123"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"output_formats":["srt"]}}`))
	}))
	defer srv.Close()
	p := &OpenSubtitles{BaseURL: srv.URL, APIKey: "stale-key", Username: "user", Password: "pass", Client: srv.Client()}

	health := p.Health(context.Background())
	if health.Healthy {
		t.Fatalf("a key the provider refuses must fail the connection test, got %+v", health)
	}
	if !strings.Contains(health.Message, "API key") || strings.Contains(health.Message, "username or password") {
		t.Fatalf("health must blame the API key, got %q", health.Message)
	}
	if !strings.Contains(health.Message, "abc123") {
		t.Fatalf("health must carry the provider request id, got %q", health.Message)
	}
	for _, path := range paths {
		if path == "/api/v1/login" {
			t.Fatal("a rejected API key must not be retried as a login")
		}
	}
	p.Health(context.Background())
	if len(queries) < 2 || queries[0] == "" || queries[0] == queries[1] {
		t.Fatalf("each probe must defeat the provider cache with its own query, got %q", queries)
	}
}

func TestOpenSubtitlesLoginRejectedKeyIsNotAnAccountFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"You cannot consume this service","request_id":"ff01"}`))
	}))
	defer srv.Close()
	p := &OpenSubtitles{BaseURL: srv.URL, APIKey: "bad-key", Username: "user", Password: "pass", Client: srv.Client()}
	err := p.login(context.Background())
	if !errors.Is(err, ErrProviderAuth) {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(err.Error(), "API key") {
		t.Fatalf("a rejected consumer must name the API key, got %q", err)
	}
	if strings.Contains(err.Error(), "username or password") {
		t.Fatalf("an API key fault must never be reported as an account fault, got %q", err)
	}
	if !strings.Contains(err.Error(), "ff01") {
		t.Fatalf("the error must carry the request id, got %q", err)
	}
}

func TestOpenSubtitlesWithoutAPIKeyNeverReachesTheNetwork(t *testing.T) {
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	p := &OpenSubtitles{BaseURL: srv.URL, Username: "user", Password: "pass", Client: srv.Client()}
	for _, err := range []error{
		errorOf(func() error {
			_, err := p.Search(context.Background(), SearchRequest{Languages: []string{"en"}, Title: "Film"})
			return err
		}),
		errorOf(func() error { _, err := p.Download(context.Background(), Candidate{ProviderID: "7"}); return err }),
		p.login(context.Background()),
	} {
		if !errors.Is(err, ErrProviderAuth) || !strings.Contains(err.Error(), "no OpenSubtitles API key is saved") {
			t.Fatalf("a missing API key must fail loudly before the request, got %v", err)
		}
	}
	if health := p.Health(context.Background()); health.Healthy || !strings.Contains(health.Message, "no OpenSubtitles API key") {
		t.Fatalf("health without a key must say so, got %+v", health)
	}
	if requests != 0 {
		t.Fatalf("a client with no API key sent %d requests", requests)
	}
}

func errorOf(call func() error) error { return call() }

func TestOpenSubtitlesClassifiesProviderResponses(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		account bool
		is      error
		names   string
		notName string
	}{
		{name: "api key", status: 403, body: `{"message":"You cannot consume this service","request_id":"r1"}`, is: ErrProviderAuth, names: "API key", notName: "username or password"},
		{name: "user agent", status: 403, body: `{"error":"User agent required"}`, is: ErrProviderAuth, names: "User-Agent", notName: "API key"},
		{name: "account", status: 401, body: `{"message":"Error, invalid username/password  ","status":401}`, is: ErrProviderAuth, names: "username or password", notName: "API key is missing"},
		{name: "login rate limit", status: 429, body: `{"message":"Login rate limit exceeded: 1 req/sec per IP"}`, is: ErrProviderRate, names: "one login per second"},
		{name: "expired token", status: 500, body: `{"message":"invalid token"}`, is: ErrProviderAuth, names: "session token"},
		{name: "anonymous quota", status: 406, body: `{"message":"download limit reached"}`, is: ErrProviderAnonymousQuota, names: "anonymous download limit"},
		{name: "account quota", status: 406, body: `{"message":"download limit reached"}`, account: true, is: ErrProviderQuota, names: "download quota"},
		{name: "unknown status", status: 418, body: `{"message":"Teapot","request_id":"r9"}`, is: ErrProviderDown, names: "HTTP 418"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
			}))
			defer srv.Close()
			p := &OpenSubtitles{BaseURL: srv.URL, APIKey: "key", Client: srv.Client()}
			if c.account {
				p.Username, p.Password = "user", "pass"
			}
			resp, err := p.request(context.Background(), http.MethodGet, "/api/v1/subtitles", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			got := p.classify(resp)
			if !errors.Is(got, c.is) {
				t.Fatalf("classified as %v, want %v", got, c.is)
			}
			if !strings.Contains(got.Error(), c.names) {
				t.Fatalf("message %q must name %q", got, c.names)
			}
			if c.notName != "" && strings.Contains(got.Error(), c.notName) {
				t.Fatalf("message %q must not blame %q", got, c.notName)
			}
			if !strings.Contains(got.Error(), fmt.Sprintf("HTTP %d", c.status)) {
				t.Fatalf("message %q must carry the status", got)
			}
		})
	}
}

func TestOpenSubtitlesUnknownResponseKeepsItsOwnFacts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte(`{"message":"Teapot mode","request_id":"req-42"}`))
	}))
	defer srv.Close()
	p := &OpenSubtitles{BaseURL: srv.URL, APIKey: "key", Username: "user", Password: "pass", Client: srv.Client()}
	_, err := p.Search(context.Background(), SearchRequest{Languages: []string{"en"}, Title: "Film"})
	for _, want := range []string{"HTTP 418", "Teapot mode", "request_id req-42"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("an unrecognised response must keep %q, got %q", want, err)
		}
	}
	if errors.Is(err, ErrProviderAuth) {
		t.Fatalf("an unrecognised response must not inherit an auth diagnosis, got %q", err)
	}
}

func TestOpenSubtitlesNeverLeaksCredentials(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	secrets := []string{"super-secret-key", "operator-name", "operator-password"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"You cannot consume this service: super-secret-key for operator-name with operator-password","request_id":"r7"}`))
	}))
	defer srv.Close()
	p := &OpenSubtitles{BaseURL: srv.URL, APIKey: secrets[0], Username: secrets[1], Password: secrets[2], Client: srv.Client()}
	_, searchErr := p.Search(context.Background(), SearchRequest{Languages: []string{"en"}, Title: "Film"})
	health := p.Health(context.Background())
	for _, secret := range secrets {
		for label, text := range map[string]string{"search error": searchErr.Error(), "health message": health.Message, "log": logged.String()} {
			if strings.Contains(text, secret) {
				t.Fatalf("%s leaked a credential: %q", label, text)
			}
		}
	}
	if !strings.Contains(logged.String(), "api key invalid or missing") {
		t.Fatalf("every provider outcome must be logged with its classification, got %q", logged.String())
	}
}

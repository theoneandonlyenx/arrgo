package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"

	"github.com/go-chi/chi/v5"
)

type fakeQbittorrentSource struct {
	mappings  []downloader.PathMapping
	config    *fulfillment.QbittorrentConnectionRuntimeConfig
	err       error
	updateErr error
}

func (f *fakeQbittorrentSource) GetQbittorrentConnection() (*fulfillment.QbittorrentConnection, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.config == nil {
		return nil, fulfillment.ErrNotFound
	}
	return &f.config.QbittorrentConnection, nil
}

func (f *fakeQbittorrentSource) UpdateQbittorrentConnection(input fulfillment.QbittorrentConnectionInput, _ int, _ time.Time) (*fulfillment.QbittorrentConnection, error) {
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	if f.config == nil {
		return nil, fulfillment.ErrNotFound
	}
	if input.ClientType != "" && input.ClientType != f.config.ClientType {
		f.config.APIKey = ""
	}
	f.config.ClientType = input.ClientType
	f.config.Username = input.Username
	f.config.Host = input.Host
	f.config.TrackerListURL = input.TrackerListURL
	f.config.Enabled = input.Enabled
	if input.APIKey != "" {
		f.config.APIKey = input.APIKey
	}
	return &f.config.QbittorrentConnection, nil
}

func (f *fakeQbittorrentSource) QbittorrentConnectionCredentials() (fulfillment.QbittorrentCredentials, error) {
	if f.config == nil {
		return fulfillment.QbittorrentCredentials{}, fulfillment.ErrNotFound
	}
	return fulfillment.QbittorrentCredentials{ClientType: f.config.ClientType, Host: f.config.Host, Username: f.config.Username, Secret: f.config.APIKey, Enabled: f.config.Enabled}, nil
}

func (f *fakeQbittorrentSource) ListRemotePathMappings() ([]downloader.PathMapping, error) {
	return f.mappings, nil
}

func (f *fakeQbittorrentSource) ReplaceRemotePathMappings(in []downloader.PathMapping) ([]downloader.PathMapping, error) {
	out, err := downloader.NormalizePathMappings(in)
	f.mappings = out
	return out, err
}

func (f *fakeQbittorrentSource) QbittorrentConnectionRuntimeConfig() (*fulfillment.QbittorrentConnectionRuntimeConfig, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.config == nil {
		return nil, fulfillment.ErrNotFound
	}
	return f.config, nil
}

func (f *fakeQbittorrentSource) RecordQbittorrentTrackerSync(time.Time, string, string) error {
	return nil
}

func qbittorrentHandler(source QbittorrentConnectionSource) http.Handler {
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetQbittorrentConnection(source)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	return r
}

func qbittorrentTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v2/app/preferences", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("v5.0.4"))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func TestAdminGetQbittorrentConnectionUnconfigured(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/qbittorrent", nil)
	qbittorrentHandler(&fakeQbittorrentSource{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["configured"] != false {
		t.Fatalf("unconfigured body = %#v", body)
	}
}

func TestAdminUpdateQbittorrentConnectionRedactsAndPersists(t *testing.T) {
	source := &fakeQbittorrentSource{config: &fulfillment.QbittorrentConnectionRuntimeConfig{
		QbittorrentConnection: fulfillment.QbittorrentConnection{
			ID: 1, Host: "http://old:8080", HasAPIKey: true, Enabled: true, Revision: 3,
		},
		APIKey: "secret",
	}}
	handler := qbittorrentHandler(source)

	// Blank API key on update keeps the stored secret.
	body, _ := json.Marshal(map[string]any{
		"host": "http://new:8080", "trackerListUrl": "https://example/trackers.txt",
		"enabled": true, "revision": 3,
	})
	req := httptest.NewRequest(http.MethodPut, "/qbittorrent", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var conn fulfillment.QbittorrentConnection
	if err := json.Unmarshal(rec.Body.Bytes(), &conn); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if conn.Host != "http://new:8080" || !conn.HasAPIKey {
		t.Fatalf("updated connection = %+v", conn)
	}
	if source.config.APIKey != "secret" {
		t.Fatalf("blank API key overwrote secret")
	}
	if rec.Body.String() != "" && bytes.Contains(rec.Body.Bytes(), []byte("secret")) {
		t.Fatalf("response leaked secret: %s", rec.Body.String())
	}
}

func TestAdminUpdateQbittorrentConnectionStaleRevision(t *testing.T) {
	source := &fakeQbittorrentSource{updateErr: fulfillment.ErrConflict}
	body, _ := json.Marshal(map[string]any{"host": "http://new:8080", "revision": 1})
	req := httptest.NewRequest(http.MethodPut, "/qbittorrent", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	qbittorrentHandler(source).ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status %d, want 409", rec.Code)
	}
}

func TestAdminTestQbittorrentDraft(t *testing.T) {
	server := qbittorrentTestServer(t)
	handler := qbittorrentHandler(&fakeQbittorrentSource{})

	draft := map[string]any{
		"host": server.URL, "apiKey": "draft-key",
		"trackerListUrl": "", "enabled": true,
	}
	body, _ := json.Marshal(draft)
	rec := postJSON(t, handler, "/qbittorrent/test", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var health fulfillment.SeerrIntegrationHealth
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if health.State != "healthy" {
		t.Fatalf("health = %+v, want healthy", health)
	}
}

func TestAdminTestQbittorrentDraftKeepsPersistedAPIKey(t *testing.T) {
	server := qbittorrentTestServer(t)
	source := &fakeQbittorrentSource{config: &fulfillment.QbittorrentConnectionRuntimeConfig{
		QbittorrentConnection: fulfillment.QbittorrentConnection{ID: 1, Host: server.URL, HasAPIKey: true, Enabled: true, Revision: 1},
		APIKey:                "persisted-key",
	}}
	body, _ := json.Marshal(map[string]any{"host": server.URL, "enabled": true})
	rec := postJSON(t, qbittorrentHandler(source), "/qbittorrent/test", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
}

func TestAdminTestQbittorrentInvalidHost(t *testing.T) {
	draft := map[string]any{"host": "not-a-url", "apiKey": "k"}
	body, _ := json.Marshal(draft)
	rec := postJSON(t, qbittorrentHandler(&fakeQbittorrentSource{}), "/qbittorrent/test", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	var health map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if health["state"] != "failed" {
		t.Fatalf("invalid host state = %#v, want failed", health)
	}
}

func TestAdminTestQbittorrentWithoutDraftUsesPersisted(t *testing.T) {
	server := qbittorrentTestServer(t)
	source := &fakeQbittorrentSource{config: &fulfillment.QbittorrentConnectionRuntimeConfig{
		QbittorrentConnection: fulfillment.QbittorrentConnection{
			ID: 1, Host: server.URL, HasAPIKey: true, Enabled: true, Revision: 1,
		},
		APIKey: "persisted-key",
	}}
	rec := postJSON(t, qbittorrentHandler(source), "/qbittorrent/test", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var health map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if health["state"] != "healthy" {
		t.Fatalf("persisted test state = %#v, want healthy", health)
	}
}

func TestAdminUpdateQbittorrentConnectionAppliesWithoutRestart(t *testing.T) {
	qbt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer new-key" {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(qbt.Close)
	source := &fakeQbittorrentSource{config: &fulfillment.QbittorrentConnectionRuntimeConfig{
		QbittorrentConnection: fulfillment.QbittorrentConnection{ID: 1, Host: "http://qbittorrent:8080", Enabled: true, Revision: 1},
	}}
	live := downloader.NewSwitchable()
	if err := ConnectDownloader(source, live); err != nil || live.Configured() {
		t.Fatalf("a connection without an API key must stay disconnected: configured=%v err=%v", live.Configured(), err)
	}
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, live)
	h.SetQbittorrentConnection(source)
	r := chi.NewRouter()
	h.RegisterRoutes(r)

	put := func(body map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/qbittorrent", bytes.NewReader(raw)))
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT status %d: %s", rec.Code, rec.Body.String())
		}
	}
	put(map[string]any{"host": qbt.URL, "apiKey": "new-key", "enabled": true, "revision": 1})
	if _, err := live.List(context.Background(), downloader.ListFilter{}); err != nil {
		t.Fatalf("saved connection was not applied live: %v", err)
	}

	put(map[string]any{"host": qbt.URL, "enabled": false, "revision": 2})
	if _, err := live.List(context.Background(), downloader.ListFilter{}); downloader.KindOf(err) != downloader.ErrKindUnavailable {
		t.Fatalf("disabled connection still in use: %v", err)
	}
}

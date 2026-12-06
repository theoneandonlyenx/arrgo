package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/scrapers"
	"github.com/theoneandonlyenx/arrgo/internal/quality"

	"github.com/go-chi/chi/v5"
)

func TestAdminIndexerUpdateRetainsBlankSecret(t *testing.T) {
	h, repo := newAdminWithManagedIndexer(t, managedConfiguration("old-secret"), nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	rec := performIndexerRequest(t, router, http.MethodPut, "/indexers/1", map[string]any{
		"name":   "Renamed",
		"apiKey": "",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "old-secret") {
		t.Fatalf("response leaked secret: %q", rec.Body.String())
	}

	var response indexer.ConfigurationView
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.Name != "Renamed" || !response.HasAPIKey {
		t.Fatalf("response = %+v, want renamed configured secret", response)
	}

	stored, err := repo.GetConfiguration(context.Background(), 1)
	if err != nil {
		t.Fatalf("read stored configuration: %v", err)
	}
	if stored.APIKey != "old-secret" {
		t.Fatalf("stored API key = %q, want retained secret", stored.APIKey)
	}
}

func TestAdminIndexerCommandsReturnOnlyRedactedConfiguration(t *testing.T) {
	h, _ := newAdminWithManagedIndexer(t, indexer.Configuration{}, nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	created := performIndexerRequest(t, router, http.MethodPost, "/indexers", map[string]any{
		"kind":        "test",
		"name":        "Private",
		"baseUrl":     "https://indexer.example",
		"apiKey":      "api-secret",
		"cookie":      "session=secret",
		"enabled":     true,
		"categories":  []string{"movies"},
		"rateLimitMs": 1000,
		"timeoutMs":   30000,
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body = %s", created.Code, created.Body.String())
	}
	if got := created.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("create content type = %q, want application/json", got)
	}
	if body := created.Body.String(); strings.Contains(body, "api-secret") || strings.Contains(body, "session=secret") {
		t.Fatalf("create leaked credentials: %q", body)
	}

	listed := performIndexerRequest(t, router, http.MethodGet, "/indexers", nil)
	if listed.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", listed.Code, listed.Body.String())
	}
	if body := listed.Body.String(); strings.Contains(body, "api-secret") || strings.Contains(body, "session=secret") {
		t.Fatalf("list leaked credentials: %q", body)
	}

	deleted := performIndexerRequest(t, router, http.MethodDelete, "/indexers/1", nil)
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, body = %s", deleted.Code, deleted.Body.String())
	}
}

func TestAdminIndexerAllowsAndLoadsMultipleConfigurationsOfSameKind(t *testing.T) {
	h, _ := newAdminWithManagedIndexer(t, indexer.Configuration{}, nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)
	for _, name := range []string{"Tracker A", "Tracker B"} {
		created := performIndexerRequest(t, router, http.MethodPost, "/indexers", map[string]any{
			"kind": "test", "name": name, "baseUrl": "https://indexer.example", "enabled": true,
			"categories": []string{}, "rateLimitMs": 1, "timeoutMs": 30000,
		})
		if created.Code != http.StatusCreated {
			t.Fatalf("create %s status=%d body=%s", name, created.Code, created.Body.String())
		}
	}
	listed := performIndexerRequest(t, router, http.MethodGet, "/indexers", nil)
	var configurations []indexer.ConfigurationView
	if err := json.Unmarshal(listed.Body.Bytes(), &configurations); err != nil || len(configurations) != 2 || configurations[0].ID == configurations[1].ID {
		t.Fatalf("configurations=%#v error=%v", configurations, err)
	}
}

func TestAdminIndexerTestFailureReturnsSafeHealth(t *testing.T) {
	probeErr := errors.New("https://operator:probe-secret@indexer.example unavailable")
	h, _ := newAdminWithManagedIndexer(t, managedConfiguration("api-secret"), probeErr)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	rec := performIndexerRequest(t, router, http.MethodPost, "/indexers/1/test", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); strings.Contains(body, "probe-secret") || strings.Contains(body, "operator") {
		t.Fatalf("test response leaked remote error: %q", body)
	}
	var response indexer.ConfigurationView
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.Health != indexer.HealthDegraded || response.Reason != indexer.HealthReasonUnavailable {
		t.Fatalf("response = %+v, want unavailable degraded health", response)
	}
}

func TestAdminIndexerUpdateReloadsSearchSnapshot(t *testing.T) {
	h, _ := newAdminWithManagedIndexer(t, managedConfiguration(""), nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	updated := performIndexerRequest(t, router, http.MethodPut, "/indexers/1", map[string]any{"name": "Replacement"})
	if updated.Code != http.StatusOK {
		t.Fatalf("update status = %d, body = %s", updated.Code, updated.Body.String())
	}

	searched := performIndexerRequest(t, router, http.MethodGet, "/indexer/search?q=movie", nil)
	if searched.Code != http.StatusOK {
		t.Fatalf("search status = %d, body = %s", searched.Code, searched.Body.String())
	}
	var results []indexer.Torrent
	if err := json.Unmarshal(searched.Body.Bytes(), &results); err != nil {
		t.Fatalf("decode search response: %v", err)
	}
	if len(results) != 1 || results[0].Source != "Replacement" {
		t.Fatalf("search results = %+v, want reloaded replacement adapter", results)
	}
}

func TestAdminNormalizedIndexerSearchReturnsParsedRawEvidence(t *testing.T) {
	h, _ := newAdminWithManagedIndexer(t, managedConfiguration(""), nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	rec := performIndexerRequest(t, router, http.MethodGet, "/indexer/search/normalized?q=movie", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var candidates []indexer.NormalizedCandidate
	if err := json.Unmarshal(rec.Body.Bytes(), &candidates); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(candidates) != 1 || len(candidates[0].Provenance) != 1 || candidates[0].Parsed.Title != "Managed result" {
		t.Fatalf("candidates = %+v, want parsed candidate with raw provenance", candidates)
	}
	if !slices.Contains(candidates[0].Warnings, "missing_info_hash") {
		t.Fatalf("warnings = %v, want missing info hash", candidates[0].Warnings)
	}
}

func TestAdminNormalizedIndexerSearchEvaluatesSelectedQualityProfile(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "policy.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	qualityService := quality.NewService(quality.NewRepository(db))
	profile, err := qualityService.Get(1)
	if err != nil || profile == nil {
		t.Fatalf("load profile: %v", err)
	}
	manager := newManagerWith(t, testManagedIndexer{source: "trusted"})
	h := New(nil, qualityService, nil, manager, nil, nil, nil, nil, nil, nil, nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	rec := performIndexerRequest(t, router, http.MethodGet, "/indexer/search/normalized?q=movie&profileId=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var candidates []indexer.NormalizedCandidate
	if err := json.Unmarshal(rec.Body.Bytes(), &candidates); err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].Evaluation == nil || candidates[0].Evaluation.PolicyVersion != profile.PolicyVersion {
		t.Fatalf("candidates = %+v, want versioned policy evaluation", candidates)
	}
}

func TestAdminNormalizedIndexerSearchReportsEvaluatedQuality(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "policy.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	manager := newManagerWith(t, testManagedIndexer{name: "Movie.2020.1080p.HDCAM.x264-GRP"})
	h := New(nil, quality.NewService(quality.NewRepository(db)), nil, manager, nil, nil, nil, nil, nil, nil, nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	rec := performIndexerRequest(t, router, http.MethodGet, "/indexer/search/normalized?q=movie&profileId=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var candidates []indexer.NormalizedCandidate
	if err := json.Unmarshal(rec.Body.Bytes(), &candidates); err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].Evaluation == nil || candidates[0].Evaluation.QualityID != 1 || candidates[0].QualityID != 1 {
		t.Fatalf("candidates = %+v, want pre-retail release reported as evaluated Unknown quality", candidates)
	}
}

func TestAdminNormalizedIndexerSearchPropagatesCancelledRequest(t *testing.T) {
	started := make(chan struct{}, 1)
	seen := make(chan error, 1)
	mgr := newManagerWith(t, &cancelledRequestIndexer{started: started, seen: seen})
	h := New(nil, nil, nil, mgr, nil, nil, nil, nil, nil, nil, nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-started
		cancel()
	}()
	req := httptest.NewRequest(http.MethodGet, "/indexer/search/normalized?q=movie", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
	select {
	case err := <-seen:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("adapter context error = %v, want cancelled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled request did not reach adapter")
	}
}

func TestAdminIndexerRejectsInvalidWriteWithoutChangingConfiguration(t *testing.T) {
	h, _ := newAdminWithManagedIndexer(t, managedConfiguration(""), nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	rec := performIndexerRequest(t, router, http.MethodPut, "/indexers/1", map[string]any{"timeoutMs": 0})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	listed := performIndexerRequest(t, router, http.MethodGet, "/indexers", nil)
	var configurations []indexer.ConfigurationView
	if err := json.Unmarshal(listed.Body.Bytes(), &configurations); err != nil {
		t.Fatalf("decode configurations: %v", err)
	}
	if len(configurations) != 1 || configurations[0].TimeoutMS != 1000 {
		t.Fatalf("configurations = %+v, want unchanged timeout", configurations)
	}
}

func TestAdminIndexerRejectsOverflowingMilliseconds(t *testing.T) {
	for _, field := range []string{"rateLimitMs", "timeoutMs"} {
		t.Run(field, func(t *testing.T) {
			h, _ := newAdminWithManagedIndexer(t, managedConfiguration(""), nil)
			router := chi.NewRouter()
			h.RegisterRoutes(router)

			rec := performIndexerRequest(t, router, http.MethodPut, "/indexers/1", map[string]any{
				field: int64(288230376151711745),
			})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestAdminIndexerRejectsTrailingJSONWrite(t *testing.T) {
	h, _ := newAdminWithManagedIndexer(t, indexer.Configuration{}, nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	req := httptest.NewRequest(http.MethodPost, "/indexers", strings.NewReader(`{"kind":"test","name":"One","enabled":true,"rateLimitMs":1000,"timeoutMs":1000}{}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestAdminIndexerCreateSetsJSONContentTypeOverHTTP(t *testing.T) {
	h, _ := newAdminWithManagedIndexer(t, indexer.Configuration{}, nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	response, err := http.Post(server.URL+"/indexers", "application/json", strings.NewReader(`{"kind":"test","name":"One","baseUrl":"https://indexer.example","enabled":true,"rateLimitMs":1000,"timeoutMs":1000}`))
	if err != nil {
		t.Fatalf("post configuration: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d", response.StatusCode)
	}
	if got := response.Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("content type = %q, want application/json", got)
	}
}

func newAdminWithManagedIndexer(t *testing.T, initial indexer.Configuration, probeErr error) (*Handler, *indexer.Repository) {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "admin.db")})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo := indexer.NewRepository(db.DB)
	if initial.Kind != "" {
		if _, err := repo.SaveConfiguration(context.Background(), initial); err != nil {
			t.Fatalf("save initial configuration: %v", err)
		}
	}
	registry := indexer.NewRegistry(map[string]indexer.Factory{
		"test": func(configuration indexer.Configuration) (indexer.Indexer, error) {
			return testManagedIndexer{probeErr: probeErr, source: configuration.Name}, nil
		},
		"bitsearch":       scrapers.NewBitSearch,
		"torrentdownload": scrapers.NewTorrentDownload,
		"eztv":            scrapers.NewEZTV,
		"torznab":         scrapers.NewTorznab,
	})
	service := indexer.NewService(repo, registry, nil)
	if err := service.Reload(context.Background()); err != nil {
		t.Fatalf("reload managed indexers: %v", err)
	}
	return NewWithManagedIndexers(nil, nil, nil, nil, service, nil, nil, nil, nil, nil, nil, nil), repo
}

// newManagerWith returns a managed-indexer manager that serves idx from one enabled configuration.
func newManagerWith(t *testing.T, idx indexer.Indexer) *indexer.Manager {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "managed.db")})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo := indexer.NewRepository(db.DB)
	if _, err := repo.SaveConfiguration(context.Background(), managedConfiguration("")); err != nil {
		t.Fatalf("save configuration: %v", err)
	}
	service := indexer.NewService(repo, indexer.NewRegistry(map[string]indexer.Factory{
		"test": func(indexer.Configuration) (indexer.Indexer, error) { return idx, nil },
	}), nil)
	if err := service.Reload(context.Background()); err != nil {
		t.Fatalf("reload managed indexers: %v", err)
	}
	return indexer.NewManagedManager(service)
}

func managedConfiguration(apiKey string) indexer.Configuration {
	return indexer.Configuration{
		Kind:      "test",
		Name:      "Managed",
		BaseURL:   "https://indexer.example",
		APIKey:    apiKey,
		Enabled:   true,
		RateLimit: time.Second,
		Timeout:   time.Second,
	}
}

type testManagedIndexer struct {
	probeErr error
	source   string
	name     string
}

func (i testManagedIndexer) Descriptor() indexer.Descriptor { return indexer.Descriptor{Kind: "test"} }

func (i testManagedIndexer) Search(context.Context, string, indexer.SearchOptions) ([]indexer.Torrent, error) {
	name := i.name
	if name == "" {
		name = "Managed result"
	}
	return []indexer.Torrent{{Name: name, Source: i.source}}, nil
}

func (i testManagedIndexer) Probe(context.Context) error { return i.probeErr }

type cancelledRequestIndexer struct {
	started chan<- struct{}
	seen    chan<- error
}

func (i *cancelledRequestIndexer) Descriptor() indexer.Descriptor {
	return indexer.Descriptor{Kind: "cancelled"}
}

func (i *cancelledRequestIndexer) Search(ctx context.Context, _ string, _ indexer.SearchOptions) ([]indexer.Torrent, error) {
	i.started <- struct{}{}
	<-ctx.Done()
	i.seen <- ctx.Err()
	return nil, ctx.Err()
}

func (i *cancelledRequestIndexer) Probe(context.Context) error { return nil }

func performIndexerRequest(t *testing.T, router http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var content []byte
	if body != nil {
		var err error
		content, err = json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, bytes.NewReader(content))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	router.ServeHTTP(rec, req)
	return rec
}

func TestAdminIndexerDefaultsEndpoint(t *testing.T) {
	h, _ := newAdminWithManagedIndexer(t, indexer.Configuration{}, nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	rec := performIndexerRequest(t, router, http.MethodGet, "/indexers/defaults", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var defaults []indexer.Default
	if err := json.Unmarshal(rec.Body.Bytes(), &defaults); err != nil {
		t.Fatalf("decode defaults: %v", err)
	}
	if len(defaults) != len(indexer.Defaults) {
		t.Fatalf("defaults = %d entries, want %d", len(defaults), len(indexer.Defaults))
	}
	for _, d := range defaults {
		if d.Name == "" {
			t.Fatalf("default kind %s missing a name", d.Kind)
		}
	}
}

func TestAdminCreateManagedIndexerAppliesShippedDefaults(t *testing.T) {
	h, _ := newAdminWithManagedIndexer(t, indexer.Configuration{}, nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	rec := performIndexerRequest(t, router, http.MethodPost, "/indexers", map[string]any{
		"kind": "bitsearch",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var view indexer.ConfigurationView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode view: %v", err)
	}
	if view.Name != "BitSearch" || view.BaseURL != "https://bitsearch.eu" {
		t.Fatalf("view = %+v, want shipped BitSearch defaults", view)
	}
}

func TestAdminCreateManagedIndexerRequiresCustomEndpointWithoutDefault(t *testing.T) {
	h, _ := newAdminWithManagedIndexer(t, indexer.Configuration{}, nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	// Torznab has no shipped endpoint: creating it without a URL must fail
	// instead of persisting an unusable configuration.
	rec := performIndexerRequest(t, router, http.MethodPost, "/indexers", map[string]any{
		"kind":    "torznab",
		"enabled": true,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s, want 400", rec.Code, rec.Body.String())
	}
}

func TestAdminNormalizedIndexerSearchEvaluatesTitleAndYearMismatch(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "policy.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	qualityService := quality.NewService(quality.NewRepository(db))
	manager := newManagerWith(t, testManagedIndexer{source: "trusted"})
	h := New(nil, qualityService, nil, manager, nil, nil, nil, nil, nil, nil, nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	// The indexer ignores the query and returns "Managed result".
	rec := performIndexerRequest(t, router, http.MethodGet, "/indexer/search/normalized?q=Colony+2026&profileId=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var candidates []indexer.NormalizedCandidate
	if err := json.Unmarshal(rec.Body.Bytes(), &candidates); err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].Evaluation == nil {
		t.Fatalf("candidates = %+v, want evaluation", candidates)
	}
	if candidates[0].Evaluation.Accepted {
		t.Fatalf("candidate %q must be rejected for query 'Colony 2026'", candidates[0].Parsed.RawTitle)
	}
	if !slices.Contains(candidates[0].Evaluation.Rejections, "identity_mismatch") {
		t.Fatalf("rejections = %v, want identity_mismatch", candidates[0].Evaluation.Rejections)
	}
}

type recordingIndexer struct {
	name string
	seen chan<- indexer.SearchOptions
}

func (i recordingIndexer) Descriptor() indexer.Descriptor {
	return indexer.Descriptor{Kind: "recording"}
}

func (i recordingIndexer) Search(_ context.Context, _ string, opts indexer.SearchOptions) ([]indexer.Torrent, error) {
	i.seen <- opts
	return []indexer.Torrent{{Name: i.name, Source: "recording"}}, nil
}

func (i recordingIndexer) Probe(context.Context) error { return nil }

func searchNormalizedWithProfile(t *testing.T, query, name string) ([]indexer.NormalizedCandidate, indexer.SearchOptions, int) {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "policy.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	qualityService := quality.NewService(quality.NewRepository(db))
	seen := make(chan indexer.SearchOptions, 1)
	manager := newManagerWith(t, recordingIndexer{name: name, seen: seen})
	h := New(nil, qualityService, nil, manager, nil, nil, nil, nil, nil, nil, nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	rec := performIndexerRequest(t, router, http.MethodGet, "/indexer/search/normalized?profileId=1&"+query, nil)
	if rec.Code != http.StatusOK {
		return nil, indexer.SearchOptions{}, rec.Code
	}
	var candidates []indexer.NormalizedCandidate
	if err := json.Unmarshal(rec.Body.Bytes(), &candidates); err != nil {
		t.Fatal(err)
	}
	return candidates, <-seen, rec.Code
}

func TestAdminNormalizedIndexerSearchStructuredParametersOverrideQueryTarget(t *testing.T) {
	const release = "Some.Show.S02E05.1080p.WEB-DL.x264-GRP"

	candidates, opts, code := searchNormalizedWithProfile(t, "q=Some+Show", release)
	if code != http.StatusOK || len(candidates) != 1 || !slices.Contains(candidates[0].Evaluation.Rejections, "media_kind_mismatch") {
		t.Fatalf("query-only candidates = %+v (status %d), want movie target rejecting an episode release", candidates, code)
	}
	if opts.MediaKind != "" || opts.Season != 0 || opts.Episode != 0 || opts.Year != 0 || opts.ImdbID != "" {
		t.Fatalf("query-only options = %+v, want no structured fields", opts)
	}

	candidates, opts, code = searchNormalizedWithProfile(t, "q=Some+Show&kind=episode&season=2&episode=5&year=2020&imdbId=tt1234567", release)
	if code != http.StatusOK || len(candidates) != 1 {
		t.Fatalf("override candidates = %+v (status %d)", candidates, code)
	}
	for _, rejection := range candidates[0].Evaluation.Rejections {
		if rejection == "media_kind_mismatch" || rejection == "episode_mismatch" || rejection == "identity_mismatch" {
			t.Fatalf("rejections = %v, want episode identity to match the override target", candidates[0].Evaluation.Rejections)
		}
	}
	// The managed service fills in category, page and limit defaults.
	opts.Category, opts.Page, opts.Limit = "", 0, 0
	want := indexer.SearchOptions{MediaKind: "episode", Season: 2, Episode: 5, Year: 2020, ImdbID: "tt1234567"}
	if opts != want {
		t.Fatalf("options = %+v, want %+v", opts, want)
	}

	candidates, _, code = searchNormalizedWithProfile(t, "q=Some+Show+S02E05&kind=movie", release)
	if code != http.StatusOK || len(candidates) != 1 || !slices.Contains(candidates[0].Evaluation.Rejections, "media_kind_mismatch") {
		t.Fatalf("kind=movie candidates = %+v (status %d), want movie target to override episode query", candidates, code)
	}

	candidates, _, code = searchNormalizedWithProfile(t, "q=Some+Show+S02E05&season=3", release)
	if code != http.StatusOK || len(candidates) != 1 || !slices.Contains(candidates[0].Evaluation.Rejections, "episode_mismatch") {
		t.Fatalf("season override candidates = %+v (status %d), want episode_mismatch for season 3", candidates, code)
	}
}

func TestAdminNormalizedIndexerSearchRejectsInvalidStructuredParameters(t *testing.T) {
	h, _ := newAdminWithManagedIndexer(t, managedConfiguration(""), nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	for _, query := range []string{"kind=show", "season=x", "episode=-1", "year=abc"} {
		rec := performIndexerRequest(t, router, http.MethodGet, "/indexer/search/normalized?q=movie&"+query, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400", query, rec.Code)
		}
	}
}

func TestAdminIndexerRefusesToChangeProwlarrManagedRows(t *testing.T) {
	initial := managedConfiguration("secret")
	initial.Source, initial.ArrApp = indexer.SourceProwlarr, "radarr"
	h, repo := newAdminWithManagedIndexer(t, initial, nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)

	put := performIndexerRequest(t, router, http.MethodPut, "/indexers/1", map[string]any{"name": "Renamed"})
	del := performIndexerRequest(t, router, http.MethodDelete, "/indexers/1", nil)
	if put.Code != http.StatusConflict || del.Code != http.StatusConflict {
		t.Fatalf("put = %d, delete = %d, want 409", put.Code, del.Code)
	}
	if !strings.Contains(put.Body.String(), "Prowlarr") {
		t.Fatalf("body = %q, want message naming Prowlarr", put.Body.String())
	}
	stored, err := repo.GetConfiguration(context.Background(), 1)
	if err != nil || stored.Name != "Managed" {
		t.Fatalf("stored = %+v, %v; want unchanged", stored, err)
	}
}

package intake_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/api/intake"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/scrapers"
)

const prowlarrKey = "prowlarr-secret-key"

type syncHarness struct {
	router    http.Handler
	service   *indexer.Service
	torznab   *httptest.Server
	torznabOK atomic.Bool
}

func newSyncHarness(t *testing.T) *syncHarness {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "intake.db")})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	service := indexer.NewService(indexer.NewRepository(db.DB), indexer.NewRegistry(map[string]indexer.Factory{"torznab": scrapers.NewTorznab}), nil)
	if err := service.Reload(context.Background()); err != nil {
		t.Fatalf("reload: %v", err)
	}
	h := &syncHarness{service: service}
	h.torznabOK.Store(true)
	h.torznab = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.torznabOK.Load() || r.URL.Query().Get("apikey") != prowlarrKey {
			http.Error(w, "nope", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte(`<?xml version="1.0"?><caps><searching><search available="yes"/></searching></caps>`))
	}))
	t.Cleanup(h.torznab.Close)
	root := chi.NewRouter()
	for _, app := range []intake.App{intake.Radarr, intake.Sonarr} {
		root.Route("/"+string(app)+"/api/v3", func(r chi.Router) { intake.Register(r, app, intake.Deps{Indexers: service}) })
	}
	h.router = root
	return h
}

func (h *syncHarness) do(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var content []byte
	if body != nil {
		content, _ = json.Marshal(body)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, httptest.NewRequest(method, path, bytes.NewReader(content)))
	return rec
}

func decodeInto[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(rec.Body.Bytes(), &value); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return value
}

type resource = map[string]any

func fieldValue(r resource, name string) any {
	for _, f := range r["fields"].([]any) {
		if f.(map[string]any)["name"] == name {
			return f.(map[string]any)["value"]
		}
	}
	return nil
}

// prowlarrResource builds the body Prowlarr's Radarr.BuildRadarrIndexer / Sonarr.BuildSonarrIndexer
// sends: the schema's Torznab fields limited to its syncFields, with its own values set.
func (h *syncHarness) prowlarrResource(t *testing.T, app string, id int, name string) resource {
	t.Helper()
	schema := decodeInto[[]resource](t, h.do(t, http.MethodGet, "/"+app+"/api/v3/indexer/schema", nil))
	var torznab resource
	for _, s := range schema {
		if s["implementation"] == "Torznab" {
			torznab = s
		}
	}
	if torznab == nil {
		t.Fatalf("schema has no Torznab: %v", schema)
	}
	categories := []int{2000, 2040}
	if app == "sonarr" {
		categories = []int{5030, 5040}
	}
	values := map[string]any{
		"baseUrl": h.torznab.URL + "/" + string(rune('0'+id)) + "/", "apiPath": "/api", "apiKey": prowlarrKey,
		"categories": categories, "minimumSeeders": 3, "seedCriteria.seedRatio": 1.5, "seedCriteria.seedTime": 60,
	}
	var fields []any
	for _, f := range torznab["fields"].([]any) {
		field := f.(map[string]any)
		if v, ok := values[field["name"].(string)]; ok {
			field["value"] = v
			fields = append(fields, field)
		}
	}
	torznab["fields"] = fields
	torznab["name"] = name + " (Prowlarr)"
	torznab["priority"] = 25
	torznab["tags"] = []int{}
	return torznab
}

func TestProwlarrSyncSequenceOnBothApps(t *testing.T) {
	for _, app := range []string{"radarr", "sonarr"} {
		t.Run(app, func(t *testing.T) {
			h := newSyncHarness(t)
			base := "/" + app + "/api/v3/indexer"

			schema := decodeInto[[]resource](t, h.do(t, http.MethodGet, base+"/schema", nil))
			if len(schema) != 2 {
				t.Fatalf("schema = %v", schema)
			}
			for _, name := range []string{"baseUrl", "apiPath", "apiKey", "categories", "minimumSeeders", "seedCriteria.seedRatio", "seedCriteria.seedTime", "rejectBlocklistedTorrentHashesWhileGrabbing"} {
				found := false
				for _, s := range schema {
					if s["implementation"] == "Torznab" && hasField(s, name) {
						found = true
					}
				}
				if !found {
					t.Fatalf("Torznab schema lacks field %q", name)
				}
			}

			body := h.prowlarrResource(t, app, 1, "Alpha")
			if rec := h.do(t, http.MethodPost, base+"/test", body); rec.Code != http.StatusNoContent {
				t.Fatalf("test = %d %s", rec.Code, rec.Body.String())
			}
			if rows, _ := h.service.ListConfigurations(context.Background()); len(rows) != 0 {
				t.Fatalf("test persisted %d rows", len(rows))
			}

			created := h.do(t, http.MethodPost, base+"?forceSave=true", body)
			if created.Code != http.StatusCreated {
				t.Fatalf("create = %d %s", created.Code, created.Body.String())
			}
			if strings.Contains(created.Body.String(), prowlarrKey) {
				t.Fatalf("create leaked api key: %s", created.Body.String())
			}
			made := decodeInto[resource](t, created)
			id := int64(made["id"].(float64))
			if made["name"] != "Alpha (Prowlarr)" || fieldValue(made, "apiKey") != "********" {
				t.Fatalf("created = %v", made)
			}

			list := decodeInto[[]resource](t, h.do(t, http.MethodGet, base, nil))
			if len(list) != 1 || list[0]["name"] != "Alpha (Prowlarr)" || list[0]["enableRss"] != true {
				t.Fatalf("list = %v", list)
			}
			stored, err := h.service.SyncedConfiguration(context.Background(), app, id)
			if err != nil || stored.Source != "prowlarr" || stored.BaseURL != h.torznab.URL+"/1/api" {
				t.Fatalf("stored = %+v, %v", stored, err)
			}
			wantCategory := map[string]string{"radarr": "movies", "sonarr": "tv"}[app]
			if len(stored.Categories) != 1 || stored.Categories[0] != wantCategory {
				t.Fatalf("categories = %v", stored.Categories)
			}

			// A retried POST of the same endpoint updates in place.
			again := h.do(t, http.MethodPost, base, body)
			if again.Code != http.StatusCreated || int64(decodeInto[resource](t, again)["id"].(float64)) != id {
				t.Fatalf("retried create = %d %s", again.Code, again.Body.String())
			}

			// PUT echoing the masked key keeps the stored key.
			put := decodeInto[resource](t, h.do(t, http.MethodGet, base+"/"+itoa(id), nil))
			put["name"], put["priority"], put["enableRss"] = "Alpha renamed (Prowlarr)", 10, false
			rec := h.do(t, http.MethodPut, base+"/"+itoa(id)+"?forceSave=true", put)
			if rec.Code != http.StatusAccepted {
				t.Fatalf("put = %d %s", rec.Code, rec.Body.String())
			}
			echoed := decodeInto[resource](t, rec)
			if echoed["name"] != "Alpha renamed (Prowlarr)" || echoed["priority"] != float64(10) || echoed["enableRss"] != false {
				t.Fatalf("put echo = %v", echoed)
			}
			if kept, err := h.service.SyncedConfiguration(context.Background(), app, id); err != nil || !kept.HasAPIKey {
				t.Fatalf("masked PUT lost the key: %+v, %v", kept, err)
			}
			if rec := h.do(t, http.MethodPost, base+"/testall", nil); rec.Code != http.StatusOK ||
				!strings.Contains(rec.Body.String(), `"isValid":true`) {
				t.Fatalf("testall = %d %s", rec.Code, rec.Body.String())
			}

			h.torznabOK.Store(false)
			bad := h.do(t, http.MethodPost, base+"/testall", nil)
			if bad.Code != http.StatusBadRequest || strings.Contains(bad.Body.String(), prowlarrKey) ||
				!strings.Contains(bad.Body.String(), `"isValid":false`) {
				t.Fatalf("failing testall = %d %s", bad.Code, bad.Body.String())
			}

			if rec := h.do(t, http.MethodDelete, base+"/"+itoa(id), nil); rec.Code != http.StatusOK {
				t.Fatalf("delete = %d", rec.Code)
			}
			if rec := h.do(t, http.MethodGet, base+"/"+itoa(id), nil); rec.Code != http.StatusNotFound {
				t.Fatalf("get after delete = %d", rec.Code)
			}
		})
	}
}

func hasField(r resource, name string) bool {
	for _, f := range r["fields"].([]any) {
		if f.(map[string]any)["name"] == name {
			return true
		}
	}
	return false
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }

func TestProwlarrSyncedIndexersAreIsolatedPerApp(t *testing.T) {
	h := newSyncHarness(t)
	rec := h.do(t, http.MethodPost, "/radarr/api/v3/indexer", h.prowlarrResource(t, "radarr", 1, "Alpha"))
	id := itoa(int64(decodeInto[resource](t, rec)["id"].(float64)))

	if list := decodeInto[[]resource](t, h.do(t, http.MethodGet, "/sonarr/api/v3/indexer", nil)); len(list) != 0 {
		t.Fatalf("sonarr sees radarr rows: %v", list)
	}
	other := h.prowlarrResource(t, "sonarr", 1, "Alpha")
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		if got := h.do(t, method, "/sonarr/api/v3/indexer/"+id, other); got.Code != http.StatusNotFound {
			t.Fatalf("sonarr %s of radarr row = %d", method, got.Code)
		}
	}
	// Same endpoint and name on the other app is its own row with a suffixed name.
	sonarr := decodeInto[resource](t, h.do(t, http.MethodPost, "/sonarr/api/v3/indexer", other))
	if sonarr["name"] != "Alpha (Prowlarr)" {
		t.Fatalf("arr-facing name = %v", sonarr["name"])
	}
	rows, _ := h.service.ListConfigurations(context.Background())
	names := map[string]bool{}
	for _, r := range rows {
		names[r.Name] = true
	}
	if len(rows) != 2 || !names["Alpha (Prowlarr)"] || !names["Alpha (Prowlarr) (Sonarr)"] {
		t.Fatalf("internal names = %v", names)
	}
}

func TestIndexerWritesValidateInput(t *testing.T) {
	h := newSyncHarness(t)
	base := "/radarr/api/v3/indexer"
	cases := map[string]func(resource){
		"unknown implementation": func(r resource) { r["implementation"] = "Cardigann" },
		"credentials in url": func(r resource) {
			setField(r, "baseUrl", "http://user:pass@indexer.example/")
		},
		"non http url":    func(r resource) { setField(r, "baseUrl", "ftp://indexer.example/") },
		"missing api key": func(r resource) { setField(r, "apiKey", "") },
		"bad priority":    func(r resource) { r["priority"] = 99 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			body := h.prowlarrResource(t, "radarr", 1, "Alpha")
			mutate(body)
			for _, path := range []string{base, base + "/test"} {
				rec := h.do(t, http.MethodPost, path, body)
				if name == "bad priority" && path != base {
					continue // priority is only validated when saving
				}
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("%s = %d %s", path, rec.Code, rec.Body.String())
				}
				failures := decodeInto[[]map[string]any](t, rec)
				if len(failures) == 0 || failures[0]["errorMessage"] == "" || failures[0]["severity"] != "error" {
					t.Fatalf("failure shape = %s", rec.Body.String())
				}
			}
		})
	}
	if rows, _ := h.service.ListConfigurations(context.Background()); len(rows) != 0 {
		t.Fatalf("rejected writes persisted %d rows", len(rows))
	}
	huge := httptest.NewRecorder()
	h.router.ServeHTTP(huge, httptest.NewRequest(http.MethodPost, base, strings.NewReader(`{"name":"`+strings.Repeat("a", 70<<10)+`"}`)))
	if huge.Code != http.StatusBadRequest {
		t.Fatalf("oversized body = %d", huge.Code)
	}
}

func setField(r resource, name string, value any) {
	for _, f := range r["fields"].([]any) {
		if f.(map[string]any)["name"] == name {
			f.(map[string]any)["value"] = value
		}
	}
}

func TestNewznabIsAcceptedAndNeverProbed(t *testing.T) {
	h := newSyncHarness(t)
	body := h.prowlarrResource(t, "radarr", 1, "Usenet")
	body["implementation"], body["configContract"] = "Newznab", "NewznabSettings"
	h.torznabOK.Store(false)
	if rec := h.do(t, http.MethodPost, "/radarr/api/v3/indexer/test", body); rec.Code != http.StatusNoContent {
		t.Fatalf("newznab test = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(t, http.MethodPost, "/radarr/api/v3/indexer", body); rec.Code != http.StatusCreated {
		t.Fatalf("newznab create = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(t, http.MethodPost, "/radarr/api/v3/indexer/testall", nil); rec.Code != http.StatusOK {
		t.Fatalf("testall = %d %s", rec.Code, rec.Body.String())
	}
}

func TestIndexerRoutesAnswer503WithoutService(t *testing.T) {
	root := chi.NewRouter()
	root.Route("/api/v3", func(r chi.Router) { intake.Register(r, intake.Radarr, intake.Deps{}) })
	rec := httptest.NewRecorder()
	root.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v3/indexer", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", rec.Code)
	}
}

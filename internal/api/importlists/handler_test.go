package importlistsapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/importlists"
)

type fakeProvider struct {
	items []importlists.Item
	err   error
}

func (p *fakeProvider) Fetch(context.Context, importlists.List) ([]importlists.Item, error) {
	return p.items, p.err
}

type fakeLibrary struct{ added map[int]bool }

func (l *fakeLibrary) Has(_ importlists.MediaType, tmdbID int) (bool, error) {
	return l.added[tmdbID], nil
}

func (l *fakeLibrary) Add(_ context.Context, _ importlists.List, item importlists.Item) error {
	l.added[item.TmdbID] = true
	return nil
}

type fakeTrakt struct{ err error }

func (f *fakeTrakt) status() (importlists.TraktStatus, error) {
	return importlists.TraktStatus{ClientID: "client"}, f.err
}
func (f *fakeTrakt) TraktStatus(context.Context) (importlists.TraktStatus, error) { return f.status() }
func (f *fakeTrakt) SaveClient(context.Context, string, string) (importlists.TraktStatus, error) {
	return f.status()
}
func (f *fakeTrakt) StartDevice(context.Context) (importlists.TraktStatus, error) { return f.status() }
func (f *fakeTrakt) PollDevice(context.Context) (importlists.TraktStatus, error)  { return f.status() }
func (f *fakeTrakt) Disconnect(context.Context) (importlists.TraktStatus, error)  { return f.status() }

type env struct {
	router   http.Handler
	provider *fakeProvider
	library  *fakeLibrary
	trakt    *fakeTrakt
	service  *importlists.Service
}

func newEnv(t *testing.T, withTrakt bool) *env {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	e := &env{provider: &fakeProvider{}, library: &fakeLibrary{added: map[int]bool{}}, trakt: &fakeTrakt{}}
	e.service = importlists.NewService(importlists.NewStore(db.DB, nil),
		map[importlists.Kind]importlists.Provider{importlists.KindTMDbList: e.provider}, nil, e.library, nil)
	var trakt importlists.TraktAuth
	if withTrakt {
		trakt = e.trakt
	}
	router := chi.NewRouter()
	New(e.service, trakt).RegisterRoutes(router)
	e.router = router
	return e
}

// syncNow queues list 1 like the UI and runs the background pass in place.
func (e *env) syncNow(t *testing.T) importlists.List {
	t.Helper()
	e.expect(t, "POST", "/lists/1/sync", "", 202)
	if err := e.service.SyncDue(context.Background()); err != nil && !strings.Contains(err.Error(), "tmdb down") {
		t.Fatal(err)
	}
	lists := decodeInto[[]importlists.List](t, e.expect(t, "GET", "/lists", "", 200))
	return lists[0]
}

func (e *env) do(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func (e *env) expect(t *testing.T, method, path, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	rec := e.do(t, method, path, body)
	if rec.Code != want {
		t.Fatalf("%s %s = %d %q, want %d", method, path, rec.Code, rec.Body.String(), want)
	}
	return rec
}

func decodeInto[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

const tmdbList = `{"name":"Faves","kind":"tmdb_list","source":"42","mediaType":"movie","enabled":true}`

func TestListsCRUD(t *testing.T) {
	e := newEnv(t, true)
	if got := e.expect(t, "GET", "/lists", "", 200).Body.String(); strings.TrimSpace(got) != "[]" {
		t.Fatalf("empty lists = %s", got)
	}
	created := decodeInto[importlists.List](t, e.expect(t, "POST", "/lists", tmdbList, 201))
	if created.ID == 0 || created.Name != "Faves" || created.SyncIntervalMinutes != importlists.DefaultSyncInterval {
		t.Fatalf("created = %+v", created)
	}
	if lists := decodeInto[[]importlists.List](t, e.expect(t, "GET", "/lists", "", 200)); len(lists) != 1 {
		t.Fatalf("lists = %+v", lists)
	}
	updated := decodeInto[importlists.List](t, e.expect(t, "PUT", "/lists/1",
		strings.Replace(tmdbList, "Faves", "Renamed", 1), 200))
	if updated.Name != "Renamed" {
		t.Fatalf("updated = %+v", updated)
	}

	invalid := e.expect(t, "POST", "/lists", `{"name":"x","kind":"tmdb_list","source":"abc","mediaType":"movie"}`, 400)
	if !strings.Contains(invalid.Body.String(), "source") {
		t.Fatalf("validation message = %q", invalid.Body.String())
	}
	e.expect(t, "POST", "/lists", `{"name":"x","kind":"tmdb_list","source":"1","mediaType":"movie","bogus":1}`, 400)
	e.expect(t, "POST", "/lists", `{`, 400)
	e.expect(t, "POST", "/lists", `{"name":"`+strings.Repeat("a", 70<<10)+`"}`, 400)
	e.expect(t, "PUT", "/lists/abc", tmdbList, 400)
	e.expect(t, "PUT", "/lists/99", tmdbList, 404)
	e.expect(t, "POST", "/lists/99/sync", "", 404)

	e.expect(t, "DELETE", "/lists/1", "", 204)
	e.expect(t, "DELETE", "/lists/1", "", 404)
}

func TestSyncRecordsOutcome(t *testing.T) {
	e := newEnv(t, true)
	e.expect(t, "POST", "/lists", tmdbList, 201)

	e.provider.items = []importlists.Item{{TmdbID: 10, Title: "A"}, {TmdbID: 11, Title: "B"}}
	ok := e.syncNow(t)
	if ok.LastStatus != importlists.StatusOK || ok.LastAdded != 2 || !e.library.added[10] {
		t.Fatalf("ok sync = %+v", ok)
	}

	e.provider.err = errors.New("tmdb down")
	failed := e.syncNow(t)
	if failed.LastStatus != importlists.StatusError || !strings.Contains(failed.LastError, "tmdb down") {
		t.Fatalf("failed sync = %+v", failed)
	}
}

func TestExclusions(t *testing.T) {
	e := newEnv(t, true)
	body := `{"mediaType":"movie","tmdbId":5,"title":"Nope","year":2001}`
	first := decodeInto[importlists.Exclusion](t, e.expect(t, "POST", "/exclusions", body, 201))
	again := decodeInto[importlists.Exclusion](t, e.expect(t, "POST", "/exclusions", body, 201))
	if first.ID == 0 || again.ID != first.ID {
		t.Fatalf("add not idempotent: %+v vs %+v", first, again)
	}
	e.expect(t, "POST", "/exclusions", `{"mediaType":"show","tmdbId":6,"tvdbId":7}`, 201)

	if all := decodeInto[[]importlists.Exclusion](t, e.expect(t, "GET", "/exclusions", "", 200)); len(all) != 2 {
		t.Fatalf("all = %+v", all)
	}
	shows := decodeInto[[]importlists.Exclusion](t, e.expect(t, "GET", "/exclusions?mediaType=show", "", 200))
	if len(shows) != 1 || shows[0].TmdbID != 6 {
		t.Fatalf("shows = %+v", shows)
	}
	e.expect(t, "GET", "/exclusions?mediaType=music", "", 400)
	e.expect(t, "POST", "/exclusions", `{"mediaType":"movie","tmdbId":0}`, 400)
	e.expect(t, "POST", "/exclusions", `{"mediaType":"movie","tmdbId":5,"extra":true}`, 400)

	e.expect(t, "DELETE", "/exclusions/1", "", 204)
	e.expect(t, "DELETE", "/exclusions/1", "", 404)
	e.expect(t, "DELETE", "/exclusions/x", "", 400)
}

func TestTraktRoutes(t *testing.T) {
	e := newEnv(t, true)
	routes := []struct{ method, path, body string }{
		{"GET", "/trakt", ""},
		{"PUT", "/trakt", `{"clientId":"id","clientSecret":"secret"}`},
		{"POST", "/trakt/device", ""},
		{"POST", "/trakt/device/poll", ""},
		{"DELETE", "/trakt", ""},
	}
	for _, rt := range routes {
		status := decodeInto[importlists.TraktStatus](t, e.expect(t, rt.method, rt.path, rt.body, 200))
		if status.ClientID != "client" {
			t.Fatalf("%s %s status = %+v", rt.method, rt.path, status)
		}
	}
	e.expect(t, "PUT", "/trakt", `{"clientId":"id","token":"x"}`, 400)

	for err, want := range map[error]int{
		importlists.ErrTraktClientMissing:            400,
		importlists.ErrNoDevicePending:               400,
		importlists.ErrInvalid:                       400,
		importlists.ErrDeviceExpired:                 410,
		importlists.ErrDeviceDenied:                  410,
		errors.New("upstream said secret-value-123"): 500,
	} {
		e.trakt.err = err
		rec := e.expect(t, "POST", "/trakt/device/poll", "", want)
		if want == 500 && strings.Contains(rec.Body.String(), "secret-value-123") {
			t.Fatalf("500 leaked detail: %q", rec.Body.String())
		}
	}

	noTrakt := newEnv(t, false)
	for _, rt := range routes {
		noTrakt.expect(t, rt.method, rt.path, rt.body, 503)
	}
}

func TestPlexTokenNeverReturned(t *testing.T) {
	e := newEnv(t, true)
	const token = "plex-token-abcdef"
	var bodies []string
	check := func(method, body string, want int, configured bool) {
		rec := e.expect(t, method, "/plex", body, want)
		bodies = append(bodies, rec.Body.String())
		if want == 200 && decodeInto[plexStatus](t, rec).Configured != configured {
			t.Fatalf("%s /plex configured != %v: %s", method, configured, rec.Body.String())
		}
	}
	check("GET", "", 200, false)
	check("PUT", `{"token":"  `+token+`  "}`, 200, true)
	check("GET", "", 200, true)
	check("PUT", `{"token":"   "}`, 400, false)
	check("PUT", `{"token":"`+strings.Repeat("a", 201)+`"}`, 400, false)
	check("PUT", `{"token":"x","extra":1}`, 400, false)
	check("DELETE", "", 200, false)
	check("GET", "", 200, false)
	for _, b := range bodies {
		if strings.Contains(b, token) {
			t.Fatalf("response leaked the Plex token: %q", b)
		}
	}
}

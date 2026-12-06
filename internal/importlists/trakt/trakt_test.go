package trakt

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/importlists"
)

type fakeClock struct{ t time.Time }

func (f *fakeClock) Now() time.Time { return f.t }

type reply struct {
	status    int
	file      string
	body      string
	pageCount string
}

type request struct {
	key    string
	header http.Header
	body   map[string]string
}

// fakeTrakt serves replies keyed by "METHOD /path?query". A key with several
// replies serves them in order and then repeats the last one.
type fakeTrakt struct {
	t       *testing.T
	mu      sync.Mutex
	replies map[string][]reply
	got     []request
}

func newFake(t *testing.T, replies map[string][]reply) (*fakeTrakt, *httptest.Server) {
	f := &fakeTrakt{t: t, replies: replies}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeTrakt) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := r.Method + " " + r.URL.RequestURI()
	var body map[string]string
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.got = append(f.got, request{key: key, header: r.Header.Clone(), body: body})
	queue := f.replies[key]
	if len(queue) == 0 {
		f.t.Errorf("unexpected request %s", key)
		w.WriteHeader(http.StatusTeapot)
		return
	}
	rep := queue[0]
	if len(queue) > 1 {
		f.replies[key] = queue[1:]
	}
	if rep.pageCount != "" {
		w.Header().Set("X-Pagination-Page-Count", rep.pageCount)
	}
	if rep.status == 0 {
		rep.status = http.StatusOK
	}
	w.WriteHeader(rep.status)
	if rep.file != "" {
		b, err := os.ReadFile(filepath.Join("testdata", rep.file))
		if err != nil {
			f.t.Errorf("read fixture: %v", err)
		}
		_, _ = w.Write(b)
	}
	_, _ = w.Write([]byte(rep.body))
}

func (f *fakeTrakt) requests() []request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]request(nil), f.got...)
}

var start = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func newStore(t *testing.T, clock importlists.Clock, creds *importlists.Credentials) *importlists.Store {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := importlists.NewStore(db.DB, clock)
	if creds != nil {
		creds.Provider = importlists.ProviderTrakt
		if err := store.SaveCredentials(context.Background(), creds); err != nil {
			t.Fatalf("seed credentials: %v", err)
		}
	}
	return store
}

func connected(clock *fakeClock) *importlists.Credentials {
	return &importlists.Credentials{ClientID: "cid", ClientSecret: "csecret", AccessToken: "tok",
		RefreshToken: "refresh", ExpiresAt: clock.Now().Add(30 * 24 * time.Hour)}
}

func getCreds(t *testing.T, store *importlists.Store) *importlists.Credentials {
	t.Helper()
	c, err := store.GetCredentials(context.Background(), importlists.ProviderTrakt)
	if err != nil {
		t.Fatalf("get credentials: %v", err)
	}
	return c
}

const q1, q2 = "?limit=100&page=1", "?limit=100&page=2"

var (
	matrix = importlists.Item{TmdbID: 603, ImdbID: "tt0133093", Title: "The Matrix", Year: 1999}
	heat   = importlists.Item{TmdbID: 949, ImdbID: "tt0113277", Title: "Heat", Year: 1995}
	bb     = importlists.Item{TmdbID: 1396, TvdbID: 81189, ImdbID: "tt0903747", Title: "Breaking Bad", Year: 2008}
)

func TestFetchKinds(t *testing.T) {
	tests := []struct {
		name       string
		kind       importlists.Kind
		media      importlists.MediaType
		source     string
		connected  bool
		replies    map[string][]reply
		wantBearer bool
		want       []importlists.Item
	}{
		{name: "watchlist movies paginated", kind: importlists.KindTraktWatchlist, media: importlists.MediaMovie, connected: true,
			replies: map[string][]reply{
				"GET /users/me/watchlist/movies" + q1: {{file: "items_movies_p1.json", pageCount: "2"}},
				"GET /users/me/watchlist/movies" + q2: {{file: "items_movies_p2.json", pageCount: "2"}},
			}, wantBearer: true, want: []importlists.Item{matrix, heat}},
		{name: "watchlist shows", kind: importlists.KindTraktWatchlist, media: importlists.MediaShow, connected: true,
			replies:    map[string][]reply{"GET /users/me/watchlist/shows" + q1: {{file: "items_shows.json", pageCount: "1"}}},
			wantBearer: true, want: []importlists.Item{bb}},
		{name: "user list movies connected", kind: importlists.KindTraktList, media: importlists.MediaMovie, source: "jane.doe/my-list", connected: true,
			replies:    map[string][]reply{"GET /users/jane.doe/lists/my-list/items/movies" + q1: {{file: "items_movies_p1.json"}}},
			wantBearer: true, want: []importlists.Item{matrix}},
		{name: "public list shows without account", kind: importlists.KindTraktList, media: importlists.MediaShow, source: "jane.doe/my-list",
			replies: map[string][]reply{"GET /users/jane.doe/lists/my-list/items/shows" + q1: {{file: "items_shows.json"}}},
			want:    []importlists.Item{bb}},
		{name: "popular movies", kind: importlists.KindTraktPopular, media: importlists.MediaMovie, connected: true,
			replies: map[string][]reply{"GET /movies/popular" + q1: {{file: "popular_movies.json"}}},
			want:    []importlists.Item{{TmdbID: 27205, ImdbID: "tt1375666", Title: "Inception", Year: 2010}}},
		{name: "popular shows", kind: importlists.KindTraktPopular, media: importlists.MediaShow,
			replies: map[string][]reply{"GET /shows/popular" + q1: {{file: "popular_shows.json"}}},
			want:    []importlists.Item{{TmdbID: 1399, TvdbID: 121361, ImdbID: "tt0944947", Title: "Game of Thrones", Year: 2011}}},
		{name: "trending movies", kind: importlists.KindTraktTrending, media: importlists.MediaMovie,
			replies: map[string][]reply{"GET /movies/trending" + q1: {{file: "trending_movies.json"}}},
			want:    []importlists.Item{{TmdbID: 438631, ImdbID: "tt1160419", Title: "Dune", Year: 2021}}},
		{name: "trending shows", kind: importlists.KindTraktTrending, media: importlists.MediaShow, connected: true,
			replies: map[string][]reply{"GET /shows/trending" + q1: {{file: "trending_shows.json"}}},
			want:    []importlists.Item{{TmdbID: 95396, TvdbID: 371980, ImdbID: "tt11280740", Title: "Severance", Year: 2022}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clock := &fakeClock{t: start}
			creds := &importlists.Credentials{ClientID: "cid", ClientSecret: "csecret"}
			if tc.connected {
				creds = connected(clock)
			}
			fake, srv := newFake(t, tc.replies)
			c := New(newStore(t, clock, creds), srv.Client(), srv.URL, clock)
			got, err := c.Fetch(context.Background(), importlists.List{Kind: tc.kind, MediaType: tc.media, Source: tc.source})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("items = %+v, want %+v", got, tc.want)
			}
			reqs := fake.requests()
			if len(reqs) != len(tc.replies) {
				t.Fatalf("made %d requests, want %d", len(reqs), len(tc.replies))
			}
			for _, r := range reqs {
				if r.header.Get("trakt-api-key") != "cid" || r.header.Get("trakt-api-version") != "2" ||
					r.header.Get("Content-Type") != "application/json" {
					t.Errorf("%s: missing Trakt headers: %v", r.key, r.header)
				}
				wantAuth := ""
				if tc.wantBearer {
					wantAuth = "Bearer tok"
				}
				if got := r.header.Get("Authorization"); got != wantAuth {
					t.Errorf("%s: Authorization = %q, want %q", r.key, got, wantAuth)
				}
			}
		})
	}
}

func TestFetchStopsAtPageCap(t *testing.T) {
	clock := &fakeClock{t: start}
	replies := map[string][]reply{}
	for p := 1; p <= maxPages; p++ {
		replies["GET /movies/popular?limit=100&page="+strconv.Itoa(p)] = []reply{{body: "[]", pageCount: "999"}}
	}
	fake, srv := newFake(t, replies)
	c := New(newStore(t, clock, &importlists.Credentials{ClientID: "cid"}), srv.Client(), srv.URL, clock)
	if _, err := c.Fetch(context.Background(), importlists.List{Kind: importlists.KindTraktPopular, MediaType: importlists.MediaMovie}); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if n := len(fake.requests()); n != maxPages {
		t.Fatalf("made %d requests, want %d", n, maxPages)
	}
}

func TestFetchNeedsSetup(t *testing.T) {
	clock := &fakeClock{t: start}
	_, srv := newFake(t, nil)
	ctx := context.Background()

	c := New(newStore(t, clock, nil), srv.Client(), srv.URL, clock)
	_, err := c.Fetch(ctx, importlists.List{Kind: importlists.KindTraktPopular, MediaType: importlists.MediaMovie})
	if !errors.Is(err, importlists.ErrTraktClientMissing) {
		t.Fatalf("no client id: err = %v, want ErrTraktClientMissing", err)
	}

	c = New(newStore(t, clock, &importlists.Credentials{ClientID: "cid", ClientSecret: "s"}), srv.Client(), srv.URL, clock)
	_, err = c.Fetch(ctx, importlists.List{Kind: importlists.KindTraktWatchlist, MediaType: importlists.MediaMovie})
	if err == nil || !strings.Contains(err.Error(), "connect Trakt") {
		t.Fatalf("watchlist without token: err = %v", err)
	}
}

func TestDeviceFlowSurvivesRestart(t *testing.T) {
	clock := &fakeClock{t: start}
	store := newStore(t, clock, nil)
	fake, srv := newFake(t, map[string][]reply{
		"POST /oauth/device/code":  {{file: "device_code.json"}},
		"POST /oauth/device/token": {{status: http.StatusBadRequest}, {file: "token.json"}},
	})
	ctx := context.Background()
	c := New(store, srv.Client(), srv.URL, clock)

	if _, err := c.StartDevice(ctx); !errors.Is(err, importlists.ErrTraktClientMissing) {
		t.Fatalf("StartDevice without client: err = %v", err)
	}
	if _, err := c.SaveClient(ctx, "  ", "x"); !errors.Is(err, importlists.ErrInvalid) {
		t.Fatalf("SaveClient empty id: err = %v", err)
	}
	if _, err := c.SaveClient(ctx, " cid ", " csecret "); err != nil {
		t.Fatalf("SaveClient: %v", err)
	}

	st, err := c.StartDevice(ctx)
	if err != nil {
		t.Fatalf("StartDevice: %v", err)
	}
	if !st.Pending || st.UserCode != "5055CC52" || st.VerificationURL != "https://trakt.tv/activate" ||
		!st.DeviceExpiresAt.Equal(start.Add(10*time.Minute)) || st.PollInterval != 5 || st.Connected {
		t.Fatalf("status after start = %+v", st)
	}

	// A restart between start and poll must keep the pending sign-in.
	c = New(store, srv.Client(), srv.URL, clock)
	clock.t = clock.t.Add(5 * time.Second)
	if st, err = c.PollDevice(ctx); err != nil || !st.Pending || st.Connected {
		t.Fatalf("poll pending: %+v, %v", st, err)
	}
	clock.t = clock.t.Add(5 * time.Second)
	if st, err = c.PollDevice(ctx); err != nil || st.Pending || !st.Connected || st.UserCode != "" {
		t.Fatalf("poll success: %+v, %v", st, err)
	}
	if !st.ExpiresAt.Equal(clock.t.Add(7776000 * time.Second)) {
		t.Fatalf("ExpiresAt = %v", st.ExpiresAt)
	}

	reqs := fake.requests()
	if want := map[string]string{"client_id": "cid"}; !reflect.DeepEqual(reqs[0].body, want) {
		t.Fatalf("device code body = %v", reqs[0].body)
	}
	if want := map[string]string{"code": "dev-code-123", "client_id": "cid", "client_secret": "csecret"}; !reflect.DeepEqual(reqs[1].body, want) {
		t.Fatalf("device token body = %v", reqs[1].body)
	}

	c = New(store, srv.Client(), srv.URL, clock)
	if st, err = c.TraktStatus(ctx); err != nil || !st.Connected || st.ClientID != "cid" || !st.SecretConfigured {
		t.Fatalf("status after restart: %+v, %v", st, err)
	}
	if creds := getCreds(t, store); creds.AccessToken != "new-access-token" || creds.RefreshToken != "new-refresh-token" || creds.DeviceCode != "" {
		t.Fatalf("stored credentials not updated: access=%q refresh=%q device=%q", creds.AccessToken, creds.RefreshToken, creds.DeviceCode)
	}
	if _, err := c.PollDevice(ctx); !errors.Is(err, importlists.ErrNoDevicePending) {
		t.Fatalf("poll after success: err = %v", err)
	}
}

func pendingCreds(clock *fakeClock) *importlists.Credentials {
	return &importlists.Credentials{ClientID: "cid", ClientSecret: "csecret", DeviceCode: "dev", UserCode: "U",
		VerificationURL: "https://trakt.tv/activate", DeviceExpiresAt: clock.Now().Add(time.Minute), PollInterval: 5}
}

func TestDevicePollFailuresClearPending(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   error
	}{
		{http.StatusNotFound, importlists.ErrDeviceExpired},
		{http.StatusConflict, importlists.ErrDeviceExpired},
		{http.StatusGone, importlists.ErrDeviceExpired},
		{http.StatusTeapot, importlists.ErrDeviceDenied},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			clock := &fakeClock{t: start}
			store := newStore(t, clock, pendingCreds(clock))
			_, srv := newFake(t, map[string][]reply{"POST /oauth/device/token": {{status: tc.status}}})
			c := New(store, srv.Client(), srv.URL, clock)
			st, err := c.PollDevice(context.Background())
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if st.Pending || st.UserCode != "" {
				t.Fatalf("status still pending: %+v", st)
			}
			if creds := getCreds(t, store); creds.DeviceCode != "" || creds.ClientID != "cid" {
				t.Fatalf("stored device code %q, client %q", creds.DeviceCode, creds.ClientID)
			}
		})
	}
}

func TestDevicePollSlowDownStaysPending(t *testing.T) {
	clock := &fakeClock{t: start}
	_, srv := newFake(t, map[string][]reply{"POST /oauth/device/token": {{status: http.StatusTooManyRequests}}})
	c := New(newStore(t, clock, pendingCreds(clock)), srv.Client(), srv.URL, clock)
	if st, err := c.PollDevice(context.Background()); err != nil || !st.Pending {
		t.Fatalf("poll 429: %+v, %v", st, err)
	}
}

func TestDeviceLocalExpiryMakesNoRequest(t *testing.T) {
	clock := &fakeClock{t: start}
	store := newStore(t, clock, pendingCreds(clock))
	fake, srv := newFake(t, nil)
	c := New(store, srv.Client(), srv.URL, clock)
	clock.t = clock.t.Add(2 * time.Minute)
	if st, _ := c.TraktStatus(context.Background()); st.Pending {
		t.Fatalf("status pending after expiry: %+v", st)
	}
	if _, err := c.PollDevice(context.Background()); !errors.Is(err, importlists.ErrDeviceExpired) {
		t.Fatalf("err = %v, want ErrDeviceExpired", err)
	}
	if n := len(fake.requests()); n != 0 {
		t.Fatalf("made %d requests, want 0", n)
	}
	if creds := getCreds(t, store); creds.DeviceCode != "" {
		t.Fatalf("expired device code still stored")
	}
}

func TestFetchRefreshesNearExpiry(t *testing.T) {
	clock := &fakeClock{t: start}
	creds := connected(clock)
	creds.ExpiresAt = clock.Now().Add(time.Hour)
	store := newStore(t, clock, creds)
	fake, srv := newFake(t, map[string][]reply{
		"POST /oauth/token":                   {{file: "token.json"}},
		"GET /users/me/watchlist/movies" + q1: {{body: "[]"}},
	})
	c := New(store, srv.Client(), srv.URL, clock)
	if _, err := c.Fetch(context.Background(), importlists.List{Kind: importlists.KindTraktWatchlist, MediaType: importlists.MediaMovie}); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	reqs := fake.requests()
	want := map[string]string{"refresh_token": "refresh", "client_id": "cid", "client_secret": "csecret",
		"redirect_uri": "urn:ietf:wg:oauth:2.0:oob", "grant_type": "refresh_token"}
	if len(reqs) != 2 || !reflect.DeepEqual(reqs[0].body, want) {
		t.Fatalf("refresh request = %+v", reqs)
	}
	if got := reqs[1].header.Get("Authorization"); got != "Bearer new-access-token" {
		t.Fatalf("fetch Authorization = %q", got)
	}
	stored := getCreds(t, store)
	if stored.AccessToken != "new-access-token" || stored.RefreshToken != "new-refresh-token" ||
		!stored.ExpiresAt.Equal(start.Add(7776000*time.Second)) {
		t.Fatalf("stored tokens not refreshed: %q %q %v", stored.AccessToken, stored.RefreshToken, stored.ExpiresAt)
	}
}

func TestErrorsDoNotLeakSecrets(t *testing.T) {
	const secret, token, refresh = "csecret-XYZ", "access-XYZ", "refresh-XYZ"
	leak := secret + " " + token + " " + refresh
	ctx := context.Background()

	t.Run("fetch 500", func(t *testing.T) {
		clock := &fakeClock{t: start}
		creds := &importlists.Credentials{ClientID: "cid", ClientSecret: secret, AccessToken: token,
			RefreshToken: refresh, ExpiresAt: start.Add(30 * 24 * time.Hour)}
		_, srv := newFake(t, map[string][]reply{
			"GET /users/me/watchlist/movies" + q1: {{status: http.StatusInternalServerError, body: leak}},
		})
		c := New(newStore(t, clock, creds), srv.Client(), srv.URL, clock)
		_, err := c.Fetch(ctx, importlists.List{Kind: importlists.KindTraktWatchlist, MediaType: importlists.MediaMovie})
		if err == nil || !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "/users/me/watchlist/movies") {
			t.Fatalf("err = %v", err)
		}
		if strings.Contains(err.Error(), "XYZ") {
			t.Fatalf("error leaks a secret: %v", err)
		}
	})

	t.Run("refresh 401", func(t *testing.T) {
		clock := &fakeClock{t: start}
		creds := &importlists.Credentials{ClientID: "cid", ClientSecret: secret, AccessToken: token,
			RefreshToken: refresh, ExpiresAt: start.Add(time.Hour)}
		_, srv := newFake(t, map[string][]reply{"POST /oauth/token": {{status: http.StatusUnauthorized, body: leak}}})
		c := New(newStore(t, clock, creds), srv.Client(), srv.URL, clock)
		_, err := c.Fetch(ctx, importlists.List{Kind: importlists.KindTraktWatchlist, MediaType: importlists.MediaMovie})
		if err == nil || !strings.Contains(err.Error(), "reconnect Trakt") {
			t.Fatalf("err = %v", err)
		}
		if strings.Contains(err.Error(), "XYZ") {
			t.Fatalf("error leaks a secret: %v", err)
		}
	})

	t.Run("device token 500", func(t *testing.T) {
		clock := &fakeClock{t: start}
		creds := pendingCreds(clock)
		creds.ClientSecret = secret
		_, srv := newFake(t, map[string][]reply{"POST /oauth/device/token": {{status: http.StatusInternalServerError, body: leak}}})
		store := newStore(t, clock, creds)
		c := New(store, srv.Client(), srv.URL, clock)
		st, err := c.PollDevice(ctx)
		if err == nil || strings.Contains(err.Error(), "XYZ") {
			t.Fatalf("err = %v", err)
		}
		if !st.Pending {
			t.Fatalf("a server error must keep the pending sign-in: %+v", st)
		}
	})
}

func TestSaveClientAndDisconnect(t *testing.T) {
	clock := &fakeClock{t: start}
	store := newStore(t, clock, connected(clock))
	c := New(store, nil, "", clock)
	ctx := context.Background()

	if st, err := c.SaveClient(ctx, "cid", ""); err != nil || !st.Connected || !st.SecretConfigured {
		t.Fatalf("same client id must keep tokens and secret: %+v, %v", st, err)
	}
	if st, err := c.Disconnect(ctx); err != nil || st.Connected || st.ClientID != "cid" || !st.SecretConfigured {
		t.Fatalf("Disconnect: %+v, %v", st, err)
	}

	store = newStore(t, clock, connected(clock))
	c = New(store, nil, "", clock)
	if st, err := c.SaveClient(ctx, "other", ""); err != nil || st.Connected || st.ClientID != "other" {
		t.Fatalf("new client id must drop tokens: %+v, %v", st, err)
	}
	if creds := getCreds(t, store); creds.ClientSecret != "csecret" || creds.RefreshToken != "" {
		t.Fatalf("stored secret %q refresh %q", creds.ClientSecret, creds.RefreshToken)
	}
}

func TestFailedRefreshClearsTokensAndKeepsClient(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized} {
		clock := &fakeClock{t: start}
		creds := connected(clock)
		creds.ExpiresAt = clock.Now().Add(time.Hour)
		store := newStore(t, clock, creds)
		_, srv := newFake(t, map[string][]reply{"POST /oauth/token": {{status: status}}})
		c := New(store, srv.Client(), srv.URL, clock)
		_, err := c.Fetch(context.Background(), importlists.List{Kind: importlists.KindTraktWatchlist, MediaType: importlists.MediaMovie})
		if err == nil || !strings.Contains(err.Error(), "reconnect Trakt") {
			t.Fatalf("status %d: err = %v", status, err)
		}
		got := getCreds(t, store)
		if got.AccessToken != "" || got.RefreshToken != "" || !got.ExpiresAt.IsZero() || got.ClientID != "cid" || got.ClientSecret != "csecret" {
			t.Errorf("status %d: stored = %+v", status, got)
		}
		if st, _ := c.TraktStatus(context.Background()); st.Connected {
			t.Errorf("status %d: still connected", status)
		}
	}
}

func TestSendsUserAgent(t *testing.T) {
	clock := &fakeClock{t: start}
	fake, srv := newFake(t, map[string][]reply{"GET /movies/popular" + q1: {{body: "[]"}}})
	store := newStore(t, clock, &importlists.Credentials{ClientID: "cid"})
	c := New(store, srv.Client(), srv.URL, clock)
	if _, err := c.Fetch(context.Background(), importlists.List{Kind: importlists.KindTraktPopular, MediaType: importlists.MediaMovie}); err != nil {
		t.Fatal(err)
	}
	if ua := fake.requests()[0].header.Get("User-Agent"); ua != "ArrGo" {
		t.Errorf("User-Agent = %q", ua)
	}
}

func TestFailedStartOnEmptyStoreSavesNothing(t *testing.T) {
	clock := &fakeClock{t: start}
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	c := New(importlists.NewStore(db.DB, clock), nil, "http://127.0.0.1:1", clock)
	if _, err := c.StartDevice(context.Background()); !errors.Is(err, importlists.ErrTraktClientMissing) {
		t.Fatal(err)
	}
	if _, err := c.PollDevice(context.Background()); !errors.Is(err, importlists.ErrNoDevicePending) {
		t.Fatal(err)
	}
	var n int
	if err := db.DB.QueryRow("SELECT COUNT(*) FROM import_list_credentials").Scan(&n); err != nil || n != 0 {
		t.Errorf("rows = %d, %v", n, err)
	}
}

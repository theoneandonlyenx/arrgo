package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/naming"
)

func newNamingRouter(store NamingSource) chi.Router {
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	if store != nil {
		h.SetNaming(store)
	}
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	return r
}

func memStore() naming.Store {
	m := map[string]string{}
	return naming.Store{
		Get: func(k string) (string, error) { return m[k], nil },
		Set: func(k, v string) error { m[k] = v; return nil },
	}
}

func namingReq(method, path, body string) *http.Request {
	return httptest.NewRequest(method, path, strings.NewReader(body))
}

func TestNamingUnavailable(t *testing.T) {
	rec := serve(newNamingRouter(nil), namingReq("GET", "/naming", ""))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code %d", rec.Code)
	}
}

func TestNamingGetPutRoundTrip(t *testing.T) {
	r := newNamingRouter(memStore())
	rec := serve(r, namingReq("GET", "/naming", ""))
	var got struct {
		Config  naming.Config
		Presets []naming.Preset
		Tokens  map[string][]string
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != 200 {
		t.Fatalf("%d %v %s", rec.Code, err, rec.Body)
	}
	if got.Config != naming.Default() || len(got.Presets) == 0 || len(got.Tokens["movie"]) == 0 || len(got.Tokens["series"]) == 0 {
		t.Fatalf("unexpected %+v", got)
	}
	cfg := naming.Default()
	cfg.MovieFile = "{Movie Title}"
	body, _ := json.Marshal(cfg)
	if rec := serve(r, namingReq("PUT", "/naming", string(body))); rec.Code != 200 {
		t.Fatalf("put %d %s", rec.Code, rec.Body)
	}
	rec = serve(r, namingReq("GET", "/naming", ""))
	if !strings.Contains(rec.Body.String(), `"movieFile":"{Movie Title}"`) {
		t.Fatalf("not persisted: %s", rec.Body)
	}
}

func TestNamingPutInvalid(t *testing.T) {
	r := newNamingRouter(memStore())
	cfg := naming.Default()
	cfg.MovieFolder = "{Bogus}"
	body, _ := json.Marshal(cfg)
	rec := serve(r, namingReq("PUT", "/naming", string(body)))
	var out struct{ Errors map[string]string }
	if rec.Code != 400 || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.Errors["movieFolder"] == "" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestNamingPreview(t *testing.T) {
	store := memStore()
	r := newNamingRouter(store)
	body, _ := json.Marshal(naming.Default())
	rec := serve(r, namingReq("POST", "/naming/preview", string(body)))
	var out struct {
		Errors  map[string]string
		Preview namingPreview
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Errors) != 0 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if out.Preview.Movie != "The Movie (2021)/The Movie (2021).mkv" || !strings.HasSuffix(out.Preview.MultiEpisode, "S02E03-E04.mkv") || !strings.Contains(out.Preview.DailyEpisode, "2024-03-15") {
		t.Fatalf("%+v", out.Preview)
	}
	bad := naming.Default()
	bad.SeasonFolder = "{nope}"
	body, _ = json.Marshal(bad)
	rec = serve(r, namingReq("POST", "/naming/preview", string(body)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"seasonFolder"`) || strings.Contains(rec.Body.String(), `"preview"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if raw, _ := store.Get(naming.SettingsKey); raw != "" {
		t.Fatal("preview saved the config")
	}
}

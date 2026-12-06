package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/rootfolders"
)

func newRootFolderRouter(t *testing.T, wire bool) (chi.Router, string) {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	movies := filepath.Join(dir, "movies")
	if err := os.MkdirAll(movies, 0o755); err != nil {
		t.Fatal(err)
	}
	svc := rootfolders.New(db, func() config.MediaConfig { return config.MediaConfig{MoviesPath: movies} })
	if err := svc.SyncDefaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	if wire {
		h.SetRootFolders(svc)
	}
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	return r, dir
}

func rfDo(r http.Handler, method, url, body string) *httptest.ResponseRecorder {
	return serve(r, httptest.NewRequest(method, url, strings.NewReader(body)))
}

func TestRootFolderEndpoints(t *testing.T) {
	r, dir := newRootFolderRouter(t, true)
	extra := filepath.Join(dir, "movies2")
	if err := os.MkdirAll(extra, 0o755); err != nil {
		t.Fatal(err)
	}

	if rec := rfDo(r, "POST", "/rootfolders", `{"mediaType":"movie","path":"`+extra+`"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	if rec := rfDo(r, "POST", "/rootfolders", `{"mediaType":"movie","path":"`+filepath.Join(dir, "missing")+`"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing dir = %d", rec.Code)
	}
	if rec := rfDo(r, "GET", "/rootfolders?mediaType=movie", ""); rec.Code != http.StatusOK || strings.Count(rec.Body.String(), `"path"`) != 2 {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}
	if rec := rfDo(r, "DELETE", "/rootfolders/999", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("delete unknown = %d", rec.Code)
	}
	if rec := rfDo(r, "DELETE", "/rootfolders/1", ""); rec.Code != http.StatusConflict {
		t.Fatalf("delete default = %d", rec.Code)
	}
	if rec := rfDo(r, "DELETE", "/rootfolders/2", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete extra = %d", rec.Code)
	}
	if _, err := os.Stat(extra); err != nil {
		t.Fatal("delete touched the disk")
	}
}

func TestRootFoldersUnavailableWithoutService(t *testing.T) {
	r, _ := newRootFolderRouter(t, false)
	if rec := rfDo(r, "GET", "/rootfolders", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("got %d", rec.Code)
	}
}

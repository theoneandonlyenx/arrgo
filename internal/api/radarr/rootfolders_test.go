package radarr

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/rootfolders"
)

func setupRootFoldersAPI(t *testing.T) (http.Handler, *movies.Service, rootfolders.Folder, rootfolders.Folder) {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	dir := t.TempDir()
	media := config.MediaConfig{MoviesPath: filepath.Join(dir, "movies"), ShowsPath: filepath.Join(dir, "tv")}
	second := filepath.Join(dir, "movies4k")
	for _, path := range []string{media.MoviesPath, media.ShowsPath, second} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &config.Config{Media: media}
	roots := rootfolders.New(db, cfg.MediaPaths)
	ctx := context.Background()
	if err := roots.SyncDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	extra, err := roots.Create(ctx, rootfolders.Movie, second)
	if err != nil {
		t.Fatal(err)
	}
	list, err := roots.List(ctx, rootfolders.Movie)
	if err != nil {
		t.Fatal(err)
	}
	qualitySvc := quality.NewService(quality.NewRepository(db))
	movieSvc := movies.NewService(db, cfg, nil, nil, qualitySvc, nil, nil, nil)
	api := New(&Config{APIKey: "test-api-key", MoviesPath: media.MoviesPath, RootFolders: roots}, movieSvc, qualitySvc)
	return setupPublicRouter(api), movieSvc, list[0], extra
}

func TestRootFoldersListsEveryMovieRoot(t *testing.T) {
	router, _, def, extra := setupRootFoldersAPI(t)

	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/rootfolder", nil))
	var folders []RootFolder
	if err := json.Unmarshal(rr.Body.Bytes(), &folders); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("status %d: %s (%v)", rr.Code, rr.Body.String(), err)
	}
	if len(folders) != 2 || folders[0].Path != def.Path || folders[1].ID != int(extra.ID) || folders[1].Path != extra.Path || !folders[1].Accessible || folders[1].TotalSpace == 0 {
		t.Fatalf("folders = %+v", folders)
	}

	rr = httptest.NewRecorder()
	router.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/rootFolder/"+strconv.FormatInt(extra.ID, 10), nil))
	var one RootFolder
	if err := json.Unmarshal(rr.Body.Bytes(), &one); err != nil || one.Path != extra.Path {
		t.Fatalf("get by id: %d %s", rr.Code, rr.Body.String())
	}

	for _, id := range []string{"999", "nope"} {
		rr = httptest.NewRecorder()
		router.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/rootfolder/"+id, nil))
		if rr.Code != http.StatusNotFound && rr.Code != http.StatusBadRequest {
			t.Fatalf("get %s: status %d", id, rr.Code)
		}
	}
}

func TestAddMovieAcceptsSecondRootAndRejectsUnknown(t *testing.T) {
	router, movieSvc, _, extra := setupRootFoldersAPI(t)

	add := func(root string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(AddMovieRequest{Title: "The Matrix", TmdbID: 603, Year: 1999, QualityProfileID: 1, RootFolderPath: root})
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/movie", bytes.NewReader(body)))
		return rr
	}
	for _, bad := range []string{"", "/elsewhere", filepath.Dir(extra.Path)} {
		if rr := add(bad); rr.Code != http.StatusBadRequest || rr.Body.String() != "unknown root folder\n" {
			t.Fatalf("root %q: %d %q", bad, rr.Code, rr.Body.String())
		}
	}
	if rr := add(extra.Path + "/"); rr.Code != http.StatusCreated {
		t.Fatalf("second root: %d %s", rr.Code, rr.Body.String())
	}
	movie, err := movieSvc.GetByTmdbID(603)
	if err != nil || movie == nil || movie.RootFolderPath != extra.Path {
		t.Fatalf("stored movie = %+v, %v", movie, err)
	}
}

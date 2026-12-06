package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
)

func availabilityRouter(t *testing.T) (http.Handler, *movies.Movie) {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "arrgo.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	movie := &movies.Movie{TmdbID: 99, Title: "Dated", Year: 2026, Monitored: true, QualityProfileID: 1}
	if err := movies.NewRepository(db).Create(movie); err != nil {
		t.Fatal(err)
	}
	h := New(movies.NewService(db, &config.Config{}, nil, nil, nil, nil, nil, nil), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	return r, movie
}

func TestAvailabilitySettingsEndpoints(t *testing.T) {
	h, _ := availabilityRouter(t)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings/availability", nil))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"delayDays":0}` {
		t.Fatalf("default GET = %d %s", rec.Code, rec.Body.String())
	}
	for _, bad := range []string{`{"delayDays":-1}`, `{"delayDays":366}`, `{"delayDays":1.5}`, `{"delayDays":"3"}`, `nope`} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/settings/availability", strings.NewReader(bad)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("PUT %s = %d, want 400", bad, rec.Code)
		}
	}
	if rec := sendJSON(t, h, http.MethodPut, "/settings/availability", map[string]int{"delayDays": 14}); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"delayDays":14}` {
		t.Fatalf("PUT = %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings/availability", nil))
	if strings.TrimSpace(rec.Body.String()) != `{"delayDays":14}` {
		t.Fatalf("GET after PUT = %s", rec.Body.String())
	}
}

func TestUpdateMovieAvailabilityEndpoint(t *testing.T) {
	h, movie := availabilityRouter(t)
	path := "/movie/" + strconv.Itoa(movie.ID) + "/availability"

	if rec := sendJSON(t, h, http.MethodPut, path, map[string]string{"minimumAvailability": "preDB"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid value = %d, want 400", rec.Code)
	}
	if rec := sendJSON(t, h, http.MethodPut, "/movie/9999/availability", map[string]string{"minimumAvailability": "announced"}); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown movie = %d, want 404", rec.Code)
	}
	rec := sendJSON(t, h, http.MethodPut, path, map[string]string{"minimumAvailability": "inCinemas"})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s", rec.Code, rec.Body.String())
	}
	var got movies.Movie
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.ID != movie.ID || got.MinimumAvailability != movies.AvailabilityInCinemas {
		t.Fatalf("response = %s, %v", rec.Body.String(), err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/movie/"+strconv.Itoa(movie.ID), nil))
	if !strings.Contains(rec.Body.String(), `"minimumAvailability":"inCinemas"`) {
		t.Fatalf("GET after PUT = %s", rec.Body.String())
	}
}

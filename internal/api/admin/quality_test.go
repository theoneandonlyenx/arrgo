package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/quality"

	"github.com/go-chi/chi/v5"
)

func TestQualityProfileUpdateStaleVersionReturnsConflict(t *testing.T) {
	qualityService := quality.NewService(quality.NewRepository(newQualityTestDB(t)))
	profile, err := qualityService.Get(1)
	if err != nil {
		t.Fatal(err)
	}
	stale := *profile
	profile.Name = "Updated first"
	if err := qualityService.Update(profile); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(stale)
	if err != nil {
		t.Fatal(err)
	}
	router := qualityTestRouter(qualityService)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/quality-profiles/1", bytes.NewReader(body)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, body = %s; want conflict", rec.Code, rec.Body.String())
	}
}

func TestQualityProfileDeleteMapsTypedErrors(t *testing.T) {
	db := newQualityTestDB(t)
	qualityService := quality.NewService(quality.NewRepository(db))
	profile := &quality.QualityProfile{Name: "Referenced"}
	if err := qualityService.Create(profile); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO movies (tmdb_id, title, quality_profile_id) VALUES (?, ?, ?)`, 999003, "Referenced", profile.ID); err != nil {
		t.Fatal(err)
	}
	router := qualityTestRouter(qualityService)
	for _, test := range []struct {
		path string
		want int
	}{
		{"/quality-profiles/999999", http.StatusNotFound},
		{"/quality-profiles/" + strconv.Itoa(profile.ID), http.StatusConflict},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, test.path, nil))
		if rec.Code != test.want {
			t.Errorf("DELETE %s status = %d, want %d", test.path, rec.Code, test.want)
		}
	}
}

func qualityTestRouter(qualityService *quality.Service) *chi.Mux {
	h := New(nil, qualityService, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := chi.NewRouter()
	h.RegisterRoutes(router)
	return router
}

func newQualityTestDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "quality.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

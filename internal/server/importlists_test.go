package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/importlists"
)

func TestImportListsRoutesRequireAuthentication(t *testing.T) {
	testServer := setupTestServer()
	t.Cleanup(func() { _ = testServer.testDB.Close() })
	testServer.SetImportLists(importlists.NewService(importlists.NewStore(testServer.testDB.DB, nil), nil, nil, nil, nil), nil)

	for _, path := range []string{"/api/admin/importlists/lists", "/api/admin/importlists/plex"} {
		rec := httptest.NewRecorder()
		testServer.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status = %d, want 401", path, rec.Code)
		}
	}
}

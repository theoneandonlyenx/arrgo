package admin

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/backup"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/settings"

	"github.com/go-chi/chi/v5"
)

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time { return c.now }

func newBackupRouter(t *testing.T) (chi.Router, *backup.Service, *int) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "arrgo.db")
	db, err := database.New(config.DatabaseConfig{Path: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	svc, err := backup.New(db.DB, dbPath, settings.NewService(db.DB), fixedClock{time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	restarts := 0
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetBackups(svc, func() { restarts++ })
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	return r, svc, &restarts
}

func serve(r http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func restoreRequest(t *testing.T, data []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "arrgo.db")
	if err != nil {
		t.Fatal(err)
	}
	fw.Write(data)
	mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/backups/restore", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

func TestAdminBackupsUnconfigured(t *testing.T) {
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	r := chi.NewRouter()
	h.RegisterRoutes(r)
	if rec := serve(r, httptest.NewRequest(http.MethodGet, "/backups", nil)); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestAdminBackupsCreateListDownloadDelete(t *testing.T) {
	r, svc, _ := newBackupRouter(t)

	rec := serve(r, httptest.NewRequest(http.MethodPost, "/backups", nil))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body)
	}
	var created backup.Backup
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.Kind != backup.KindManual || created.Size == 0 {
		t.Fatalf("created = %+v, %v", created, err)
	}

	rec = serve(r, httptest.NewRequest(http.MethodGet, "/backups", nil))
	var listed struct {
		Backups   []backup.Backup `json:"backups"`
		Settings  backup.Settings `json:"settings"`
		Directory string          `json:"directory"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Backups) != 1 || listed.Backups[0].Name != created.Name || listed.Settings.IntervalHours != 24 || listed.Settings.RetentionDays != 14 || listed.Directory != svc.Dir() {
		t.Fatalf("list = %s", rec.Body)
	}

	rec = serve(r, httptest.NewRequest(http.MethodGet, "/backups/"+created.Name+"/download", nil))
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "SQLite format 3\x00") || int64(rec.Body.Len()) != created.Size {
		t.Fatalf("download = %d, %d bytes", rec.Code, rec.Body.Len())
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename="`+created.Name+`"` {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	if rec := serve(r, httptest.NewRequest(http.MethodGet, "/backups/arrgo.db/download", nil)); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid name = %d", rec.Code)
	}
	if rec := serve(r, httptest.NewRequest(http.MethodGet, "/backups/arrgo-manual-20200101-000000.db/download", nil)); rec.Code != http.StatusNotFound {
		t.Fatalf("missing = %d", rec.Code)
	}

	if rec := serve(r, httptest.NewRequest(http.MethodDelete, "/backups/"+created.Name, nil)); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d: %s", rec.Code, rec.Body)
	}
	if list, _ := svc.List(); len(list) != 0 {
		t.Fatalf("after delete = %+v", list)
	}
}

func TestAdminBackupSettings(t *testing.T) {
	r, svc, _ := newBackupRouter(t)
	if rec := serve(r, httptest.NewRequest(http.MethodPut, "/backups/settings", strings.NewReader(`{"intervalHours":-1,"retentionDays":14}`))); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid = %d", rec.Code)
	}
	if rec := serve(r, httptest.NewRequest(http.MethodPut, "/backups/settings", strings.NewReader(`{"intervalHours":6,"retentionDays":30}`))); rec.Code != http.StatusOK {
		t.Fatalf("valid = %d: %s", rec.Code, rec.Body)
	}
	if got, _ := svc.Settings(); got != (backup.Settings{IntervalHours: 6, RetentionDays: 30}) {
		t.Fatalf("settings = %+v", got)
	}
}

func TestAdminBackupRestore(t *testing.T) {
	r, svc, restarts := newBackupRouter(t)

	rec := serve(r, restoreRequest(t, []byte("not a database")))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "not a SQLite database") || *restarts != 0 {
		t.Fatalf("garbage = %d %q, restarts %d", rec.Code, rec.Body, *restarts)
	}
	if rec := serve(r, httptest.NewRequest(http.MethodPost, "/backups/restore", strings.NewReader("x"))); rec.Code != http.StatusBadRequest {
		t.Fatalf("not multipart = %d", rec.Code)
	}

	created, err := svc.Create(t.Context(), backup.KindManual)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(svc.Dir(), created.Name))
	if err != nil {
		t.Fatal(err)
	}
	rec = serve(r, restoreRequest(t, data))
	if rec.Code != http.StatusAccepted || strings.TrimSpace(rec.Body.String()) != `{"restarting":true}` || *restarts != 1 {
		t.Fatalf("restore = %d %q, restarts %d", rec.Code, rec.Body, *restarts)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(svc.Dir()), "arrgo.db.restore")); err != nil {
		t.Fatalf("restore not staged: %v", err)
	}
}

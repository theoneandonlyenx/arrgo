package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/logger"
	"github.com/theoneandonlyenx/arrgo/internal/migration"
)

type serverFakeMigrationReader struct{}

func (serverFakeMigrationReader) ReadLive(context.Context, migration.LiveSourceRequest) (*migration.SnapshotPayload, error) {
	return &migration.SnapshotPayload{SourceApp: migration.SourceRadarr, SourceVersion: "5.0.0"}, nil
}

func (serverFakeMigrationReader) ReadArchive(context.Context, string) (*migration.SnapshotPayload, error) {
	return &migration.SnapshotPayload{SourceApp: migration.SourceRadarr, SourceVersion: "5.0.0"}, nil
}

func newServerMigrationService(t *testing.T, db *database.DB) *migration.Service {
	t.Helper()
	return migration.NewService(migration.ServiceDeps{
		DB:          db.DB,
		Repository:  migration.NewRepository(db.DB),
		TempBaseDir: t.TempDir(),
		Readers: map[migration.SourceApp]migration.SourceReader{
			migration.SourceRadarr: serverFakeMigrationReader{},
		},
	})
}

func TestMigrationAdminRoutesAreRegisteredAndRequireAuth(t *testing.T) {
	srv := setupTestServer()
	srv.loggerService = logger.NewService(srv.testDB.DB)
	srv.SetMigration(newServerMigrationService(t, srv.testDB))

	requests := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/admin/migration/snapshots"},
		{http.MethodPost, "/api/admin/migration/snapshots/live"},
		{http.MethodPost, "/api/admin/migration/snapshots/archive"},
		{http.MethodGet, "/api/admin/migration/snapshots/1"},
		{http.MethodDelete, "/api/admin/migration/snapshots/1"},
		{http.MethodPost, "/api/admin/migration/preview"},
		{http.MethodPost, "/api/admin/migration/apply"},
		{http.MethodGet, "/api/admin/migration/batches"},
		{http.MethodGet, "/api/admin/migration/batches/1"},
		{http.MethodPost, "/api/admin/migration/batches/1/undo"},
	}
	for _, tc := range requests {
		rec := httptest.NewRecorder()
		srv.router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s unauthenticated status = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}

	for _, path := range []string{"/api/admin/migration/snapshots", "/api/admin/migration/batches"} {
		rec := httptest.NewRecorder()
		srv.router.ServeHTTP(rec, srv.makeAuthenticatedRequest(http.MethodGet, path))
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
			t.Fatalf("%s authenticated status = %d body = %s", path, rec.Code, rec.Body)
		}
	}
}

func TestMigrationLiveCaptureNeverLogsCredentials(t *testing.T) {
	srv := setupTestServer()
	srv.loggerService = logger.NewService(srv.testDB.DB)
	srv.SetMigration(newServerMigrationService(t, srv.testDB))

	const secret = "SUPER_SECRET_TOKEN_XYZ"
	req := srv.makeAuthenticatedRequest(http.MethodPost, "/api/admin/migration/snapshots/live")
	req.Header.Set("Content-Type", "application/json")
	req.Body = io.NopCloser(strings.NewReader(`{"sourceApp":"radarr","url":"http://radarr:7878","apiKey":"` + secret + `"}`))
	rec := httptest.NewRecorder()
	srv.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("live capture status = %d: %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatal("live capture response leaked the request credential")
	}

	var leaked int
	if err := srv.testDB.DB.QueryRow(
		`SELECT COUNT(*) FROM system_logs WHERE message LIKE ? OR COALESCE(details, '') LIKE ?`,
		"%"+secret+"%", "%"+secret+"%").Scan(&leaked); err != nil {
		t.Fatal(err)
	}
	if leaked != 0 {
		t.Fatalf("%d log rows contain the request credential", leaked)
	}
}

func TestMigrationApplyWorkDispatchesThroughScheduler(t *testing.T) {
	srv := setupTestServer()
	migrationSvc := newServerMigrationService(t, srv.testDB)

	repo := fulfillment.NewRepository(srv.testDB.DB)
	scheduler := fulfillment.NewScheduler(repo, fulfillment.RealClock{})
	scheduler.RegisterHandler(fulfillment.WorkKindMigrationApply, migrationSvc.ProcessMigrationApplyWork)

	item, err := scheduler.EnqueueGlobal(fulfillment.WorkKindMigrationApply, []byte(`{"batchId":0}`), time.Time{}, 1)
	if err != nil {
		t.Fatalf("enqueue migration.apply: %v", err)
	}
	processed, err := scheduler.ProcessDue(context.Background())
	if err != nil {
		t.Fatalf("process due: %v", err)
	}
	if processed != 1 {
		t.Fatalf("processed = %d, want 1", processed)
	}
	got, err := repo.GetWorkItem(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != fulfillment.WorkDone {
		t.Fatalf("work state = %s, want %s (last error %q)", got.State, fulfillment.WorkDone, got.LastError)
	}
}

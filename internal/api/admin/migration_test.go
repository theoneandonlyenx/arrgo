package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/migration"
)

type fakeMigrationSource struct {
	snapshots    []migration.Snapshot
	snapshotsErr error

	liveSnapshot *migration.Snapshot
	liveErr      error
	liveRequest  *migration.LiveSourceRequest

	archiveSnapshot *migration.Snapshot
	archiveErr      error
	archiveApp      migration.SourceApp
	archiveFilename string
	archiveBytes    []byte

	getSnapshot    *migration.Snapshot
	getSnapshotID  int64
	getSnapshotErr error

	deleteID  int64
	deleteErr error

	preview         *migration.Preview
	previewIDs      []int64
	previewMappings []migration.RootPathMapping
	previewErr      error

	applyBatch     *migration.Batch
	applySelection migration.Selection
	applyCalled    bool
	applyErr       error

	batches    []migration.Batch
	batchesErr error

	getBatch    *migration.Batch
	getBatchID  int64
	getBatchErr error

	undoReport *migration.UndoReport
	undoID     int64
	undoCalled bool
	undoErr    error
}

func (f *fakeMigrationSource) ListSnapshots(context.Context) ([]migration.Snapshot, error) {
	return f.snapshots, f.snapshotsErr
}

func (f *fakeMigrationSource) CaptureLiveSnapshot(_ context.Context, req migration.LiveSourceRequest) (*migration.Snapshot, error) {
	f.liveRequest = &req
	return f.liveSnapshot, f.liveErr
}

func (f *fakeMigrationSource) CaptureArchiveSnapshot(_ context.Context, app migration.SourceApp, filename string, r io.Reader, _ int64) (*migration.Snapshot, error) {
	f.archiveApp = app
	f.archiveFilename = filename
	f.archiveBytes, _ = io.ReadAll(r)
	return f.archiveSnapshot, f.archiveErr
}

func (f *fakeMigrationSource) GetSnapshot(_ context.Context, id int64) (*migration.Snapshot, error) {
	f.getSnapshotID = id
	return f.getSnapshot, f.getSnapshotErr
}

func (f *fakeMigrationSource) DeleteSnapshot(_ context.Context, id int64) error {
	f.deleteID = id
	return f.deleteErr
}

func (f *fakeMigrationSource) Preview(_ context.Context, ids []int64, mappings []migration.RootPathMapping) (*migration.Preview, error) {
	f.previewIDs = ids
	f.previewMappings = mappings
	return f.preview, f.previewErr
}

func (f *fakeMigrationSource) Apply(_ context.Context, selection migration.Selection) (*migration.Batch, error) {
	f.applyCalled = true
	f.applySelection = selection
	return f.applyBatch, f.applyErr
}

func (f *fakeMigrationSource) ListBatches(context.Context) ([]migration.Batch, error) {
	return f.batches, f.batchesErr
}

func (f *fakeMigrationSource) GetBatch(_ context.Context, id int64) (*migration.Batch, error) {
	f.getBatchID = id
	return f.getBatch, f.getBatchErr
}

func (f *fakeMigrationSource) UndoBatch(_ context.Context, id int64) (*migration.UndoReport, error) {
	f.undoCalled = true
	f.undoID = id
	return f.undoReport, f.undoErr
}

func newMigrationTestRouter(source MigrationSource) chi.Router {
	r := chi.NewRouter()
	NewMigrationHandler(source).RegisterRoutes(r)
	return r
}

func serveMigration(r http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func jsonRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func multipartArchiveRequest(t *testing.T, sourceApp, filename string, data []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if sourceApp != "" {
		if err := writer.WriteField("sourceApp", sourceApp); err != nil {
			t.Fatal(err)
		}
	}
	if filename != "" {
		part, err := writer.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/snapshots/archive", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

func TestMigrationListsAlwaysReturnJSONArrays(t *testing.T) {
	router := newMigrationTestRouter(&fakeMigrationSource{})

	for _, path := range []string{"/snapshots", "/batches"} {
		rec := serveMigration(router, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d: %s", path, rec.Code, rec.Body)
		}
		if got := strings.TrimSpace(rec.Body.String()); got != "[]" {
			t.Fatalf("%s body = %q, want []", path, got)
		}
		if contentType := rec.Header().Get("Content-Type"); contentType != "application/json" {
			t.Fatalf("%s content type = %q", path, contentType)
		}
	}
}

func TestMigrationSnapshotGetAndDelete(t *testing.T) {
	source := &fakeMigrationSource{getSnapshot: &migration.Snapshot{ID: 7, SourceApp: migration.SourceRadarr}}
	router := newMigrationTestRouter(source)

	rec := serveMigration(router, httptest.NewRequest(http.MethodGet, "/snapshots/7", nil))
	if rec.Code != http.StatusOK || source.getSnapshotID != 7 {
		t.Fatalf("get = %d id=%d body=%s", rec.Code, source.getSnapshotID, rec.Body)
	}
	var snapshot migration.Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snapshot); err != nil || snapshot.ID != 7 {
		t.Fatalf("snapshot = %+v, %v", snapshot, err)
	}

	source.getSnapshotErr = migration.ErrNotFound
	if rec := serveMigration(router, httptest.NewRequest(http.MethodGet, "/snapshots/9", nil)); rec.Code != http.StatusNotFound {
		t.Fatalf("missing snapshot status = %d", rec.Code)
	}

	rec = serveMigration(router, httptest.NewRequest(http.MethodDelete, "/snapshots/7", nil))
	if rec.Code != http.StatusNoContent || source.deleteID != 7 {
		t.Fatalf("delete = %d id=%d", rec.Code, source.deleteID)
	}

	source.deleteErr = migration.ErrNotFound
	if rec := serveMigration(router, httptest.NewRequest(http.MethodDelete, "/snapshots/9", nil)); rec.Code != http.StatusNotFound {
		t.Fatalf("missing delete status = %d", rec.Code)
	}

	for _, path := range []string{"/snapshots/abc", "/snapshots/0"} {
		if rec := serveMigration(router, httptest.NewRequest(http.MethodGet, path, nil)); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d", path, rec.Code)
		}
	}
}

func TestMigrationLiveCapture(t *testing.T) {
	source := &fakeMigrationSource{liveSnapshot: &migration.Snapshot{ID: 3, SourceApp: migration.SourceRadarr}}
	router := newMigrationTestRouter(source)

	rec := serveMigration(router, jsonRequest(http.MethodPost, "/snapshots/live", `{"sourceApp":"radarr","url":"http://radarr:7878","apiKey":"SUPER_SECRET_TOKEN_XYZ"}`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("live status = %d: %s", rec.Code, rec.Body)
	}
	if source.liveRequest == nil || source.liveRequest.APIKey != "SUPER_SECRET_TOKEN_XYZ" || source.liveRequest.URL != "http://radarr:7878" {
		t.Fatalf("live request = %+v", source.liveRequest)
	}
	if strings.Contains(rec.Body.String(), "SUPER_SECRET_TOKEN_XYZ") {
		t.Fatal("live response leaked the request credential")
	}

	source.liveRequest = nil
	rec = serveMigration(router, jsonRequest(http.MethodPost, "/snapshots/live", `{"sourceApp":"bogus"}`))
	if rec.Code != http.StatusBadRequest || source.liveRequest != nil {
		t.Fatalf("invalid source status = %d request=%+v", rec.Code, source.liveRequest)
	}
	if rec := serveMigration(router, jsonRequest(http.MethodPost, "/snapshots/live", `{`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed body status = %d", rec.Code)
	}

	source.liveErr = errors.New("invalid live source url")
	if rec := serveMigration(router, jsonRequest(http.MethodPost, "/snapshots/live", `{"sourceApp":"radarr","url":"bad"}`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid url status = %d: %s", rec.Code, rec.Body)
	}
	source.liveErr = errors.New("dial tcp: connection refused")
	if rec := serveMigration(router, jsonRequest(http.MethodPost, "/snapshots/live", `{"sourceApp":"radarr","url":"http://radarr"}`)); rec.Code != http.StatusInternalServerError {
		t.Fatalf("upstream failure status = %d: %s", rec.Code, rec.Body)
	}
}

func TestMigrationArchiveUpload(t *testing.T) {
	source := &fakeMigrationSource{archiveSnapshot: &migration.Snapshot{ID: 4, SourceApp: migration.SourceRadarr, SourceMode: migration.SourceModeArchive}}
	router := newMigrationTestRouter(source)

	rec := serveMigration(router, multipartArchiveRequest(t, "radarr", "radarr_backup.zip", []byte("zip-bytes")))
	if rec.Code != http.StatusCreated {
		t.Fatalf("archive status = %d: %s", rec.Code, rec.Body)
	}
	if source.archiveApp != migration.SourceRadarr || source.archiveFilename != "radarr_backup.zip" || string(source.archiveBytes) != "zip-bytes" {
		t.Fatalf("archive capture = %q %q %q", source.archiveApp, source.archiveFilename, source.archiveBytes)
	}

	source.archiveErr = fmt.Errorf("capture archive: %w", migration.ErrArchiveZipBomb)
	if rec := serveMigration(router, multipartArchiveRequest(t, "radarr", "bomb.zip", []byte("x"))); rec.Code != http.StatusBadRequest {
		t.Fatalf("zip bomb status = %d: %s", rec.Code, rec.Body)
	}
	source.archiveErr = fmt.Errorf("capture archive: %w", migration.ErrArchiveUnsafePath)
	if rec := serveMigration(router, multipartArchiveRequest(t, "radarr", "evil.zip", []byte("x"))); rec.Code != http.StatusBadRequest {
		t.Fatalf("unsafe path status = %d: %s", rec.Code, rec.Body)
	}
	source.archiveErr = fmt.Errorf("capture archive: %w", migration.ErrArchiveTooLarge)
	if rec := serveMigration(router, multipartArchiveRequest(t, "radarr", "huge.zip", []byte("x"))); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too large status = %d: %s", rec.Code, rec.Body)
	}
	source.archiveErr = &http.MaxBytesError{Limit: 1}
	if rec := serveMigration(router, multipartArchiveRequest(t, "radarr", "huge.zip", []byte("x"))); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("max bytes status = %d: %s", rec.Code, rec.Body)
	}

	if rec := serveMigration(router, multipartArchiveRequest(t, "", "radarr.zip", []byte("x"))); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing source app status = %d", rec.Code)
	}
	if rec := serveMigration(router, multipartArchiveRequest(t, "radarr", "", nil)); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing file status = %d", rec.Code)
	}
	if rec := serveMigration(router, multipartArchiveRequest(t, "bogus", "x.zip", []byte("x"))); rec.Code != http.StatusBadRequest {
		t.Fatalf("unsupported source app status = %d", rec.Code)
	}
}

func TestMigrationArchiveRejectsOverlongSourceApp(t *testing.T) {
	source := &fakeMigrationSource{archiveSnapshot: &migration.Snapshot{ID: 5, SourceApp: migration.SourceRadarr}}
	router := newMigrationTestRouter(source)

	rec := serveMigration(router, multipartArchiveRequest(t, "radarr"+strings.Repeat("x", 100), "radarr.zip", []byte("x")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("overlong source app status = %d: %s", rec.Code, rec.Body)
	}
	if source.archiveApp != "" {
		t.Fatalf("overlong source app reached capture: %q", source.archiveApp)
	}
}

func TestMigrationPreview(t *testing.T) {
	source := &fakeMigrationSource{preview: &migration.Preview{SnapshotIDs: []int64{1, 2}}}
	router := newMigrationTestRouter(source)

	rec := serveMigration(router, jsonRequest(http.MethodPost, "/preview", `{"snapshotIds":[1,2],"rootMappings":[{"oldRoot":"/old","newRoot":"/new"}]}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d: %s", rec.Code, rec.Body)
	}
	if len(source.previewIDs) != 2 || source.previewIDs[1] != 2 || len(source.previewMappings) != 1 || source.previewMappings[0].NewRoot != "/new" {
		t.Fatalf("preview args = %+v %+v", source.previewIDs, source.previewMappings)
	}

	source.previewErr = migration.ErrNotFound
	if rec := serveMigration(router, jsonRequest(http.MethodPost, "/preview", `{"snapshotIds":[9]}`)); rec.Code != http.StatusNotFound {
		t.Fatalf("missing preview status = %d", rec.Code)
	}
}

func TestMigrationApplyStatusAndConflicts(t *testing.T) {
	source := &fakeMigrationSource{applyBatch: &migration.Batch{ID: 11, State: migration.BatchStateApplying}}
	router := newMigrationTestRouter(source)

	rec := serveMigration(router, jsonRequest(http.MethodPost, "/apply", `{"snapshotIds":[1],"includeMovies":true}`))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("apply status = %d: %s", rec.Code, rec.Body)
	}
	if !source.applyCalled || len(source.applySelection.SnapshotIDs) != 1 || !source.applySelection.IncludeMovies {
		t.Fatalf("apply selection = %+v", source.applySelection)
	}

	source.applyCalled = false
	if rec := serveMigration(router, jsonRequest(http.MethodPost, "/apply", `{"snapshotIds":[]}`)); rec.Code != http.StatusBadRequest || source.applyCalled {
		t.Fatalf("empty apply status = %d called=%v", rec.Code, source.applyCalled)
	}

	source.applyErr = errors.New("apply migration: another migration batch is still applying")
	if rec := serveMigration(router, jsonRequest(http.MethodPost, "/apply", `{"snapshotIds":[1]}`)); rec.Code != http.StatusConflict {
		t.Fatalf("apply conflict status = %d: %s", rec.Code, rec.Body)
	}
	source.applyErr = fmt.Errorf("apply migration: one or more snapshots no longer exist: %w", migration.ErrNotFound)
	if rec := serveMigration(router, jsonRequest(http.MethodPost, "/apply", `{"snapshotIds":[1]}`)); rec.Code != http.StatusNotFound {
		t.Fatalf("apply missing snapshot status = %d: %s", rec.Code, rec.Body)
	}
	source.applyErr = errors.New("apply migration: custom format \"bad\": invalid specification")
	if rec := serveMigration(router, jsonRequest(http.MethodPost, "/apply", `{"snapshotIds":[1]}`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("apply validation status = %d: %s", rec.Code, rec.Body)
	}
}

func TestMigrationBatchDetail(t *testing.T) {
	source := &fakeMigrationSource{getBatch: &migration.Batch{
		ID:    21,
		State: migration.BatchStateCompleted,
		Items: []migration.BatchItem{{ID: 1, BatchID: 21, ItemKind: migration.BatchItemKindMovie, ItemKey: "tmdb:1"}},
	}}
	router := newMigrationTestRouter(source)

	rec := serveMigration(router, httptest.NewRequest(http.MethodGet, "/batches/21", nil))
	if rec.Code != http.StatusOK || source.getBatchID != 21 {
		t.Fatalf("batch status = %d id=%d body=%s", rec.Code, source.getBatchID, rec.Body)
	}
	var batch migration.Batch
	if err := json.Unmarshal(rec.Body.Bytes(), &batch); err != nil || len(batch.Items) != 1 || batch.Items[0].ItemKind != migration.BatchItemKindMovie {
		t.Fatalf("batch = %+v, %v", batch, err)
	}

	source.getBatchErr = migration.ErrNotFound
	if rec := serveMigration(router, httptest.NewRequest(http.MethodGet, "/batches/99", nil)); rec.Code != http.StatusNotFound {
		t.Fatalf("missing batch status = %d", rec.Code)
	}
}

func TestMigrationUndo(t *testing.T) {
	source := &fakeMigrationSource{
		getBatch:   &migration.Batch{ID: 31, State: migration.BatchStateCompleted},
		undoReport: &migration.UndoReport{BatchID: 31, TotalRemoved: 2, ByEntity: map[string]migration.UndoEntityCounts{}},
	}
	router := newMigrationTestRouter(source)

	rec := serveMigration(router, httptest.NewRequest(http.MethodPost, "/batches/31/undo", nil))
	if rec.Code != http.StatusOK || !source.undoCalled || source.undoID != 31 {
		t.Fatalf("undo status = %d called=%v id=%d body=%s", rec.Code, source.undoCalled, source.undoID, rec.Body)
	}

	source.undoCalled = false
	rec = serveMigration(router, jsonRequest(http.MethodPost, "/batches/31/undo", `{}`))
	if rec.Code != http.StatusOK || !source.undoCalled {
		t.Fatalf("undo empty object status = %d called=%v", rec.Code, source.undoCalled)
	}

	source.undoCalled = false
	source.getBatch.State = migration.BatchStateApplying
	if rec := serveMigration(router, jsonRequest(http.MethodPost, "/batches/31/undo", `{}`)); rec.Code != http.StatusConflict || source.undoCalled {
		t.Fatalf("undo applying status = %d called=%v", rec.Code, source.undoCalled)
	}
	source.getBatch.State = migration.BatchStateUndone
	if rec := serveMigration(router, jsonRequest(http.MethodPost, "/batches/31/undo", `{}`)); rec.Code != http.StatusConflict || source.undoCalled {
		t.Fatalf("undo undone status = %d called=%v", rec.Code, source.undoCalled)
	}

	source.getBatchErr = migration.ErrNotFound
	if rec := serveMigration(router, jsonRequest(http.MethodPost, "/batches/99/undo", `{}`)); rec.Code != http.StatusNotFound {
		t.Fatalf("undo missing status = %d", rec.Code)
	}

	source.getBatchErr = nil
	source.getBatch.State = migration.BatchStateCompleted
	if rec := serveMigration(router, jsonRequest(http.MethodPost, "/batches/31/undo", `[]`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("undo invalid body status = %d", rec.Code)
	}

	source.undoErr = errors.New("undo batch 31: batch is already undone")
	if rec := serveMigration(router, jsonRequest(http.MethodPost, "/batches/31/undo", `{}`)); rec.Code != http.StatusConflict {
		t.Fatalf("undo race conflict status = %d: %s", rec.Code, rec.Body)
	}
}

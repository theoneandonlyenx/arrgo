package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/migration"
)

// MigrationSource is the read/write migration surface the admin API exposes.
// *migration.Service implements it.
type MigrationSource interface {
	ListSnapshots(context.Context) ([]migration.Snapshot, error)
	CaptureLiveSnapshot(context.Context, migration.LiveSourceRequest) (*migration.Snapshot, error)
	CaptureArchiveSnapshot(context.Context, migration.SourceApp, string, io.Reader, int64) (*migration.Snapshot, error)
	GetSnapshot(context.Context, int64) (*migration.Snapshot, error)
	DeleteSnapshot(context.Context, int64) error
	Preview(context.Context, []int64, []migration.RootPathMapping) (*migration.Preview, error)
	Apply(context.Context, migration.Selection) (*migration.Batch, error)
	ListBatches(context.Context) ([]migration.Batch, error)
	GetBatch(context.Context, int64) (*migration.Batch, error)
	UndoBatch(context.Context, int64) (*migration.UndoReport, error)
}

const (
	migrationArchiveOverhead = 1 << 20
	migrationUploadTimeout   = 30 * time.Minute
	migrationJSONBodyLimit   = 32 << 20
	migrationSmallBodyLimit  = 1 << 20
	migrationSourceAppLimit  = 64
)

// MigrationHandler serves /api/admin/migration.
type MigrationHandler struct {
	source MigrationSource
}

func NewMigrationHandler(source MigrationSource) *MigrationHandler {
	return &MigrationHandler{source: source}
}

func (h *MigrationHandler) RegisterRoutes(r chi.Router) {
	r.Get("/snapshots", h.handleListSnapshots)
	r.Post("/snapshots/live", h.handleCaptureLiveSnapshot)
	r.Post("/snapshots/archive", h.handleCaptureArchiveSnapshot)
	r.Get("/snapshots/{id}", h.handleGetSnapshot)
	r.Delete("/snapshots/{id}", h.handleDeleteSnapshot)
	r.Post("/preview", h.handlePreview)
	r.Post("/apply", h.handleApply)
	r.Get("/batches", h.handleListBatches)
	r.Get("/batches/{id}", h.handleGetBatch)
	r.Post("/batches/{id}/undo", h.handleUndoBatch)
}

func (h *MigrationHandler) handleListSnapshots(w http.ResponseWriter, r *http.Request) {
	snapshots, err := h.source.ListSnapshots(r.Context())
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	if snapshots == nil {
		snapshots = []migration.Snapshot{}
	}
	writeMigrationJSON(w, http.StatusOK, snapshots)
}

func (h *MigrationHandler) handleCaptureLiveSnapshot(w http.ResponseWriter, r *http.Request) {
	extendMigrationDeadlines(w)

	var request migration.LiveSourceRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, migrationSmallBodyLimit)).Decode(&request); err != nil {
		http.Error(w, "invalid live source request", http.StatusBadRequest)
		return
	}
	if !request.SourceApp.Valid() {
		http.Error(w, "unsupported source app", http.StatusBadRequest)
		return
	}
	ctx, cancel := migrationRequestContext(r, migrationUploadTimeout)
	defer cancel()
	snapshot, err := h.source.CaptureLiveSnapshot(ctx, request)
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	writeMigrationJSON(w, http.StatusCreated, snapshot)
}

func (h *MigrationHandler) handleCaptureArchiveSnapshot(w http.ResponseWriter, r *http.Request) {
	extendMigrationDeadlines(w)
	r.Body = http.MaxBytesReader(w, r.Body, migration.MaxArchiveBytes+migrationArchiveOverhead)

	reader, err := r.MultipartReader()
	if err != nil {
		writeArchiveReadError(w, err)
		return
	}
	ctx, cancel := migrationRequestContext(r, migrationUploadTimeout)
	defer cancel()

	sourceApp := ""
	for {
		part, err := reader.NextPart()
		if err != nil {
			if errors.Is(err, io.EOF) {
				http.Error(w, "missing file field", http.StatusBadRequest)
				return
			}
			writeArchiveReadError(w, err)
			return
		}
		switch part.FormName() {
		case "sourceApp":
			data, readErr := io.ReadAll(io.LimitReader(part, migrationSourceAppLimit+1))
			_ = part.Close()
			if readErr != nil {
				http.Error(w, "invalid source app", http.StatusBadRequest)
				return
			}
			if len(data) > migrationSourceAppLimit {
				http.Error(w, "sourceApp is too long", http.StatusBadRequest)
				return
			}
			sourceApp = strings.TrimSpace(string(data))
		case "file":
			if sourceApp == "" {
				_ = part.Close()
				http.Error(w, "sourceApp must be sent before the backup file", http.StatusBadRequest)
				return
			}
			if !migration.SourceApp(sourceApp).Valid() {
				_ = part.Close()
				http.Error(w, "unsupported source app", http.StatusBadRequest)
				return
			}
			filename := part.FileName()
			snapshot, captureErr := h.source.CaptureArchiveSnapshot(ctx, migration.SourceApp(sourceApp), filename, part, 0)
			_ = part.Close()
			if captureErr != nil {
				writeMigrationError(w, captureErr)
				return
			}
			writeMigrationJSON(w, http.StatusCreated, snapshot)
			return
		default:
			_ = part.Close()
		}
	}
}

func (h *MigrationHandler) handleGetSnapshot(w http.ResponseWriter, r *http.Request) {
	id, ok := migrationIDParam(r)
	if !ok {
		http.Error(w, "invalid snapshot ID", http.StatusBadRequest)
		return
	}
	snapshot, err := h.source.GetSnapshot(r.Context(), id)
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	writeMigrationJSON(w, http.StatusOK, snapshot)
}

func (h *MigrationHandler) handleDeleteSnapshot(w http.ResponseWriter, r *http.Request) {
	id, ok := migrationIDParam(r)
	if !ok {
		http.Error(w, "invalid snapshot ID", http.StatusBadRequest)
		return
	}
	if err := h.source.DeleteSnapshot(r.Context(), id); err != nil {
		writeMigrationError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *MigrationHandler) handlePreview(w http.ResponseWriter, r *http.Request) {
	var request struct {
		SnapshotIDs  []int64                     `json:"snapshotIds"`
		RootMappings []migration.RootPathMapping `json:"rootMappings"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, migrationSmallBodyLimit)).Decode(&request); err != nil {
		http.Error(w, "invalid preview request", http.StatusBadRequest)
		return
	}
	preview, err := h.source.Preview(r.Context(), request.SnapshotIDs, request.RootMappings)
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	writeMigrationJSON(w, http.StatusOK, preview)
}

func (h *MigrationHandler) handleApply(w http.ResponseWriter, r *http.Request) {
	var selection migration.Selection
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, migrationJSONBodyLimit)).Decode(&selection); err != nil {
		http.Error(w, "invalid migration selection", http.StatusBadRequest)
		return
	}
	if len(selection.SnapshotIDs) == 0 {
		http.Error(w, "at least one snapshot is required", http.StatusBadRequest)
		return
	}
	batch, err := h.source.Apply(r.Context(), selection)
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	writeMigrationJSON(w, http.StatusAccepted, batch)
}

func (h *MigrationHandler) handleListBatches(w http.ResponseWriter, r *http.Request) {
	batches, err := h.source.ListBatches(r.Context())
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	if batches == nil {
		batches = []migration.Batch{}
	}
	writeMigrationJSON(w, http.StatusOK, batches)
}

func (h *MigrationHandler) handleGetBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := migrationIDParam(r)
	if !ok {
		http.Error(w, "invalid batch ID", http.StatusBadRequest)
		return
	}
	batch, err := h.source.GetBatch(r.Context(), id)
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	writeMigrationJSON(w, http.StatusOK, batch)
}

func (h *MigrationHandler) handleUndoBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := migrationIDParam(r)
	if !ok {
		http.Error(w, "invalid batch ID", http.StatusBadRequest)
		return
	}
	if !decodeOptionalUndoBody(w, r) {
		return
	}
	batch, err := h.source.GetBatch(r.Context(), id)
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	switch batch.State {
	case migration.BatchStateApplying, migration.BatchStateUndone:
		http.Error(w, "batch cannot be undone in state "+string(batch.State), http.StatusConflict)
		return
	}
	report, err := h.source.UndoBatch(r.Context(), id)
	if err != nil {
		writeMigrationError(w, err)
		return
	}
	writeMigrationJSON(w, http.StatusOK, report)
}

// decodeOptionalUndoBody accepts an empty body or a JSON object, as the UI sends {}.
func decodeOptionalUndoBody(w http.ResponseWriter, r *http.Request) bool {
	if r.Body == nil {
		return true
	}
	var body map[string]any
	err := json.NewDecoder(io.LimitReader(r.Body, migrationSmallBodyLimit)).Decode(&body)
	if err == nil || errors.Is(err, io.EOF) {
		return true
	}
	http.Error(w, "invalid undo request", http.StatusBadRequest)
	return false
}

func migrationIDParam(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	return id, err == nil && id > 0
}

// extendMigrationDeadlines lets a 512 MiB archive upload outlive the HTTP
// server's 15s read/write timeouts. Unsupported writers ignore the error.
func extendMigrationDeadlines(w http.ResponseWriter) {
	controller := http.NewResponseController(w)
	deadline := time.Now().Add(migrationUploadTimeout)
	_ = controller.SetReadDeadline(deadline)
	_ = controller.SetWriteDeadline(deadline)
}

// migrationRequestContext replaces the 60s chi middleware deadline with one
// long enough for a large upload and its read-only extraction.
func migrationRequestContext(r *http.Request, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), timeout)
}

func writeArchiveReadError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "backup file is too large", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, "expected a multipart upload with sourceApp and file fields", http.StatusBadRequest)
}

func writeMigrationJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeMigrationError(w http.ResponseWriter, err error) {
	http.Error(w, err.Error(), migrationErrorStatus(err))
}

func migrationErrorStatus(err error) int {
	var tooLarge *http.MaxBytesError
	switch {
	case errors.Is(err, migration.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, migration.ErrArchiveTooLarge), errors.As(err, &tooLarge):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, migration.ErrArchiveTooManyEntries),
		errors.Is(err, migration.ErrArchiveZipBomb),
		errors.Is(err, migration.ErrArchiveUnsafePath),
		errors.Is(err, migration.ErrArchiveUnsupportedEntry),
		errors.Is(err, migration.ErrInvalidSQLite):
		return http.StatusBadRequest
	}

	message := strings.ToLower(err.Error())
	if strings.Contains(message, "still applying") || strings.Contains(message, "already undone") {
		return http.StatusConflict
	}
	for _, needle := range []string{
		"invalid", "required", "must be", "unsupported", "no matching snapshots",
		"unknown quality", "has no qualities", "naming config", "remote path mappings",
		"import list", "subtitle profile", "custom format",
	} {
		if strings.Contains(message, needle) {
			return http.StatusBadRequest
		}
	}
	return http.StatusInternalServerError
}

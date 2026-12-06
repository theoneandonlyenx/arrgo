package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"

	"github.com/theoneandonlyenx/arrgo/internal/backup"

	"github.com/go-chi/chi/v5"
)

type BackupSource interface {
	Dir() string
	List() ([]backup.Backup, error)
	Create(context.Context, backup.Kind) (backup.Backup, error)
	Open(name string) (*os.File, error)
	Delete(name string) error
	Settings() (backup.Settings, error)
	SetSettings(backup.Settings) error
	StageRestore(context.Context, io.Reader) error
}

// SetBackups enables the backup routes. restart is called after a restore is
// staged and its response flushed; it must not block (the staged file is
// applied on the next start).
func (h *Handler) SetBackups(source BackupSource, restart func()) {
	if source == nil {
		h.layout.backups = nil
		return
	}
	h.layout.backups = restartingBackups{source, restart}
}

type restartingBackups struct {
	BackupSource
	restart func()
}

func (h *Handler) registerBackupRoutes(r chi.Router) {
	r.Route("/backups", func(r chi.Router) {
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if h.layout.backups == nil {
					http.Error(w, "backups are not configured", http.StatusServiceUnavailable)
					return
				}
				next.ServeHTTP(w, r)
			})
		})
		r.Get("/", h.handleListBackups)
		r.Post("/", h.handleCreateBackup)
		r.Put("/settings", h.handleUpdateBackupSettings)
		r.Post("/restore", h.handleRestoreBackup)
		r.Get("/{name}/download", h.handleDownloadBackup)
		r.Delete("/{name}", h.handleDeleteBackup)
	})
}

func writeBackupError(w http.ResponseWriter, err error) {
	var invalid *backup.ValidationError
	switch {
	case errors.As(err, &invalid), errors.Is(err, backup.ErrInvalidName):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, backup.ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (h *Handler) handleListBackups(w http.ResponseWriter, _ *http.Request) {
	src := h.layout.backups
	list, err := src.List()
	if err != nil {
		writeBackupError(w, err)
		return
	}
	set, err := src.Settings()
	if err != nil {
		writeBackupError(w, err)
		return
	}
	renderJSON(w, map[string]any{"backups": list, "settings": set, "directory": src.Dir()})
}

func (h *Handler) handleCreateBackup(w http.ResponseWriter, r *http.Request) {
	b, err := h.layout.backups.Create(r.Context(), backup.KindManual)
	if err != nil {
		writeBackupError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(b)
}

func (h *Handler) handleUpdateBackupSettings(w http.ResponseWriter, r *http.Request) {
	var in backup.Settings
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid backup settings", http.StatusBadRequest)
		return
	}
	if err := h.layout.backups.SetSettings(in); err != nil {
		writeBackupError(w, err)
		return
	}
	renderJSON(w, in)
}

func (h *Handler) handleDownloadBackup(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	f, err := h.layout.backups.Open(name)
	if err != nil {
		writeBackupError(w, err)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		writeBackupError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-sqlite3")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	http.ServeContent(w, r, name, info.ModTime(), f)
}

func (h *Handler) handleDeleteBackup(w http.ResponseWriter, r *http.Request) {
	if err := h.layout.backups.Delete(chi.URLParam(r, "name")); err != nil {
		writeBackupError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleRestoreBackup(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, backup.MaxRestoreBytes+1<<20)
	reader, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "expected a multipart upload with a file field", http.StatusBadRequest)
		return
	}
	for {
		part, err := reader.NextPart()
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				http.Error(w, "backup file is too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "missing file field", http.StatusBadRequest)
			return
		}
		if part.FormName() != "file" {
			part.Close()
			continue
		}
		err = h.layout.backups.StageRestore(r.Context(), part)
		part.Close()
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				http.Error(w, "backup file is too large", http.StatusRequestEntityTooLarge)
				return
			}
			writeBackupError(w, err)
			return
		}
		break
	}
	var restart func()
	if rb, ok := h.layout.backups.(restartingBackups); ok {
		restart = rb.restart
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(map[string]bool{"restarting": restart != nil})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	if restart != nil {
		restart()
	}
}

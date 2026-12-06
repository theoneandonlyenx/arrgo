package admin

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

const maxFormatImportBytes = 4 << 20

func (h *Handler) writeFormatError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, quality.ErrFormatNotFound):
		http.Error(w, "Custom format not found", http.StatusNotFound)
	case errors.Is(err, quality.ErrFormatNameTaken):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, quality.ErrFormatInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		slog.Error("custom format request failed", "error", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

func (h *Handler) handleListCustomFormats(w http.ResponseWriter, r *http.Request) {
	formats, err := h.qualityService.ListFormats()
	if err != nil {
		http.Error(w, "Failed to list custom formats", http.StatusInternalServerError)
		return
	}
	renderJSON(w, formats)
}

func (h *Handler) handleGetCustomFormat(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid ID", http.StatusBadRequest)
		return
	}
	f, err := h.qualityService.GetFormat(id)
	if err != nil {
		http.Error(w, "Failed to get custom format", http.StatusInternalServerError)
		return
	}
	if f == nil {
		http.Error(w, "Custom format not found", http.StatusNotFound)
		return
	}
	renderJSON(w, f)
}

func decodeCustomFormat(r *http.Request) (indexer.CustomFormat, error) {
	var f indexer.CustomFormat
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxFormatImportBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&f); err != nil {
		return f, err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return f, io.ErrUnexpectedEOF
	}
	return f, nil
}

func (h *Handler) handleCreateCustomFormat(w http.ResponseWriter, r *http.Request) {
	f, err := decodeCustomFormat(r)
	if err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	f.ID = 0
	if err := h.qualityService.CreateFormat(&f); err != nil {
		h.writeFormatError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	renderJSON(w, f)
}

func (h *Handler) handleUpdateCustomFormat(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid ID", http.StatusBadRequest)
		return
	}
	f, err := decodeCustomFormat(r)
	if err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	f.ID = id
	if err := h.qualityService.UpdateFormat(&f); err != nil {
		h.writeFormatError(w, err)
		return
	}
	renderJSON(w, f)
}

func (h *Handler) handleDeleteCustomFormat(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid ID", http.StatusBadRequest)
		return
	}
	if err := h.qualityService.DeleteFormat(id); err != nil {
		h.writeFormatError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func formatApp(r *http.Request) (quality.ArrApp, bool) {
	switch app := quality.ArrApp(r.URL.Query().Get("app")); app {
	case "":
		return quality.AppRadarr, true
	case quality.AppRadarr, quality.AppSonarr:
		return app, true
	}
	return "", false
}

// handleImportCustomFormats accepts one TRaSH-style format or an array of them.
func (h *Handler) handleImportCustomFormats(w http.ResponseWriter, r *http.Request) {
	app, ok := formatApp(r)
	if !ok {
		http.Error(w, "app must be radarr or sonarr", http.StatusBadRequest)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxFormatImportBytes))
	if err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	formats, err := h.qualityService.ImportFormats(app, data)
	if err != nil {
		h.writeFormatError(w, err)
		return
	}
	renderJSON(w, formats)
}

func (h *Handler) handleExportCustomFormat(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "Invalid ID", http.StatusBadRequest)
		return
	}
	app, ok := formatApp(r)
	if !ok {
		http.Error(w, "app must be radarr or sonarr", http.StatusBadRequest)
		return
	}
	f, err := h.qualityService.GetFormat(id)
	if err != nil {
		http.Error(w, "Failed to get custom format", http.StatusInternalServerError)
		return
	}
	if f == nil {
		http.Error(w, "Custom format not found", http.StatusNotFound)
		return
	}
	data, err := quality.ToTrashJSON(app, *f)
	if err != nil {
		http.Error(w, "Failed to export custom format", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", "attachment; filename="+strconv.Quote("format-"+strconv.Itoa(f.ID)+".json"))
	_, _ = w.Write(data)
}

func (h *Handler) handleListQualitySizes(w http.ResponseWriter, r *http.Request) {
	defs, err := h.qualityService.ListQualityDefinitions()
	if err != nil {
		http.Error(w, "Failed to list quality definitions", http.StatusInternalServerError)
		return
	}
	renderJSON(w, defs)
}

func (h *Handler) handleUpdateQualitySizes(w http.ResponseWriter, r *http.Request) {
	var defs []quality.QualityDefinition
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxFormatImportBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&defs); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if err := h.qualityService.UpdateQualityDefinitions(defs); err != nil {
		if errors.Is(err, quality.ErrDefinitionInvalid) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		slog.Error("update quality definitions", "error", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	h.handleListQualitySizes(w, r)
}

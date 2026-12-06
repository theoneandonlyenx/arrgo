// Package arrcompat serves the /api/v3 endpoints that Radarr and Sonarr share and that tools such as
// Recyclarr use to sync custom formats, profile scores and quality sizes. Only enum numbers differ
// between the apps, and quality.ToArrFormat/FromArrFormat translate those.
package arrcompat

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/theoneandonlyenx/arrgo/internal/quality"

	"github.com/go-chi/chi/v5"
)

const maxBody = 1 << 20

type handler struct {
	app quality.ArrApp
	svc *quality.Service
}

// Register mounts the shared routes on r, which must already sit behind the API-key middleware.
func Register(r chi.Router, app quality.ArrApp, svc *quality.Service) {
	if svc == nil {
		return
	}
	h := &handler{app: app, svc: svc}

	r.Get("/customformat", h.listFormats)
	r.Post("/customformat", h.createFormat)
	r.Get("/customformat/schema", h.formatSchema)
	r.Get("/customformat/{id}", h.getFormat)
	r.Put("/customformat/{id}", h.updateFormat)
	r.Delete("/customformat/{id}", h.deleteFormat)

	r.Get("/qualityprofile/schema", h.profileSchema)
	r.Post("/qualityprofile", h.createProfile)
	r.Put("/qualityprofile/{id}", h.updateProfile)
	if app == quality.AppRadarr {
		// Sonarr's handler already serves this path in its own (flat) shape.
		r.Get("/qualityprofile/{id}", h.getProfile)
	}

	r.Get("/qualitydefinition", h.listDefinitions)
	r.Put("/qualitydefinition", h.updateDefinition)
	r.Put("/qualitydefinition/update", h.updateDefinitions)
	r.Get("/qualitydefinition/{id}", h.getDefinition)
	r.Put("/qualitydefinition/{id}", h.updateDefinition)

}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// badRequest answers in Radarr's validation-failure shape, which Recyclarr logs verbatim.
func badRequest(w http.ResponseWriter, err error) {
	writeJSON(w, http.StatusBadRequest, []map[string]string{{"propertyName": "", "errorMessage": err.Error(), "severity": "error"}})
}

func serverError(w http.ResponseWriter, err error) {
	http.Error(w, "internal error: "+err.Error(), http.StatusInternalServerError)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(v); err != nil {
		badRequest(w, errors.New("invalid JSON body: "+err.Error()))
		return false
	}
	return true
}

func pathID(w http.ResponseWriter, r *http.Request) (int, bool) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil || id <= 0 {
		badRequest(w, errors.New("invalid id"))
		return 0, false
	}
	return id, true
}

func (h *handler) listFormats(w http.ResponseWriter, r *http.Request) {
	formats, err := h.svc.ListFormats()
	if err != nil {
		serverError(w, err)
		return
	}
	out := make([]quality.ArrFormat, len(formats))
	for i, f := range formats {
		out[i] = quality.ToArrFormat(h.app, f)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) formatSchema(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, quality.ArrFormatSchema(h.app))
}

func (h *handler) getFormat(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	f, err := h.svc.GetFormat(id)
	if err != nil {
		serverError(w, err)
		return
	}
	if f == nil {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, quality.ToArrFormat(h.app, *f))
}

func (h *handler) createFormat(w http.ResponseWriter, r *http.Request) {
	var in quality.ArrFormat
	if !decode(w, r, &in) {
		return
	}
	f, err := quality.FromArrFormat(h.app, in)
	if err != nil {
		badRequest(w, err)
		return
	}
	f.ID = 0
	if err := h.svc.CreateFormat(&f); err != nil {
		badRequest(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, quality.ToArrFormat(h.app, f))
}

func (h *handler) updateFormat(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in quality.ArrFormat
	if !decode(w, r, &in) {
		return
	}
	f, err := quality.FromArrFormat(h.app, in)
	if err != nil {
		badRequest(w, err)
		return
	}
	f.ID = id
	if err := h.svc.UpdateFormat(&f); err != nil {
		if errors.Is(err, quality.ErrFormatNotFound) {
			http.NotFound(w, r)
			return
		}
		badRequest(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, quality.ToArrFormat(h.app, f))
}

func (h *handler) deleteFormat(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteFormat(id); err != nil {
		if errors.Is(err, quality.ErrFormatNotFound) {
			http.NotFound(w, r)
			return
		}
		serverError(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

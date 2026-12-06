package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/libraryimport"
)

// matchBatch bounds one match request so it stays well inside HTTP timeouts;
// the UI repeats the call until nothing is left.
const matchBatch = 10

// LibraryImportSource adopts an existing library: scan, match, review, import.
type LibraryImportSource interface {
	Overview() (*libraryimport.Overview, error)
	Scan(context.Context) (*libraryimport.Overview, error)
	MatchNext(context.Context, int) (libraryimport.MatchProgress, error)
	UpdateItem(context.Context, int64, libraryimport.ItemUpdate) (*libraryimport.Item, error)
	Queue(context.Context, libraryimport.QueueRequest) (*libraryimport.QueueResult, error)
}

// RegisterLibraryImportRoutes mounts /library-import. source is read per request
// because the service is wired after the routes are built.
func RegisterLibraryImportRoutes(r chi.Router, source func() LibraryImportSource) {
	with := func(handle func(LibraryImportSource, http.ResponseWriter, *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, req *http.Request) {
			src := source()
			if src == nil {
				http.Error(w, "library import is not configured", http.StatusServiceUnavailable)
				return
			}
			handle(src, w, req)
		}
	}
	r.Route("/library-import", func(r chi.Router) {
		r.Get("/", with(func(src LibraryImportSource, w http.ResponseWriter, _ *http.Request) {
			overview, err := src.Overview()
			respondLibraryImport(w, overview, err)
		}))
		r.Post("/scan", with(func(src LibraryImportSource, w http.ResponseWriter, req *http.Request) {
			overview, err := src.Scan(req.Context())
			respondLibraryImport(w, overview, err)
		}))
		r.Post("/match", with(func(src LibraryImportSource, w http.ResponseWriter, req *http.Request) {
			progress, err := src.MatchNext(req.Context(), matchBatch)
			respondLibraryImport(w, progress, err)
		}))
		r.Patch("/items/{id}", with(func(src LibraryImportSource, w http.ResponseWriter, req *http.Request) {
			id, err := strconv.ParseInt(chi.URLParam(req, "id"), 10, 64)
			if err != nil || id <= 0 {
				http.Error(w, "invalid item ID", http.StatusBadRequest)
				return
			}
			var update libraryimport.ItemUpdate
			if err := json.NewDecoder(req.Body).Decode(&update); err != nil {
				http.Error(w, "invalid item update", http.StatusBadRequest)
				return
			}
			if (update.TmdbID == nil) == (update.Skip == nil) || (update.TmdbID != nil && *update.TmdbID <= 0) {
				http.Error(w, "set either a positive tmdbId or skip", http.StatusBadRequest)
				return
			}
			item, err := src.UpdateItem(req.Context(), id, update)
			respondLibraryImport(w, item, err)
		}))
		r.Post("/import", with(func(src LibraryImportSource, w http.ResponseWriter, req *http.Request) {
			var request libraryimport.QueueRequest
			if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
				http.Error(w, "invalid import request", http.StatusBadRequest)
				return
			}
			result, err := src.Queue(req.Context(), request)
			respondLibraryImport(w, result, err)
		}))
	})
}

func respondLibraryImport(w http.ResponseWriter, body any, err error) {
	switch {
	case err == nil:
		renderJSON(w, body)
	case errors.Is(err, libraryimport.ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, libraryimport.ErrItemBusy):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, libraryimport.ErrInvalidRequest), errors.Is(err, libraryimport.ErrNothingToImport):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, libraryimport.ErrTMDbUnavailable):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

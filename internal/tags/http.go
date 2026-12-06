package tags

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
)

// API serves /tag for both compatibility APIs, which differ only in the title list /tag/detail
// returns (movieIds for Radarr, seriesIds for Sonarr). A nil Store reads as no tags and refuses writes.
type API struct {
	Store  *Store
	Series bool
}

func (a API) List(w http.ResponseWriter, r *http.Request) {
	if a.Store == nil {
		writeJSON(w, http.StatusOK, []Tag{})
		return
	}
	list, err := a.Store.List()
	if err != nil {
		http.Error(w, "failed to list tags", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (a API) Create(w http.ResponseWriter, r *http.Request) {
	label, ok := a.readLabel(w, r)
	if !ok {
		return
	}
	tag, err := a.Store.Create(label)
	if !a.fail(w, err) {
		writeJSON(w, http.StatusCreated, tag)
	}
}

func (a API) Get(w http.ResponseWriter, r *http.Request) {
	id, ok := tagID(w, r)
	if !ok {
		return
	}
	if a.Store == nil {
		http.NotFound(w, r)
		return
	}
	tag, err := a.Store.Get(id)
	if !a.fail(w, err) {
		writeJSON(w, http.StatusOK, tag)
	}
}

func (a API) Update(w http.ResponseWriter, r *http.Request) {
	label, ok := a.readLabel(w, r)
	if !ok {
		return
	}
	id, ok := tagID(w, r)
	if !ok {
		return
	}
	tag, err := a.Store.Rename(id, label)
	if !a.fail(w, err) {
		writeJSON(w, http.StatusOK, tag)
	}
}

func (a API) Delete(w http.ResponseWriter, r *http.Request) {
	id, ok := tagID(w, r)
	if !ok {
		return
	}
	if a.Store == nil {
		http.Error(w, "tags unavailable", http.StatusServiceUnavailable)
		return
	}
	if !a.fail(w, a.Store.Delete(id)) {
		writeJSON(w, http.StatusOK, struct{}{})
	}
}

func (a API) Details(w http.ResponseWriter, r *http.Request) {
	if a.Store == nil {
		writeJSON(w, http.StatusOK, []map[string]any{})
		return
	}
	details, err := a.Store.Details()
	if err != nil {
		http.Error(w, "failed to list tags", http.StatusInternalServerError)
		return
	}
	out := make([]map[string]any, len(details))
	for i, d := range details {
		out[i] = a.detailJSON(d)
	}
	writeJSON(w, http.StatusOK, out)
}

func (a API) Detail(w http.ResponseWriter, r *http.Request) {
	id, ok := tagID(w, r)
	if !ok {
		return
	}
	if a.Store == nil {
		http.NotFound(w, r)
		return
	}
	details, err := a.Store.Details()
	if err != nil {
		http.Error(w, "failed to list tags", http.StatusInternalServerError)
		return
	}
	for _, d := range details {
		if d.ID == id {
			writeJSON(w, http.StatusOK, a.detailJSON(d))
			return
		}
	}
	http.NotFound(w, r)
}

// detailJSON lists the link arrays ArrGo has no equivalent for as empty, which clients decode.
func (a API) detailJSON(d Detail) map[string]any {
	out := map[string]any{
		"id": d.ID, "label": d.Label,
		"delayProfileIds": []int{}, "importListIds": []int{}, "notificationIds": []int{},
		"restrictionIds": []int{}, "indexerIds": []int{}, "downloadClientIds": []int{}, "autoTagIds": []int{},
	}
	if a.Series {
		out["seriesIds"] = d.SeriesIDs
	} else {
		out["movieIds"] = d.MovieIDs
	}
	return out
}

func (a API) readLabel(w http.ResponseWriter, r *http.Request) (string, bool) {
	if a.Store == nil {
		http.Error(w, "tags unavailable", http.StatusServiceUnavailable)
		return "", false
	}
	var body struct {
		Label string `json:"label"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid tag body", http.StatusBadRequest)
		return "", false
	}
	return body.Label, true
}

// fail writes the error response for err and reports whether there was one.
func (a API) fail(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrInvalidLabel):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, "tag operation failed", http.StatusInternalServerError)
	}
	return true
}

func tagID(w http.ResponseWriter, r *http.Request) (int, bool) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid tag ID", http.StatusBadRequest)
		return 0, false
	}
	return id, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

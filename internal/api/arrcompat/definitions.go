package arrcompat

import (
	"net/http"

	"github.com/theoneandonlyenx/arrgo/internal/quality"

	"github.com/go-chi/chi/v5"
)

// Definition is Radarr's quality definition. Its id is the ArrGo quality id. Sizes are MB per minute;
// a null max or preferred means no limit, which ArrGo stores as 0.
type Definition struct {
	ID            int        `json:"id"`
	Quality       QualityRef `json:"quality"`
	Title         string     `json:"title"`
	Weight        int        `json:"weight"`
	MinSize       float64    `json:"minSize"`
	MaxSize       *float64   `json:"maxSize"`
	PreferredSize *float64   `json:"preferredSize"`
}

func nullIfZero(v float64) *float64 {
	if v == 0 {
		return nil
	}
	return &v
}

func toDefinition(d quality.QualityDefinition) Definition {
	return Definition{ID: d.Quality.ID, Quality: QualityRef{ID: d.Quality.ID, Name: d.Quality.Name}, Title: d.Quality.Name,
		Weight: d.Quality.Rank + 1, MinSize: d.MinSize, MaxSize: nullIfZero(d.MaxSize), PreferredSize: nullIfZero(d.PreferredSize)}
}

func (h *handler) definitions(w http.ResponseWriter) ([]quality.QualityDefinition, bool) {
	defs, err := h.svc.ListQualityDefinitions()
	if err != nil {
		serverError(w, err)
		return nil, false
	}
	return defs, true
}

func (h *handler) writeDefinitions(w http.ResponseWriter, status int) {
	defs, ok := h.definitions(w)
	if !ok {
		return
	}
	out := make([]Definition, len(defs))
	for i, d := range defs {
		out[i] = toDefinition(d)
	}
	writeJSON(w, status, out)
}

func (h *handler) listDefinitions(w http.ResponseWriter, r *http.Request) {
	h.writeDefinitions(w, http.StatusOK)
}

func (h *handler) getDefinition(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	defs, ok := h.definitions(w)
	if !ok {
		return
	}
	for _, d := range defs {
		if d.Quality.ID == id {
			writeJSON(w, http.StatusOK, toDefinition(d))
			return
		}
	}
	http.NotFound(w, r)
}

// target finds the quality a sent definition is for: by its quality (name first, as for profiles), else
// by its id.
func target(d Definition) (quality.Quality, bool) {
	if q, ok := resolveQuality(&d.Quality); ok {
		return q, true
	}
	return quality.GetQualityByID(d.ID)
}

// merge applies the sent definitions over the stored ones and saves the full list; unknown ones are ignored.
func (h *handler) merge(w http.ResponseWriter, in []Definition) bool {
	defs, ok := h.definitions(w)
	if !ok {
		return false
	}
	for _, d := range in {
		q, found := target(d)
		if !found {
			continue
		}
		for i := range defs {
			if defs[i].Quality.ID != q.ID {
				continue
			}
			defs[i].MinSize = d.MinSize
			defs[i].MaxSize = 0
			if d.MaxSize != nil {
				defs[i].MaxSize = *d.MaxSize
			}
			defs[i].PreferredSize = d.MinSize // the service requires preferred >= min, so "no preference" is the minimum
			if d.PreferredSize != nil {
				defs[i].PreferredSize = *d.PreferredSize
			}
		}
	}
	if err := h.svc.UpdateQualityDefinitions(defs); err != nil {
		badRequest(w, err)
		return false
	}
	return true
}

func (h *handler) updateDefinitions(w http.ResponseWriter, r *http.Request) {
	var in []Definition
	if !decode(w, r, &in) {
		return
	}
	if h.merge(w, in) {
		h.writeDefinitions(w, http.StatusAccepted)
	}
}

// updateDefinition serves PUT /qualitydefinition/{id} and, as Radarr allows, PUT /qualitydefinition with
// the id in the body.
func (h *handler) updateDefinition(w http.ResponseWriter, r *http.Request) {
	var in Definition
	if !decode(w, r, &in) {
		return
	}
	if chi.URLParam(r, "id") != "" {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		in.ID, in.Quality = id, QualityRef{ID: id}
	}
	q, found := target(in)
	if !found {
		http.NotFound(w, r)
		return
	}
	in.ID, in.Quality = q.ID, QualityRef{ID: q.ID}
	if !h.merge(w, []Definition{in}) {
		return
	}
	defs, ok := h.definitions(w)
	if !ok {
		return
	}
	for _, d := range defs {
		if d.Quality.ID == q.ID {
			writeJSON(w, http.StatusAccepted, toDefinition(d))
			return
		}
	}
	http.NotFound(w, r)
}

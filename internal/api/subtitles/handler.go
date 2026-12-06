package subtitlesapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strconv"

	"github.com/theoneandonlyenx/arrgo/internal/subtitles"

	"github.com/go-chi/chi/v5"
)

type Handler struct{ service *subtitles.Service }

func New(service *subtitles.Service) *Handler { return &Handler{service: service} }

func (h *Handler) RegisterRoutes(r chi.Router) {
	r.Get("/status", h.status)
	r.Get("/profiles", h.listProfiles)
	r.Post("/profiles", h.createProfile)
	r.Get("/profiles/{id}", h.getProfile)
	r.Put("/profiles/{id}", h.updateProfile)
	r.Delete("/profiles/{id}", h.deleteProfile)
	r.Put("/profiles/{id}/default", h.setDefaultProfile)
	r.Get("/media/{id}", h.wanted)
	r.Post("/media/{id}/evaluate", h.evaluate)
	r.Get("/media/{id}/candidates", h.candidates)
	r.Post("/media/{id}/search", h.search)
	r.Post("/media/{id}/candidates/{candidateID}/download", h.download)
	r.Post("/media/{id}/candidates/{candidateID}/override", h.downloadOverride)
	r.Get("/providers", h.listProviders)
	r.Put("/providers", h.saveProvider)
	r.Post("/providers/{id}/test", h.testProvider)
	r.Get("/assignments", h.assignments)
	r.Get("/assignments/{kind}/{id}", h.assignment)
	r.Put("/assignments", h.assignProfile)
	r.Patch("/assignments/{kind}/{id}", h.monitorAssignment)
	r.Get("/owners/{kind}/{id}/media", h.ownerMedia)
	r.Delete("/files/{id}", h.removeFile)
	r.Put("/media/{id}/embedded", h.setEmbeddedTracks)
	r.Get("/events", h.events)
}
func (h *Handler) status(w http.ResponseWriter, r *http.Request) {
	diagnostics, err := h.service.Diagnostics()
	h.write(w, diagnostics, err)
}
func (h *Handler) listProfiles(w http.ResponseWriter, r *http.Request) {
	profiles, err := h.service.ListProfiles()
	h.write(w, profiles, err)
}
func (h *Handler) createProfile(w http.ResponseWriter, r *http.Request) {
	var p subtitles.SubtitleProfile
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		http.Error(w, "invalid profile", http.StatusBadRequest)
		return
	}
	if err := h.service.CreateProfile(&p); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.write(w, p, nil)
}
func (h *Handler) getProfile(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid profile", 400)
		return
	}
	p, err := h.service.GetProfile(id)
	h.write(w, p, err)
}
func (h *Handler) updateProfile(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid profile", 400)
		return
	}
	var p subtitles.SubtitleProfile
	if err = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		http.Error(w, "invalid profile", 400)
		return
	}
	p.ID = id
	if err = h.service.UpdateProfile(&p); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	h.write(w, p, nil)
}
func (h *Handler) deleteProfile(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid profile", 400)
		return
	}
	if raw := r.URL.Query().Get("reassignTo"); raw != "" {
		reassignTo, parseErr := strconv.Atoi(raw)
		if parseErr != nil {
			http.Error(w, "invalid replacement profile", http.StatusBadRequest)
			return
		}
		err = h.service.DeleteProfile(id, reassignTo)
	} else {
		err = h.service.DeleteProfile(id)
	}
	if err != nil {
		message, status := errorResponse(err)
		http.Error(w, message, status)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (h *Handler) setDefaultProfile(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid profile", 400)
		return
	}
	if err = h.service.SetDefaultProfile(id); err != nil {
		message, status := errorResponse(err)
		http.Error(w, message, status)
		return
	}
	profiles, err := h.service.ListProfiles()
	h.write(w, profiles, err)
}
func (h *Handler) wanted(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid media", 400)
		return
	}
	wanted, err := h.service.Wanted(id)
	h.write(w, wanted, err)
}
func (h *Handler) evaluate(w http.ResponseWriter, r *http.Request) {
	mediaID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid media", 400)
		return
	}
	var req struct {
		ProfileID int `json:"profileId"`
	}
	if err = decodeOptional(w, r, &req); err != nil {
		http.Error(w, "invalid evaluation", 400)
		return
	}
	evaluation, err := h.service.EvaluateMedia(mediaID, req.ProfileID)
	h.write(w, evaluation, err)
}
func (h *Handler) candidates(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid media", 400)
		return
	}
	candidates, err := h.service.Candidates(id)
	h.write(w, candidates, err)
}
func (h *Handler) search(w http.ResponseWriter, r *http.Request) {
	mediaID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid media", 400)
		return
	}
	var req struct {
		ProviderID int64 `json:"providerId"`
		ProfileID  int   `json:"profileId"`
	}
	if err = decodeOptional(w, r, &req); err != nil {
		http.Error(w, "invalid search", 400)
		return
	}
	results, err := h.service.Search(r.Context(), mediaID, req.ProviderID, req.ProfileID)
	if err != nil {
		h.write(w, nil, err)
		return
	}
	candidates := make([]subtitles.Candidate, 0, len(results))
	for _, result := range results {
		candidate := result.Candidate
		candidate.Score = result.Score
		candidate.Confidence = result.Confidence
		candidate.Rejected = result.Rejected
		candidate.RejectionReasons = result.Reasons
		if evidence, marshalErr := json.Marshal(result.Reasons); marshalErr == nil {
			candidate.Evidence = string(evidence)
		}
		candidates = append(candidates, candidate)
	}
	h.write(w, candidates, nil)
}
func (h *Handler) download(w http.ResponseWriter, r *http.Request) {
	mediaID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid media", 400)
		return
	}
	candidateID, err := strconv.ParseInt(chi.URLParam(r, "candidateID"), 10, 64)
	if err != nil {
		http.Error(w, "invalid candidate", 400)
		return
	}
	path, err := h.service.Download(r.Context(), mediaID, candidateID)
	h.write(w, map[string]string{"path": path}, err)
}
func (h *Handler) downloadOverride(w http.ResponseWriter, r *http.Request) {
	mediaID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid media", 400)
		return
	}
	candidateID, err := strconv.ParseInt(chi.URLParam(r, "candidateID"), 10, 64)
	if err != nil {
		http.Error(w, "invalid candidate", 400)
		return
	}
	var input struct {
		Actor string `json:"actor"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&input)
	path, err := h.service.DownloadWithOverride(r.Context(), mediaID, candidateID, true, input.Actor)
	h.write(w, map[string]string{"path": path}, err)
}
func (h *Handler) listProviders(w http.ResponseWriter, r *http.Request) {
	providers, err := h.service.Providers()
	h.write(w, providers, err)
}
func (h *Handler) saveProvider(w http.ResponseWriter, r *http.Request) {
	var p subtitles.ProviderConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil {
		http.Error(w, "invalid provider", 400)
		return
	}
	if err := h.service.SaveProvider(&p); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	p.APIKey, p.Username, p.Password = "", "", ""
	h.write(w, p, nil)
}
func (h *Handler) testProvider(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid provider", 400)
		return
	}
	health, err := h.service.TestProvider(r.Context(), id)
	h.write(w, health, err)
}

func (h *Handler) assignments(w http.ResponseWriter, r *http.Request) {
	assignments, err := h.service.Assignments(r.URL.Query().Get("ownerKind"), 0)
	h.write(w, assignments, err)
}
func (h *Handler) assignment(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid owner", 400)
		return
	}
	a, err := h.service.Assignment(chi.URLParam(r, "kind"), id)
	h.write(w, a, err)
}

func (h *Handler) assignProfile(w http.ResponseWriter, r *http.Request) {
	var assignment subtitles.ProfileAssignment
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&assignment); err != nil {
		http.Error(w, "invalid assignment", http.StatusBadRequest)
		return
	}
	if err := h.service.AssignProfile(&assignment); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.write(w, assignment, nil)
}
func (h *Handler) monitorAssignment(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid owner", http.StatusBadRequest)
		return
	}
	var input struct {
		Monitored bool `json:"monitored"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&input); err != nil {
		http.Error(w, "invalid monitor state", http.StatusBadRequest)
		return
	}
	h.write(w, nil, h.service.SetAssignmentMonitored(chi.URLParam(r, "kind"), id, input.Monitored))
}
func (h *Handler) ownerMedia(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid owner", 400)
		return
	}
	media, err := h.service.OwnerMedia(chi.URLParam(r, "kind"), id)
	h.write(w, media, err)
}
func (h *Handler) removeFile(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid subtitle file", 400)
		return
	}
	if err = h.service.QueueRemoval(id, "operator"); err != nil {
		http.Error(w, "the subtitle file could not be removed; check that this server can write to the media folder", 500)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (h *Handler) setEmbeddedTracks(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid media", 400)
		return
	}
	var tracks []subtitles.EmbeddedTrack
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&tracks); err != nil {
		http.Error(w, "invalid embedded tracks", 400)
		return
	}
	if err := h.service.SetEmbeddedTracks(id, tracks); err != nil {
		http.Error(w, "the subtitle tracks already inside this media file could not be saved", 500)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (h *Handler) events(w http.ResponseWriter, r *http.Request) {
	mediaID, err := strconv.ParseInt(r.URL.Query().Get("mediaId"), 10, 64)
	if err != nil {
		http.Error(w, "invalid media", 400)
		return
	}
	events, err := h.service.Events(mediaID)
	h.write(w, events, err)
}

// decodeOptional accepts an absent request body, so a caller that supplies no
// ids at all reaches the service's own resolution.
func decodeOptional(w http.ResponseWriter, r *http.Request, target any) error {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(target)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func errorResponse(err error) (string, int) {
	switch {
	case errors.Is(err, subtitles.ErrNoSafeCandidate):
		return err.Error(), http.StatusUnprocessableEntity
	case errors.Is(err, subtitles.ErrMediaReplaced):
		return err.Error(), http.StatusConflict
	case errors.Is(err, subtitles.ErrProfileInUse):
		return err.Error(), http.StatusConflict
	case errors.Is(err, subtitles.ErrAssignmentNotFound), errors.Is(err, subtitles.ErrNoProfile):
		return err.Error(), http.StatusNotFound
	case errors.Is(err, subtitles.ErrProviderCredentials), errors.Is(err, subtitles.ErrProviderAuth):
		return err.Error(), http.StatusFailedDependency
	case errors.Is(err, subtitles.ErrProviderDown),
		errors.Is(err, subtitles.ErrProviderQuota),
		errors.Is(err, subtitles.ErrProviderRate):
		return err.Error(), http.StatusServiceUnavailable
	case err.Error() == "sql: no rows in result set":
		return "that item no longer exists on this server", http.StatusNotFound
	default:
		return "the subtitle request did not finish; the server log records why", http.StatusInternalServerError
	}
}

func (h *Handler) write(w http.ResponseWriter, value any, err error) {
	if err != nil {
		message, status := errorResponse(err)
		http.Error(w, message, status)
		return
	}
	if v := reflect.ValueOf(value); v.Kind() == reflect.Slice && v.IsNil() {
		value = []any{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

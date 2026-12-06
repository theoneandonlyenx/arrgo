package admin

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/seerr"
)

func (h *Handler) handleSeerrIntegration(w http.ResponseWriter, _ *http.Request) {
	if h.seerrIntegration == nil {
		http.Error(w, "Seerr integration is unavailable", http.StatusServiceUnavailable)
		return
	}
	item, err := h.seerrIntegration.GetSeerrIntegration()
	if errors.Is(err, fulfillment.ErrNotFound) {
		renderJSON(w, map[string]any{"configured": false})
		return
	}
	if err != nil {
		http.Error(w, "Seerr configuration unavailable", http.StatusInternalServerError)
		return
	}
	health, _ := h.seerrIntegration.GetSeerrIntegrationHealth()
	renderJSON(w, map[string]any{"configured": true, "integration": item, "health": health})
}

func (h *Handler) handleUpdateSeerrIntegration(w http.ResponseWriter, r *http.Request) {
	if h.seerrIntegration == nil {
		http.Error(w, "Seerr integration is unavailable", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		fulfillment.SeerrIntegrationInput
		Revision int `json:"revision"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid Seerr configuration", http.StatusBadRequest)
		return
	}
	item, err := h.seerrIntegration.UpdateSeerrIntegration(body.SeerrIntegrationInput, body.Revision, time.Now().UTC())
	if errors.Is(err, fulfillment.ErrConflict) {
		http.Error(w, "Seerr configuration is stale", http.StatusConflict)
		return
	}
	if err != nil {
		// Validation errors are safe to surface: they tell the operator
		// exactly which field was wrong (e.g. a URL missing its scheme).
		http.Error(w, "Seerr configuration update failed: "+err.Error(), http.StatusBadRequest)
		return
	}
	renderJSON(w, item)
}

func (h *Handler) handleTestSeerrIntegration(w http.ResponseWriter, r *http.Request) {
	if h.seerrIntegration == nil {
		http.Error(w, "Seerr integration is unavailable", http.StatusServiceUnavailable)
		return
	}
	// The settings UI sends the unsaved form, so test what the operator typed;
	// an empty or all-default body tests the saved integration.
	var draft fulfillment.SeerrIntegrationInput
	hasDraft := false
	if err := json.NewDecoder(r.Body).Decode(&draft); err == nil && !seerrInputZero(draft) {
		hasDraft = true
	} else if err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "invalid Seerr test payload", http.StatusBadRequest)
		return
	}
	if hasDraft {
		h.testSeerrDraft(w, r, draft)
		return
	}
	config, err := h.seerrIntegration.SeerrIntegrationRuntimeConfig()
	if err != nil || !config.Enabled {
		http.Error(w, "Seerr integration is not configured", http.StatusBadRequest)
		return
	}
	version, err := seerr.NewManagedClient(h.seerrIntegration, nil).TestConnection(r.Context())
	if err != nil {
		if fulfillment.ExternalRequestKindOf(err) == fulfillment.ExternalRequestRateLimited {
			http.Error(w, "Seerr rate limit is active", http.StatusTooManyRequests)
			return
		}
		http.Error(w, "Seerr connection test failed", http.StatusBadGateway)
		return
	}
	renderJSON(w, fulfillment.SeerrIntegrationHealth{State: "healthy", Version: version, LastContactAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()})
}

// seerrInputZero reports whether a decoded body carries no meaningful draft
// fields, so callers that send "{}" fall back to the persisted config.
func seerrInputZero(input fulfillment.SeerrIntegrationInput) bool {
	return input.BaseURL == "" && input.APIKey == "" && input.TimeoutSeconds == 0 &&
		input.MinimumVersionMajor == 0 && input.RateLimitSeconds == 0 && !input.Enabled
}

// testSeerrDraft verifies a not-yet-saved Seerr configuration. It is
// side-effect free: no persistence, no durable rate-limit gate, and no health
// or diagnostic records are written. A blank API key reuses the persisted
// secret (matching the "leave blank to keep current token" edit flow).
func (h *Handler) testSeerrDraft(w http.ResponseWriter, r *http.Request, draft fulfillment.SeerrIntegrationInput) {
	draft = fulfillment.NormalizeSeerrIntegrationInput(draft)
	if err := fulfillment.ValidateSeerrIntegrationInput(draft); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if draft.BaseURL == "" {
		http.Error(w, "Seerr URL is required", http.StatusBadRequest)
		return
	}
	if draft.APIKey == "" {
		if config, err := h.seerrIntegration.SeerrIntegrationRuntimeConfig(); err == nil {
			draft.APIKey = config.APIKey
		}
	}
	if draft.APIKey == "" {
		http.Error(w, "Seerr API token is required", http.StatusBadRequest)
		return
	}
	httpClient := &http.Client{Timeout: time.Duration(draft.TimeoutSeconds) * time.Second}
	version, err := seerr.NewClient(draft.APIKey, httpClient).TestConnection(r.Context(), draft.BaseURL, draft.MinimumVersionMajor)
	if err != nil {
		if fulfillment.ExternalRequestKindOf(err) == fulfillment.ExternalRequestRateLimited {
			http.Error(w, "Seerr rate limit is active", http.StatusTooManyRequests)
			return
		}
		http.Error(w, "Seerr connection test failed", http.StatusBadGateway)
		return
	}
	renderJSON(w, fulfillment.SeerrIntegrationHealth{State: "healthy", Version: version, LastContactAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()})
}

func (h *Handler) handleSeerrDiagnostics(w http.ResponseWriter, _ *http.Request) {
	if h.seerrIntegration == nil {
		http.Error(w, "Seerr integration is unavailable", http.StatusServiceUnavailable)
		return
	}
	items, err := h.seerrIntegration.ListSeerrIntegrationDiagnostics(50)
	if err != nil {
		http.Error(w, "Seerr diagnostics unavailable", http.StatusInternalServerError)
		return
	}
	renderJSON(w, items)
}

func (h *Handler) handleSeerrEvents(w http.ResponseWriter, _ *http.Request) {
	if h.seerrIntegration == nil {
		http.Error(w, "Seerr integration is unavailable", http.StatusServiceUnavailable)
		return
	}
	items, err := h.seerrIntegration.ListSeerrIntegrationEvents(50)
	if err != nil {
		http.Error(w, "Seerr events unavailable", http.StatusInternalServerError)
		return
	}
	renderJSON(w, items)
}

func (h *Handler) handleSeerrReconcile(w http.ResponseWriter, r *http.Request) {
	if h.seerr == nil {
		http.Error(w, "Seerr reconciliation is unavailable", http.StatusServiceUnavailable)
		return
	}
	if err := h.seerr.Reconcile(r.Context()); err != nil {
		http.Error(w, "Seerr reconciliation failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	renderJSON(w, map[string]string{"state": "completed"})
}

package admin

import (
	"net/http"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

type downloaderHealthResponse struct {
	Name               string   `json:"name"`
	State              string   `json:"state"`
	Reason             string   `json:"reason"`
	LastAttemptAt      string   `json:"lastAttemptAt"`
	LastSuccessAt      string   `json:"lastSuccessAt"`
	NextActionAt       string   `json:"nextActionAt"`
	UpdatedAt          string   `json:"updatedAt"`
	AffectedAttemptIDs []int64  `json:"affectedAttemptIds"`
	OrphanHashes       []string `json:"orphanHashes"`
}

// handleDownloaderCapabilities returns [] when no client is wired.
func (h *Handler) handleDownloaderCapabilities(w http.ResponseWriter, r *http.Request) {
	type capabilitiesResponse struct {
		Name         string   `json:"name"`
		Capabilities []string `json:"capabilities"`
	}
	out := capabilitiesResponse{}
	if h.downloader != nil {
		out.Name = h.downloader.Name()
		for _, c := range h.downloader.Capabilities().All() {
			out.Capabilities = append(out.Capabilities, string(c))
		}
	}
	renderJSON(w, out)
}

func (h *Handler) handleDownloaderHealth(w http.ResponseWriter, r *http.Request) {
	if h.reconciliation == nil {
		renderDownloaderHealthError(w, "not_configured")
		return
	}
	health, err := h.reconciliation.DownloaderHealth()
	if err != nil || health == nil {
		renderDownloaderHealthError(w, "unavailable")
		return
	}
	renderJSON(w, projectDownloaderHealth(health))
}

func (h *Handler) handleDownloaderReconcile(w http.ResponseWriter, r *http.Request) {
	if h.reconciliation == nil {
		renderDownloaderHealthError(w, "not_configured")
		return
	}
	if err := h.reconciliation.Reconcile(r.Context()); err != nil {
		renderDownloaderHealthError(w, "reconcile_failed")
		return
	}
	health, err := h.reconciliation.DownloaderHealth()
	if err != nil || health == nil {
		renderDownloaderHealthError(w, "unavailable")
		return
	}
	renderJSON(w, projectDownloaderHealth(health))
}

func projectDownloaderHealth(health *fulfillment.DownloaderHealth) downloaderHealthResponse {
	return downloaderHealthResponse{
		Name: health.Name, State: health.State, Reason: health.Reason,
		LastAttemptAt:      health.LastAttemptAt.Format(time.RFC3339Nano),
		LastSuccessAt:      health.LastSuccessAt.Format(time.RFC3339Nano),
		NextActionAt:       health.NextActionAt.Format(time.RFC3339Nano),
		UpdatedAt:          health.UpdatedAt.Format(time.RFC3339Nano),
		AffectedAttemptIDs: append([]int64{}, health.AffectedAttemptIDs...),
		OrphanHashes:       append([]string{}, health.OrphanHashes...),
	}
}

func renderDownloaderHealthError(w http.ResponseWriter, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	renderJSON(w, downloaderHealthResponse{State: "degraded", Reason: reason, AffectedAttemptIDs: []int64{}, OrphanHashes: []string{}})
}

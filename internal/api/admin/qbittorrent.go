package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

func (h *Handler) handleQbittorrentConnection(w http.ResponseWriter, _ *http.Request) {
	if h.qbittorrent == nil {
		http.Error(w, "download client connection is unavailable", http.StatusServiceUnavailable)
		return
	}
	item, err := h.qbittorrent.GetQbittorrentConnection()
	if errors.Is(err, fulfillment.ErrNotFound) {
		renderJSON(w, map[string]any{"configured": false})
		return
	}
	if err != nil {
		http.Error(w, "download client connection unavailable", http.StatusInternalServerError)
		return
	}
	renderJSON(w, map[string]any{"configured": true, "connection": item})
}

func (h *Handler) handleUpdateQbittorrentConnection(w http.ResponseWriter, r *http.Request) {
	if h.qbittorrent == nil {
		http.Error(w, "download client connection is unavailable", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		fulfillment.QbittorrentConnectionInput
		Revision int `json:"revision"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid download client connection", http.StatusBadRequest)
		return
	}
	item, err := h.qbittorrent.UpdateQbittorrentConnection(body.QbittorrentConnectionInput, body.Revision, time.Now().UTC())
	if errors.Is(err, fulfillment.ErrConflict) {
		http.Error(w, "download client connection is stale", http.StatusConflict)
		return
	}
	if err != nil {
		// Validation errors are safe to surface: they tell the operator
		// exactly which field was wrong (e.g. a URL missing its scheme).
		http.Error(w, "download client connection update failed: "+err.Error(), http.StatusBadRequest)
		return
	}
	if !h.applyLiveDownloader(w) {
		return
	}
	renderJSON(w, item)
}

// applyLiveDownloader re-reads the saved connection and mappings into the live
// client. It reports false after writing an error response.
func (h *Handler) applyLiveDownloader(w http.ResponseWriter) bool {
	live, ok := h.downloader.(*downloader.Switchable)
	if !ok {
		return true
	}
	if err := ConnectDownloader(h.qbittorrent, live); err != nil {
		http.Error(w, "saved but not applied: "+err.Error(), http.StatusInternalServerError)
		return false
	}
	return true
}

// ConnectDownloader points live at the saved connection and path mappings, or
// disconnects it when the connection is missing, disabled, has no host, or
// lacks a secret its client type needs.
func ConnectDownloader(source interface {
	QbittorrentConnectionCredentials() (fulfillment.QbittorrentCredentials, error)
	ListRemotePathMappings() ([]downloader.PathMapping, error)
}, live *downloader.Switchable) error {
	creds, err := source.QbittorrentConnectionCredentials()
	if errors.Is(err, fulfillment.ErrNotFound) || (err == nil && (!creds.Enabled || creds.Host == "" ||
		(creds.Secret == "" && downloader.ClientNeedsSecret(creds.ClientType)))) {
		live.Set(nil, "", nil)
		return nil
	}
	if err != nil {
		return fmt.Errorf("read download client connection: %w", err)
	}
	mappings, err := source.ListRemotePathMappings()
	if err != nil {
		return fmt.Errorf("read remote path mappings: %w", err)
	}
	client, err := downloader.NewClient(creds.ClientType, creds.Host, creds.Username, creds.Secret)
	if err != nil {
		return fmt.Errorf("build %s client: %w", creds.ClientType, err)
	}
	live.Set(client, creds.Host, mappings)
	return nil
}

func (h *Handler) handleTestQbittorrentConnection(w http.ResponseWriter, r *http.Request) {
	if h.qbittorrent == nil {
		http.Error(w, "download client connection is unavailable", http.StatusServiceUnavailable)
		return
	}
	// The settings UI sends the unsaved form, so test what the operator typed;
	// an empty body tests the saved connection.
	var draft fulfillment.QbittorrentConnectionInput
	hasDraft := false
	if err := json.NewDecoder(r.Body).Decode(&draft); err == nil && !qbittorrentInputZero(draft) {
		hasDraft = true
	} else if err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "invalid download client test payload", http.StatusBadRequest)
		return
	}
	if hasDraft {
		h.testQbittorrentDraft(w, r, draft)
		return
	}
	config, err := h.qbittorrent.QbittorrentConnectionRuntimeConfig()
	if err != nil {
		http.Error(w, "no saved download client connection to test", http.StatusBadRequest)
		return
	}
	h.testQbittorrentDraft(w, r, fulfillment.QbittorrentConnectionInput{
		ClientType:     config.ClientType,
		Host:           config.Host,
		Username:       config.Username,
		APIKey:         config.APIKey,
		TrackerListURL: config.TrackerListURL,
		Enabled:        config.Enabled,
	})
}

func (h *Handler) testQbittorrentDraft(w http.ResponseWriter, r *http.Request, draft fulfillment.QbittorrentConnectionInput) {
	draft = fulfillment.NormalizeQbittorrentConnectionInput(draft)
	// The edit form intentionally omits write-only secrets. Match update's
	// blank-to-keep contract so retesting a saved connection reuses its
	// secret, but never hand one client type's secret to another.
	if draft.APIKey == "" {
		if config, err := h.qbittorrent.QbittorrentConnectionRuntimeConfig(); err == nil && config.ClientType == draft.ClientType {
			draft.APIKey = config.APIKey
		}
	}
	failed := func(category, message string) {
		renderJSON(w, map[string]any{"state": "failed", "category": category, "message": message})
	}
	if err := fulfillment.ValidateQbittorrentConnectionInput(draft); err != nil {
		failed("invalid", err.Error())
		return
	}
	if draft.Host == "" {
		failed("invalid", "download client host is required")
		return
	}
	if draft.APIKey == "" && downloader.ClientNeedsSecret(draft.ClientType) {
		failed("invalid", fulfillment.ErrSecretRequired.Error())
		return
	}
	client, err := downloader.NewClient(draft.ClientType, draft.Host, draft.Username, draft.APIKey)
	if err != nil {
		failed("invalid", err.Error())
		return
	}
	if err := client.Probe(r.Context()); err != nil {
		failed("unreachable", err.Error())
		return
	}
	message := client.Name() + " is reachable and the credentials are valid"
	if draft.TrackerListURL != "" {
		urls, err := fulfillment.FetchTrackerList(r.Context(), nil, draft.TrackerListURL)
		if err != nil {
			failed("unreachable", "tracker list: "+err.Error())
			return
		}
		message = fmt.Sprintf("%s is reachable; tracker list parsed %d trackers", client.Name(), len(urls))
	}
	renderJSON(w, map[string]any{"state": "healthy", "message": message})
}

func qbittorrentInputZero(input fulfillment.QbittorrentConnectionInput) bool {
	return input.ClientType == "" && input.Host == "" && input.Username == "" && input.APIKey == "" && input.TrackerListURL == "" && !input.Enabled
}

package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/theoneandonlyenx/arrgo/internal/auth"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"

	"github.com/go-chi/chi/v5"
)

type fulfillmentSearchRequest struct {
	Trigger fulfillment.SearchTrigger `json:"trigger"`
}

func (h *Handler) handleSearchHistory(w http.ResponseWriter, r *http.Request) {
	result, ok := h.fulfillmentHistory(w, r)
	if ok {
		renderJSON(w, result.Attempts)
	}
}

func (h *Handler) handleCandidateReservoir(w http.ResponseWriter, r *http.Request) {
	result, ok := h.fulfillmentHistory(w, r)
	if ok {
		renderJSON(w, result.Reservoir)
	}
}

func (h *Handler) handleFulfillmentSearch(w http.ResponseWriter, r *http.Request) {
	h.runFulfillmentSearch(w, r, false)
}

func (h *Handler) handleFulfillmentRefresh(w http.ResponseWriter, r *http.Request) {
	h.runFulfillmentSearch(w, r, true)
}

func (h *Handler) fulfillmentHistory(w http.ResponseWriter, r *http.Request) (*fulfillment.SearchResult, bool) {
	if h.fulfillmentSearch == nil {
		http.Error(w, "fulfillment search unavailable", http.StatusServiceUnavailable)
		return nil, false
	}
	intentID, ok := fulfillmentIntentID(w, r)
	if !ok {
		return nil, false
	}
	result, err := h.fulfillmentSearch.History(intentID)
	if err != nil {
		writeFulfillmentSearchError(w, err)
		return nil, false
	}
	return result, true
}

func (h *Handler) runFulfillmentSearch(w http.ResponseWriter, r *http.Request, refresh bool) {
	if h.fulfillmentSearch == nil {
		http.Error(w, "fulfillment search unavailable", http.StatusServiceUnavailable)
		return
	}
	intentID, ok := fulfillmentIntentID(w, r)
	if !ok {
		return
	}
	request := fulfillmentSearchRequest{Trigger: fulfillment.TriggerManual}
	if r.Body != nil {
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		if err := decoder.Decode(&request); err != nil && !errors.Is(err, io.EOF) {
			http.Error(w, "invalid search request", http.StatusBadRequest)
			return
		}
		if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			http.Error(w, "invalid search request", http.StatusBadRequest)
			return
		}
	}
	if request.Trigger == "" {
		request.Trigger = fulfillment.TriggerManual
	}
	if request.Trigger != fulfillment.TriggerManual && request.Trigger != fulfillment.TriggerAuto && request.Trigger != fulfillment.TriggerRetry {
		http.Error(w, "invalid search trigger", http.StatusBadRequest)
		return
	}
	actor := fulfillment.ActorSystem
	if userID, exists := auth.GetUserIDFromContext(r.Context()); exists {
		actor = fulfillment.Actor(string(fulfillment.ActorUserPrefix) + strconv.Itoa(userID))
	}
	key := r.Header.Get("Idempotency-Key")
	var result *fulfillment.SearchResult
	var err error
	if refresh {
		result, err = h.fulfillmentSearch.Refresh(r.Context(), intentID, request.Trigger, actor, key)
	} else {
		result, err = h.fulfillmentSearch.Search(r.Context(), intentID, request.Trigger, actor, key)
	}
	if err != nil {
		writeFulfillmentSearchError(w, err)
		return
	}
	renderJSON(w, result)
}

func fulfillmentIntentID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid fulfillment intent ID", http.StatusBadRequest)
		return 0, false
	}
	return id, true
}

func writeFulfillmentSearchError(w http.ResponseWriter, err error) {
	var command *fulfillment.CommandError
	if errors.As(err, &command) {
		switch command.Kind {
		case fulfillment.ErrKindNotFound:
			http.Error(w, "fulfillment intent not found", http.StatusNotFound)
			return
		case fulfillment.ErrKindConflict, fulfillment.ErrKindInvalidTransition:
			http.Error(w, "fulfillment search conflict", http.StatusConflict)
			return
		}
	}
	if errors.Is(err, fulfillment.ErrNotFound) {
		http.Error(w, "fulfillment intent not found", http.StatusNotFound)
		return
	}
	if errors.Is(err, context.Canceled) {
		http.Error(w, "search cancelled", http.StatusRequestTimeout)
		return
	}
	http.Error(w, "fulfillment search unavailable", http.StatusServiceUnavailable)
}

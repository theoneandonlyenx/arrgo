package admin

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/auth"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

type fulfillmentInterventionRequest struct {
	Version        *int                           `json:"version"`
	IdempotencyKey string                         `json:"idempotencyKey"`
	Action         fulfillment.InterventionAction `json:"action"`
	AttemptID      int64                          `json:"attemptId"`
	CandidateID    int64                          `json:"candidateId"`
}

type fulfillmentStatusResponse struct {
	ID      int64  `json:"id"`
	State   string `json:"state"`
	Reason  string `json:"reason"`
	Version int    `json:"version"`
	Paused  bool   `json:"paused"`
}

func (h *Handler) handleFulfillmentStatus(w http.ResponseWriter, r *http.Request) {
	if h.fulfillmentControl == nil {
		http.Error(w, "fulfillment intervention unavailable", http.StatusServiceUnavailable)
		return
	}
	intentID, ok := fulfillmentIntentID(w, r)
	if !ok {
		return
	}
	intent, paused, err := h.fulfillmentControl.Status(intentID)
	if err != nil {
		if errors.Is(err, fulfillment.ErrInterventionUnavailable) {
			http.Error(w, "fulfillment intervention unavailable", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "fulfillment intent not found", http.StatusNotFound)
		return
	}
	renderJSON(w, fulfillmentStatusResponse{ID: intent.ID, State: string(intent.State), Reason: intent.Reason, Version: intent.PolicyVersion, Paused: paused})
}

func (h *Handler) handleFulfillmentIntervention(w http.ResponseWriter, r *http.Request) {
	if h.fulfillmentControl == nil {
		http.Error(w, "fulfillment intervention unavailable", http.StatusServiceUnavailable)
		return
	}
	intentID, ok := fulfillmentIntentID(w, r)
	if !ok {
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	var request fulfillmentInterventionRequest
	if err := decoder.Decode(&request); err != nil || decoder.Decode(&struct{}{}) != io.EOF || !validInterventionRequest(request) {
		http.Error(w, "invalid intervention request", http.StatusBadRequest)
		return
	}
	actor := fulfillment.ActorSystem
	if userID, ok := auth.GetUserIDFromContext(r.Context()); ok {
		actor = fulfillment.Actor(string(fulfillment.ActorUserPrefix) + strconv.Itoa(userID))
	}
	result, err := h.fulfillmentControl.Execute(r.Context(), actor, fulfillment.InterventionCommand{IntentID: intentID, Version: *request.Version, IdempotencyKey: request.IdempotencyKey, Action: request.Action, AttemptID: request.AttemptID, CandidateID: request.CandidateID})
	if err != nil {
		if errors.Is(err, fulfillment.ErrInterventionUnavailable) {
			http.Error(w, "fulfillment intervention unavailable", http.StatusServiceUnavailable)
			return
		}
		var command *fulfillment.CommandError
		if errors.As(err, &command) {
			if command.Kind == fulfillment.ErrKindNotFound {
				http.Error(w, command.Message, http.StatusNotFound)
			} else {
				http.Error(w, command.Message, http.StatusConflict)
			}
			return
		}
		http.Error(w, "fulfillment intervention unavailable", http.StatusServiceUnavailable)
		return
	}
	renderJSON(w, result)
}

func validInterventionRequest(request fulfillmentInterventionRequest) bool {
	if request.Version == nil || *request.Version < 0 || strings.TrimSpace(request.IdempotencyKey) == "" {
		return false
	}
	switch request.Action {
	case fulfillment.InterventionChooseCandidate:
		return request.CandidateID > 0 && request.AttemptID == 0
	case fulfillment.InterventionReplace, fulfillment.InterventionVerifyAgain, fulfillment.InterventionImportAgain:
		return request.AttemptID > 0 && request.CandidateID == 0
	case fulfillment.InterventionRetry, fulfillment.InterventionPauseAutomation, fulfillment.InterventionResumeAutomation, fulfillment.InterventionCancelIntent, fulfillment.InterventionResolveAttention:
		return request.AttemptID == 0 && request.CandidateID == 0
	default:
		return false
	}
}

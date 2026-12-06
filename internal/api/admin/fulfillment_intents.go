package admin

import (
	"net/http"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

type fulfillmentIntentSummary struct {
	ID        int64  `json:"id"`
	MediaType string `json:"mediaType"`
	Title     string `json:"title"`
	Year      int    `json:"year"`
	State     string `json:"state"`
	Reason    string `json:"reason"`
	Monitored bool   `json:"monitored"`
}

func (h *Handler) handleFulfillmentIntents(w http.ResponseWriter, _ *http.Request) {
	if h.fulfillmentIntents == nil {
		http.Error(w, "fulfillment intents unavailable", http.StatusServiceUnavailable)
		return
	}
	intents, err := h.fulfillmentIntents.ListIntents()
	if err != nil {
		http.Error(w, "fulfillment intents unavailable", http.StatusServiceUnavailable)
		return
	}
	result := make([]fulfillmentIntentSummary, 0, len(intents))
	for _, intent := range intents {
		result = append(result, fulfillmentIntentSummary{
			ID:        intent.ID,
			MediaType: string(intent.MediaType),
			Title:     intent.Title,
			Year:      intent.Year,
			State:     string(intent.State),
			Reason:    intent.Reason,
			Monitored: intent.Monitored,
		})
	}
	renderJSON(w, result)
}

var _ FulfillmentIntentSource = (*fulfillment.Repository)(nil)

package admin

import (
	"net/http"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

type WorkStatusSource interface {
	ListWorkItems() ([]fulfillment.WorkStatusView, error)
}

// handleListWork returns [] when no scheduler is wired.
func (h *Handler) handleListWork(w http.ResponseWriter, r *http.Request) {
	if h.workStatus == nil {
		renderJSON(w, []fulfillment.WorkStatusView{})
		return
	}
	items, err := h.workStatus.ListWorkItems()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	renderJSON(w, items)
}

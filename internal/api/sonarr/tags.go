package sonarr

import (
	"net/http"

	"github.com/theoneandonlyenx/arrgo/internal/tags"
)

type Tag struct {
	ID    int    `json:"id"`
	Label string `json:"label"`
}

func (h *Handler) tagAPI() tags.API { return tags.API{Store: h.services.Tags, Series: true} }

func (h *Handler) handleTags(w http.ResponseWriter, r *http.Request)       { h.tagAPI().List(w, r) }
func (h *Handler) handleCreateTag(w http.ResponseWriter, r *http.Request)  { h.tagAPI().Create(w, r) }
func (h *Handler) handleTagDetails(w http.ResponseWriter, r *http.Request) { h.tagAPI().Details(w, r) }
func (h *Handler) handleTagDetail(w http.ResponseWriter, r *http.Request)  { h.tagAPI().Detail(w, r) }
func (h *Handler) handleGetTag(w http.ResponseWriter, r *http.Request)     { h.tagAPI().Get(w, r) }
func (h *Handler) handleUpdateTag(w http.ResponseWriter, r *http.Request)  { h.tagAPI().Update(w, r) }
func (h *Handler) handleDeleteTag(w http.ResponseWriter, r *http.Request)  { h.tagAPI().Delete(w, r) }

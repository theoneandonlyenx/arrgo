package radarr

import (
	"github.com/theoneandonlyenx/arrgo/internal/api/arrcompat"
	"github.com/theoneandonlyenx/arrgo/internal/quality"

	"github.com/go-chi/chi/v5"
)

// registerCustomFormats adds the custom format, profile-write, quality definition and naming routes
// that Recyclarr syncs through.
func registerCustomFormats(r chi.Router, svc *quality.Service) {
	arrcompat.Register(r, quality.AppRadarr, svc)
}

package sonarr

import (
	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/api/intake"
)

// RegisterIntakeRoutes mounts Prowlarr's indexer sync and autobrr's release push.
func RegisterIntakeRoutes(r chi.Router, deps intake.Deps) { intake.Register(r, intake.Sonarr, deps) }

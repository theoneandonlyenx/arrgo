// Package intake serves the endpoints other *arr tools push into ArrGo through
// its Radarr and Sonarr APIs: Prowlarr's indexer sync and autobrr's release push.
package intake

import (
	"context"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

// App is the *arr API a route is served under; it decides resource shapes and
// which media a push may match.
type App string

const (
	Radarr App = "radarr"
	Sonarr App = "sonarr"
)

// ReleasePusher puts a pushed release through fulfillment's normal policy.
type ReleasePusher interface {
	PushRelease(context.Context, fulfillment.PushedRelease) (*fulfillment.PushOutcome, error)
}

// Deps are resolved per request, so a nil field answers 503 instead of
// failing route registration.
type Deps struct {
	Indexers *indexer.Service
	Releases ReleasePusher
}

// Register mounts the intake routes for one app on its /api/v3 router.
func Register(r chi.Router, app App, deps Deps) {
	registerIndexerRoutes(r, app, deps)
	registerPushRoutes(r, app, deps)
}

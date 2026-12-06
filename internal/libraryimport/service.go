package libraryimport

import (
	"fmt"
	"strings"
	"sync"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// Service adopts media already on disk: Scan finds title folders under the
// roots, MatchNext matches them to TMDb, the user reviews them, and Queue
// imports the chosen ones in place through durable work items.
type Service struct {
	deps       Deps
	repo       *Repository
	fulfill    *fulfillment.Repository
	engine     *fulfillment.Engine
	extensions map[string]bool
	// scanMu serializes scans and matching so two requests never race on the same rows.
	scanMu sync.Mutex
}

func New(deps Deps) (*Service, error) {
	if deps.DB == nil || deps.Clock == nil || deps.Roots == nil {
		return nil, fmt.Errorf("library import requires database, clock and roots")
	}
	fulfill := fulfillment.NewRepository(deps.DB.DB)
	exts := make(map[string]bool, len(deps.Extensions))
	for _, ext := range deps.Extensions {
		exts[strings.ToLower(ext)] = true
	}
	return &Service{
		deps:       deps,
		repo:       NewRepository(deps.DB.DB),
		fulfill:    fulfill,
		engine:     fulfillment.NewEngine(fulfill, deps.Clock, deps.Events),
		extensions: exts,
	}, nil
}

// Overview returns the current roots, per-state counts and every item.
func (s *Service) Overview() (*Overview, error) {
	items, err := s.repo.List("")
	if err != nil {
		return nil, err
	}
	summary, err := s.repo.Summary()
	if err != nil {
		return nil, err
	}
	return &Overview{Roots: s.roots(), Summary: summary, Items: items}, nil
}

func (s *Service) roots() Roots {
	roots := s.deps.Roots()
	return Roots{Movies: nonEmpty(roots.Movies), Shows: nonEmpty(roots.Shows)}
}

func nonEmpty(paths []string) []string {
	out := []string{}
	for _, p := range paths {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return out
}

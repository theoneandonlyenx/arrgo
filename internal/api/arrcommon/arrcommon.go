// Package arrcommon holds what the Radarr- and Sonarr-compatible APIs share: their optional
// service dependencies, Radarr-style paging and the health check shape.
package arrcommon

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/exclusions"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/tags"
)

// Control runs the same fulfillment interventions the ArrGo UI uses.
type Control interface {
	Execute(context.Context, fulfillment.Actor, fulfillment.InterventionCommand) (*fulfillment.InterventionResult, error)
	Status(int64) (*fulfillment.Intent, bool, error)
}

// Search runs or reads a durable search for an intent.
type Search interface {
	Search(context.Context, int64, fulfillment.SearchTrigger, fulfillment.Actor, string) (*fulfillment.SearchResult, error)
}

// HealthCheck is Radarr's and Sonarr's /health item. Type is "ok", "notice", "warning" or "error".
type HealthCheck struct {
	Source  string `json:"source"`
	Type    string `json:"type"`
	Message string `json:"message"`
	WikiURL string `json:"wikiUrl"`
}

// Services are the dependencies beyond the title services. Every field may be nil; endpoints
// that need a missing one answer 503 or an empty result.
type Services struct {
	Fulfillment *fulfillment.Repository
	Control     Control
	Search      Search
	Downloader  downloader.Client
	Tags        *tags.Store
	Exclusions  *exclusions.Store
	Health      func(context.Context) []HealthCheck
	// Cutoff feeds /wanted/cutoff; nil means no item is cutoff-unmet.
	Cutoff Cutoff
	// Host reports the listening port, API key and shows path; nil falls back to defaults.
	Host func() HostInfo
}

// Page is Radarr's and Sonarr's paging envelope.
type Page[T any] struct {
	Page          int    `json:"page"`
	PageSize      int    `json:"pageSize"`
	SortKey       string `json:"sortKey"`
	SortDirection string `json:"sortDirection"`
	TotalRecords  int    `json:"totalRecords"`
	Records       []T    `json:"records"`
}

const (
	maxPage     = 1_000_000
	maxPageSize = 1_000
)

// Paginate slices already-sorted records by the request's page and pageSize (default
// defaultSize, or every record when defaultSize is 0).
func Paginate[T any](r *http.Request, records []T, sortKey, sortDirection string, defaultSize int) Page[T] {
	if records == nil {
		records = []T{}
	}
	if defaultSize <= 0 {
		defaultSize = len(records)
	}
	page := PositiveQuery(r, "page", 1, maxPage)
	size := PositiveQuery(r, "pageSize", defaultSize, maxPageSize)
	start := min((page-1)*size, len(records))
	end := min(start+size, len(records))
	if v := r.URL.Query().Get("sortKey"); v != "" {
		sortKey = v
	}
	if v := r.URL.Query().Get("sortDirection"); v != "" {
		sortDirection = v
	}
	return Page[T]{Page: page, PageSize: size, SortKey: sortKey, SortDirection: sortDirection, TotalRecords: len(records), Records: records[start:end]}
}

// PositiveQuery reads a positive integer query value, clamped to max.
func PositiveQuery(r *http.Request, name string, fallback, max int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil || n < 1 {
		return fallback
	}
	return min(n, max)
}

func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// CanonicalPath lowercases a path and trims trailing slashes. Radarr and Sonarr run on ASP.NET,
// whose routing ignores case and a trailing slash, and clients rely on that (Ombi posts to
// /api/v3/Command/), so every compatibility route is registered in this form.
func CanonicalPath(path string) string {
	return strings.TrimRight(strings.ToLower(path), "/")
}

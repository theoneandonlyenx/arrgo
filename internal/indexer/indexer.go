// Package indexer provides the torrent search interface and manager.
package indexer

import (
	"context"
	"time"
)

type Indexer interface {
	Descriptor() Descriptor
	Search(context.Context, string, SearchOptions) ([]Torrent, error)
	Probe(context.Context) error
}

// defaultSearchTimeout bounds one whole search across every managed indexer.
const defaultSearchTimeout = 60 * time.Second

// Manager is the search entry point over the managed indexer service.
type Manager struct {
	timeout time.Duration
	managed *Service
}

func NewManagedManager(service *Service) *Manager {
	return &Manager{managed: service, timeout: defaultSearchTimeout}
}

// SearchAll queries all enabled indexers and aggregates results.
// Results are deduplicated and sorted by seeds (descending).
func (m *Manager) SearchAll(query string, options SearchOptions) ([]Torrent, error) {
	return m.searchAll(context.Background(), query, options, true)
}

// SearchAllRaw returns every adapter record for evidence-preserving consumers.
func (m *Manager) SearchAllRaw(ctx context.Context, query string, options SearchOptions) ([]Torrent, error) {
	return m.searchAll(ctx, query, options, false)
}

func (m *Manager) searchAll(ctx context.Context, query string, options SearchOptions, deduplicate bool) ([]Torrent, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, m.timeout)
		defer cancel()
	}
	var torrents []Torrent
	var err error
	if deduplicate {
		torrents, _, err = m.managed.SearchAll(ctx, query, options)
	} else {
		torrents, _, err = m.managed.SearchAllRaw(ctx, query, options)
	}
	return torrents, err
}

// deduplicateTorrents dedupes by raw BTIH only; canonical grouping lives in
// NormalizeCandidates.
func deduplicateTorrents(torrents []Torrent) []Torrent {
	seen := make(map[string]bool)
	unique := make([]Torrent, 0, len(torrents))

	for _, t := range torrents {
		hash := extractInfoHash(t.Magnet)
		if hash == "" {
			hash = t.Name + "|" + t.Size
		}

		if !seen[hash] {
			seen[hash] = true
			unique = append(unique, t)
		}
	}

	return unique
}

func extractInfoHash(magnet string) string {
	const prefix = "btih:"
	start := 0
	for i := 0; i <= len(magnet)-len(prefix); i++ {
		if magnet[i:i+len(prefix)] == prefix {
			start = i + len(prefix)
			break
		}
	}
	if start == 0 {
		return ""
	}

	end := start
	for end < len(magnet) && magnet[end] != '&' {
		end++
	}

	return magnet[start:end]
}

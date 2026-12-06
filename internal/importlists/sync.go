package importlists

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

// Service syncs lists. Its schedule lives in import_lists.next_sync_at, so a
// restart resumes it: lists that came due while ArrGo was down sync on the
// next tick.
type Service struct {
	store     *Store
	providers map[Kind]Provider
	resolver  Resolver
	library   Library
	clock     Clock
	// mu serialises syncs so a manual sync and the scheduled tick never add the same title twice.
	mu   sync.Mutex
	wake chan struct{}
}

func NewService(store *Store, providers map[Kind]Provider, resolver Resolver, library Library, clock Clock) *Service {
	if clock == nil {
		clock = realClock{}
	}
	return &Service{store: store, providers: providers, resolver: resolver, library: library, clock: clock, wake: make(chan struct{}, 1)}
}

func (s *Service) Store() *Store { return s.store }

// SyncDue syncs every enabled list whose next sync time has passed. One
// list's failure is recorded on that list and does not stop the others.
func (s *Service) SyncDue(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	lists, err := s.store.DueLists(ctx, s.clock.Now())
	if err != nil {
		return err
	}
	var failures []error
	for _, list := range lists {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := s.syncLocked(ctx, list); err != nil {
			failures = append(failures, fmt.Errorf("import list %d (%s): %w", list.ID, list.Name, err))
		}
	}
	return errors.Join(failures...)
}

// RequestSync makes a list due now and wakes Run, so a long list syncs in the
// background instead of on the HTTP request.
func (s *Service) RequestSync(ctx context.Context, id int64) (*List, error) {
	list, err := s.store.MarkDue(ctx, id, s.clock.Now())
	if err != nil {
		return nil, err
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return list, nil
}

// Run syncs due lists every minute and whenever RequestSync wakes it, until ctx ends.
func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := s.SyncDue(ctx); err != nil && ctx.Err() == nil {
			log.Printf("import list sync: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.wake:
		}
	}
}

// Sync runs one list now, whether or not it is due or enabled, and returns it
// with the recorded outcome.
func (s *Service) Sync(ctx context.Context, id int64) (*List, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.store.GetList(ctx, id)
	if err != nil {
		return nil, err
	}
	if _, err := s.syncLocked(ctx, *list); err != nil && ctx.Err() != nil {
		return nil, err
	}
	return s.store.GetList(ctx, id)
}

// listTimeout bounds one list so a stuck provider records an error instead of blocking every other list.
const listTimeout = 20 * time.Minute

func (s *Service) syncLocked(ctx context.Context, list List) (SyncResult, error) {
	runCtx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	result, err := s.run(runCtx, list)
	now := s.clock.Now()
	result.SyncedAt = now
	result.NextSyncAt = now.Add(time.Duration(list.SyncIntervalMinutes) * time.Minute)
	result.Status = StatusOK
	if err != nil {
		if ctx.Err() != nil {
			// Shutdown: leave the list due so it syncs again after the restart.
			return result, err
		}
		result.Status, result.Error = StatusError, truncate(err.Error(), 500)
	}
	if recordErr := s.store.RecordSync(context.WithoutCancel(ctx), list.ID, result); recordErr != nil {
		return result, errors.Join(err, recordErr)
	}
	return result, err
}

// run adds every listed title that is not excluded and not already in the
// library. Adding is idempotent because the library check runs first and the
// add path itself upserts by TMDb ID.
func (s *Service) run(ctx context.Context, list List) (SyncResult, error) {
	var r SyncResult
	provider := s.providers[list.Kind]
	if provider == nil {
		return r, fmt.Errorf("no provider for %s lists", list.Kind)
	}
	items, err := provider.Fetch(ctx, list)
	if err != nil {
		return r, fmt.Errorf("fetch list: %w", err)
	}
	excluded, err := s.store.excludedSet(ctx, list.MediaType)
	if err != nil {
		return r, err
	}
	seen := map[int]bool{}
	var failures []error
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return r, err
		}
		if excluded.has(item) {
			// Excluded by an ID the provider already gave: skip the TMDb lookup.
			if item.TmdbID > 0 && seen[item.TmdbID] {
				continue
			}
			if item.TmdbID > 0 {
				seen[item.TmdbID] = true
			}
			r.Found++
			r.Excluded++
			continue
		}
		if item.TmdbID <= 0 {
			item.TmdbID, err = s.resolve(ctx, list.MediaType, item)
			if err != nil {
				failures = append(failures, fmt.Errorf("resolve %s: %w", describe(item), err))
				r.Unresolved++
				continue
			}
		}
		if item.TmdbID <= 0 {
			r.Unresolved++
			continue
		}
		if seen[item.TmdbID] {
			continue
		}
		seen[item.TmdbID] = true
		r.Found++
		if excluded.has(item) {
			r.Excluded++
			continue
		}
		has, err := s.library.Has(list.MediaType, item.TmdbID)
		if err != nil {
			failures = append(failures, fmt.Errorf("check %s: %w", describe(item), err))
			continue
		}
		if has {
			r.Existing++
			continue
		}
		if err := s.library.Add(ctx, list, item); err != nil {
			failures = append(failures, fmt.Errorf("add %s: %w", describe(item), err))
			continue
		}
		r.Added++
	}
	r.Found += r.Unresolved
	if len(failures) > 0 {
		return r, fmt.Errorf("%d of %d titles failed; first: %w", len(failures), len(items), failures[0])
	}
	return r, nil
}

func (s *Service) resolve(ctx context.Context, mediaType MediaType, item Item) (int, error) {
	if s.resolver == nil {
		return 0, nil
	}
	if item.ImdbID != "" {
		id, err := s.resolver.TmdbFromIMDb(ctx, item.ImdbID, mediaType)
		if err != nil || id > 0 || mediaType != MediaShow || item.TvdbID <= 0 {
			return id, err
		}
	}
	if mediaType == MediaShow && item.TvdbID > 0 {
		return s.resolver.TmdbFromTVDB(ctx, item.TvdbID)
	}
	return 0, nil
}

func describe(item Item) string {
	switch {
	case item.Title != "" && item.Year > 0:
		return fmt.Sprintf("%q (%d)", item.Title, item.Year)
	case item.Title != "":
		return fmt.Sprintf("%q", item.Title)
	case item.ImdbID != "":
		return item.ImdbID
	default:
		return fmt.Sprintf("tmdb:%d", item.TmdbID)
	}
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

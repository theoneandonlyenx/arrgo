package indexer

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"
)

// Clock supplies the timestamps used for durable health and rate gates.
type Clock interface {
	Now() time.Time
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

type SearchOutcome struct {
	ConfigurationID int64
	Name            string
	Kind            string
	Count           int
	Err             error
	Duration        time.Duration
}

// Service searches managed indexers through immutable runtime snapshots.
type Service struct {
	repo     *Repository
	registry Registry
	clock    Clock

	reloadMu sync.Mutex
	mu       sync.RWMutex
	snapshot []runtimeEntry
	cache    queryCache
}

type runtimeEntry struct {
	configuration Configuration
	adapter       Indexer
	gate          *rateGate
}

type rateGate struct {
	mu        sync.Mutex
	next      time.Time
	coolUntil time.Time
	turn      chan struct{}
}

// rateLimitCooldown is how long an indexer that answered "too many requests"
// is left alone. Contacting it again sooner only extends its ban.
const rateLimitCooldown = 10 * time.Minute

const healthWriteTimeout = time.Second

// NewService creates a managed indexer service. Call Reload before its first
// search so the service has a complete, repository-backed snapshot.
func NewService(repo *Repository, registry Registry, clock Clock) *Service {
	if clock == nil {
		clock = realClock{}
	}
	return &Service{repo: repo, registry: registry, clock: clock, snapshot: []runtimeEntry{}}
}

func (s *Service) ListConfigurations(ctx context.Context) ([]ConfigurationView, error) {
	configurations, err := s.repo.ListConfigurations(ctx)
	if err != nil {
		return nil, err
	}
	views := make([]ConfigurationView, 0, len(configurations))
	for _, configuration := range configurations {
		views = append(views, ProjectConfiguration(configuration))
	}
	return views, nil
}

func (s *Service) GetConfiguration(ctx context.Context, id int64) (ConfigurationView, error) {
	configuration, err := s.repo.GetConfiguration(ctx, id)
	if err != nil {
		return ConfigurationView{}, err
	}
	return ProjectConfiguration(configuration), nil
}

// ErrReadOnlyConfiguration refuses admin changes to an indexer Prowlarr syncs;
// Prowlarr would overwrite them on its next sync.
var ErrReadOnlyConfiguration = errors.New("indexer configuration is managed by Prowlarr")

func (s *Service) CreateConfiguration(ctx context.Context, configuration Configuration) (ConfigurationView, error) {
	if configuration.ID != 0 {
		return ConfigurationView{}, errors.New("new indexer configuration cannot have an ID")
	}
	if configuration.Source != "" {
		return ConfigurationView{}, ErrReadOnlyConfiguration
	}
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	return s.createLocked(ctx, configuration)
}

func (s *Service) createLocked(ctx context.Context, configuration Configuration) (ConfigurationView, error) {
	configurations, err := s.repo.ListConfigurations(ctx)
	if err != nil {
		return ConfigurationView{}, err
	}
	configurations = append(configurations, configuration)
	entries, _, err := s.buildSnapshot(configurations)
	if err != nil {
		return ConfigurationView{}, err
	}
	saved, err := s.repo.SaveConfiguration(ctx, configuration)
	if err != nil {
		return ConfigurationView{}, err
	}
	if !replaceSnapshotConfiguration(entries, configuration.ID, saved) && !s.omittedFromSnapshot(saved) {
		return ConfigurationView{}, errors.New("created indexer missing from runtime snapshot")
	}
	s.publish(entries)
	return ProjectConfiguration(saved), nil
}

// UpdateConfiguration persists an existing configuration and retains configured
// credentials when an admin editor submits blank secret fields.
func (s *Service) UpdateConfiguration(ctx context.Context, configuration Configuration) (ConfigurationView, error) {
	if configuration.ID == 0 {
		return ConfigurationView{}, ErrConfigurationNotFound
	}
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	current, err := s.repo.GetConfiguration(ctx, configuration.ID)
	if err != nil {
		return ConfigurationView{}, err
	}
	if current.Source != "" || configuration.Source != "" {
		return ConfigurationView{}, ErrReadOnlyConfiguration
	}
	return s.updateLocked(ctx, configuration, current)
}

func (s *Service) updateLocked(ctx context.Context, configuration, current Configuration) (ConfigurationView, error) {
	if configuration.APIKey == "" {
		configuration.APIKey = current.APIKey
	}
	if configuration.Cookie == "" {
		configuration.Cookie = current.Cookie
	}
	configurations, err := s.repo.ListConfigurations(ctx)
	if err != nil {
		return ConfigurationView{}, err
	}
	found := false
	for i := range configurations {
		if configurations[i].ID == configuration.ID {
			configurations[i] = configuration
			found = true
			break
		}
	}
	if !found {
		return ConfigurationView{}, ErrConfigurationNotFound
	}
	entries, _, err := s.buildSnapshot(configurations)
	if err != nil {
		return ConfigurationView{}, err
	}
	saved, err := s.repo.SaveConfiguration(ctx, configuration)
	if err != nil {
		return ConfigurationView{}, err
	}
	if !replaceSnapshotConfiguration(entries, configuration.ID, saved) && !s.omittedFromSnapshot(saved) {
		return ConfigurationView{}, errors.New("updated indexer missing from runtime snapshot")
	}
	s.publish(entries)
	return ProjectConfiguration(saved), nil
}

// DeleteConfiguration publishes a complete prebuilt replacement snapshot only
// after the deletion commits.
func (s *Service) DeleteConfiguration(ctx context.Context, id int64) error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	return s.deleteLocked(ctx, id, func(c Configuration) error {
		if c.Source != "" {
			return ErrReadOnlyConfiguration
		}
		return nil
	})
}

func (s *Service) deleteLocked(ctx context.Context, id int64, allow func(Configuration) error) error {
	configurations, err := s.repo.ListConfigurations(ctx)
	if err != nil {
		return err
	}
	replacementConfigurations := make([]Configuration, 0, len(configurations))
	found := false
	for _, configuration := range configurations {
		if configuration.ID == id {
			if err := allow(configuration); err != nil {
				return err
			}
			found = true
			continue
		}
		replacementConfigurations = append(replacementConfigurations, configuration)
	}
	if !found {
		return ErrConfigurationNotFound
	}
	replacement, _, err := s.buildSnapshot(replacementConfigurations)
	if err != nil {
		return err
	}
	if err := s.repo.DeleteConfiguration(ctx, id); err != nil {
		return err
	}
	s.publish(replacement)
	return nil
}

func (s *Service) buildSnapshot(configurations []Configuration) ([]runtimeEntry, Configuration, error) {
	entries := make([]runtimeEntry, 0, len(configurations))
	for _, configuration := range configurations {
		if (!configuration.Enabled && strings.TrimSpace(configuration.BaseURL) == "") || configuration.Kind == KindNewznab {
			continue
		}
		if err := validateConfiguration(configuration); err != nil {
			return nil, configuration, err
		}
		adapter, err := s.registry.Build(configuration)
		if err != nil || adapter == nil {
			if s.isPausedMissingCredentials(configuration) {
				continue
			}
			if err == nil {
				err = errors.New("nil indexer adapter")
			}
			return nil, configuration, fmt.Errorf("build managed indexer %d: %w", configuration.ID, safeContactError("build", err))
		}
		entries = append(entries, runtimeEntry{configuration: configuration, adapter: adapter, gate: newRateGate()})
	}
	return entries, Configuration{}, nil
}

func (s *Service) omittedFromSnapshot(configuration Configuration) bool {
	return configuration.Kind == KindNewznab ||
		(!configuration.Enabled && strings.TrimSpace(configuration.BaseURL) == "") ||
		s.isPausedMissingCredentials(configuration)
}

// isPausedMissingCredentials reports whether a disabled configuration fails to
// build solely because required credentials (API key and/or cookie) are blank.
// Migrated indexers are saved paused without secrets and stay excluded from
// live search snapshots until enabled with valid credentials.
func (s *Service) isPausedMissingCredentials(configuration Configuration) bool {
	if configuration.Enabled || s.registry == nil {
		return false
	}
	if configuration.APIKey != "" && configuration.Cookie != "" {
		return false
	}
	candidates := make([]Configuration, 0, 3)
	if configuration.APIKey == "" {
		c := configuration
		c.APIKey = "placeholder"
		candidates = append(candidates, c)
	}
	if configuration.Cookie == "" {
		c := configuration
		c.Cookie = "placeholder"
		candidates = append(candidates, c)
	}
	if configuration.APIKey == "" && configuration.Cookie == "" {
		c := configuration
		c.APIKey = "placeholder"
		c.Cookie = "placeholder"
		candidates = append(candidates, c)
	}
	for _, candidate := range candidates {
		if adapter, err := s.registry.Build(candidate); err == nil && adapter != nil {
			return true
		}
	}
	return false
}

func replaceSnapshotConfiguration(entries []runtimeEntry, oldID int64, saved Configuration) bool {
	for i := range entries {
		if entries[i].configuration.ID == oldID {
			entries[i].configuration = saved
			return true
		}
	}
	return false
}

func (s *Service) publish(entries []runtimeEntry) {
	s.mu.Lock()
	s.snapshot = entries
	s.mu.Unlock()
	s.cache.clear()
}

// Reload builds every configured adapter before atomically replacing the
// snapshot. A failed build leaves the previously active snapshot in place.
func (s *Service) Reload(ctx context.Context) error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	return s.reload(ctx)
}

func (s *Service) reload(ctx context.Context) error {
	configurations, err := s.repo.ListConfigurations(ctx)
	if err != nil {
		return fmt.Errorf("list managed indexers: %w", err)
	}
	entries, failed, err := s.buildSnapshot(configurations)
	if err != nil {
		healthCtx, cancel := s.healthContext(ctx, failed.Timeout)
		_, _ = s.repo.RecordHealth(healthCtx, failed.ID, failed.Revision, HealthDegraded, HealthReasonInvalidConfiguration, s.clock.Now())
		cancel()
		return err
	}
	s.publish(entries)
	return nil
}

// SearchAll searches every enabled indexer independently. Each call uses the
// copied snapshot it began with, even if a concurrent reload succeeds.
func (s *Service) SearchAll(ctx context.Context, query string, options SearchOptions) ([]Torrent, []SearchOutcome, error) {
	return s.searchAll(ctx, query, options, true, false)
}

// SearchAllRaw returns every adapter record for evidence-preserving consumers.
func (s *Service) SearchAllRaw(ctx context.Context, query string, options SearchOptions) ([]Torrent, []SearchOutcome, error) {
	return s.searchAll(ctx, query, options, false, false)
}

// SearchAllRawPaced preserves raw evidence while waiting for each managed
// indexer's configured rate window. It is for bounded strategy work only;
// interactive callers retain SearchAllRaw's immediate rate-limit behavior.
func (s *Service) SearchAllRawPaced(ctx context.Context, query string, options SearchOptions) ([]Torrent, []SearchOutcome, error) {
	return s.searchAll(ctx, query, options, false, true)
}

func (s *Service) searchAll(ctx context.Context, query string, options SearchOptions, deduplicate, paced bool) ([]Torrent, []SearchOutcome, error) {
	options, err := NormalizeSearchOptions(options, CategoryMovies, CategoryMovies, CategoryTV)
	if err != nil {
		return nil, nil, err
	}
	entries := s.enabledEntries(options)
	if len(entries) == 0 {
		return []Torrent{}, []SearchOutcome{}, nil
	}

	outcomes := make([]SearchOutcome, len(entries))
	results := make([][]Torrent, len(entries))
	var group sync.WaitGroup
	for i := range entries {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			entry := &entries[i]
			started := s.clock.Now()
			key := queryCacheKey{configurationID: entry.configuration.ID, revision: entry.configuration.Revision, query: query, options: options}
			var torrents []Torrent
			cached := false
			if paced {
				torrents, cached = s.cache.get(key, started)
			}
			var err error
			if !cached {
				contact := s.contact
				if paced {
					contact = s.contactPaced
				}
				err = contact(ctx, entry, "search", func(callCtx context.Context) error {
					var searchErr error
					torrents, searchErr = entry.adapter.Search(callCtx, query, options)
					return searchErr
				})
				if err == nil {
					for resultIndex := range torrents {
						torrents[resultIndex].SourceConfigurationID = entry.configuration.ID
						torrents[resultIndex].SourceName = entry.configuration.Name
						if torrents[resultIndex].Source == "" {
							torrents[resultIndex].Source = entry.adapter.Descriptor().Kind
						}
					}
					if paced {
						s.cache.put(key, torrents, s.clock.Now())
					}
				}
			}
			if err == nil {
				results[i] = torrents
			}
			outcomes[i] = SearchOutcome{
				ConfigurationID: entry.configuration.ID,
				Name:            entry.configuration.Name,
				Kind:            entry.adapter.Descriptor().Kind,
				Count:           len(torrents),
				Err:             err,
				Duration:        s.clock.Now().Sub(started),
			}
		}(i)
	}
	group.Wait()

	all := make([]Torrent, 0)
	failed := 0
	for i, outcome := range outcomes {
		if outcome.Err != nil {
			failed++
			continue
		}
		all = append(all, results[i]...)
	}
	if failed == len(outcomes) {
		return nil, outcomes, errors.New("all enabled indexers failed")
	}
	if deduplicate {
		all = deduplicateTorrents(all)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Seeds > all[j].Seeds })
	return all, outcomes, nil
}

// TestConnection probes one configured adapter through its normal rate gate
// and timeout path, then returns its redacted health projection.
func (s *Service) TestConnection(ctx context.Context, id int64) (ConfigurationView, error) {
	entry, ok := s.entryByID(id)
	if !ok {
		return ConfigurationView{}, ErrConfigurationNotFound
	}
	err := s.contact(ctx, &entry, "probe", entry.adapter.Probe)
	viewCtx, cancel := s.healthContext(ctx, entry.configuration.Timeout)
	configuration, viewErr := s.repo.GetConfiguration(viewCtx, id)
	cancel()
	if viewErr != nil {
		return ConfigurationView{}, safeContactError("probe", viewErr)
	}
	return ProjectConfiguration(configuration), err
}

func (s *Service) enabledEntries(options SearchOptions) []runtimeEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entries := make([]runtimeEntry, 0, len(s.snapshot))
	for _, entry := range s.snapshot {
		descriptor := entry.adapter.Descriptor()
		if entry.configuration.Enabled && supportsCategory(entry.configuration.Categories, options.Category, true) &&
			supportsCategory(descriptor.Categories, options.Category, true) && (options.Page == 1 || descriptor.Paged) {
			entries = append(entries, entry)
		}
	}
	return entries
}

func supportsCategory(categories []string, requested string, emptyMeansAll bool) bool {
	if requested == "" {
		return true
	}
	if len(categories) == 0 {
		return emptyMeansAll
	}
	for _, category := range categories {
		if strings.EqualFold(strings.TrimSpace(category), requested) {
			return true
		}
	}
	return false
}

func (s *Service) entryByID(id int64) (runtimeEntry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, entry := range s.snapshot {
		if entry.configuration.ID == id {
			return entry, true
		}
	}
	return runtimeEntry{}, false
}

func (s *Service) contact(ctx context.Context, entry *runtimeEntry, operation string, call func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return s.recordContact(ctx, entry, operation, err)
	}
	if entry.gate.cooling(s.clock.Now()) {
		return s.recordContact(ctx, entry, operation, &Error{Kind: ErrKindRateLimited, Op: operation, Msg: "indexer rate limit cooling down"})
	}
	if !entry.gate.tryAcquire() {
		return s.recordContact(ctx, entry, operation, &Error{Kind: ErrKindRateLimited, Op: operation, Msg: "rate limit reached"})
	}
	defer entry.gate.release()
	if !entry.gate.allow(s.clock.Now(), entry.configuration.RateLimit) {
		return s.recordContact(ctx, entry, operation, &Error{Kind: ErrKindRateLimited, Op: operation, Msg: "rate limit reached"})
	}
	return s.callAndRecord(ctx, entry, operation, call)
}

func (s *Service) contactPaced(ctx context.Context, entry *runtimeEntry, operation string, call func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return s.recordContact(ctx, entry, operation, err)
	}
	if !entry.gate.acquire(ctx) {
		return s.recordContact(ctx, entry, operation, ctx.Err())
	}
	defer entry.gate.release()
	if wait := entry.gate.wait(s.clock.Now()); wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return s.recordContact(ctx, entry, operation, ctx.Err())
		}
	}
	if err := ctx.Err(); err != nil {
		return s.recordContact(ctx, entry, operation, err)
	}
	if entry.gate.cooling(s.clock.Now()) {
		return s.recordContact(ctx, entry, operation, &Error{Kind: ErrKindRateLimited, Op: operation, Msg: "indexer rate limit cooling down"})
	}
	entry.gate.advance(s.clock.Now(), entry.configuration.RateLimit)
	return s.callAndRecord(ctx, entry, operation, call)
}

func (s *Service) callAndRecord(ctx context.Context, entry *runtimeEntry, operation string, call func(context.Context) error) error {
	callCtx, cancel := context.WithTimeout(ctx, entry.configuration.Timeout)
	err := call(callCtx)
	if err == nil && callCtx.Err() != nil {
		err = callCtx.Err()
	}
	cancel()
	if KindOf(err) == ErrKindRateLimited {
		entry.gate.coolDown(s.clock.Now().Add(rateLimitCooldown))
	}
	return s.recordContact(ctx, entry, operation, err)
}

func (s *Service) recordContact(ctx context.Context, entry *runtimeEntry, operation string, err error) error {
	err = safeContactError(operation, err)
	health, reason := HealthHealthy, HealthReason("")
	if err != nil {
		health, reason = HealthDegraded, healthReason(err)
	}
	healthCtx, cancel := s.healthContext(ctx, entry.configuration.Timeout)
	defer cancel()
	type healthWriteResult struct {
		applied bool
		err     error
	}
	result := make(chan healthWriteResult, 1)
	go func() {
		applied, recordErr := s.repo.RecordHealth(healthCtx, entry.configuration.ID, entry.configuration.Revision, health, reason, s.clock.Now())
		result <- healthWriteResult{applied: applied, err: recordErr}
	}()
	// Health is bookkeeping: if only its write fails or runs past its own limit
	// while the caller still waits, keep the real outcome (dropping results
	// that did arrive made searches fail at random under database load). A
	// caller that already gave up still gets its context error.
	select {
	case write := <-result:
		if write.err != nil {
			if ctx.Err() != nil {
				return safeContactError(operation, ctx.Err())
			}
			log.Printf("indexer %q: recording health failed: %v", entry.configuration.Name, safeContactError(operation, write.err))
		}
	case <-healthCtx.Done():
		if ctx.Err() != nil {
			return safeContactError(operation, ctx.Err())
		}
		log.Printf("indexer %q: recording health timed out", entry.configuration.Name)
	}
	return err
}

func (s *Service) healthContext(ctx context.Context, configurationTimeout time.Duration) (context.Context, context.CancelFunc) {
	timeout := configurationTimeout
	if timeout > healthWriteTimeout {
		timeout = healthWriteTimeout
	}
	return context.WithTimeout(ctx, timeout)
}

func (g *rateGate) allow(now time.Time, limit time.Duration) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.next.IsZero() && now.Before(g.next) {
		return false
	}
	g.next = now.Add(limit)
	return true
}

func newRateGate() *rateGate {
	g := &rateGate{turn: make(chan struct{}, 1)}
	g.turn <- struct{}{}
	return g
}

func (g *rateGate) acquire(ctx context.Context) bool {
	select {
	case <-g.turn:
		return true
	case <-ctx.Done():
		return false
	}
}

func (g *rateGate) tryAcquire() bool {
	select {
	case <-g.turn:
		return true
	default:
		return false
	}
}

func (g *rateGate) release() { g.turn <- struct{}{} }

func (g *rateGate) cooling(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return now.Before(g.coolUntil)
}

func (g *rateGate) coolDown(until time.Time) {
	g.mu.Lock()
	g.coolUntil = until
	g.mu.Unlock()
}

func (g *rateGate) wait(now time.Time) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.next.After(now) {
		return g.next.Sub(now)
	}
	return 0
}

func (g *rateGate) advance(now time.Time, limit time.Duration) {
	g.mu.Lock()
	g.next = now.Add(limit)
	g.mu.Unlock()
}

func safeContactError(operation string, err error) error {
	if err == nil {
		return nil
	}
	kind := KindOf(err)
	if errors.Is(err, context.Canceled) {
		kind = ErrKindCancelled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		kind = ErrKindTimeout
	}
	if kind == ErrKindInternal {
		kind = ErrKindUnavailable
	}
	return &Error{Kind: kind, Op: operation, Msg: safeContactMessage(kind)}
}

func healthReason(err error) HealthReason {
	switch KindOf(err) {
	case ErrKindTimeout:
		return HealthReasonTimeout
	case ErrKindUnauthorized:
		return HealthReasonUnauthorized
	case ErrKindRateLimited:
		return HealthReasonRateLimited
	case ErrKindMalformed:
		return HealthReasonMalformed
	case ErrKindCancelled:
		return HealthReasonCancelled
	case ErrKindInvalidConfiguration:
		return HealthReasonInvalidConfiguration
	default:
		return HealthReasonUnavailable
	}
}

func safeContactMessage(kind ErrorKind) string {
	switch kind {
	case ErrKindTimeout:
		return "request timed out"
	case ErrKindUnauthorized:
		return "authorization failed"
	case ErrKindRateLimited:
		return "rate limit reached"
	case ErrKindMalformed:
		return "malformed response"
	case ErrKindCancelled:
		return "request cancelled"
	case ErrKindInvalidConfiguration:
		return "invalid indexer configuration"
	default:
		return "request unavailable"
	}
}

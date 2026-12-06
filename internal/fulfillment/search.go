package fulfillment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

const reservoirFreshFor = 6 * time.Hour

// SearchResult is the durable projection produced by a bounded strategy run.
type SearchResult struct {
	Run       *SearchRun                 `json:"run"`
	Attempts  []*SearchQueryAttempt      `json:"attempts"`
	Reservoir []*CandidateReservoirEntry `json:"reservoir"`
	Refreshed bool                       `json:"refreshed"`
}

// SearchService owns discovery only. It deliberately cannot create download
// attempts or inspect downloader health.
type SearchService struct {
	repo                *Repository
	engine              *Engine
	indexers            *indexer.Service
	quality             *quality.Service
	clock               Clock
	reliability         *SourceReliabilityService
	persist             func(context.Context, *Intent, indexer.Policy, int64, *SearchQueryAttempt, []indexer.Torrent, bool) (accepted, healthy bool, err error)
	beforePersistCommit func(context.Context)
	resolveTarget       TargetResolver
}

// TargetResolver enriches the base target built from an intent.
type TargetResolver func(ctx context.Context, intent *Intent, target *indexer.Target) error

type storedIdentityKey struct{}

// WithStoredIdentity marks ctx so target resolvers use stored identity
// metadata and never fetch it.
func WithStoredIdentity(ctx context.Context) context.Context {
	return context.WithValue(ctx, storedIdentityKey{}, true)
}

func StoredIdentityOnly(ctx context.Context) bool {
	only, _ := ctx.Value(storedIdentityKey{}).(bool)
	return only
}

func (s *SearchService) SetTargetResolver(f TargetResolver) {
	s.resolveTarget = f
}

func NewSearchService(repo *Repository, engine *Engine, managed *indexer.Service, qualityService *quality.Service, clock Clock, reliabilityPolicy SourceReliabilityPolicy) (*SearchService, error) {
	if clock == nil {
		clock = RealClock{}
	}
	reliability, err := NewSourceReliabilityService(repo, clock, reliabilityPolicy)
	if err != nil {
		return nil, err
	}
	s := &SearchService{repo: repo, engine: engine, indexers: managed, quality: qualityService, clock: clock, reliability: reliability}
	s.persist = s.persistSearchOutcome
	return s, nil
}

// Search starts one fulfillment-owned search run. It runs every primary query
// of the intent's search plan and the broaden stage only when no accepted
// candidate has a healthy swarm, stopping there at the first one that does: a
// poorly seeded hit keeps looking for a better release. Existing fresh pool
// entries are retained; callers that need a contact regardless use Refresh.
func (s *SearchService) Search(ctx context.Context, intentID int64, trigger SearchTrigger, actor Actor, idempotencyKey string) (*SearchResult, error) {
	return s.search(ctx, intentID, trigger, actor, idempotencyKey, false, false)
}

// SearchUpgrade runs the same discovery for a fulfilled intent without ever
// changing the intent's state, also on failure or cancellation, so its current
// file stays the truth. It stops early once the intent leaves fulfilled.
func (s *SearchService) SearchUpgrade(ctx context.Context, intentID int64, trigger SearchTrigger, actor Actor, idempotencyKey string) (*SearchResult, error) {
	return s.search(ctx, intentID, trigger, actor, idempotencyKey, false, true)
}

// Refresh repeats discovery only when the persisted reservoir is stale unless
// callers explicitly use a new search run through Search.
func (s *SearchService) Refresh(ctx context.Context, intentID int64, trigger SearchTrigger, actor Actor, idempotencyKey string) (*SearchResult, error) {
	entries, err := s.repo.ListReservoirByIntent(intentID)
	if err != nil {
		return nil, err
	}
	intent, err := s.repo.GetIntent(intentID)
	if err != nil {
		return nil, err
	}
	profile, err := s.quality.Get(intent.QualityProfileID)
	if err != nil {
		return nil, err
	}
	if profile == nil {
		return nil, fmt.Errorf("quality profile %d not found", intent.QualityProfileID)
	}
	lastSeen := time.Time{}
	policyCurrent := len(entries) > 0
	for _, entry := range entries {
		if entry.LastSeenAt.After(lastSeen) {
			lastSeen = entry.LastSeenAt
		}
		if entry.PolicyVersion != profile.PolicyVersion {
			policyCurrent = false
		}
	}
	if !policyCurrent {
		policy, err := s.policy(ctx, intent)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrSearchConfiguration, err)
		}
		if err := s.reevaluateReservoir(ctx, intent.ID, policy); err != nil {
			return nil, err
		}
	}
	if policyCurrent && !lastSeen.IsZero() && s.clock.Now().Sub(lastSeen) < reservoirFreshFor {
		return &SearchResult{Reservoir: entries}, nil
	}
	return s.search(ctx, intentID, trigger, actor, idempotencyKey, true, false)
}

// ReRankStale re-scores every reservoir whose policy version is behind its
// profile, offline and idempotently: stored provenance is re-evaluated without
// contacting an indexer or TMDb.
func (s *SearchService) ReRankStale(ctx context.Context) (int, error) {
	ctx = WithStoredIdentity(ctx)
	if s.repo == nil || s.quality == nil {
		return 0, errors.New("fulfillment search unavailable")
	}
	intents, err := s.repo.ListIntents()
	if err != nil {
		return 0, err
	}
	reRanked := 0
	for _, intent := range intents {
		if err := ctx.Err(); err != nil {
			return reRanked, err
		}
		profile, err := s.quality.Get(intent.QualityProfileID)
		if err != nil {
			return reRanked, err
		}
		if profile == nil {
			continue
		}
		entries, err := s.repo.ListReservoirByIntent(intent.ID)
		if err != nil {
			return reRanked, err
		}
		stale := false
		for _, entry := range entries {
			if entry.PolicyVersion != profile.PolicyVersion {
				stale = true
				break
			}
		}
		if !stale {
			continue
		}
		policy, err := s.policy(ctx, intent)
		if err != nil {
			return reRanked, err
		}
		if err := s.reevaluateReservoir(ctx, intent.ID, policy); err != nil {
			return reRanked, err
		}
		reRanked++
	}
	return reRanked, nil
}

func (s *SearchService) reevaluateReservoir(ctx context.Context, intentID int64, policy indexer.Policy) error {
	return s.repo.WithTxContext(ctx, func(tx *Repository) error {
		entries, err := tx.ListReservoirByIntent(intentID)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if entry.PolicyVersion == policy.Version {
				continue
			}
			evaluation := indexer.PolicyEvaluation{
				PolicyVersion: policy.Version,
				Accepted:      false,
				Rejections:    []string{"raw_provenance_not_normalizable"},
				Components:    []indexer.ScoreComponent{},
			}
			var provenance []indexer.Torrent
			if json.Unmarshal([]byte(entry.Raw), &provenance) == nil {
				for _, candidate := range indexer.NormalizeCandidates(provenance) {
					if candidate.InfoHash == entry.InfoHash {
						parsed, err := indexer.EncodeParsedRelease(candidate)
						if err != nil {
							return err
						}
						entry.Parsed = parsed
						if err := refreshCandidateParsed(tx, entry.SourceCandidateID, parsed); err != nil {
							return err
						}
						evaluation = indexer.EvaluatePolicy(candidate, policy)
						if s.reliability != nil {
							if err := s.reliability.ApplyWithRepository(tx, &evaluation, provenanceSources(candidate.Provenance), []byte(entry.Raw), entry.Parsed); err != nil {
								return err
							}
						}
						break
					}
				}
			}
			evidence, err := json.Marshal(evaluation)
			if err != nil {
				return err
			}
			entry.PolicyEvidence = evidence
			entry.Accepted = evaluation.Accepted
			entry.RejectReason = strings.Join(evaluation.Rejections, ",")
			entry.Score = evaluation.Total
			entry.PolicyVersion = evaluation.PolicyVersion
			if err := tx.UpsertReservoirEntry(entry); err != nil {
				return err
			}
		}
		return tx.ReRankReservoirContext(ctx, intentID)
	})
}

func refreshCandidateParsed(tx *Repository, candidateID int64, parsed []byte) error {
	if candidateID == 0 {
		return nil
	}
	release, err := tx.GetCandidate(candidateID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	release.Parsed = parsed
	return tx.UpdateCandidate(release)
}

// History reloads the durable query provenance and current ranked pool after a
// process restart without contacting an indexer.
func (s *SearchService) History(intentID int64) (*SearchResult, error) {
	if _, err := s.repo.GetIntent(intentID); err != nil {
		return nil, err
	}
	attempts, err := s.repo.ListQueryAttemptsByIntent(intentID)
	if err != nil {
		return nil, err
	}
	reservoir, err := s.repo.ListReservoirByIntent(intentID)
	if err != nil {
		return nil, err
	}
	return &SearchResult{Attempts: attempts, Reservoir: reservoir}, nil
}

func (s *SearchService) search(ctx context.Context, intentID int64, trigger SearchTrigger, actor Actor, idempotencyKey string, refreshed, upgrade bool) (*SearchResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.repo == nil || s.engine == nil || s.indexers == nil || s.quality == nil {
		return nil, errors.New("fulfillment search unavailable")
	}
	intent, err := s.repo.GetIntent(intentID)
	if err != nil {
		return nil, err
	}
	firstQuery := intentPlan(intent, baseTarget(intent)).firstQuery()
	run, created, err := s.engine.CreateSearchRunWithStatus(CreateSearchRunCommand{IntentID: intent.ID, Trigger: trigger, Query: firstQuery, Actor: actor, IdempotencyKey: idempotencyKey, Upgrade: upgrade})
	if err != nil {
		return nil, err
	}
	if !created {
		if run.State == SearchRunning {
			run, err = s.engine.ReconcileInterruptedSearchRun(run.ID, actor)
			if err != nil {
				return nil, err
			}
		}
		return s.persistedResult(run.ID, intent.ID, refreshed)
	}
	policy, err := s.policy(ctx, intent)
	if err != nil {
		return nil, s.fail(run.ID, intent.ID, actor, upgrade, fmt.Errorf("%w: %v", ErrSearchConfiguration, err))
	}

	result := &SearchResult{Run: run, Attempts: []*SearchQueryAttempt{}, Refreshed: refreshed}
	plan := intentPlan(intent, policy.Target)
	category := categoryFor(intent.MediaType)
	sequence := 0
	accepted, healthy := false, false
	hadSuccessfulContact := false
	for stageIndex, stage := range [][]plannedQuery{plan.primary, plan.broaden} {
		if healthy {
			break
		}
		for queryIndex, query := range stage {
			if err := ctx.Err(); err != nil {
				s.cancel(run.ID, intent.ID, actor, upgrade)
				return s.cancelledResult(result, intent.ID)
			}
			if err := s.ensureSearchActive(intent.ID, upgrade); err != nil {
				s.cancel(run.ID, intent.ID, actor, upgrade)
				return s.cancelledResult(result, intent.ID)
			}
			options := query.options
			options.Category = category
			started := s.clock.Now()
			torrents, outcomes, searchErr := s.indexers.SearchAllRawPaced(ctx, query.text, options)
			finished := s.clock.Now()
			if err := ctx.Err(); err != nil || indexer.KindOf(searchErr) == indexer.ErrKindCancelled {
				s.cancel(run.ID, intent.ID, actor, upgrade)
				return s.cancelledResult(result, intent.ID)
			}
			if searchErr == nil && len(outcomes) == 0 && options.Page > 1 {
				continue
			}
			sequence++
			action, stopOnAccept := nextAction(stageIndex, queryIndex == len(stage)-1, healthy, len(plan.broaden) > 0)
			attempt := &SearchQueryAttempt{SearchRunID: run.ID, Sequence: sequence, Query: query.text, Category: category, Page: options.Page,
				Indexers: outcomeNames(outcomes), Sources: outcomeSources(outcomes), DurationMS: finished.Sub(started).Milliseconds(), Errors: outcomeErrors(outcomes),
				CandidateCount: len(indexer.NormalizeCandidates(torrents)), NextAction: action, StartedAt: started, FinishedAt: finished,
				Observations: []*SearchCandidateObservation{}}
			if searchErr != nil && len(torrents) == 0 {
				err := s.repo.WithTxContext(ctx, func(tx *Repository) error {
					if err := ctx.Err(); err != nil {
						return err
					}
					return tx.CreateQueryAttempt(attempt)
				})
				if errors.Is(err, context.Canceled) {
					s.cancel(run.ID, intent.ID, actor, upgrade)
					return s.cancelledResult(result, intent.ID)
				}
				if err != nil {
					return nil, s.fail(run.ID, intent.ID, actor, upgrade, err)
				}
				result.Attempts = append(result.Attempts, attempt)
				continue
			}
			hadSuccessfulContact = true
			found, foundHealthy, err := s.persist(ctx, intent, policy, run.ID, attempt, torrents, stopOnAccept)
			if errors.Is(err, context.Canceled) {
				s.cancel(run.ID, intent.ID, actor, upgrade)
				return s.cancelledResult(result, intent.ID)
			}
			if err != nil {
				return nil, s.fail(run.ID, intent.ID, actor, upgrade, err)
			}
			result.Attempts = append(result.Attempts, attempt)
			if errors.Is(ctx.Err(), context.Canceled) {
				s.cancel(run.ID, intent.ID, actor, upgrade)
				return s.cancelledResult(result, intent.ID)
			}
			accepted, healthy = accepted || found, healthy || foundHealthy
			if foundHealthy && stopOnAccept {
				break
			}
		}
	}
	planned := len(plan.primary)+len(plan.broaden) > 0
	return s.complete(run.ID, intent.ID, actor, upgrade, accepted, !hadSuccessfulContact && planned, result)
}

// Observe records releases that reached ArrGo without a query, such as an
// autobrr push, as one completed search run of the intent, through the same
// policy evaluation and reservoir a search uses. A repeated idempotency key
// replays the persisted run.
func (s *SearchService) Observe(ctx context.Context, intentID int64, trigger SearchTrigger, actor Actor, idempotencyKey string, sources []SourceReference, torrents []indexer.Torrent) (*SearchResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.repo == nil || s.engine == nil || s.quality == nil || len(torrents) == 0 {
		return nil, errors.New("fulfillment observation unavailable")
	}
	intent, err := s.repo.GetIntent(intentID)
	if err != nil {
		return nil, err
	}
	query := torrents[0].Name
	run, created, err := s.engine.CreateSearchRunWithStatus(CreateSearchRunCommand{IntentID: intent.ID, Trigger: trigger, Query: query, Actor: actor, IdempotencyKey: idempotencyKey})
	if err != nil {
		return nil, err
	}
	if !created {
		if run.State == SearchRunning {
			if run, err = s.engine.ReconcileInterruptedSearchRun(run.ID, actor); err != nil {
				return nil, err
			}
		}
		return s.persistedResult(run.ID, intent.ID, false)
	}
	policy, err := s.policy(ctx, intent)
	if err != nil {
		return nil, s.fail(run.ID, intent.ID, actor, false, fmt.Errorf("%w: %v", ErrSearchConfiguration, err))
	}
	names := make([]string, 0, len(sources))
	for _, source := range sources {
		names = append(names, source.Name)
	}
	now := s.clock.Now()
	attempt := &SearchQueryAttempt{SearchRunID: run.ID, Sequence: 1, Query: query, Category: categoryFor(intent.MediaType), Indexers: names, Sources: sources,
		Errors: map[string]string{}, CandidateCount: len(indexer.NormalizeCandidates(torrents)), NextAction: "none", StartedAt: now, FinishedAt: now,
		Observations: []*SearchCandidateObservation{}}
	accepted, _, err := s.persist(ctx, intent, policy, run.ID, attempt, torrents, false)
	if errors.Is(err, context.Canceled) {
		s.cancel(run.ID, intent.ID, actor, false)
		return s.cancelledResult(&SearchResult{Run: run, Attempts: []*SearchQueryAttempt{}}, intent.ID)
	}
	if err != nil {
		return nil, s.fail(run.ID, intent.ID, actor, false, err)
	}
	return s.complete(run.ID, intent.ID, actor, false, accepted, false, &SearchResult{Run: run, Attempts: []*SearchQueryAttempt{attempt}})
}

// complete closes a search run and releases its intent back to wanted with a
// reason that tells whether the run left accepted candidates.
func (s *SearchService) complete(runID, intentID int64, actor Actor, upgrade, accepted, failed bool, result *SearchResult) (*SearchResult, error) {
	to, reason, message := SearchCompleted.State(), ReasonSearchCompleted, ""
	if failed {
		to, reason, message = SearchFailed.State(), ReasonSearchFailed, "all indexer contacts failed"
	}
	completedRun, _, err := s.engine.ApplySearchRunTransition(TransitionCommand{EntityID: runID, To: to, Reason: reason, Actor: actor, FinishedAt: s.clock.Now(), ErrorMsg: message})
	if err != nil {
		return nil, s.fail(runID, intentID, actor, upgrade, err)
	}
	result.Run = completedRun
	intentReason := ReasonCandidatesReady
	if !accepted {
		intentReason = ReasonSearchEmpty
	}
	if failed {
		intentReason = ReasonSearchFailed
	}
	if !upgrade {
		if _, _, err := s.engine.ApplyIntentTransition(TransitionCommand{EntityID: intentID, To: IntentWanted.State(), Reason: intentReason, Actor: actor}); err != nil {
			return nil, s.fail(runID, intentID, actor, upgrade, err)
		}
	}
	result.Reservoir, err = s.repo.ListReservoirByIntent(intentID)
	if err != nil {
		return nil, s.fail(runID, intentID, actor, upgrade, err)
	}
	return result, nil
}

func (s *SearchService) persistedResult(runID, intentID int64, refreshed bool) (*SearchResult, error) {
	run, err := s.repo.GetSearchRun(runID)
	if err != nil {
		return nil, err
	}
	attempts, err := s.repo.ListQueryAttemptsBySearchRun(runID)
	if err != nil {
		return nil, err
	}
	reservoir, err := s.repo.ListReservoirByIntent(intentID)
	if err != nil {
		return nil, err
	}
	return &SearchResult{Run: run, Attempts: attempts, Reservoir: reservoir, Refreshed: refreshed}, nil
}

func (s *SearchService) fail(runID, intentID int64, actor Actor, upgrade bool, original error) error {
	now := s.clock.Now()
	_, _, _ = s.engine.ApplySearchRunTransition(TransitionCommand{EntityID: runID, To: SearchFailed.State(), Reason: ReasonSearchFailed, Actor: actor, FinishedAt: now, ErrorMsg: "search persistence or finalization failed"})
	if upgrade {
		return original
	}
	_, _, _ = s.engine.ApplyIntentTransition(TransitionCommand{EntityID: intentID, To: IntentWanted.State(), Reason: ReasonSearchFailed, Actor: actor})
	return original
}

func (s *SearchService) cancelledResult(result *SearchResult, intentID int64) (*SearchResult, error) {
	entries, err := s.repo.ListReservoirByIntent(intentID)
	if err != nil {
		return nil, err
	}
	result.Reservoir = entries
	return result, context.Canceled
}

func (s *SearchService) cancel(runID, intentID int64, actor Actor, upgrade bool) {
	_, _, _ = s.engine.ApplySearchRunTransition(TransitionCommand{EntityID: runID, To: SearchCancelled.State(), Reason: ReasonSearchCancelled, Actor: actor, FinishedAt: s.clock.Now()})
	if upgrade {
		return
	}
	intent, err := s.repo.GetIntent(intentID)
	if err == nil && intent.State != IntentCancelled && intent.State != IntentFulfilled {
		_, _, _ = s.engine.ApplyIntentTransition(TransitionCommand{EntityID: intentID, To: IntentWanted.State(), Reason: ReasonSearchCancelled, Actor: actor})
	}
}

func (s *SearchService) ensureSearchActive(intentID int64, upgrade bool) error {
	intent, err := s.repo.GetIntent(intentID)
	if err != nil {
		return err
	}
	if intent.State == IntentCancelled || (upgrade && intent.State != IntentFulfilled) {
		return context.Canceled
	}
	return nil
}

func (s *SearchService) policy(ctx context.Context, intent *Intent) (indexer.Policy, error) {
	profile, err := s.quality.Get(intent.QualityProfileID)
	if err != nil {
		return indexer.Policy{}, err
	}
	if profile == nil {
		return indexer.Policy{}, fmt.Errorf("quality profile %d not found", intent.QualityProfileID)
	}
	policy := profile.EvaluationPolicy()
	policy.EvaluatedAt = s.clock.Now()
	target, err := intentTarget(ctx, intent, s.resolveTarget)
	if err != nil {
		return indexer.Policy{}, err
	}
	policy.Target = target
	return policy, nil
}

func intentTarget(ctx context.Context, intent *Intent, resolve TargetResolver) (*indexer.Target, error) {
	target := baseTarget(intent)
	if target != nil && resolve != nil {
		if err := resolve(ctx, intent, target); err != nil {
			return nil, err
		}
	}
	return target, nil
}

func baseTarget(intent *Intent) *indexer.Target {
	switch intent.MediaType {
	case MediaTypeEpisode:
		target := &indexer.Target{Kind: indexer.TargetEpisode, Titles: []string{episodeShowTitle(intent)}, Year: intent.Year, TmdbID: showIDFromExternalKey(intent.ExternalKey)}
		target.Season, target.Episode, _ = intentEpisode(intent.ExternalKey)
		return target
	case MediaTypeMovie:
		return &indexer.Target{Kind: indexer.TargetMovie, Titles: []string{strings.TrimSpace(intent.Title)}, Year: intent.Year, TmdbID: showIDFromExternalKey(intent.ExternalKey)}
	}
	return nil
}

func intentPlan(intent *Intent, target *indexer.Target) searchPlan {
	if target == nil {
		target = &indexer.Target{Titles: []string{strings.TrimSpace(intent.Title)}, Year: intent.Year}
	}
	return planSearch(*target)
}

func episodeShowTitle(intent *Intent) string {
	title := strings.TrimSpace(intent.Title)
	if cut := strings.LastIndex(title, " S"); cut > 0 {
		return strings.TrimSpace(title[:cut])
	}
	return title
}

func (s *SearchService) persistSearchOutcome(ctx context.Context, intent *Intent, policy indexer.Policy, runID int64, attempt *SearchQueryAttempt, torrents []indexer.Torrent, stopOnAccept bool) (bool, bool, error) {
	normalized := indexer.NormalizeCandidates(torrents)
	accepted, healthy := false, false
	if s.reliability != nil {
		if err := s.reliability.RecordEligibleOutcomes(); err != nil {
			return false, false, err
		}
	}
	err := s.repo.WithTxContext(ctx, func(tx *Repository) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := tx.CreateQueryAttempt(attempt); err != nil {
			return err
		}
		for _, candidate := range normalized {
			if err := ctx.Err(); err != nil {
				return err
			}
			if candidate.InfoHash == "" {
				continue
			} // provenance count retains invalid-BTIH observations.
			evaluation := indexer.EvaluatePolicy(candidate, policy)
			parsedForReliability, err := json.Marshal(struct {
				Release any `json:"release"`
			}{Release: candidate.Parsed})
			if err != nil {
				return err
			}
			rawForReliability, err := json.Marshal(candidate.Provenance)
			if err != nil {
				return err
			}
			if s.reliability != nil {
				if err := s.reliability.ApplyWithRepository(tx, &evaluation, provenanceSources(candidate.Provenance), rawForReliability, parsedForReliability); err != nil {
					return err
				}
			}
			if evaluation.Accepted {
				accepted = true
				healthy = healthy || evaluation.HealthySwarm()
			}
			parsed, err := indexer.EncodeParsedRelease(candidate)
			if err != nil {
				return err
			}
			raw, err := json.Marshal(candidate.Provenance)
			if err != nil {
				return err
			}
			evidence, err := json.Marshal(evaluation)
			if err != nil {
				return err
			}
			first := candidate.Provenance[0]
			observation := &SearchCandidateObservation{QueryAttemptID: attempt.ID, InfoHash: candidate.InfoHash,
				Indexers: provenanceIndexerList(candidate.Provenance), Sources: provenanceSources(candidate.Provenance), Parsed: parsed, Raw: string(raw), PolicyEvidence: evidence,
				Accepted: evaluation.Accepted, RejectReason: strings.Join(evaluation.Rejections, ","), Score: evaluation.Total, ObservedAt: attempt.FinishedAt}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := tx.CreateSearchCandidateObservation(observation); err != nil {
				return err
			}
			attempt.Observations = append(attempt.Observations, observation)
			release := &ReleaseCandidate{SearchRunID: runID, InfoHash: candidate.InfoHash, Indexer: provenanceIndexers(candidate.Provenance),
				Sources: provenanceSources(candidate.Provenance),
				Title:   first.Name, SizeBytes: first.SizeBytes, Seeds: first.Seeds, Peers: first.Leeches, Parsed: parsed, Raw: string(raw),
				Accepted: evaluation.Accepted, RejectReason: strings.Join(evaluation.Rejections, ","), Score: evaluation.Total}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := tx.CreateCandidate(release); err != nil {
				if !errors.Is(err, ErrDuplicate) {
					return err
				}
				release, err = tx.GetCandidateBySearchRunHash(runID, candidate.InfoHash)
				if err != nil {
					return err
				}
				release.Indexer, release.Sources, release.Title, release.SizeBytes = provenanceIndexers(candidate.Provenance), provenanceSources(candidate.Provenance), first.Name, first.SizeBytes
				release.Seeds, release.Peers, release.Parsed, release.Raw = first.Seeds, first.Leeches, parsed, string(raw)
				release.Accepted, release.RejectReason, release.Score = evaluation.Accepted, strings.Join(evaluation.Rejections, ","), evaluation.Total
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := tx.UpdateCandidate(release); err != nil {
					return err
				}
			}
			now := s.clock.Now()
			entry := &CandidateReservoirEntry{IntentID: intent.ID, InfoHash: candidate.InfoHash, SourceCandidateID: release.ID, Title: first.Name,
				Indexers: provenanceIndexerList(candidate.Provenance), Sources: provenanceSources(candidate.Provenance), Parsed: parsed, Raw: string(raw), PolicyEvidence: evidence,
				Accepted: evaluation.Accepted, RejectReason: strings.Join(evaluation.Rejections, ","), Score: evaluation.Total,
				PolicyVersion: evaluation.PolicyVersion, FirstSeenAt: now, LastSeenAt: now}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := tx.UpsertReservoirEntry(entry); err != nil {
				return err
			}
		}
		if healthy && stopOnAccept {
			attempt.NextAction = "stop_accepted_candidate"
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := tx.UpdateQueryAttemptNextAction(attempt.ID, attempt.NextAction); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := tx.ReRankReservoirContext(ctx, intent.ID); err != nil {
			return err
		}
		if s.beforePersistCommit != nil {
			s.beforePersistCommit(ctx)
		}
		return ctx.Err()
	})
	return accepted, healthy, err
}

func categoryFor(mediaType MediaType) string {
	if mediaType == MediaTypeMovie {
		return indexer.CategoryMovies
	}
	return indexer.CategoryTV
}

func nextAction(stageIndex int, lastInStage, accepted, canBroaden bool) (string, bool) {
	switch {
	case stageIndex == 0 && !lastInStage:
		return "next_query", false
	case accepted:
		return "stop_accepted_candidate", true
	case stageIndex == 0 && canBroaden:
		return "broaden", true
	case lastInStage:
		return "none", true
	}
	return "next_query", true
}

func outcomeNames(outcomes []indexer.SearchOutcome) []string {
	names := make([]string, 0, len(outcomes))
	for _, outcome := range outcomes {
		names = append(names, outcome.Name)
	}
	sort.Strings(names)
	return names
}

func outcomeErrors(outcomes []indexer.SearchOutcome) map[string]string {
	errs := map[string]string{}
	for _, outcome := range outcomes {
		if outcome.Err != nil {
			errs[outcome.Name] = string(indexer.KindOf(outcome.Err))
		}
	}
	return errs
}

func outcomeSources(outcomes []indexer.SearchOutcome) []SourceReference {
	sources := make([]SourceReference, 0, len(outcomes))
	for _, outcome := range outcomes {
		sources = append(sources, SourceReference{ConfigurationID: outcome.ConfigurationID, Name: outcome.Name, Kind: outcome.Kind})
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].ConfigurationID < sources[j].ConfigurationID })
	return sources
}

func provenanceSources(provenance []indexer.Torrent) []SourceReference {
	sources := make([]SourceReference, 0, len(provenance))
	seen := map[string]struct{}{}
	for _, torrent := range provenance {
		key := fmt.Sprintf("%d\x00%s\x00%s", torrent.SourceConfigurationID, torrent.SourceName, torrent.Source)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		sources = append(sources, SourceReference{ConfigurationID: torrent.SourceConfigurationID, Name: torrent.SourceName, Kind: torrent.Source})
	}
	sort.Slice(sources, func(i, j int) bool {
		if sources[i].ConfigurationID != sources[j].ConfigurationID {
			return sources[i].ConfigurationID < sources[j].ConfigurationID
		}
		if sources[i].Name != sources[j].Name {
			return sources[i].Name < sources[j].Name
		}
		return sources[i].Kind < sources[j].Kind
	})
	return sources
}

func provenanceIndexerList(provenance []indexer.Torrent) []string {
	seen := map[string]struct{}{}
	for _, torrent := range provenance {
		if torrent.Source != "" {
			seen[torrent.Source] = struct{}{}
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func provenanceIndexers(provenance []indexer.Torrent) string {
	return strings.Join(provenanceIndexerList(provenance), ",")
}

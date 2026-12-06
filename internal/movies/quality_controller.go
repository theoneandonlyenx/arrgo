package movies

import (
	"encoding/json"
	"fmt"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

// QualityController is the only movie path that turns a ranked reservoir entry
// into an initial or upgrade attempt. It refuses stale profile evaluation and
// records an explainable decision before touching the fulfillment engine.
type QualityController struct {
	movies      *Repository
	fulfillment *fulfillment.Repository
	engine      *fulfillment.Engine
	quality     *quality.Service
}

func NewQualityController(movies *Repository, repo *fulfillment.Repository, engine *fulfillment.Engine, profiles *quality.Service) (*QualityController, error) {
	if movies == nil || repo == nil || engine == nil || profiles == nil {
		return nil, fmt.Errorf("movie quality controller requires repositories, engine, and profiles")
	}
	return &QualityController{movies: movies, fulfillment: repo, engine: engine, quality: profiles}, nil
}

// SelectCandidate implements fulfillment's policy-owned selection boundary.
// The movie projection supplies the current imported version required for a
// safe upgrade comparison.
func (c *QualityController) SelectCandidate(intentID int64, entry *fulfillment.CandidateReservoirEntry, actor fulfillment.Actor, idempotencyKey string) (*fulfillment.DownloadAttempt, error) {
	movie, err := c.movies.GetByFulfillmentIntentID(intentID)
	if err != nil {
		return nil, err
	}
	if movie == nil {
		return nil, fmt.Errorf("movie fulfillment intent %d has no movie projection", intentID)
	}
	attempt, decision, err := c.Select(movie.ID, entry, actor, idempotencyKey)
	if err != nil {
		return nil, err
	}
	if attempt == nil {
		return nil, fmt.Errorf("%w: movie candidate rejected: %s", fulfillment.ErrCandidateRefused, decision.Reason)
	}
	return attempt, nil
}

// Select creates a pending attempt only after the profile version and current
// version comparison agree. The downloader add remains fulfillment-controller
// ownership; this prevents duplicate active attempts at the domain boundary.
func (c *QualityController) Select(movieID int, entry *fulfillment.CandidateReservoirEntry, actor fulfillment.Actor, idempotencyKey string) (*fulfillment.DownloadAttempt, UpgradeDecision, error) {
	movie, err := c.movies.Get(movieID)
	if err != nil {
		return nil, UpgradeDecision{}, fmt.Errorf("get movie: %w", err)
	}
	if movie == nil {
		return nil, UpgradeDecision{}, fmt.Errorf("get movie: id %d not found", movieID)
	}
	if movie.FulfillmentIntentID == 0 || entry == nil || entry.IntentID != movie.FulfillmentIntentID {
		return nil, UpgradeDecision{Reason: "candidate_not_for_movie"}, nil
	}
	profile, err := c.quality.Get(movie.QualityProfileID)
	if err != nil {
		return nil, UpgradeDecision{}, err
	}
	if profile == nil {
		return nil, UpgradeDecision{Reason: "profile_missing"}, nil
	}
	if entry.PolicyVersion != profile.PolicyVersion || !entry.Accepted {
		return nil, UpgradeDecision{Reason: "profile_recheck_required", Details: []string{"candidate was not accepted by the current profile revision"}}, nil
	}
	parsed, err := indexer.DecodeParsedRelease(entry.Parsed)
	if err != nil {
		return nil, UpgradeDecision{Reason: "candidate_quality_unknown"}, nil
	}
	var evaluation indexer.PolicyEvaluation
	if json.Unmarshal(entry.PolicyEvidence, &evaluation) != nil || evaluation.QualityID == 0 {
		return nil, UpgradeDecision{Reason: "profile_recheck_required", Details: []string{"candidate has no evaluated quality"}}, nil
	}
	candidateQuality, _ := quality.GetQualityByID(evaluation.QualityID)
	current, err := c.movies.CurrentQualityVersion(movie.ID)
	if err != nil {
		return nil, UpgradeDecision{}, err
	}
	decision := EvaluateUpgrade(profile, current, candidateQuality.ID, parsed, indexer.FormatInput{OriginalLanguage: indexer.LanguageName(movie.OriginalLanguage)})
	if !decision.Wanted {
		return nil, decision, nil
	}
	intent, err := c.fulfillment.GetIntent(movie.FulfillmentIntentID)
	if err != nil {
		return nil, UpgradeDecision{}, err
	}
	if current != nil && intent.State == fulfillment.IntentFulfilled {
		selection := *entry
		selection.SelectedProfileID = profile.ID
		selection.SelectedProfileVersion = profile.PolicyVersion
		attempt, err := c.engine.CreateQualityUpgradeSuccessor(intent.ID, &selection, actor, idempotencyKey)
		return attempt, decision, err
	}
	selection := *entry
	selection.SelectedProfileID = profile.ID
	selection.SelectedProfileVersion = profile.PolicyVersion
	attempt, err := c.engine.CreateControllerSuccessor(intent.ID, &selection, actor, idempotencyKey)
	return attempt, decision, err
}

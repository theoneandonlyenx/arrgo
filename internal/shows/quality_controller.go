package shows

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

// EpisodeQualityController is the only episode path that turns a ranked reservoir entry into an
// initial or upgrade attempt. It refuses stale profile evaluation and records an explainable
// decision before touching the fulfillment engine.
type EpisodeQualityController struct {
	shows       *Repository
	fulfillment *fulfillment.Repository
	engine      *fulfillment.Engine
	quality     *quality.Service
	notifier    Notifier
}

func NewEpisodeQualityController(shows *Repository, repo *fulfillment.Repository, engine *fulfillment.Engine, profiles *quality.Service, notifier Notifier) (*EpisodeQualityController, error) {
	if shows == nil || repo == nil || engine == nil || profiles == nil {
		return nil, fmt.Errorf("episode quality controller requires repositories, engine, and profiles")
	}
	return &EpisodeQualityController{shows: shows, fulfillment: repo, engine: engine, quality: profiles, notifier: notifier}, nil
}

// SelectCandidate implements fulfillment's policy-owned selection boundary.
// The intent's external key resolves the show and episode for the wanted-set
// and upgrade comparison.
func (c *EpisodeQualityController) SelectCandidate(intentID int64, entry *fulfillment.CandidateReservoirEntry, actor fulfillment.Actor, idempotencyKey string) (*fulfillment.DownloadAttempt, error) {
	intent, err := c.fulfillment.GetIntent(intentID)
	if err != nil {
		return nil, err
	}
	if intent == nil {
		return nil, fmt.Errorf("episode quality controller: intent %d not found", intentID)
	}
	showID, season, episode, ok := ParseEpisodeKey(intent.ExternalKey)
	if !ok {
		return nil, fmt.Errorf("episode quality controller: intent %d is not episode-scoped", intentID)
	}
	attempt, decision, err := c.Select(showID, season, episode, entry, actor, idempotencyKey)
	if err != nil {
		return nil, err
	}
	if attempt == nil {
		return nil, fmt.Errorf("%w: episode candidate rejected: %s", fulfillment.ErrCandidateRefused, decision.Reason)
	}
	return attempt, nil
}

// Select creates a pending attempt only after the profile version, wanted-set,
// and current version comparison agree. The downloader add remains
// fulfillment-controller ownership; this prevents duplicate active attempts at
// the domain boundary.
func (c *EpisodeQualityController) Select(showID, season, episode int, entry *fulfillment.CandidateReservoirEntry, actor fulfillment.Actor, idempotencyKey string) (*fulfillment.DownloadAttempt, UpgradeDecision, error) {
	show, err := c.shows.GetByTmdbID(showID)
	if err != nil {
		return nil, UpgradeDecision{}, fmt.Errorf("get show: %w", err)
	}
	if show == nil {
		return nil, UpgradeDecision{}, fmt.Errorf("get show: tmdb id %d not found", showID)
	}
	if entry == nil || entry.IntentID == 0 {
		return nil, UpgradeDecision{Reason: "candidate_not_for_episode"}, nil
	}
	profile, err := c.quality.Get(show.QualityProfileID)
	if err != nil {
		return nil, UpgradeDecision{}, err
	}
	if profile == nil {
		return nil, UpgradeDecision{Reason: "profile_missing"}, nil
	}
	if entry.PolicyVersion != profile.PolicyVersion || !entry.Accepted {
		return nil, UpgradeDecision{Reason: "profile_recheck_required", Details: []string{"candidate was not accepted by the current profile revision"}}, nil
	}
	parsed, ok := decodeCandidateRelease(entry.Parsed)
	if !ok {
		return nil, UpgradeDecision{Reason: "candidate_quality_unknown"}, nil
	}
	if unwanted := c.unwantedEpisode(show, season, episode, parsed); unwanted != "" {
		return nil, UpgradeDecision{Reason: "pack_contains_unwanted", Details: []string{unwanted}}, nil
	}
	entry, parsed, err = c.resolveCoverageWinner(show, season, episode, profile.PolicyVersion, entry, parsed)
	if err != nil {
		return nil, UpgradeDecision{}, err
	}
	var evaluation indexer.PolicyEvaluation
	if json.Unmarshal(entry.PolicyEvidence, &evaluation) != nil || evaluation.QualityID == 0 {
		return nil, UpgradeDecision{Reason: "profile_recheck_required", Details: []string{"candidate has no evaluated quality"}}, nil
	}
	candidateQuality, _ := quality.GetQualityByID(evaluation.QualityID)
	current, err := c.shows.CurrentEpisodeQualityVersion(entry.IntentID)
	if err != nil {
		return nil, UpgradeDecision{}, err
	}
	decision := EvaluateUpgrade(profile, current, candidateQuality.ID, parsed, indexer.FormatInput{OriginalLanguage: indexer.LanguageName(show.OriginalLanguage)})
	if !decision.Wanted {
		return nil, decision, nil
	}
	selection := *entry
	selection.SelectedProfileID = profile.ID
	selection.SelectedProfileVersion = profile.PolicyVersion
	var attempt *fulfillment.DownloadAttempt
	if current != nil {
		intent, err := c.fulfillment.GetIntent(entry.IntentID)
		if err != nil {
			return nil, UpgradeDecision{}, err
		}
		if intent.State == fulfillment.IntentFulfilled {
			attempt, err = c.engine.CreateQualityUpgradeSuccessor(entry.IntentID, &selection, actor, idempotencyKey)
			if err != nil {
				return nil, decision, err
			}
			c.notifyGrab(show, season, episode, candidateQuality, parsed, attempt)
			return attempt, decision, nil
		}
	}
	attempt, err = c.engine.CreateControllerSuccessor(entry.IntentID, &selection, actor, idempotencyKey)
	if err != nil {
		return nil, decision, err
	}
	c.notifyGrab(show, season, episode, candidateQuality, parsed, attempt)
	return attempt, decision, nil
}

// unwantedEpisode returns a reason when the candidate claims an episode the
// show does not want, protecting the wanted-set gate against junk pack imports.
// The candidate's own episode is always included in the check so a monitoring
// change since intent creation cannot smuggle an unwanted grab through.
func (c *EpisodeQualityController) unwantedEpisode(show *Show, season, episode int, parsed parser.ParsedRelease) string {
	wantedSet, _, err := c.wantedEpisodeSet(show)
	if err != nil {
		return "inventory unavailable"
	}
	inventory, err := c.shows.Episodes(show.ID)
	if err != nil {
		return "inventory unavailable"
	}
	for _, ref := range claimedEpisodes(season, episode, parsed, inventory) {
		if !wantedSet[ref.Season*1_000_000+ref.Episode] {
			return fmt.Sprintf("candidate contains S%02dE%02d which the show does not want", ref.Season, ref.Episode)
		}
	}
	return ""
}

// wantedEpisodeSet computes the show's live wanted episodes once, as both a
// season*1e6+episode lookup set and an ordered EpisodeRef slice. "Wanted"
// here means monitored/desired, not "missing a file"; an already-fulfilled
// but still-monitored episode stays wanted so a quality upgrade never trips
// the unwanted-episode gate.
func (c *EpisodeQualityController) wantedEpisodeSet(show *Show) (map[int]bool, []parser.EpisodeRef, error) {
	seasons, err := c.shows.Seasons(show.ID)
	if err != nil {
		return nil, nil, err
	}
	episodes, err := c.shows.Episodes(show.ID)
	if err != nil {
		return nil, nil, err
	}
	wanted := ComputeWanted(show, seasons, episodes, time.Now())
	wantedSet := make(map[int]bool, len(wanted.Wanted))
	refs := make([]parser.EpisodeRef, 0, len(wanted.Wanted))
	for _, ep := range wanted.Wanted {
		wantedSet[ep.SeasonNumber*1_000_000+ep.EpisodeNumber] = true
		refs = append(refs, parser.EpisodeRef{Season: ep.SeasonNumber, Episode: ep.EpisodeNumber})
	}
	return wantedSet, refs, nil
}

// claimedEpisodes returns every episode a release covers. Packs without an
// explicit set expand against the show's inventory: an absolute range ("1-129"),
// a season pack, or a complete series. A plain single-episode release found by
// an episode-scoped search claims the intent's own episode.
func claimedEpisodes(season, episode int, parsed parser.ParsedRelease, inventory []Episode) []parser.EpisodeRef {
	if len(parsed.EpisodeSet) > 0 {
		return parsed.EpisodeSet
	}
	var refs []parser.EpisodeRef
	add := func(keep func(Episode) bool) {
		for _, ep := range inventory {
			if ep.SeasonNumber > 0 && keep(ep) {
				refs = append(refs, parser.EpisodeRef{Season: ep.SeasonNumber, Episode: ep.EpisodeNumber})
			}
		}
	}
	switch {
	case parsed.CompleteSeries:
		add(func(Episode) bool { return true })
	case parsed.AbsoluteEpisode > 0 && parsed.AbsoluteEpisodeEnd > parsed.AbsoluteEpisode:
		from, to := parsed.AbsoluteEpisode, parsed.AbsoluteEpisodeEnd
		add(func(ep Episode) bool {
			return ep.AbsoluteNumber != nil && *ep.AbsoluteNumber >= from && *ep.AbsoluteNumber <= to
		})
		if len(refs) == 0 { // no absolute numbers known: a single-season show numbers them the same way
			add(func(ep Episode) bool {
				return ep.SeasonNumber == season && ep.EpisodeNumber >= from && ep.EpisodeNumber <= to
			})
		}
	case parsed.MediaKind == parser.MediaKindSeasonPack:
		first, last := parsed.Season, parsed.SeasonEnd
		if first == 0 {
			first = season
		}
		if last < first {
			last = first
		}
		add(func(ep Episode) bool { return ep.SeasonNumber >= first && ep.SeasonNumber <= last })
	}
	if len(refs) == 0 {
		return []parser.EpisodeRef{{Season: season, Episode: episode}}
	}
	return refs
}

func decodeCandidateRelease(raw []byte) (parser.ParsedRelease, bool) {
	parsed, err := indexer.DecodeParsedRelease(raw)
	return parsed, err == nil
}

// resolveCoverageWinner keeps the reservoir's ranking: it returns the seed
// unless an eligible entry at the current policy version, with a trusted
// episode mapping that covers the target episode and claims only wanted
// episodes, covers strictly more wanted and missing episodes than the seed
// and is in neither a lower swarm_viability tier nor a less preferred
// quality. Among those, the first in reservoir order wins.
func (c *EpisodeQualityController) resolveCoverageWinner(show *Show, season, episode, policyVersion int, seed *fulfillment.CandidateReservoirEntry, seedParsed parser.ParsedRelease) (*fulfillment.CandidateReservoirEntry, parser.ParsedRelease, error) {
	wantedSet, _, err := c.wantedEpisodeSet(show)
	if err != nil {
		return nil, parser.ParsedRelease{}, err
	}
	available, err := c.shows.availableEpisodes(show.TmdbID, season)
	if err != nil {
		return nil, parser.ParsedRelease{}, err
	}
	inventory, err := c.shows.Episodes(show.ID)
	if err != nil {
		return nil, parser.ParsedRelease{}, err
	}
	gain := func(parsed parser.ParsedRelease) int {
		count := 0
		for _, ref := range claimedEpisodes(season, episode, parsed, inventory) {
			if !wantedSet[ref.Season*1_000_000+ref.Episode] {
				return -1
			}
			if ref.Season != season || !available[ref.Episode] {
				count++
			}
		}
		return count
	}
	seedGain, seedTier, seedQuality := gain(seedParsed), componentScore(seed, "swarm_viability"), componentScore(seed, "quality")
	eligible, err := c.fulfillment.ListEligibleReplacementCandidates(seed.IntentID, time.Now())
	if err != nil {
		return nil, parser.ParsedRelease{}, err
	}
	for _, row := range eligible {
		if row.ID == seed.ID || row.PolicyVersion != policyVersion || componentScore(row, "swarm_viability") < seedTier || componentScore(row, "quality") < seedQuality {
			continue
		}
		parsed, ok := decodeCandidateRelease(row.Parsed)
		if !ok || !trustedMapping(parsed) || !slices.Contains(claimedEpisodes(season, episode, parsed, inventory), parser.EpisodeRef{Season: season, Episode: episode}) {
			continue
		}
		if gain(parsed) > seedGain {
			return row, parsed, nil
		}
	}
	return seed, seedParsed, nil
}

func componentScore(entry *fulfillment.CandidateReservoirEntry, name string) float64 {
	var evaluation indexer.PolicyEvaluation
	if json.Unmarshal(entry.PolicyEvidence, &evaluation) != nil {
		return 0
	}
	for _, component := range evaluation.Components {
		if component.Name == name {
			return component.Score
		}
	}
	return 0
}

func (c *EpisodeQualityController) notifyGrab(show *Show, season, episode int, q quality.Quality, parsed parser.ParsedRelease, attempt *fulfillment.DownloadAttempt) {
	if c.notifier == nil {
		return
	}
	refs := parsed.EpisodeSet
	if len(refs) == 0 && parsed.MediaKind == parser.MediaKindSeasonPack {
		if rows, err := c.shows.Episodes(show.ID); err == nil {
			for _, e := range rows {
				if e.SeasonNumber == season {
					refs = append(refs, parser.EpisodeRef{Season: e.SeasonNumber, Episode: e.EpisodeNumber})
				}
			}
		}
	}
	if len(refs) == 0 {
		refs = []parser.EpisodeRef{{Season: season, Episode: episode}}
	}
	episodes := c.shows.episodeInfos(show.ID, refs)
	subject := episodeSubject(show, season, episode, episodeTitleOf(episodes, season, episode))
	if len(episodes) > 1 {
		subject = fmt.Sprintf("%s - Season %d (%d episodes)", show.Title, season, len(episodes))
	}
	payload := seriesPayload(show)
	payload.SeasonNumber = season
	payload.Episodes = episodes
	payload.Quality = q.Name
	payload.Release = parsed.RawTitle
	payload.DownloadClient = "qBittorrent"
	if attempt != nil {
		payload.DownloadID = attempt.DownloadID()
		payload.DedupKey = fmt.Sprintf("grab:%d", attempt.ID)
	}
	c.notifier.Notify(notifications.EventTypeGrab, "Grab", subject, payload)
}

func episodeTitleOf(episodes []notifications.EpisodeInfo, season, episode int) string {
	for _, e := range episodes {
		if e.SeasonNumber == season && e.EpisodeNumber == episode {
			return e.Title
		}
	}
	return ""
}

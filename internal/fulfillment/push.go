package fulfillment

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

// PushedRelease is one release offered by an external tool (autobrr) through
// the Radarr/Sonarr release push API. Magnet is already resolved to a valid
// BTIH magnet by the API layer.
type PushedRelease struct {
	Title       string
	Magnet      string
	Size        int64
	Indexer     string
	PublishedAt time.Time
	MediaType   MediaType
	ImdbID      string // "tt…"
	TmdbID      int
	TvdbID      int
}

// PushOutcome is the policy verdict on a pushed release.
type PushOutcome struct {
	Matched        bool // some wanted intent is this release's media
	IntentIDs      []int64
	Accepted       bool // the quality policy accepted it for at least one intent
	Rejections     []string
	AttemptStarted bool // a download of this release is under way
}

// ErrPushUnavailable means fulfillment is not wired, e.g. no indexers or downloader.
var ErrPushUnavailable = errors.New("release push unavailable")

// PushRejectNotWanted is the rejection of a release no wanted intent matches.
const PushRejectNotWanted = "not wanted"

const pushSourceKind = "push"

// PushRelease puts a pushed release into the candidate reservoir of every
// wanted intent it is the media of, then starts it the way a completed search
// starts its best candidate. One release starts at most one download: a season
// pack starts on its first episode and covers its siblings from there, as the
// show lifecycle's pack coverage expects.
func (s *InterventionService) PushRelease(ctx context.Context, release PushedRelease) (*PushOutcome, error) {
	if s.search == nil || s.retry == nil {
		return nil, ErrPushUnavailable
	}
	torrent := indexer.Torrent{Name: strings.TrimSpace(release.Title), SizeBytes: release.Size, Magnet: release.Magnet, Source: pushSourceKind,
		SourceName: release.Indexer, ImdbID: release.ImdbID, TmdbID: release.TmdbID, TvdbID: release.TvdbID}
	if !release.PublishedAt.IsZero() {
		published := release.PublishedAt
		torrent.PublishedAt = &published
	}
	candidate := indexer.NormalizeCandidates([]indexer.Torrent{torrent})[0]
	if candidate.InfoHash == "" {
		return nil, fmt.Errorf("push release: magnet has no valid info hash")
	}
	hash := candidate.InfoHash
	// A push never waits on TMDb: matching uses the identity already stored.
	ctx = WithStoredIdentity(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()

	intents, err := s.pushTargets(ctx, release.MediaType, candidate)
	if err != nil {
		return nil, err
	}
	outcome := &PushOutcome{}
	if len(intents) == 0 {
		outcome.Rejections = []string{PushRejectNotWanted}
		return outcome, nil
	}
	reject := func(reasons ...string) {
		for _, reason := range reasons {
			if reason != "" && !slices.Contains(outcome.Rejections, reason) {
				outcome.Rejections = append(outcome.Rejections, reason)
			}
		}
	}
	var startable []*Intent
	results := map[int64]*SearchResult{}
	for _, intent := range intents {
		outcome.Matched = true
		outcome.IntentIDs = append(outcome.IntentIDs, intent.ID)
		if intent.State != IntentWanted {
			// pushTargets keeps a non-wanted intent only when it already
			// downloads this release: a repeated push.
			outcome.Accepted, outcome.AttemptStarted = true, true
			continue
		}
		sources := []SourceReference{{Name: release.Indexer, Kind: pushSourceKind}}
		result, err := s.search.Observe(ctx, intent.ID, TriggerPush, ActorSystem, fmt.Sprintf("push:%d:%s", intent.ID, hash), sources, []indexer.Torrent{torrent})
		var commandErr *CommandError
		if errors.As(err, &commandErr) {
			// Another search or grab moved the intent on since it was listed.
			reject("intent is busy")
			continue
		}
		if err != nil {
			return nil, err
		}
		entry := reservoirEntryFor(result.Reservoir, hash)
		if entry == nil {
			reject("release was not recorded")
			continue
		}
		if !entry.Accepted {
			reject(strings.Split(entry.RejectReason, ",")...)
			continue
		}
		outcome.Accepted = true
		startable = append(startable, intent)
		results[intent.ID] = result
	}
	slices.SortStableFunc(startable, func(a, b *Intent) int {
		as, ae, _ := intentEpisode(a.ExternalKey)
		bs, be, _ := intentEpisode(b.ExternalKey)
		if as != bs {
			return as - bs
		}
		return ae - be
	})
	for _, intent := range startable {
		if outcome.AttemptStarted {
			break
		}
		hold, err := s.pushHold(intent)
		if err != nil {
			return nil, err
		}
		if hold != "" {
			reject(hold)
			continue
		}
		// Scoped per call: a fixed key would replay an earlier, possibly
		// failed, successor instead of selecting again.
		key := fmt.Sprintf("push-advance:%d:%s:%d", intent.ID, hash, s.engine.clock.Now().UnixNano())
		if err := s.retry.AdvanceInitial(ctx, intent.ID, results[intent.ID], nil, key); err != nil {
			return nil, err
		}
		started, err := s.downloadsHash(intent.ID, hash)
		if err != nil {
			return nil, err
		}
		if !started {
			reject("another release was selected")
		}
		outcome.AttemptStarted = started
	}
	if outcome.AttemptStarted {
		outcome.Rejections = nil
	}
	return outcome, nil
}

// pushTargets lists the monitored intents of mediaType the candidate is the
// media of: wanted ones, and ones already downloading this exact release so a
// repeated push replays. Movies are pre-filtered by year and episodes by show
// identity before any per-intent target is resolved, so a library with
// thousands of intents stays cheap.
func (s *InterventionService) pushTargets(ctx context.Context, mediaType MediaType, candidate indexer.NormalizedCandidate) ([]*Intent, error) {
	all, err := s.repo.ListIntents()
	if err != nil {
		return nil, err
	}
	groups := map[string][]*Intent{}
	var order []string
	for _, intent := range all {
		if intent.MediaType != mediaType || !intent.Monitored || intent.State != IntentWanted && intent.State != IntentAttempting && intent.State != IntentVerifying {
			continue
		}
		key := intent.ExternalKey
		if show := showIDFromExternalKey(intent.ExternalKey); mediaType == MediaTypeEpisode && show > 0 {
			key = fmt.Sprintf("show:%d", show)
		} else if mediaType == MediaTypeMovie && !pushYearFits(candidate, intent) {
			continue
		}
		if _, seen := groups[key]; !seen {
			order = append(order, key)
		}
		groups[key] = append(groups[key], intent)
	}
	var matched []*Intent
	for _, key := range order {
		identityChecked := false
		for _, intent := range groups[key] {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			target, err := intentTarget(ctx, intent, s.search.resolveTarget)
			if err != nil {
				return nil, err
			}
			if target == nil {
				continue
			}
			reasons := indexer.MatchTarget(candidate, *target)
			if !identityChecked && (slices.Contains(reasons, "identity_mismatch") || slices.Contains(reasons, "year_mismatch")) {
				break // every episode of the show shares this identity
			}
			identityChecked = true
			if len(reasons) > 0 {
				continue
			}
			if intent.State != IntentWanted {
				downloading, err := s.downloadsHash(intent.ID, candidate.InfoHash)
				if err != nil {
					return nil, err
				}
				if !downloading {
					continue
				}
			}
			matched = append(matched, intent)
		}
	}
	return matched, nil
}

func pushYearFits(candidate indexer.NormalizedCandidate, intent *Intent) bool {
	if intent.Year == 0 || candidate.Parsed == nil || len(candidate.Parsed.Years) == 0 {
		return true
	}
	for _, torrent := range candidate.Provenance {
		if torrent.TmdbID > 0 && torrent.TmdbID == showIDFromExternalKey(intent.ExternalKey) {
			return true
		}
	}
	for _, year := range candidate.Parsed.Years {
		if year >= intent.Year-1 && year <= intent.Year+1 {
			return true
		}
	}
	return false
}

// pushHold is why an accepted push must not start now, or "" when it may.
// It applies the same gates automatic searches respect.
func (s *InterventionService) pushHold(intent *Intent) (string, error) {
	paused, err := s.repo.IsAutomationPaused(intent.ID)
	if err != nil {
		return "", err
	}
	if paused {
		return "automation is paused", nil
	}
	if s.retry.admit != nil {
		admitted, err := s.retry.admit(intent)
		if err != nil {
			return "", err
		}
		if !admitted {
			return "waiting for a free download slot", nil
		}
	}
	return "", nil
}

func (s *InterventionService) downloadsHash(intentID int64, hash string) (bool, error) {
	attempts, err := s.repo.ListAttemptsByIntent(intentID)
	if err != nil {
		return false, err
	}
	for _, attempt := range attempts {
		if !IsTerminal(attempt.State.State()) && canonicalOrLegacyHash(attempt.InfoHash) == hash {
			return true, nil
		}
	}
	return false, nil
}

func reservoirEntryFor(entries []*CandidateReservoirEntry, hash string) *CandidateReservoirEntry {
	for _, entry := range entries {
		if canonicalOrLegacyHash(entry.InfoHash) == hash {
			return entry
		}
	}
	return nil
}

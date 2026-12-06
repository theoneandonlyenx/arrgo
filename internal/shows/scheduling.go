package shows

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

// FrontierItem is one active episode download and its priority class within
// the show's watch-order frontier.
type FrontierItem struct {
	ShowID    int    `json:"showId"`
	Season    int    `json:"season"`
	Episode   int    `json:"episode"`
	Position  int    `json:"position"` // 0 = earliest wanted episode
	Priority  string `json:"priority"` // top | normal | stalled
	InfoHash  string `json:"infoHash"`
	FileIndex int    `json:"fileIndex,omitempty"`
}

// Priority classes. "top" is the earliest wanted episode; "normal" is later
// wanted work; "stalled" is a frontier torrent that has stopped progressing
// and must not be repeatedly re-promoted (the health reconciler recovers it).
const (
	PriorityTop     = "top"
	PriorityNormal  = "normal"
	PriorityStalled = "stalled"
)

type EpisodeIntent struct {
	ShowID   int
	Season   int
	Episode  int
	InfoHash string
	State    fulfillment.IntentState
}

// ParseEpisodeKey decodes an episode external key, "tmdb:<showID>:s<season>e<episode>".
func ParseEpisodeKey(key string) (showID, season, episode int, ok bool) {
	rest, found := strings.CutPrefix(key, "tmdb:")
	if !found {
		return 0, 0, 0, false
	}
	parts := strings.Split(rest, ":")
	if len(parts) != 2 {
		return 0, 0, 0, false
	}
	var sid, s, e int
	if _, err := fmt.Sscanf(parts[0], "%d", &sid); err != nil {
		return 0, 0, 0, false
	}
	if _, err := fmt.Sscanf(parts[1], "s%de%d", &s, &e); err != nil {
		return 0, 0, 0, false
	}
	return sid, s, e, true
}

// ComputePriorities maps active episode intents to frontier priority classes,
// ordered by watch order. The earliest active episode is "top"; everything else
// is "normal". It is deterministic and idempotent for a fixed frontier.
func ComputePriorities(wanted WantedSet, active []EpisodeIntent) []FrontierItem {
	order := wanted.Frontier
	if len(order) == 0 {
		order = wanted.Wanted
	}
	byKey := make(map[parser.EpisodeRef]int, len(order))
	for i, ep := range order {
		byKey[parser.EpisodeRef{Season: ep.SeasonNumber, Episode: ep.EpisodeNumber}] = i
	}
	frontier := make([]FrontierItem, 0)
	for _, intent := range active {
		pos, present := byKey[parser.EpisodeRef{Season: intent.Season, Episode: intent.Episode}]
		if !present {
			continue // not wanted anymore (e.g. already fulfilled)
		}
		frontier = append(frontier, FrontierItem{
			ShowID:   intent.ShowID,
			Season:   intent.Season,
			Episode:  intent.Episode,
			Position: pos,
			Priority: PriorityNormal,
			InfoHash: intent.InfoHash,
		})
	}
	sort.SliceStable(frontier, func(i, j int) bool { return frontier[i].Position < frontier[j].Position })
	for i := range frontier {
		if frontier[i].InfoHash != "" {
			frontier[i].Priority = PriorityTop
			break
		}
	}
	return frontier
}

// ApplyPriorities pushes the frontier's watch order into the downloader queue:
// each torrent is moved to the top, latest first, so the earliest episode ends
// up first. Stalled torrents are moved down instead. It is capability-gated:
// without queue priority support it is a no-op (never an error).
func ApplyPriorities(ctx context.Context, client downloader.Client, frontier []FrontierItem) error {
	if !client.Capabilities().Has(downloader.CapabilitySetQueuePriority) {
		return nil
	}
	ordered := slices.Clone(frontier)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Position > ordered[j].Position })
	for _, item := range ordered {
		if item.InfoHash == "" {
			continue
		}
		p := downloader.QueuePriorityTop
		if item.Priority == PriorityStalled {
			p = downloader.QueuePriorityDecrease
		}
		if err := client.SetQueuePriority(ctx, item.InfoHash, p); err != nil {
			return fmt.Errorf("apply queue priority %s for %s: %w", item.Priority, item.InfoHash, err)
		}
	}
	return nil
}

const WorkKindWatchOrderScheduling = fulfillment.WorkKindShowsWatchOrderScheduling

// SchedulingReconciler pushes each show's watch-order queue and per-file priorities into the
// downloader. A fixed frontier always produces the same assignments.
type SchedulingReconciler struct {
	lifecycle *Lifecycle
	client    downloader.Client
	clock     fulfillment.Clock
	interval  time.Duration
}

func NewSchedulingReconciler(lifecycle *Lifecycle, client downloader.Client, clock fulfillment.Clock, interval time.Duration) (*SchedulingReconciler, error) {
	if lifecycle == nil || client == nil || clock == nil {
		return nil, fmt.Errorf("new scheduling reconciler: lifecycle, client, and clock are required")
	}
	if interval <= 0 {
		return nil, fmt.Errorf("new scheduling reconciler: interval must be positive")
	}
	return &SchedulingReconciler{lifecycle: lifecycle, client: client, clock: clock, interval: interval}, nil
}

func (r *SchedulingReconciler) Register(s *fulfillment.Scheduler) {
	if s == nil {
		return
	}
	s.RegisterRecurringHandler(WorkKindWatchOrderScheduling, func(ctx context.Context, _ *fulfillment.WorkItem) (time.Time, error) {
		err := r.reconcile(ctx)
		return r.clock.Now().Add(r.interval), err
	})
	_, _ = s.EnqueueGlobal(WorkKindWatchOrderScheduling, nil, r.clock.Now(), 0)
}

func (r *SchedulingReconciler) reconcile(ctx context.Context) error {
	intents, err := r.lifecycle.ActiveEpisodeIntents()
	if err != nil {
		return err
	}
	shows, err := r.lifecycle.repo.List()
	if err != nil {
		return err
	}
	for _, show := range shows {
		seasons, err := r.lifecycle.repo.Seasons(show.ID)
		if err != nil {
			return err
		}
		episodes, err := r.lifecycle.repo.Episodes(show.ID)
		if err != nil {
			return err
		}
		wanted := ComputeWanted(&show, seasons, episodes, r.clock.Now())
		// Each show processes only its own active intents; identical SxxEyy
		// coordinates in another show must never reprioritize this torrent.
		// ActiveEpisodeIntents keys ShowID by the TMDb ID from the external
		// key, so compare against the show's TMDb ID, not the internal DB ID.
		own := make([]EpisodeIntent, 0, len(intents))
		for _, intent := range intents {
			if intent.ShowID == show.TmdbID {
				own = append(own, intent)
			}
		}
		frontier := ComputePriorities(wanted, own)
		if len(frontier) == 0 {
			continue
		}
		if err := ApplyPriorities(ctx, r.client, frontier); err != nil {
			return err
		}
		if err := r.applyPackFilePriorities(ctx, show, episodes, frontier); err != nil {
			return err
		}
	}
	return nil
}

// applyPackFilePriorities makes a gap-filling pack start with the earliest needed episode and skip
// files already fulfilled elsewhere, using FulfilledEpisodes, the same source of truth as readiness.
func (r *SchedulingReconciler) applyPackFilePriorities(ctx context.Context, show Show, episodes []Episode, frontier []FrontierItem) error {
	if !r.client.Capabilities().Has(downloader.CapabilitySetFilePriority) {
		return nil
	}
	fulfilledEpisodes, err := r.lifecycle.FulfilledEpisodes(show.ID)
	if err != nil {
		return err
	}
	fulfilled := make([]parser.EpisodeRef, 0, len(fulfilledEpisodes))
	for _, ep := range fulfilledEpisodes {
		fulfilled = append(fulfilled, parser.EpisodeRef{Season: ep.SeasonNumber, Episode: ep.EpisodeNumber})
	}
	// The descriptors must cover every episode, not only wanted ones: otherwise a fulfilled episode's
	// file stays unmatched and is never skipped.
	descs := episodeDescriptors(episodes, episodes)
	seen := make(map[string]bool, len(frontier))
	for _, item := range frontier {
		if item.InfoHash == "" || seen[item.InfoHash] {
			continue
		}
		seen[item.InfoHash] = true
		files, err := r.client.GetFiles(ctx, item.InfoHash)
		if err != nil {
			return fmt.Errorf("get files for %s: %w", item.InfoHash, err)
		}
		if len(files) <= 1 {
			continue // single-file torrent, not a pack
		}
		names := make([]string, len(files))
		for i, f := range files {
			names[i] = f.Name
		}
		mappings := parser.MapFiles(names, descs)
		torrent := downloader.Torrent{Hash: item.InfoHash}
		if err := ApplyFilePriorities(ctx, r.client, torrent, mappings, frontier, fulfilled); err != nil {
			return err
		}
	}
	return nil
}

// ApplyFilePriorities gives the files of the earliest needed frontier episode Maximum, other wanted
// files Normal, and files whose episodes are all fulfilled elsewhere Skip. A file mapped to no episode
// (season-pack marker, sample, unmatched) is never skipped. It is a no-op without the capability.
func ApplyFilePriorities(ctx context.Context, client downloader.Client, torrent downloader.Torrent, mappings []parser.FileMapping, frontier []FrontierItem, fulfilled []parser.EpisodeRef) error {
	if !client.Capabilities().Has(downloader.CapabilitySetFilePriority) {
		return nil
	}
	fulfilledSet := make(map[parser.EpisodeRef]bool, len(fulfilled))
	for _, ep := range fulfilled {
		fulfilledSet[ep] = true
	}

	// Find the earliest frontier episode contained in this torrent, and
	// whether any file is skip-eligible (all its episodes already fulfilled).
	earliest := -1
	hasSkip := false
	for _, m := range mappings {
		if len(m.Episodes) > 0 {
			allFulfilled := true
			for _, ep := range m.Episodes {
				if !fulfilledSet[ep] {
					allFulfilled = false
					break
				}
			}
			if allFulfilled {
				hasSkip = true
			}
		}
		for _, ep := range m.Episodes {
			for _, item := range frontier {
				if item.Season == ep.Season && item.Episode == ep.Episode {
					if earliest == -1 || item.Position < earliest {
						earliest = item.Position
					}
				}
			}
		}
	}
	if earliest == -1 && !hasSkip {
		return nil
	}
	// Classify every file: fulfilled-elsewhere -> Skip; covers the earliest
	// still-needed episode -> Maximum; everything else (other wanted
	// episodes, season-pack markers, unmatched files) -> Normal.
	highIdx := make([]int, 0)
	normalIdx := make([]int, 0)
	skipIdx := make([]int, 0)
	for idx, m := range mappings {
		if len(m.Episodes) > 0 {
			allFulfilled := true
			for _, ep := range m.Episodes {
				if !fulfilledSet[ep] {
					allFulfilled = false
					break
				}
			}
			if allFulfilled {
				skipIdx = append(skipIdx, idx)
				continue
			}
		}
		coversEarliest := false
		for _, ep := range m.Episodes {
			for _, item := range frontier {
				if item.Season == ep.Season && item.Episode == ep.Episode && item.Position == earliest {
					coversEarliest = true
				}
			}
		}
		if coversEarliest {
			highIdx = append(highIdx, idx)
		} else {
			normalIdx = append(normalIdx, idx)
		}
	}
	if len(highIdx) > 0 {
		if err := client.SetFilePriority(ctx, torrent.Hash, highIdx, downloader.FilePriorityMaximum); err != nil {
			return fmt.Errorf("set file priority high: %w", err)
		}
	}
	if len(normalIdx) > 0 {
		if err := client.SetFilePriority(ctx, torrent.Hash, normalIdx, downloader.FilePriorityNormal); err != nil {
			return fmt.Errorf("set file priority normal: %w", err)
		}
	}
	if len(skipIdx) > 0 {
		if err := client.SetFilePriority(ctx, torrent.Hash, skipIdx, downloader.FilePrioritySkip); err != nil {
			return fmt.Errorf("set file priority skip: %w", err)
		}
	}
	return nil
}

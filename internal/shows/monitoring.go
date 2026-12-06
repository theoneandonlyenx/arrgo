package shows

import "time"

// WantedSet is the exact wanted episode set plus the earliest-needed frontier.
type WantedSet struct {
	Wanted []Episode
	// Frontier is the ordered list of wanted episodes not yet available,
	// in the configured watch order.
	Frontier []Episode
}

// ComputeWanted derives the wanted set from the monitoring mode, persisted
// flags, air dates, and availability. now is the eligibility clock.
func ComputeWanted(show *Show, seasons []Season, episodes []Episode, now time.Time) WantedSet {
	seasonMonitored := make(map[int]bool, len(seasons))
	for _, s := range seasons {
		seasonMonitored[s.SeasonNumber] = s.Monitored
	}
	var wanted []Episode
	for _, ep := range episodes {
		if !wantedByMode(show, seasonMonitored, ep, now) {
			continue
		}
		wanted = append(wanted, ep)
	}
	ordered := OrderEpisodes(wanted, show.WatchOrder)
	return WantedSet{Wanted: wanted, Frontier: ordered}
}

func wantedByMode(show *Show, seasonMonitored map[int]bool, ep Episode, now time.Time) bool {
	if !ep.Monitored {
		return false
	}
	return modeWants(show, seasonMonitored, ep, now)
}

// modeWants reports whether the monitoring mode wants the episode, ignoring
// the persisted monitored flag. Used to apply the mode to episode flags.
func modeWants(show *Show, seasonMonitored map[int]bool, ep Episode, now time.Time) bool {
	// TMDb season 0 is the specials/extras bucket. Preserve it in inventory,
	// but do not turn bonus material into wanted downloads under ordinary
	// monitoring modes. Operators may opt in via selected-seasons monitoring.
	// Picked and next-N keep the flags ReconcileWanted wrote; they are the source of truth.
	if show.MonitoringMode == MonitoringModePicked || show.MonitoringMode == MonitoringModeNext {
		return ep.Monitored
	}
	if ep.SeasonNumber == 0 && show.MonitoringMode != MonitoringModeSeasons {
		return false
	}
	switch show.MonitoringMode {
	case MonitoringModeFuture:
		return !aired(ep, now)
	case MonitoringModeSeasons:
		return seasonMonitored[ep.SeasonNumber]
	case MonitoringModeMissing:
		return true
	case MonitoringModeStartFrom:
		return atOrAfterStart(show, ep)
	case MonitoringModeAll:
		fallthrough
	default:
		return true
	}
}

// aired reports whether the episode has a known air date strictly before now.
func aired(ep Episode, now time.Time) bool {
	t, ok := parseAirDate(ep.AirDate)
	if !ok {
		return false
	}
	return t.Before(now)
}

func atOrAfterStart(show *Show, ep Episode) bool {
	if show.StartFromSeason == nil {
		return true
	}
	if ep.SeasonNumber > *show.StartFromSeason {
		return true
	}
	if ep.SeasonNumber < *show.StartFromSeason {
		return false
	}
	if show.StartFromEpisode == nil {
		return true
	}
	return ep.EpisodeNumber >= *show.StartFromEpisode
}

// DefaultNextCount is how many episodes next-N mode keeps when none is set.
const DefaultNextCount = 3

// NextWindow returns the IDs of the next count episodes (specials excluded) in
// watch order after the watched episode, or from the show's start point when
// nothing is watched yet.
func NextWindow(show *Show, episodes []Episode, watched *EpisodeRef) map[int]bool {
	count := DefaultNextCount
	if show.NextCount != nil && *show.NextCount > 0 {
		count = *show.NextCount
	}
	var regular []Episode
	for _, ep := range episodes {
		if ep.SeasonNumber > 0 {
			regular = append(regular, ep)
		}
	}
	ordered := OrderEpisodes(regular, show.WatchOrder)
	start := 0
	if watched != nil {
		for i, ep := range ordered {
			if ep.SeasonNumber == watched.Season && ep.EpisodeNumber == watched.Episode {
				start = i + 1
				break
			}
		}
	} else {
		for start < len(ordered) && !atOrAfterStart(show, ordered[start]) {
			start++
		}
	}
	window := make(map[int]bool, count)
	for i := start; i < len(ordered) && len(window) < count; i++ {
		window[ordered[i].ID] = true
	}
	return window
}

// EpisodeRef names an episode by season and number.
type EpisodeRef struct{ Season, Episode int }

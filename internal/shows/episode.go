package shows

import (
	"sort"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

type Season struct {
	ID                int    `json:"id"`
	ShowID            int    `json:"showId"`
	SeasonNumber      int    `json:"seasonNumber"`
	AiredEpisodeCount int    `json:"airedEpisodeCount"`
	Overview          string `json:"overview,omitempty"`
	PosterPath        string `json:"posterPath,omitempty"`
	Monitored         bool   `json:"monitored"`
}

type Episode struct {
	ID             int    `json:"id"`
	ShowID         int    `json:"showId"`
	SeasonID       int    `json:"seasonId"`
	SeasonNumber   int    `json:"seasonNumber"`
	EpisodeNumber  int    `json:"episodeNumber"`
	AbsoluteNumber *int   `json:"absoluteNumber,omitempty"`
	Title          string `json:"title,omitempty"`
	Overview       string `json:"overview,omitempty"`
	AirDate        string `json:"airDate,omitempty"`
	IsSpecial      bool   `json:"isSpecial"`
	Monitored      bool   `json:"monitored"`
	RuntimeMinutes int    `json:"runtimeMinutes,omitempty"`
}

// episodeDescriptor adapts Episode to the parser's per-episode metadata
// contract (method names would collide with the struct fields).
type episodeDescriptor struct {
	Episode
	yearIndex, yearCount int
}

func (d episodeDescriptor) YearEpisode() (index, yearCount int) { return d.yearIndex, d.yearCount }

// episodeDescriptors adapts episodes for parser.MapFiles, numbering each within
// its air year across the show's full inventory in all.
func episodeDescriptors(all, episodes []Episode) []parser.EpisodeDescriptor {
	index, count := yearNumbering(all)
	descs := make([]parser.EpisodeDescriptor, 0, len(episodes))
	for _, ep := range episodes {
		descs = append(descs, episodeDescriptor{Episode: ep, yearIndex: index[parser.EpisodeRef{Season: ep.SeasonNumber, Episode: ep.EpisodeNumber}], yearCount: count[yearOf(ep)]})
	}
	return descs
}

// yearNumbering numbers regular episodes within their air year in air order,
// the way per-year release names (S2026E48) count them, and counts each year.
func yearNumbering(episodes []Episode) (map[parser.EpisodeRef]int, map[string]int) {
	index, count := map[parser.EpisodeRef]int{}, map[string]int{}
	for _, ep := range OrderEpisodes(episodes, WatchOrderAir) {
		year := yearOf(ep)
		if ep.SeasonNumber == 0 || ep.IsSpecial || year == "" {
			continue
		}
		count[year]++
		index[parser.EpisodeRef{Season: ep.SeasonNumber, Episode: ep.EpisodeNumber}] = count[year]
	}
	return index, count
}

func yearOf(ep Episode) string {
	if len(ep.AirDate) < 5 {
		return ""
	}
	return ep.AirDate[:4]
}

func (d episodeDescriptor) SeasonNumber() int  { return d.Episode.SeasonNumber }
func (d episodeDescriptor) EpisodeNumber() int { return d.Episode.EpisodeNumber }
func (d episodeDescriptor) AbsoluteNumber() (int, bool) {
	if d.Episode.AbsoluteNumber == nil {
		return 0, false
	}
	return *d.Episode.AbsoluteNumber, true
}
func (d episodeDescriptor) AirDate() string { return d.Episode.AirDate }
func (d episodeDescriptor) IsSpecial() bool { return d.Episode.IsSpecial }

type EpisodeProjection struct {
	Episode
	Wanted      bool   `json:"wanted"`
	Downloading bool   `json:"downloading,omitempty"`
	Available   bool   `json:"available,omitempty"`
	Status      string `json:"status"`
}

// EpisodeStatus: cancelled takes priority over failed/gap-recovery, because a cancelled intent is
// not retrying even if an earlier attempt on it failed.
func EpisodeStatus(wanted, downloading, available, failed, cancelled bool) string {
	switch {
	case available:
		return "available"
	case downloading:
		return "downloading"
	case cancelled:
		return "cancelled"
	case wanted && failed:
		return "gap-recovery"
	case failed:
		return "failed"
	case wanted:
		return "missing"
	default:
		return "unwanted"
	}
}

// OrderEpisodes sorts the episode list per the configured watch order.
// standard: TMDb coordinates; air: chronological by air date; absolute:
// by absolute numbering. Episodes lacking the sort key keep their standard
// position.
func OrderEpisodes(episodes []Episode, order WatchOrder) []Episode {
	sorted := append([]Episode(nil), episodes...)
	switch order {
	case WatchOrderAir:
		sort.SliceStable(sorted, func(i, j int) bool {
			di, oki := parseAirDate(sorted[i].AirDate)
			dj, okj := parseAirDate(sorted[j].AirDate)
			if oki && okj && !di.Equal(dj) {
				return di.Before(dj)
			}
			return standardLess(sorted[i], sorted[j])
		})
	case WatchOrderAbsolute:
		sort.SliceStable(sorted, func(i, j int) bool {
			ai := sorted[i].AbsoluteNumber
			aj := sorted[j].AbsoluteNumber
			if ai != nil && aj != nil && *ai != *aj {
				return *ai < *aj
			}
			return standardLess(sorted[i], sorted[j])
		})
	default:
		sort.SliceStable(sorted, func(i, j int) bool { return standardLess(sorted[i], sorted[j]) })
	}
	return sorted
}

func standardLess(a, b Episode) bool {
	if a.SeasonNumber != b.SeasonNumber {
		return a.SeasonNumber < b.SeasonNumber
	}
	return a.EpisodeNumber < b.EpisodeNumber
}

func parseAirDate(value string) (time.Time, bool) {
	if value == "" {
		return time.Time{}, false
	}
	t, err := time.Parse("2006-01-02", value)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

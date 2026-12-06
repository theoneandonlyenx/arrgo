package indexer

import (
	"math"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

const (
	defaultMovieRuntimeMinutes   = 100
	defaultEpisodeRuntimeMinutes = 40
	megabyte                     = int64(1) << 20
)

type sizeBounds struct{ min, preferred, max int64 }

var defaultQualitySizes = map[int]QualitySize{
	2: {2, 8, 40}, 3: {2, 8, 40}, 4: {2, 8, 40},
	5: {5, 20, 70}, 6: {5, 20, 70},
	7: {7, 30, 100},
	8: {8, 40, 160}, 9: {8, 40, 160},
	10: {10, 70, 250},
	11: {100, 250, 500},
	12: {25, 120, 500}, 13: {25, 120, 500}, 14: {25, 120, 500},
	15: {200, 500, 1000},
}

var seasonPackMinimumMegabytesPerMinute = map[int]float64{5: 8, 6: 8, 7: 10, 8: 15, 9: 15, 10: 20}

func expectedSize(qualityID int, parsed *parser.ParsedRelease, policy Policy) (sizeBounds, string, bool) {
	rate, overridden := policy.QualitySizes[qualityID]
	ok := overridden
	if !ok {
		rate, ok = defaultQualitySizes[qualityID]
	}
	if !ok {
		return sizeBounds{}, "no size table for quality", false
	}
	target := policy.Target
	episode := target != nil && target.Kind == TargetEpisode
	runtime := int64(defaultMovieRuntimeMinutes)
	if episode {
		runtime = defaultEpisodeRuntimeMinutes
	}
	if target != nil && target.RuntimeMinutes > 0 {
		runtime = int64(target.RuntimeMinutes)
	}
	unit := runtime * megabyte
	if episode && parsed.AbsoluteEpisodeEnd > parsed.AbsoluteEpisode {
		unit *= int64(parsed.AbsoluteEpisodeEnd - parsed.AbsoluteEpisode + 1)
	} else if episode && parsed.MediaKind == parser.MediaKindSeasonPack {
		if target.SeasonEpisodeCount <= 0 {
			return sizeBounds{}, "season episode count unknown", false
		}
		unit *= int64(target.SeasonEpisodeCount)
	} else if episode {
		unit *= int64(max(1, len(parsed.EpisodeSet)))
	}
	if parsed.MediaKind == parser.MediaKindSeasonPack && !overridden {
		if packMin, ok := seasonPackMinimumMegabytesPerMinute[qualityID]; ok {
			rate.Min = packMin
		}
	}
	bounds := sizeBounds{min: int64(rate.Min * float64(unit)), preferred: int64(rate.Preferred * float64(unit)), max: int64(rate.Max * float64(unit))}
	if rate.Max == 0 {
		bounds.max = math.MaxInt64
	}
	if !episode && policy.PreferredSizeBytes > 0 {
		bounds.preferred = policy.PreferredSizeBytes
	}
	if !episode && (target == nil || target.RuntimeMinutes <= 0) {
		bounds.max = math.MaxInt64
	}
	return bounds, "", true
}

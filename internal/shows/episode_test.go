package shows

import (
	"reflect"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

func episode(n int, air string, abs *int) Episode {
	e := Episode{SeasonNumber: 1, EpisodeNumber: n, AirDate: air, AbsoluteNumber: abs}
	return e
}

func intPtr(v int) *int { return &v }

func TestOrderEpisodesStandard(t *testing.T) {
	in := []Episode{
		episode(2, "2020-01-02", intPtr(2)),
		episode(1, "2020-01-01", intPtr(1)),
	}
	got := OrderEpisodes(in, WatchOrderStandard)
	if got[0].EpisodeNumber != 1 || got[1].EpisodeNumber != 2 {
		t.Fatalf("standard order wrong: %+v", got)
	}
}

func TestOrderEpisodesAir(t *testing.T) {
	in := []Episode{
		episode(2, "2020-01-01", intPtr(5)),
		episode(1, "2020-01-02", intPtr(6)),
	}
	got := OrderEpisodes(in, WatchOrderAir)
	if got[0].EpisodeNumber != 2 || got[1].EpisodeNumber != 1 {
		t.Fatalf("air order wrong: %+v", got)
	}
}

func TestOrderEpisodesAirUnsetDateKeepsStandardPosition(t *testing.T) {
	in := []Episode{
		episode(2, "2020-01-02", intPtr(2)),
		episode(3, "", nil),
		episode(1, "2020-01-01", intPtr(1)),
	}
	got := OrderEpisodes(in, WatchOrderAir)
	if got[0].EpisodeNumber != 1 || got[1].EpisodeNumber != 2 || got[2].EpisodeNumber != 3 {
		t.Fatalf("air order with unset date wrong: %+v", got)
	}
}

func TestOrderEpisodesAbsolute(t *testing.T) {
	in := []Episode{
		episode(1, "2020-01-01", intPtr(2)),
		episode(2, "2020-01-02", intPtr(1)),
	}
	got := OrderEpisodes(in, WatchOrderAbsolute)
	if got[0].EpisodeNumber != 2 || got[1].EpisodeNumber != 1 {
		t.Fatalf("absolute order wrong: %+v", got)
	}
}

func TestEpisodeStatus(t *testing.T) {
	cases := []struct {
		wanted, downloading, available, failed, cancelled bool
		want                                              string
	}{
		{true, false, false, false, false, "missing"},
		{true, true, false, false, false, "downloading"},
		{true, true, true, false, false, "available"},
		{false, false, true, false, false, "available"},
		{false, false, false, false, false, "unwanted"},
		{true, false, false, true, false, "gap-recovery"},
		{false, false, false, true, false, "failed"},
		{true, false, true, true, false, "available"},
		{true, true, false, true, false, "downloading"},
		// A cancelled intent is dead/inert, not actively retrying: it must
		// never read as "gap-recovery" even when a stale attempt.failed row
		// remains from before it was cancelled.
		{true, false, false, true, true, "cancelled"},
		{false, false, false, false, true, "cancelled"},
		{true, false, true, true, true, "available"},
		{true, true, false, true, true, "downloading"},
	}
	for _, c := range cases {
		if got := EpisodeStatus(c.wanted, c.downloading, c.available, c.failed, c.cancelled); got != c.want {
			t.Fatalf("EpisodeStatus(%v,%v,%v,%v,%v)=%q want %q", c.wanted, c.downloading, c.available, c.failed, c.cancelled, got, c.want)
		}
	}
}

func TestEpisodeDescriptorAdapter(t *testing.T) {
	e := Episode{SeasonNumber: 2, EpisodeNumber: 7, AirDate: "2024-01-15", AbsoluteNumber: intPtr(101), IsSpecial: false}
	d := episodeDescriptor{Episode: e}
	if d.SeasonNumber() != 2 || d.EpisodeNumber() != 7 {
		t.Errorf("season/episode mismatch: %d %d", d.SeasonNumber(), d.EpisodeNumber())
	}
	if n, ok := d.AbsoluteNumber(); !ok || n != 101 {
		t.Errorf("absolute mismatch: %d %v", n, ok)
	}
	if d.AirDate() != "2024-01-15" {
		t.Errorf("air date mismatch: %q", d.AirDate())
	}
	if d.IsSpecial() {
		t.Errorf("isSpecial should be false")
	}
	var _ parser.EpisodeDescriptor = d
}

func TestYearNumberingCountsRegularEpisodesPerAirYear(t *testing.T) {
	ep := func(season, episode int, air string) Episode {
		return Episode{SeasonNumber: season, EpisodeNumber: episode, AirDate: air, IsSpecial: season == 0}
	}
	index, count := yearNumbering([]Episode{
		ep(1, 3, "2011-01-02"), ep(1, 1, "2010-07-11"), ep(1, 2, "2010-07-18"),
		ep(0, 1, "2010-12-25"), ep(1, 4, "2011-01-09"), ep(1, 5, ""),
	})
	want := map[parser.EpisodeRef]int{{Season: 1, Episode: 1}: 1, {Season: 1, Episode: 2}: 2, {Season: 1, Episode: 3}: 1, {Season: 1, Episode: 4}: 2}
	if !reflect.DeepEqual(index, want) {
		t.Errorf("index = %v, want %v", index, want)
	}
	if !reflect.DeepEqual(count, map[string]int{"2010": 2, "2011": 2}) {
		t.Errorf("count = %v, want two episodes in each year", count)
	}
}

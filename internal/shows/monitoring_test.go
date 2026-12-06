package shows

import (
	"testing"
	"time"
)

func testShow(mode MonitoringMode) *Show {
	return &Show{ID: 1, TmdbID: 1396, Title: "Test Show", WatchOrder: WatchOrderStandard, MonitoringMode: mode}
}

func testEpisodes() []Episode {
	abs1 := 1
	abs2 := 2
	abs3 := 3
	abs4 := 4
	abs5 := 5
	return []Episode{
		{ID: 1, ShowID: 1, SeasonNumber: 1, EpisodeNumber: 1, AirDate: "2024-01-01", AbsoluteNumber: &abs1, Monitored: true},
		{ID: 2, ShowID: 1, SeasonNumber: 1, EpisodeNumber: 2, AirDate: "2024-02-01", AbsoluteNumber: &abs2, Monitored: true},
		{ID: 3, ShowID: 1, SeasonNumber: 1, EpisodeNumber: 3, AirDate: "2099-01-01", AbsoluteNumber: &abs3, Monitored: true},
		{ID: 4, ShowID: 1, SeasonNumber: 2, EpisodeNumber: 1, AirDate: "2024-03-01", AbsoluteNumber: &abs4, Monitored: true},
		{ID: 5, ShowID: 1, SeasonNumber: 2, EpisodeNumber: 2, AirDate: "", AbsoluteNumber: &abs5, IsSpecial: true, Monitored: true},
	}
}

func testSeasons() []Season {
	return []Season{
		{ID: 1, ShowID: 1, SeasonNumber: 1, Monitored: true},
		{ID: 2, ShowID: 1, SeasonNumber: 2, Monitored: false},
	}
}

func wantedKeys(ws WantedSet) map[string]bool {
	out := make(map[string]bool, len(ws.Wanted))
	for _, ep := range ws.Wanted {
		out[episodeKey(ep)] = true
	}
	return out
}

func episodeKey(ep Episode) string {
	return itoa(ep.SeasonNumber) + "x" + itoa(ep.EpisodeNumber)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func TestComputeWantedAll(t *testing.T) {
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	ws := ComputeWanted(testShow(MonitoringModeAll), testSeasons(), testEpisodes(), now)
	keys := wantedKeys(ws)
	for _, want := range []string{"1x1", "1x2", "1x3", "2x1", "2x2"} {
		if !keys[want] {
			t.Errorf("all mode: expected %s wanted, got %v", want, keys)
		}
	}
	if len(ws.Wanted) != 5 {
		t.Errorf("all mode: expected 5 wanted, got %d", len(ws.Wanted))
	}
}

func TestComputeWantedExcludesSpecialsFromOrdinaryMonitoring(t *testing.T) {
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	special := Episode{ID: 99, ShowID: 1, SeasonNumber: 0, EpisodeNumber: 1, AirDate: "2024-01-01", IsSpecial: true, Monitored: true}
	seasons := append(testSeasons(), Season{ID: 3, ShowID: 1, SeasonNumber: 0, Monitored: true})
	for _, mode := range []MonitoringMode{MonitoringModeAll, MonitoringModeFuture, MonitoringModeMissing, MonitoringModeStartFrom} {
		ws := ComputeWanted(testShow(mode), seasons, []Episode{special}, now)
		if len(ws.Wanted) != 0 {
			t.Errorf("%s: special must not be wanted by ordinary monitoring, got %#v", mode, ws.Wanted)
		}
	}
	ws := ComputeWanted(testShow(MonitoringModeSeasons), seasons, []Episode{special}, now)
	if len(ws.Wanted) != 1 {
		t.Fatalf("selected-seasons monitoring must permit explicit special opt-in, got %#v", ws.Wanted)
	}
}

func TestComputeWantedFuture(t *testing.T) {
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	ws := ComputeWanted(testShow(MonitoringModeFuture), testSeasons(), testEpisodes(), now)
	keys := wantedKeys(ws)
	// 1x3 unaired (2099), 2x2 missing air date -> future-eligible.
	for _, want := range []string{"1x3", "2x2"} {
		if !keys[want] {
			t.Errorf("future mode: expected %s wanted, got %v", want, keys)
		}
	}
	for _, not := range []string{"1x1", "1x2", "2x1"} {
		if keys[not] {
			t.Errorf("future mode: %s aired but wanted", not)
		}
	}
	if len(ws.Wanted) != 2 {
		t.Errorf("future mode: expected 2 wanted, got %d", len(ws.Wanted))
	}
}

func TestComputeWantedSeasons(t *testing.T) {
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	ws := ComputeWanted(testShow(MonitoringModeSeasons), testSeasons(), testEpisodes(), now)
	keys := wantedKeys(ws)
	// Season 1 monitored; season 2 unmonitored.
	for _, want := range []string{"1x1", "1x2", "1x3"} {
		if !keys[want] {
			t.Errorf("seasons mode: expected %s wanted, got %v", want, keys)
		}
	}
	for _, not := range []string{"2x1", "2x2"} {
		if keys[not] {
			t.Errorf("seasons mode: %s in unmonitored season but wanted", not)
		}
	}
}

func TestComputeWantedMissing(t *testing.T) {
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	ws := ComputeWanted(testShow(MonitoringModeMissing), testSeasons(), testEpisodes(), now)
	keys := wantedKeys(ws)
	// Availability is empty, so all monitored episodes are wanted.
	for _, want := range []string{"1x1", "1x2", "1x3", "2x1", "2x2"} {
		if !keys[want] {
			t.Errorf("missing mode: expected %s wanted, got %v", want, keys)
		}
	}
}

func TestComputeWantedStartFrom(t *testing.T) {
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	show := testShow(MonitoringModeStartFrom)
	s := 1
	e := 2
	show.StartFromSeason = &s
	show.StartFromEpisode = &e
	ws := ComputeWanted(show, testSeasons(), testEpisodes(), now)
	keys := wantedKeys(ws)
	for _, want := range []string{"1x2", "1x3", "2x1", "2x2"} {
		if !keys[want] {
			t.Errorf("start_from mode: expected %s wanted, got %v", want, keys)
		}
	}
	if keys["1x1"] {
		t.Errorf("start_from mode: 1x1 before start point but wanted")
	}
}

func TestComputeWantedAirDateEligibility(t *testing.T) {
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	// Missing air date is eligible in all modes (may be an unaired special).
	show := testShow(MonitoringModeAll)
	eps := []Episode{
		{ID: 1, ShowID: 1, SeasonNumber: 1, EpisodeNumber: 1, AirDate: "", Monitored: true},
	}
	ws := ComputeWanted(show, nil, eps, now)
	if len(ws.Wanted) != 1 {
		t.Errorf("all mode: missing air date should be eligible, got %d wanted", len(ws.Wanted))
	}

	// Aired episode never wanted by future mode.
	show2 := testShow(MonitoringModeFuture)
	eps2 := []Episode{
		{ID: 1, ShowID: 1, SeasonNumber: 1, EpisodeNumber: 1, AirDate: "2024-01-01", Monitored: true},
	}
	ws2 := ComputeWanted(show2, nil, eps2, now)
	if len(ws2.Wanted) != 0 {
		t.Errorf("future mode: aired episode should not be wanted, got %d", len(ws2.Wanted))
	}
}

func TestComputeWantedFrontierOrdering(t *testing.T) {
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	show := testShow(MonitoringModeAll)
	show.WatchOrder = WatchOrderAir
	ws := ComputeWanted(show, testSeasons(), testEpisodes(), now)
	if len(ws.Frontier) != 5 {
		t.Fatalf("expected 5 frontier entries, got %d", len(ws.Frontier))
	}
	// Air order: 1x1 (2024-01-01), 1x2 (2024-02-01), 2x1 (2024-03-01), 1x3 (2099), 2x2 (missing -> standard position).
	expected := []string{"1x1", "1x2", "2x1", "1x3", "2x2"}
	for i, want := range expected {
		if episodeKey(ws.Frontier[i]) != want {
			t.Errorf("air frontier[%d]: expected %s, got %s", i, want, episodeKey(ws.Frontier[i]))
		}
	}
}

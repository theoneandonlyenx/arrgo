package shows

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

func TestParseEpisodeKey(t *testing.T) {
	cases := []struct {
		key        string
		show, s, e int
		ok         bool
	}{
		{"tmdb:1396:s1e4", 1396, 1, 4, true},
		{"tmdb:1396:s2e10", 1396, 2, 10, true},
		{"tmdb:1396", 0, 0, 0, false},
		{"tmdb:1396:s1", 0, 0, 0, false},
		{"movies:1396:s1e4", 0, 0, 0, false},
		{"", 0, 0, 0, false},
	}
	for _, tc := range cases {
		show, s, e, ok := ParseEpisodeKey(tc.key)
		if ok != tc.ok || show != tc.show || s != tc.s || e != tc.e {
			t.Errorf("ParseEpisodeKey(%q) = (%d,%d,%d,%v), want (%d,%d,%d,%v)",
				tc.key, show, s, e, ok, tc.show, tc.s, tc.e, tc.ok)
		}
	}
}

func mkEpisode(season, ep int) Episode {
	return Episode{SeasonNumber: season, EpisodeNumber: ep}
}

func TestComputePrioritiesFrontierOrdering(t *testing.T) {
	for _, test := range []struct {
		name   string
		wanted WantedSet
		active []EpisodeIntent
		want   []string // "SxEy:priority" in queue order
	}{
		{
			name:   "earliest active episode is top",
			wanted: WantedSet{Wanted: []Episode{mkEpisode(1, 1), mkEpisode(1, 2), mkEpisode(1, 3)}},
			active: []EpisodeIntent{{Season: 1, Episode: 3, InfoHash: "h3"}, {Season: 1, Episode: 1, InfoHash: "h1"}, {Season: 1, Episode: 2, InfoHash: "h2"}},
			want:   []string{"1x1:top", "1x2:normal", "1x3:normal"},
		},
		{
			name:   "top moves on once the first episode is done",
			wanted: WantedSet{Wanted: []Episode{mkEpisode(1, 1), mkEpisode(1, 2), mkEpisode(1, 3)}},
			active: []EpisodeIntent{{Season: 1, Episode: 3, InfoHash: "h3"}, {Season: 1, Episode: 2, InfoHash: "h2"}},
			want:   []string{"1x2:top", "1x3:normal"},
		},
		{
			name:   "an episode still searching has no torrent to lead",
			wanted: WantedSet{Wanted: []Episode{mkEpisode(1, 1), mkEpisode(1, 2)}},
			active: []EpisodeIntent{{Season: 1, Episode: 1}, {Season: 1, Episode: 2, InfoHash: "h2"}},
			want:   []string{"1x1:normal", "1x2:top"},
		},
		{
			name: "watch order comes from the frontier",
			wanted: WantedSet{Wanted: []Episode{mkEpisode(1, 1), mkEpisode(2, 1)},
				Frontier: []Episode{mkEpisode(2, 1), mkEpisode(1, 1)}},
			active: []EpisodeIntent{{Season: 1, Episode: 1, InfoHash: "h1"}, {Season: 2, Episode: 1, InfoHash: "h21"}},
			want:   []string{"2x1:top", "1x1:normal"},
		},
	} {
		items := ComputePriorities(test.wanted, test.active)
		got := make([]string, 0, len(items))
		for _, item := range items {
			got = append(got, fmt.Sprintf("%dx%d:%s", item.Season, item.Episode, item.Priority))
		}
		if !slices.Equal(got, test.want) {
			t.Errorf("%s: priorities = %v, want %v", test.name, got, test.want)
		}
	}
}

func TestComputePrioritiesExcludesNoLongerWanted(t *testing.T) {
	wanted := WantedSet{Wanted: []Episode{mkEpisode(1, 1)}}
	active := []EpisodeIntent{
		{ShowID: 10, Season: 1, Episode: 1, InfoHash: "h1"},
		{ShowID: 10, Season: 1, Episode: 5, InfoHash: "h5"}, // no longer wanted
	}
	items := ComputePriorities(wanted, active)
	if len(items) != 1 || items[0].Episode != 1 {
		t.Fatalf("got %+v, want only episode 1", items)
	}
}

type stubClient struct {
	caps         downloader.Capabilities
	queue        map[string]downloader.QueuePriority
	file         map[string][]int
	calls        []string
	filePriority map[string]map[int]downloader.FilePriority
	files        map[string][]downloader.FileInfo // hash -> torrent files, for GetFiles
}

func (c *stubClient) Name() string                                                 { return "stub" }
func (c *stubClient) Capabilities() downloader.Capabilities                        { return c.caps }
func (c *stubClient) Probe(context.Context) error                                  { return nil }
func (c *stubClient) Add(context.Context, string, downloader.AddOptions) error     { return nil }
func (c *stubClient) Inspect(context.Context, string) (*downloader.Torrent, error) { return nil, nil }
func (c *stubClient) List(context.Context, downloader.ListFilter) ([]downloader.Torrent, error) {
	return nil, nil
}
func (c *stubClient) GetFiles(_ context.Context, hash string) ([]downloader.FileInfo, error) {
	return c.files[hash], nil
}
func (c *stubClient) Remove(context.Context, string, downloader.RemoveOptions) error { return nil }
func (c *stubClient) Pause(context.Context, ...string) error                         { return nil }
func (c *stubClient) Resume(context.Context, ...string) error                        { return nil }
func (c *stubClient) Recheck(context.Context, ...string) error                       { return nil }
func (c *stubClient) Reannounce(context.Context, ...string) error                    { return nil }
func (c *stubClient) Trackers(context.Context, string) ([]downloader.TrackerStatus, error) {
	return nil, nil
}
func (c *stubClient) SetQueuePriority(_ context.Context, hash string, p downloader.QueuePriority) error {
	if c.queue == nil {
		c.queue = map[string]downloader.QueuePriority{}
	}
	c.queue[hash] = p
	c.calls = append(c.calls, hash+":"+string(p))
	return nil
}
func (c *stubClient) SetFilePriority(_ context.Context, hash string, indices []int, p downloader.FilePriority) error {
	if c.file == nil {
		c.file = map[string][]int{}
	}
	c.file[hash] = append(c.file[hash], indices...)
	if c.filePriority == nil {
		c.filePriority = map[string]map[int]downloader.FilePriority{}
	}
	if c.filePriority[hash] == nil {
		c.filePriority[hash] = map[int]downloader.FilePriority{}
	}
	for _, idx := range indices {
		c.filePriority[hash][idx] = p
	}
	return nil
}

func TestApplyPrioritiesCapabilityGated(t *testing.T) {
	c := &stubClient{}
	// No capabilities → no-op, no error.
	if err := ApplyPriorities(context.Background(), c, []FrontierItem{{InfoHash: "h1", Priority: PriorityTop}}); err != nil {
		t.Fatalf("no-capability apply errored: %v", err)
	}
	if c.queue != nil {
		t.Fatalf("queue mutated without capability: %+v", c.queue)
	}
}

func TestApplyPrioritiesQueuesInWatchOrder(t *testing.T) {
	var caps downloader.Capabilities
	caps.Add(downloader.CapabilitySetQueuePriority)
	c := &stubClient{caps: caps}
	frontier := []FrontierItem{
		{InfoHash: "h1", Position: 0, Priority: PriorityTop},
		{InfoHash: "h3", Position: 2, Priority: PriorityNormal},
		{InfoHash: "h2", Position: 1, Priority: PriorityNormal},
		{InfoHash: "hs", Position: 3, Priority: PriorityStalled},
		{Position: 4, Priority: PriorityNormal},
	}
	if err := ApplyPriorities(context.Background(), c, frontier); err != nil {
		t.Fatalf("apply: %v", err)
	}
	want := []string{"hs:decrease", "h3:top", "h2:top", "h1:top"}
	if !slices.Equal(c.calls, want) {
		t.Fatalf("calls = %v, want %v", c.calls, want)
	}
}

func TestApplyFilePrioritiesPackEarliestFirst(t *testing.T) {
	var caps downloader.Capabilities
	caps.Add(downloader.CapabilitySetFilePriority)
	c := &stubClient{caps: caps}
	torrent := downloader.Torrent{Hash: "pack"}
	// Random file order: file 0 = ep 3, file 1 = ep 1 (earliest), file 2 = ep 2.
	mappings := []parser.FileMapping{
		{File: "Show.S01E03.mkv", Episodes: []parser.EpisodeRef{{Season: 1, Episode: 3}}},
		{File: "Show.S01E01.mkv", Episodes: []parser.EpisodeRef{{Season: 1, Episode: 1}}},
		{File: "Show.S01E02.mkv", Episodes: []parser.EpisodeRef{{Season: 1, Episode: 2}}},
	}
	frontier := []FrontierItem{
		{Season: 1, Episode: 1, Position: 0, Priority: PriorityTop},
		{Season: 1, Episode: 2, Position: 1, Priority: PriorityNormal},
		{Season: 1, Episode: 3, Position: 2, Priority: PriorityNormal},
	}
	if err := ApplyFilePriorities(context.Background(), c, torrent, mappings, frontier, nil); err != nil {
		t.Fatalf("apply file priorities: %v", err)
	}
	// File index 1 (ep 1) should be in the high set; 0 and 2 normal.
	if len(c.file["pack"]) != 3 {
		t.Fatalf("file priorities = %+v, want 3 indices", c.file["pack"])
	}
}

func TestApplyFilePrioritiesSkipsFulfilledEpisode(t *testing.T) {
	var caps downloader.Capabilities
	caps.Add(downloader.CapabilitySetFilePriority)
	c := &stubClient{caps: caps}
	torrent := downloader.Torrent{Hash: "pack"}
	// file 0 = ep 2 (already fulfilled from a separate earlier download),
	// file 1 = ep 1 (the actually wanted, actively-searching episode).
	mappings := []parser.FileMapping{
		{File: "Show.S01E02.mkv", Episodes: []parser.EpisodeRef{{Season: 1, Episode: 2}}},
		{File: "Show.S01E01.mkv", Episodes: []parser.EpisodeRef{{Season: 1, Episode: 1}}},
	}
	frontier := []FrontierItem{
		{Season: 1, Episode: 1, Position: 0, Priority: PriorityTop, InfoHash: "pack"},
	}
	fulfilled := []parser.EpisodeRef{{Season: 1, Episode: 2}}
	if err := ApplyFilePriorities(context.Background(), c, torrent, mappings, frontier, fulfilled); err != nil {
		t.Fatalf("apply file priorities: %v", err)
	}
	if got := c.filePriority["pack"][0]; got != downloader.FilePrioritySkip {
		t.Errorf("fulfilled sibling episode file priority = %v, want Skip", got)
	}
	if got := c.filePriority["pack"][1]; got != downloader.FilePriorityMaximum {
		t.Errorf("wanted episode file priority = %v, want Maximum", got)
	}
}

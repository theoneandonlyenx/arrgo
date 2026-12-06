package wanted

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
)

type fakeMovies []movies.CutoffUnmetMovie

func (f fakeMovies) CutoffUnmet() ([]movies.CutoffUnmetMovie, error) { return f, nil }
func (f fakeMovies) WantsUpgrade(id int64) (bool, error) {
	for _, m := range f {
		if m.IntentID == id {
			return true, nil
		}
	}
	return false, nil
}

type fakeEpisodes []shows.CutoffUnmetEpisode

func (f fakeEpisodes) CutoffUnmet() ([]shows.CutoffUnmetEpisode, error) { return f, nil }
func (f fakeEpisodes) WantsUpgrade(id int64) (bool, error) {
	for _, e := range f {
		if e.IntentID == id {
			return true, nil
		}
	}
	return false, nil
}

type fakeUpgrades struct {
	schedule map[int64]fulfillment.UpgradeSchedule
	marked   []int64
	searched []int64
}

func (f *fakeUpgrades) SearchNow(_ context.Context, id int64) (bool, error) {
	f.searched = append(f.searched, id)
	return true, nil
}
func (f *fakeUpgrades) MarkDue(ids []int64) (int, error) {
	f.marked = append(f.marked, ids...)
	return len(ids), nil
}
func (f *fakeUpgrades) Schedule(ids []int64) (map[int64]fulfillment.UpgradeSchedule, error) {
	return f.schedule, nil
}

func newFixture() (*Service, *fakeUpgrades) {
	last := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	up := &fakeUpgrades{schedule: map[int64]fulfillment.UpgradeSchedule{
		1: {IntentID: 1, Searches: 2, LastSearchedAt: last, NextSearchAt: last.Add(24 * time.Hour)},
	}}
	m := fakeMovies{
		{MovieID: 5, IntentID: 1, Title: "Dune", Year: 2021, ProfileName: "HD-1080p", CurrentQuality: "WEBDL-1080p", CutoffQuality: "Bluray-1080p"},
		{MovieID: 6, IntentID: 2, Title: "Zodiac", Year: 2007},
	}
	e := fakeEpisodes{
		{IntentID: 3, ShowID: 9, ShowTitle: "andor", Season: 1, Episode: 2, EpisodeTitle: "That Would Be Me"},
		{IntentID: 4, ShowID: 9, ShowTitle: "andor", Season: 1, Episode: 3},
	}
	return New(m, e, up), up
}

func ids(records []Record) string {
	var out []string
	for _, r := range records {
		out = append(out, fmt.Sprint(r.IntentID))
	}
	return strings.Join(out, ",")
}

func TestCutoffMergesByTitleAndFiltersKind(t *testing.T) {
	svc, _ := newFixture()
	for kind, want := range map[Kind]string{KindAll: "3,4,1,2", KindMovie: "1,2", KindEpisode: "3,4"} {
		records, err := svc.Cutoff(kind)
		if err != nil {
			t.Fatal(err)
		}
		if got := ids(records); got != want {
			t.Errorf("Cutoff(%s) = %s, want %s", kind, got, want)
		}
	}
}

func TestCutoffCopiesScheduleAndShapesJSON(t *testing.T) {
	svc, up := newFixture()
	records, err := svc.Cutoff(KindAll)
	if err != nil {
		t.Fatal(err)
	}
	dune := records[2]
	if !dune.LastSearchedAt.Equal(up.schedule[1].LastSearchedAt) || !dune.NextSearchAt.Equal(up.schedule[1].NextSearchAt) {
		t.Fatalf("schedule not copied: %+v", dune)
	}
	raw, _ := json.Marshal(dune)
	want := `{"intentId":1,"kind":"movie","movieId":5,"showId":0,"season":0,"episode":0,"title":"Dune","year":2021,"currentQuality":"WEBDL-1080p","cutoffQuality":"Bluray-1080p","profileName":"HD-1080p","lastSearchedAt":"2026-12-01T00:00:00Z","nextSearchAt":"2026-12-02T00:00:00Z"}`
	if string(raw) != want {
		t.Fatalf("json = %s\nwant   %s", raw, want)
	}
	raw, _ = json.Marshal(records[0])
	if !strings.Contains(string(raw), `"kind":"episode","movieId":0,"showId":9,"season":1,"episode":2,"title":"andor","episodeTitle":"That Would Be Me"`) || strings.Contains(string(raw), "SearchAt") {
		t.Fatalf("episode json = %s", raw)
	}
}

func TestSearchAllMarksListedIntentsDue(t *testing.T) {
	svc, up := newFixture()
	n, err := svc.SearchAll(KindMovie)
	if err != nil || n != 2 || fmt.Sprint(up.marked) != "[1 2]" {
		t.Fatalf("SearchAll(movie) = %d, %v; marked %v", n, err, up.marked)
	}
	empty := New(fakeMovies{}, nil, up)
	if n, err := empty.SearchAll(KindAll); err != nil || n != 0 || len(up.marked) != 2 {
		t.Fatalf("empty SearchAll = %d, %v; marked %v", n, err, up.marked)
	}
}

func TestSearchOnlyRunsForCutoffUnmetIntents(t *testing.T) {
	svc, up := newFixture()
	for _, id := range []int64{1, 4} {
		if grabbed, err := svc.Search(context.Background(), id); err != nil || !grabbed {
			t.Fatalf("Search(%d) = %v, %v", id, grabbed, err)
		}
	}
	if _, err := svc.Search(context.Background(), 99); !errors.Is(err, ErrNotCutoffUnmet) {
		t.Fatalf("Search(99) err = %v", err)
	}
	if fmt.Sprint(up.searched) != "[1 4]" {
		t.Fatalf("searched %v", up.searched)
	}
}

func TestParseKind(t *testing.T) {
	for in, want := range map[string]Kind{"": KindAll, "all": KindAll, "movie": KindMovie, "episode": KindEpisode} {
		if got, err := ParseKind(in); err != nil || got != want {
			t.Errorf("ParseKind(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := ParseKind("series"); err == nil {
		t.Error("ParseKind(series) accepted")
	}
}

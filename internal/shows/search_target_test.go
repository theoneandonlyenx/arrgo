package shows

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

var targetNow = time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)

func countingShowTMDb(t *testing.T, code int, calls *atomic.Int32) *tmdb.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(code)
		if code == http.StatusOK {
			_, _ = w.Write([]byte(identityShowJSON))
		}
	}))
	t.Cleanup(server.Close)
	client := tmdb.NewClient("test")
	client.SetBaseURL(server.URL)
	return client
}

func newTargetService(t *testing.T, client *tmdb.Client) *Service {
	t.Helper()
	db := newTestDB(t)
	t.Cleanup(func() { db.Close() })
	svc := NewService(db, &config.Config{}, client, nil, nil, nil, nil)
	configureLifecycle(t, svc, &lifecycleClock{now: targetNow})
	return svc
}

func seedTargetShow(t *testing.T, svc *Service, show *Show, episodes []Episode, unmonitored ...int) {
	t.Helper()
	show.Monitored, show.QualityProfileID, show.RootFolderPath = true, 1, "/tv"
	if err := svc.repo.Create(show); err != nil {
		t.Fatal(err)
	}
	var seasons []Season
	seen := map[int]bool{}
	for _, ep := range episodes {
		if !seen[ep.SeasonNumber] {
			seen[ep.SeasonNumber] = true
			seasons = append(seasons, Season{SeasonNumber: ep.SeasonNumber, Monitored: true})
		}
	}
	if err := svc.repo.ReplaceInventory(show.ID, seasons, episodes); err != nil {
		t.Fatal(err)
	}
	stored, err := svc.repo.Episodes(show.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ep := range stored {
		monitored := true
		for _, n := range unmonitored {
			if ep.SeasonNumber*1000+ep.EpisodeNumber == n {
				monitored = false
			}
		}
		if err := svc.repo.SetEpisodeMonitored(ep.ID, monitored); err != nil {
			t.Fatal(err)
		}
	}
}

func episodeTarget(tmdbID, season, episode int, title string) (*fulfillment.Intent, *indexer.Target) {
	intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeEpisode, ExternalKey: fmt.Sprintf("tmdb:%d:s%de%d", tmdbID, season, episode), Title: fmt.Sprintf("%s S%02dE%02d", title, season, episode)}
	return intent, &indexer.Target{Kind: indexer.TargetEpisode, Titles: []string{title}, TmdbID: tmdbID, Season: season, Episode: episode}
}

func resolveTarget(t *testing.T, svc *Service, tmdbID, season, episode int, title string) *indexer.Target {
	t.Helper()
	intent, target := episodeTarget(tmdbID, season, episode, title)
	if err := svc.SearchTarget(context.Background(), intent, target); err != nil {
		t.Fatal(err)
	}
	return target
}

func absolute(n int) *int { return &n }

func TestSearchTargetFillsShowIdentityAndSceneOffsets(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("synced show contacted tmdb")
	}))
	t.Cleanup(server.Close)
	client := tmdb.NewClient("test")
	client.SetBaseURL(server.URL)
	svc := newTargetService(t, client)
	show := &Show{TmdbID: 131041, Title: "BLUE LOCK", Year: 2022, ImdbID: "tt13660178", TvdbID: 400806,
		OriginalTitle: "ブルーロック", OriginalLanguage: "ja", OriginCountries: []string{"JP"},
		AlternateTitles: []string{"ブルーロック", "Blue Lock", "Buru Rokku"}, EpisodeRuntimeMinutes: 24, IdentitySyncedAt: targetNow}
	seedTargetShow(t, svc, show, []Episode{
		{SeasonNumber: 1, EpisodeNumber: 28, AirDate: "2024-10-05"},
		{SeasonNumber: 1, EpisodeNumber: 29, AirDate: "2024-10-12"},
	})
	if err := svc.repo.SetSceneMapping(show.ID, 2, 24, targetNow); err != nil {
		t.Fatal(err)
	}

	target := resolveTarget(t, svc, 131041, 1, 29, "Blue Lock")

	want := indexer.Target{Kind: indexer.TargetEpisode, Titles: []string{"BLUE LOCK", "ブルーロック", "Buru Rokku"}, Year: 2022,
		OriginalLanguage: "Japanese", OriginCountries: []string{"JP"}, RuntimeMinutes: 24, ImdbID: "tt13660178", TmdbID: 131041, TvdbID: 400806,
		Season: 1, Episode: 29, AirDate: "2024-10-12", YearEpisode: 2, YearEpisodeCount: 2, SeasonEpisodeCount: 2, SeasonWantedCount: 2, SceneEpisodeOffsets: map[int]int{2: 24}}
	if !reflect.DeepEqual(*target, want) {
		t.Fatalf("target = %+v, want %+v", *target, want)
	}
}

func TestSearchTargetFillsAnimeAbsoluteEpisode(t *testing.T) {
	svc := newTargetService(t, nil)
	seedTargetShow(t, svc, &Show{TmdbID: 37854, Title: "One Piece", Year: 1999, EpisodeRuntimeMinutes: 24, IdentitySyncedAt: targetNow}, []Episode{
		{SeasonNumber: 21, EpisodeNumber: 1, AbsoluteNumber: absolute(892), AirDate: "2019-07-07", RuntimeMinutes: 25},
		{SeasonNumber: 21, EpisodeNumber: 2, AbsoluteNumber: absolute(893), AirDate: "2019-07-14"},
	})

	target := resolveTarget(t, svc, 37854, 21, 1, "One Piece")

	if target.AbsoluteEpisode != 892 || target.RuntimeMinutes != 25 || target.AirDate != "2019-07-07" || target.Year != 1999 {
		t.Fatalf("target = %+v, want absolute 892, runtime 25, air date 2019-07-07", *target)
	}
	release := parser.Parse("[SubsPlease] One Piece - 892 (1080p) [ABCDEF12].mkv")
	if reasons := indexer.MatchTarget(indexer.NormalizedCandidate{Parsed: release}, *target); len(reasons) != 0 {
		t.Fatalf("absolute-numbered release rejected: %v", reasons)
	}
}

func TestSearchTargetFillsDailyEpisodeAirDate(t *testing.T) {
	svc := newTargetService(t, nil)
	seedTargetShow(t, svc, &Show{TmdbID: 2224, Title: "The Daily Show", Year: 1996, EpisodeRuntimeMinutes: 30, IdentitySyncedAt: targetNow}, []Episode{
		{SeasonNumber: 29, EpisodeNumber: 14, AirDate: "2024-01-17"},
		{SeasonNumber: 29, EpisodeNumber: 15, AirDate: "2024-01-18"},
	})

	target := resolveTarget(t, svc, 2224, 29, 15, "The Daily Show")

	if target.AirDate != "2024-01-18" || target.AbsoluteEpisode != 0 || target.RuntimeMinutes != 30 {
		t.Fatalf("target = %+v, want air date 2024-01-18 and show runtime 30", *target)
	}
	release := parser.Parse("The.Daily.Show.2024.01.18.1080p.WEB.h264-GRP")
	if reasons := indexer.MatchTarget(indexer.NormalizedCandidate{Parsed: release}, *target); len(reasons) != 0 {
		t.Fatalf("air-dated release rejected: %v", reasons)
	}
}

func TestSearchTargetSeasonWantedCountSkipsAvailableEpisodes(t *testing.T) {
	svc := newTargetService(t, nil)
	episodes := []Episode{{SeasonNumber: 1, EpisodeNumber: 0, IsSpecial: true}}
	for n := 1; n <= 6; n++ {
		episodes = append(episodes, Episode{SeasonNumber: 1, EpisodeNumber: n, AirDate: "2020-01-0" + fmt.Sprint(n)})
	}
	episodes = append(episodes, Episode{SeasonNumber: 2, EpisodeNumber: 1, AirDate: "2021-01-01"})
	seedTargetShow(t, svc, &Show{TmdbID: 500, Title: "Partly Done", Year: 2020, IdentitySyncedAt: targetNow}, episodes, 1006)

	frepo := fulfillment.NewRepository(svc.repo.db.DB)
	intents := map[int]*fulfillment.Intent{}
	for episode, state := range map[int]fulfillment.IntentState{1: fulfillment.IntentFulfilled, 2: fulfillment.IntentWanted, 3: fulfillment.IntentWanted, 5: fulfillment.IntentFulfilled} {
		intent := &fulfillment.Intent{MediaType: fulfillment.MediaTypeEpisode, ExternalKey: fmt.Sprintf("tmdb:500:s1e%d", episode), Title: "Partly Done",
			QualityProfileID: 1, RootFolderPath: "/tv", State: state, Reason: fulfillment.ReasonIntentCreated, PolicyVersion: 1, CreatedAt: targetNow, UpdatedAt: targetNow}
		if err := frepo.CreateIntent(intent); err != nil {
			t.Fatal(err)
		}
		intents[episode] = intent
	}
	file := seedImportedFile(t, svc, intents[2].ID, 1, []parser.EpisodeRef{{Season: 1, Episode: 2}}, "/dl/e2.mkv", "/tv/e2.mkv", 100)
	tx, err := svc.repo.db.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.repo.RecordEpisodeQualityVersionTx(tx, versionRow(intents[2].ID, file.AttemptID, file.ID, 7, targetNow)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	target := resolveTarget(t, svc, 500, 1, 5, "Partly Done")

	if target.SeasonEpisodeCount != 6 || target.SeasonWantedCount != 3 {
		t.Fatalf("season counts = %d episodes, %d wanted; want 6 and 3 (episodes 3, 4 and the intent's own 5)", target.SeasonEpisodeCount, target.SeasonWantedCount)
	}
}

func TestSearchTargetLazySyncsShowIdentityOnce(t *testing.T) {
	var calls atomic.Int32
	svc := newTargetService(t, countingShowTMDb(t, http.StatusOK, &calls))
	seedTargetShow(t, svc, &Show{TmdbID: 1429, Title: "Attack on Titan", Year: 2013}, nil)

	for range 2 {
		target := resolveTarget(t, svc, 1429, 1, 1, "Attack on Titan")
		if want := append([]string{"Attack on Titan"}, identityShowAliases...); !reflect.DeepEqual(target.Titles, want) {
			t.Fatalf("titles = %q, want %q", target.Titles, want)
		}
		if target.OriginalLanguage != "Japanese" || !reflect.DeepEqual(target.OriginCountries, []string{"JP"}) || target.RuntimeMinutes != 24 || target.SeasonWantedCount != 1 {
			t.Fatalf("target = %+v", *target)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("tmdb calls = %d, want exactly one lazy sync", calls.Load())
	}
}

func TestSearchTargetLazySyncFailureKeepsStoredTarget(t *testing.T) {
	var calls atomic.Int32
	svc := newTargetService(t, countingShowTMDb(t, http.StatusServiceUnavailable, &calls))
	seedTargetShow(t, svc, &Show{TmdbID: 1429, Title: "Attack on Titan", Year: 2013}, nil)

	for range 2 {
		intent, target := episodeTarget(1429, 1, 1, "Attack on Titan")
		if err := svc.SearchTarget(context.Background(), intent, target); err != nil {
			t.Fatalf("tmdb outage failed the search: %v", err)
		}
		if !reflect.DeepEqual(target.Titles, []string{"Attack on Titan"}) || target.Year != 2013 || target.OriginalLanguage != "" {
			t.Fatalf("target = %+v, want the stored identity only", *target)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("tmdb calls = %d, want one attempt", calls.Load())
	}
}

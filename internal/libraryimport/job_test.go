package libraryimport

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

const (
	movieTMDb = 603
	showTMDb  = 1396
)

type countingSearch struct{ calls int }

func (s *countingSearch) Search(context.Context, int64, fulfillment.SearchTrigger, fulfillment.Actor, string) (*fulfillment.SearchResult, error) {
	s.calls++
	return &fulfillment.SearchResult{}, nil
}

type jobEnv struct {
	svc   *Service
	clock interface {
		fulfillment.Clock
		Advance(time.Duration)
	}
	sched     *fulfillment.Scheduler
	repo      *fulfillment.Repository
	movies    *movies.Service
	shows     *shows.Service
	search    *countingSearch
	profileID int
	moviesDir string
	showsDir  string
}

func newJobEnv(t *testing.T) *jobEnv {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/movie/603":
			_ = json.NewEncoder(w).Encode(tmdb.MovieDetails{ID: movieTMDb, Title: "The Matrix", Status: "Released", ReleaseDate: "1999-03-31"})
		case "/tv/1396":
			_ = json.NewEncoder(w).Encode(tmdb.TVShowDetails{ID: showTMDb, Name: "Breaking Bad", Status: "Ended", FirstAirDate: "2008-01-20",
				Seasons: []tmdb.TVSeasonSummary{{SeasonNumber: 1, EpisodeCount: 3}}})
		case "/tv/1396/external_ids":
			_ = json.NewEncoder(w).Encode(tmdb.TVExternalIDs{ID: showTMDb})
		case "/tv/1396/season/1":
			_ = json.NewEncoder(w).Encode(tmdb.TVSeasonDetails{ID: 1, SeasonNumber: 1, Episodes: []tmdb.TVEpisode{
				{ID: 1, SeasonNumber: 1, EpisodeNumber: 1, Name: "Pilot", AirDate: "2008-01-20"},
				{ID: 2, SeasonNumber: 1, EpisodeNumber: 2, Name: "Two", AirDate: "2008-01-27"},
				{ID: 3, SeasonNumber: 1, EpisodeNumber: 3, Name: "Three", AirDate: "2008-02-03"},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := tmdb.NewClient("test")
	client.SetBaseURL(server.URL)

	db := testDB(t)
	clock := testClock()
	env := &jobEnv{clock: clock, search: &countingSearch{}, moviesDir: t.TempDir(), showsDir: t.TempDir()}
	qualitySvc := quality.NewService(quality.NewRepository(db))
	profiles, err := qualitySvc.List()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("quality profiles: %v", err)
	}
	env.profileID = profiles[0].ID

	env.repo = fulfillment.NewRepository(db.DB)
	env.sched = fulfillment.NewScheduler(env.repo, clock)
	engine := fulfillment.NewEngine(env.repo, clock, nil)
	env.movies = movies.NewService(db, &config.Config{Media: config.MediaConfig{MoviesPath: env.moviesDir}}, nil, client, qualitySvc, nil, nil, nil)
	env.shows = shows.NewService(db, &config.Config{}, client, qualitySvc, nil, nil, nil)
	if err := env.movies.ConfigureFulfillment(engine, env.sched, env.search, clock); err != nil {
		t.Fatal(err)
	}
	if err := env.shows.ConfigureFulfillment(engine, env.sched, nil, clock); err != nil {
		t.Fatal(err)
	}
	svc, err := New(Deps{
		DB: db, Movies: env.movies, Shows: env.shows, Quality: qualitySvc, Scheduler: env.sched, Clock: clock,
		Roots:      func() Roots { return Roots{Movies: []string{env.moviesDir}, Shows: []string{env.showsDir}} },
		Extensions: []string{".mkv"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Register(env.sched); err != nil {
		t.Fatal(err)
	}
	env.svc = svc
	return env
}

// matched scans the roots and returns the item at path as a user-reviewed match.
func (e *jobEnv) matched(t *testing.T, path string, tmdbID int, title string, year int) *Item {
	t.Helper()
	if _, err := e.svc.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	item, err := e.svc.repo.GetByPath(path)
	if err != nil || item == nil {
		t.Fatalf("item %s not scanned: %v", path, err)
	}
	item.State, item.Match = StateMatched, &Candidate{TmdbID: tmdbID, Title: title, Year: year}
	if err := e.svc.repo.Upsert(item); err != nil {
		t.Fatal(err)
	}
	return item
}

func (e *jobEnv) queue(t *testing.T, ids ...int64) {
	t.Helper()
	if _, err := e.svc.Queue(context.Background(), QueueRequest{ItemIDs: ids, QualityProfileID: e.profileID, Monitored: true, MonitoringMode: "all"}); err != nil {
		t.Fatal(err)
	}
}

func (e *jobEnv) run(t *testing.T) {
	t.Helper()
	if _, err := e.sched.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (e *jobEnv) item(t *testing.T, id int64) *Item {
	t.Helper()
	item, err := e.svc.repo.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func importedFiles(t *testing.T, e *jobEnv) []*fulfillment.ImportedMediaFile {
	t.Helper()
	files, err := e.repo.ListImportedMediaFiles()
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestQueueValidation(t *testing.T) {
	env := newJobEnv(t)
	ctx := context.Background()
	if _, err := env.svc.Queue(ctx, QueueRequest{QualityProfileID: env.profileID}); err == nil {
		t.Fatal("empty selection accepted")
	}
	if _, err := env.svc.Queue(ctx, QueueRequest{ItemIDs: []int64{1}, QualityProfileID: 9999}); err == nil {
		t.Fatal("unknown quality profile accepted")
	}
	if _, err := env.svc.Queue(ctx, QueueRequest{ItemIDs: []int64{1}, QualityProfileID: env.profileID, MonitoringMode: "bogus"}); err == nil {
		t.Fatal("bad monitoring mode accepted")
	}
	if _, err := env.svc.Queue(ctx, QueueRequest{ItemIDs: []int64{1}, QualityProfileID: env.profileID}); err != ErrNothingToImport {
		t.Fatalf("missing item: %v", err)
	}
	dir := filepath.Join(env.moviesDir, "Unmatched (2000)")
	writeFile(t, filepath.Join(dir, "Unmatched.2000.mkv"), "x")
	if _, err := env.svc.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	item, _ := env.svc.repo.GetByPath(dir)
	if _, err := env.svc.Queue(ctx, QueueRequest{ItemIDs: []int64{item.ID}, QualityProfileID: env.profileID}); err != ErrNothingToImport {
		t.Fatalf("unmatched item queued: %v", err)
	}
}

func TestMovieImportsInPlaceAndIsIdempotent(t *testing.T) {
	env := newJobEnv(t)
	dir := filepath.Join(env.moviesDir, "The Matrix (1999)")
	video := filepath.Join(dir, "The.Matrix.1999.1080p.BluRay.x264.mkv")
	writeFile(t, video, strings.Repeat("v", 100))
	writeFile(t, filepath.Join(dir, "The.Matrix.1999.sample.mkv"), "s")
	before, _ := os.Stat(video)
	item := env.matched(t, dir, movieTMDb, "The Matrix", 1999)

	env.queue(t, item.ID)
	if got := env.item(t, item.ID); got.State != StateQueued || got.IntentID == 0 {
		t.Fatalf("after queue: %+v", got)
	}
	env.run(t)

	got := env.item(t, item.ID)
	if got.State != StateImported || got.ImportedFiles != 1 || got.Reason != "" {
		t.Fatalf("after run: state=%s files=%d reason=%q", got.State, got.ImportedFiles, got.Reason)
	}
	movie, err := env.movies.GetByTmdbID(movieTMDb)
	if err != nil || movie == nil || !movie.HasFile || movie.FulfillmentIntentID != got.IntentID {
		t.Fatalf("movie not available: %+v %v", movie, err)
	}
	intent, err := env.repo.GetIntent(got.IntentID)
	if err != nil || intent.State != fulfillment.IntentFulfilled {
		t.Fatalf("intent: %+v %v", intent, err)
	}
	files := importedFiles(t, env)
	if len(files) != 1 || files[0].Path != video || files[0].Mode != fulfillment.ImportModeExisting {
		t.Fatalf("imported files: %+v", files)
	}
	version, err := movies.NewRepository(env.svc.deps.DB).CurrentQualityVersion(movie.ID)
	if err != nil || version == nil || version.ProfileID != env.profileID || version.QualityID == 0 {
		t.Fatalf("quality version: %+v %v", version, err)
	}
	after, _ := os.Stat(video)
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("import modified the user's file")
	}
	env.run(t)
	if env.search.calls != 0 {
		t.Fatalf("imported movie was searched %d times", env.search.calls)
	}

	// Re-running the same job (a replay after a crash) registers nothing new.
	env.svc.repo.Upsert(&Item{ID: 0, Path: "unused", State: StateUnmatched, MediaType: MediaMovie, RootPath: env.moviesDir, CreatedAt: env.clock.Now(), UpdatedAt: env.clock.Now()})
	again := env.item(t, item.ID)
	again.State = StateQueued
	if err := env.svc.repo.Upsert(again); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(jobPayload{ItemID: item.ID})
	if err := env.svc.handle(context.Background(), &fulfillment.WorkItem{Payload: payload, MaxAttempts: 3}); err != nil {
		t.Fatal(err)
	}
	if got := env.item(t, item.ID); got.State != StateImported || got.ImportedFiles != 1 {
		t.Fatalf("replay: %+v", got)
	}
	if n := len(importedFiles(t, env)); n != 1 {
		t.Fatalf("replay registered %d files", n)
	}
	if _, err := env.svc.Queue(context.Background(), QueueRequest{ItemIDs: []int64{item.ID}, QualityProfileID: env.profileID}); err != ErrNothingToImport {
		t.Fatalf("imported item re-queued: %v", err)
	}
}

func TestMovieResumesAfterInterruptedJob(t *testing.T) {
	env := newJobEnv(t)
	dir := filepath.Join(env.moviesDir, "The Matrix (1999)")
	video := filepath.Join(dir, "The.Matrix.1999.2160p.mkv")
	writeFile(t, video, "movie")
	item := env.matched(t, dir, movieTMDb, "The Matrix", 1999)
	env.queue(t, item.ID)

	// The worker claimed the job and adopted the file, then died before adding the movie.
	if claimed, err := env.repo.ClaimDueWork(env.clock.Now(), 30*time.Second, 10); err != nil || len(claimed) != 1 {
		t.Fatalf("claim: %v %d", err, len(claimed))
	}
	queued := env.item(t, item.ID)
	engine := fulfillment.NewEngine(env.repo, env.clock, nil)
	if _, _, err := engine.AdoptExisting(fulfillment.AdoptExistingCommand{IntentID: queued.IntentID, Path: video, SizeBytes: 5, Actor: fulfillment.ActorSystem, IdempotencyKey: "libraryimport:crashed"}); err != nil {
		t.Fatal(err)
	}
	env.run(t)
	if got := env.item(t, item.ID); got.State != StateQueued {
		t.Fatalf("job ran before its lease expired: %s", got.State)
	}
	env.clock.Advance(time.Minute)
	env.run(t)

	if got := env.item(t, item.ID); got.State != StateImported {
		t.Fatalf("after restart: %s %q", got.State, got.Reason)
	}
	if movie, _ := env.movies.GetByTmdbID(movieTMDb); movie == nil || !movie.HasFile {
		t.Fatalf("movie unavailable: %+v", movie)
	}
	if n := len(importedFiles(t, env)); n != 1 {
		t.Fatalf("imported %d files", n)
	}
}

func TestMovieVanishedFileFails(t *testing.T) {
	env := newJobEnv(t)
	dir := filepath.Join(env.moviesDir, "The Matrix (1999)")
	video := filepath.Join(dir, "The.Matrix.1999.mkv")
	writeFile(t, video, "movie")
	item := env.matched(t, dir, movieTMDb, "The Matrix", 1999)
	env.queue(t, item.ID)
	if err := os.Remove(video); err != nil {
		t.Fatal(err)
	}
	env.run(t)

	got := env.item(t, item.ID)
	if got.State != StateFailed || !strings.HasPrefix(got.Reason, reasonFileMissing) {
		t.Fatalf("got %s %q", got.State, got.Reason)
	}
	if n := len(importedFiles(t, env)); n != 0 {
		t.Fatalf("registered %d files", n)
	}
	// A failed item can be retried once the file is back.
	writeFile(t, video, "movie")
	env.queue(t, item.ID)
	env.run(t)
	if got := env.item(t, item.ID); got.State != StateImported {
		t.Fatalf("retry: %s %q", got.State, got.Reason)
	}
}

func TestMovieSymlinkIsRefused(t *testing.T) {
	env := newJobEnv(t)
	outside := filepath.Join(t.TempDir(), "real.mkv")
	writeFile(t, outside, "movie")
	dir := filepath.Join(env.moviesDir, "The Matrix (1999)")
	link := filepath.Join(dir, "The.Matrix.1999.mkv")
	writeFile(t, filepath.Join(dir, "placeholder.mkv"), "p")
	item := env.matched(t, dir, movieTMDb, "The Matrix", 1999)
	if err := os.Remove(filepath.Join(dir, "placeholder.mkv")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	item.Files = []ScannedFile{{Path: link, SizeBytes: 5}}
	if err := env.svc.repo.Upsert(item); err != nil {
		t.Fatal(err)
	}
	env.queue(t, item.ID)
	env.run(t)
	if got := env.item(t, item.ID); got.State != StateFailed || !strings.HasPrefix(got.Reason, reasonUnsafeFile) {
		t.Fatalf("got %s %q", got.State, got.Reason)
	}
}

func TestMovieAlreadyInLibraryKeepsExistingMedia(t *testing.T) {
	env := newJobEnv(t)
	first := filepath.Join(env.moviesDir, "The Matrix (1999)")
	writeFile(t, filepath.Join(first, "The.Matrix.1999.mkv"), "one")
	second := filepath.Join(env.moviesDir, "The Matrix 1999 Remastered")
	writeFile(t, filepath.Join(second, "The.Matrix.1999.Remastered.mkv"), "two")
	a := env.matched(t, first, movieTMDb, "The Matrix", 1999)
	b := env.matched(t, second, movieTMDb, "The Matrix", 1999)
	env.queue(t, a.ID)
	env.run(t)
	env.queue(t, b.ID)
	env.run(t)

	if got := env.item(t, a.ID); got.State != StateImported {
		t.Fatalf("first: %s", got.State)
	}
	got := env.item(t, b.ID)
	if got.State != StateImported || got.Reason != reasonAlreadyHasMedia || got.ImportedFiles != 0 {
		t.Fatalf("second: %s %q %d", got.State, got.Reason, got.ImportedFiles)
	}
	if n := len(importedFiles(t, env)); n != 1 {
		t.Fatalf("imported %d files", n)
	}
}

func TestShowImportsEpisodesIncludingMultiEpisodeFile(t *testing.T) {
	env := newJobEnv(t)
	dir := filepath.Join(env.showsDir, "Breaking Bad (2008)")
	one := filepath.Join(dir, "Season 01", "Breaking.Bad.S01E01E02.1080p.WEB-DL.x265.mkv")
	three := filepath.Join(dir, "Season 01", "Breaking.Bad.S01E03.720p.HDTV.x264.mkv")
	stray := filepath.Join(dir, "Season 01", "Breaking Bad - Behind Scenes Reel.mkv")
	writeFile(t, one, "ep one and two")
	writeFile(t, three, "ep three")
	writeFile(t, stray, "stray")
	item := env.matched(t, dir, showTMDb, "Breaking Bad", 2008)
	env.queue(t, item.ID)
	env.run(t)

	got := env.item(t, item.ID)
	if got.State != StateImported || got.ImportedFiles != 2 || !strings.Contains(got.Reason, "1 files not matched") {
		t.Fatalf("show item: %s files=%d reason=%q", got.State, got.ImportedFiles, got.Reason)
	}
	show, err := env.shows.GetByTmdbID(showTMDb)
	if err != nil || show == nil {
		t.Fatalf("show: %v", err)
	}
	fulfilled, err := env.shows.FulfilledEpisodes(show.ID)
	if err != nil || len(fulfilled) != 3 {
		t.Fatalf("fulfilled episodes %d: %v", len(fulfilled), err)
	}
	covers := map[string]int{}
	for _, f := range importedFiles(t, env) {
		if f.Mode != fulfillment.ImportModeExisting || len(f.Episodes) == 0 {
			t.Fatalf("imported file: %+v", f)
		}
		covers[f.Path]++
	}
	if covers[one] != 2 || covers[three] != 1 || len(covers) != 2 {
		t.Fatalf("coverage by path: %v", covers)
	}
	versions, err := shows.NewRepository(env.svc.deps.DB).ListCurrentEpisodeQualityVersions()
	if err != nil || len(versions) != 3 {
		t.Fatalf("quality versions %d: %v", len(versions), err)
	}

	// Replay: nothing is registered twice.
	again := env.item(t, item.ID)
	again.State = StateQueued
	if err := env.svc.repo.Upsert(again); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(jobPayload{ItemID: item.ID})
	if err := env.svc.handle(context.Background(), &fulfillment.WorkItem{Payload: payload, MaxAttempts: 3}); err != nil {
		t.Fatal(err)
	}
	if n := len(importedFiles(t, env)); n != 3 {
		t.Fatalf("replay changed imported rows: %d", n)
	}
	if got := env.item(t, item.ID); got.State != StateImported || got.ImportedFiles != 2 {
		t.Fatalf("replay: %s %d %q", got.State, got.ImportedFiles, got.Reason)
	}
	for _, f := range []string{one, three, stray} {
		if _, err := os.Stat(f); err != nil {
			t.Fatalf("user file touched: %v", err)
		}
	}
}

func TestShowWithNoMatchingFilesFails(t *testing.T) {
	env := newJobEnv(t)
	dir := filepath.Join(env.showsDir, "Breaking Bad (2008)")
	writeFile(t, filepath.Join(dir, "random clip.mkv"), "x")
	item := env.matched(t, dir, showTMDb, "Breaking Bad", 2008)
	env.queue(t, item.ID)
	env.run(t)
	if got := env.item(t, item.ID); got.State != StateFailed || got.Reason != reasonNoEpisodes {
		t.Fatalf("got %s %q", got.State, got.Reason)
	}
}

func TestQualityFromProbeWhenNameIsSilent(t *testing.T) {
	env := newJobEnv(t)
	env.svc.deps.Probe = fakeProbe{VideoInfo{Height: 1080, Codec: "hevc"}}
	got, err := env.svc.qualityOf(context.Background(), "/lib/Movie (2000)/Movie.mkv", env.profileID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got.evidence), "1080p") || !strings.Contains(string(got.evidence), "x265") {
		t.Fatalf("evidence: %s", got.evidence)
	}
	for height, want := range map[int]string{2160: "2160p", 1080: "1080p", 720: "720p", 480: "480p", 0: ""} {
		if resolutionFor(height) != want {
			t.Fatalf("resolutionFor(%d) = %q", height, resolutionFor(height))
		}
	}
}

func TestFFprobeMissingBinaryIsNotAnError(t *testing.T) {
	info, err := FFprobe{Binary: filepath.Join(t.TempDir(), "no-such-ffprobe")}.ProbeVideo(context.Background(), "x.mkv")
	if err != nil || info != (VideoInfo{}) {
		t.Fatalf("got %+v %v", info, err)
	}
}

type fakeProbe struct{ info VideoInfo }

func (p fakeProbe) ProbeVideo(context.Context, string) (VideoInfo, error) { return p.info, nil }

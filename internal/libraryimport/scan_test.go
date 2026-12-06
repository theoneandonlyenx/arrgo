package libraryimport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

func newScanService(t *testing.T, db *database.DB, tm TMDb, roots *Roots) *Service {
	t.Helper()
	deps := Deps{DB: db, Clock: testClock(), Roots: func() Roots { return *roots }, Extensions: []string{".mkv", ".MP4"}}
	if tm != nil {
		deps.TMDb = tm
	}
	s, err := New(deps)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// registerImported records path as active imported media of a fresh intent.
func registerImported(t *testing.T, db *database.DB, path string) {
	t.Helper()
	clock := testClock()
	repo := fulfillment.NewRepository(db.DB)
	intent, _, err := fulfillment.NewEngine(repo, clock, nil).CreateIntent(fulfillment.CreateIntentCommand{
		MediaType: fulfillment.MediaTypeMovie, ExternalKey: "path:" + path, Title: filepath.Base(path), Monitored: true,
		Actor: fulfillment.ActorSystem, IdempotencyKey: "create:" + path,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt := &fulfillment.DownloadAttempt{IntentID: intent.ID, AttemptNumber: 1, State: fulfillment.AttemptImported, PolicyVersion: 1}
	if err := repo.CreateAttempt(attempt); err != nil {
		t.Fatal(err)
	}
	now := clock.Now()
	plan := &fulfillment.ImportPlan{IntentID: intent.ID, AttemptID: attempt.ID, SourcePath: path, DestinationPath: path,
		RequestedMode: "copy", EffectiveMode: "copy", SizeBytes: 1, State: "committed", CreatedAt: now, UpdatedAt: now}
	if err := repo.CreateImportPlan(plan); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateImportedMediaFile(&fulfillment.ImportedMediaFile{IntentID: intent.ID, AttemptID: attempt.ID,
		ImportPlanID: plan.ID, SourcePath: path, Path: path, SizeBytes: 1, Mode: "copy", ImportedAt: now}); err != nil {
		t.Fatal(err)
	}
}

func itemsByName(t *testing.T, o *Overview) map[string]*Item {
	t.Helper()
	out := map[string]*Item{}
	for _, item := range o.Items {
		out[item.Name] = item
	}
	return out
}

func TestScanFindsTitlesAndSkipsNoise(t *testing.T) {
	db := testDB(t)
	movies, shows, outside := t.TempDir(), t.TempDir(), t.TempDir()
	missing := filepath.Join(t.TempDir(), "gone")

	heat := filepath.Join(movies, "Heat (1995) {tmdb-949}")
	writeFile(t, filepath.Join(heat, "Heat.1995.1080p.mkv"), "movie")
	writeFile(t, filepath.Join(heat, "heat-sample.mkv"), "x")
	writeFile(t, filepath.Join(heat, "Sample", "clip.mkv"), "x")
	writeFile(t, filepath.Join(heat, "Extras", "making of.mkv"), "x")
	writeFile(t, filepath.Join(heat, "Behind The Scenes", "bts.mkv"), "x")
	writeFile(t, filepath.Join(heat, "heat.nfo"), "x")
	writeFile(t, filepath.Join(heat, ".hidden.mkv"), "x")
	writeFile(t, filepath.Join(movies, "Loose Movie (2010).MKV"), "loose")
	writeFile(t, filepath.Join(movies, "notes.txt"), "x")
	writeFile(t, filepath.Join(movies, "Only Subs", "movie.srt"), "x")
	writeFile(t, filepath.Join(movies, ".Trash", "Old.mkv"), "x")
	writeFile(t, filepath.Join(movies, "@eaDir", "thumb.mkv"), "x")
	writeFile(t, filepath.Join(movies, "Sampled Movie (2004)", "Sampled.Movie.2004.mp4"), "movie")
	writeFile(t, filepath.Join(movies, "Sample Size (2020)", "Sample.Size.2020.mkv"), "movie")
	writeFile(t, filepath.Join(movies, "sample.mkv"), "x")
	writeFile(t, filepath.Join(outside, "Elsewhere (2000)", "Elsewhere.mkv"), "x")
	if err := os.Symlink(filepath.Join(outside, "Elsewhere (2000)"), filepath.Join(movies, "Linked (2000)")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "Elsewhere (2000)", "Elsewhere.mkv"), filepath.Join(heat, "linked.mkv")); err != nil {
		t.Fatal(err)
	}

	bb := filepath.Join(shows, "Breaking Bad [tvdbid-81189]")
	writeFile(t, filepath.Join(bb, "Season 1", "Breaking.Bad.S01E01.mkv"), "ep")
	writeFile(t, filepath.Join(bb, "Season 1", "Breaking.Bad.S01E02.mkv"), "ep")
	writeFile(t, filepath.Join(bb, "Season 2", "Breaking.Bad.S02E01.mkv"), "ep")
	writeFile(t, filepath.Join(shows, "Empty Show", "Season 1", "cover.jpg"), "x")

	roots := Roots{Movies: []string{movies, missing}, Shows: []string{shows}}
	s := newScanService(t, db, nil, &roots)
	o, err := s.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(o.RootErrors) != 1 || o.RootErrors[0].Path != missing {
		t.Fatalf("root errors = %#v, want the missing root only", o.RootErrors)
	}
	got := itemsByName(t, o)
	if len(got) != 5 {
		t.Fatalf("items = %v, want Heat, the loose movie, Sampled Movie, Sample Size and Breaking Bad", keys(got))
	}
	h := got["Heat (1995) {tmdb-949}"]
	if h == nil || h.MediaType != MediaMovie || h.FileCount != 1 || h.Files[0].Path != filepath.Join(heat, "Heat.1995.1080p.mkv") ||
		h.State != StateUnmatched || h.RootPath != movies || h.SizeBytes != 5 {
		t.Fatalf("heat = %#v", h)
	}
	if l := got["Loose Movie (2010).MKV"]; l == nil || l.Path != filepath.Join(movies, "Loose Movie (2010).MKV") || l.FileCount != 1 {
		t.Fatalf("loose movie = %#v", l)
	}
	if b := got["Breaking Bad [tvdbid-81189]"]; b == nil || b.MediaType != MediaShow || b.FileCount != 3 {
		t.Fatalf("show = %#v", b)
	}
	if o.Summary[StateUnmatched] != 5 {
		t.Fatalf("summary = %#v", o.Summary)
	}
}

func TestRescanKeepsDecisionsAndDropsVanishedPaths(t *testing.T) {
	db := testDB(t)
	movies := t.TempDir()
	for _, name := range []string{"Kept (2001)", "Skipped (2002)", "Gone (2003)", "Queued Gone (2004)"} {
		writeFile(t, filepath.Join(movies, name, name+".mkv"), "movie")
	}
	roots := Roots{Movies: []string{movies}}
	s := newScanService(t, db, nil, &roots)
	o, err := s.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := itemsByName(t, o)
	kept := got["Kept (2001)"]
	kept.State, kept.Match, kept.MatchSource, kept.Confidence = StateMatched, &Candidate{TmdbID: 7, Title: "Kept", Year: 2001}, SourceManual, ConfidenceHigh
	kept.QualityProfileID, kept.Monitored = 3, false
	skipped := got["Skipped (2002)"]
	skipped.State = StateSkipped
	queued := got["Queued Gone (2004)"]
	queued.State = StateQueued
	for _, item := range []*Item{kept, skipped, queued} {
		if err := s.repo.Upsert(item); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"Gone (2003)", "Queued Gone (2004)"} {
		if err := os.RemoveAll(filepath.Join(movies, name)); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(movies, "Kept (2001)", "Kept.Part2.mkv"), "more")

	o, err = s.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got = itemsByName(t, o)
	if _, ok := got["Gone (2003)"]; ok || len(got) != 3 {
		t.Fatalf("items = %v, want the vanished unqueued folder dropped", keys(got))
	}
	if got["Queued Gone (2004)"].State != StateQueued {
		t.Fatal("a queued item must survive its folder vanishing")
	}
	k := got["Kept (2001)"]
	if k.State != StateMatched || k.Match == nil || k.Match.TmdbID != 7 || k.MatchSource != SourceManual ||
		k.QualityProfileID != 3 || k.Monitored || k.FileCount != 2 || k.ID != kept.ID {
		t.Fatalf("kept = %#v", k)
	}
	if got["Skipped (2002)"].State != StateSkipped {
		t.Fatal("skip decision lost on re-scan")
	}

	// A root that becomes unreadable leaves its rows alone.
	if err := os.Rename(movies, movies+".moved"); err != nil {
		t.Fatal(err)
	}
	o, err = s.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(o.RootErrors) != 1 || len(o.Items) != 3 {
		t.Fatalf("root errors = %#v, items = %d", o.RootErrors, len(o.Items))
	}
}

func TestScanMarksAlreadyImportedFiles(t *testing.T) {
	db := testDB(t)
	movies, shows := t.TempDir(), t.TempDir()
	own := filepath.Join(movies, "Own (2020)", "Own (2020).mkv")
	writeFile(t, own, "movie")
	registerImported(t, db, own)
	later := filepath.Join(movies, "Later (2021)", "Later.mkv")
	writeFile(t, later, "movie")
	ep1 := filepath.Join(shows, "Show", "Season 1", "Show.S01E01.mkv")
	writeFile(t, ep1, "ep")
	registerImported(t, db, ep1)

	roots := Roots{Movies: []string{movies}, Shows: []string{shows}}
	s := newScanService(t, db, nil, &roots)
	o, err := s.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := itemsByName(t, o)
	if got["Own (2020)"].State != StateImported || got["Own (2020)"].ImportedFiles != 1 {
		t.Fatalf("own library item = %#v, want imported without matching", got["Own (2020)"])
	}
	if got["Later (2021)"].State != StateUnmatched || got["Show"].State != StateImported {
		t.Fatalf("later = %s, show = %s", got["Later (2021)"].State, got["Show"].State)
	}

	laterItem := got["Later (2021)"]
	laterItem.State, laterItem.Match = StateMatched, &Candidate{TmdbID: 21, Title: "Later", Year: 2021}
	if err := s.repo.Upsert(laterItem); err != nil {
		t.Fatal(err)
	}
	registerImported(t, db, later)
	writeFile(t, filepath.Join(shows, "Show", "Season 1", "Show.S01E02.mkv"), "new ep")
	o, err = s.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got = itemsByName(t, o)
	if got["Later (2021)"].State != StateImported {
		t.Fatalf("later = %s, want imported once its file is registered", got["Later (2021)"].State)
	}
	if got["Show"].State != StateUnmatched {
		t.Fatalf("show with a new, unregistered episode = %s, want back to matching", got["Show"].State)
	}

	show := got["Show"]
	show.State, show.Match = StateImported, &Candidate{TmdbID: 1396, Title: "Show"}
	if err := s.repo.Upsert(show); err != nil {
		t.Fatal(err)
	}
	if o, err = s.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := itemsByName(t, o)["Show"]; got.State != StateMatched || got.Match == nil || got.Match.TmdbID != 1396 {
		t.Fatalf("matched show with a new episode = %#v, want matched with its match kept", got)
	}
}

func TestScanHonoursCancellation(t *testing.T) {
	db := testDB(t)
	movies := t.TempDir()
	writeFile(t, filepath.Join(movies, "A (2000)", "A.mkv"), "movie")
	roots := Roots{Movies: []string{movies}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newScanService(t, db, nil, &roots).Scan(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("scan err = %v, want context.Canceled", err)
	}
}

func keys(m map[string]*Item) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

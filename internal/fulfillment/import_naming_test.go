package fulfillment

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

// legacyMovieDestination and legacyTVDestination are the fixed layouts the
// importer used before configurable naming; Default must match them exactly.
func legacyMovieDestination(intent *Intent, source string) string {
	root := filepath.Clean(intent.RootFolderPath)
	name := legacySafeName(intent.Title)
	if intent.Year > 0 {
		name = fmt.Sprintf("%s (%d)", name, intent.Year)
	}
	return filepath.Join(root, name, name+strings.ToLower(filepath.Ext(source)))
}

func legacyTVDestination(intent *Intent, source string, eps []parser.EpisodeRef) string {
	root := filepath.Clean(intent.RootFolderPath)
	show := legacySafeName(intent.Title)
	if idx := strings.LastIndex(show, " S"); idx > 0 {
		show = show[:idx]
	}
	season := 1
	if len(eps) > 0 {
		season = eps[0].Season
	}
	var label string
	for i, e := range eps {
		if i > 0 {
			label += "-"
		}
		label += fmt.Sprintf("E%02d", e.Episode)
	}
	return filepath.Join(root, show, fmt.Sprintf("Season %d", season), fmt.Sprintf("%s - S%02d%s%s", show, season, label, strings.ToLower(filepath.Ext(source))))
}

func legacySafeName(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == 0 {
			return '_'
		}
		return r
	}, name))
	if name == "" || name == "." || name == ".." {
		return "untitled"
	}
	return name
}

func TestDefaultNamingMatchesLegacyLayout(t *testing.T) {
	titles := []string{"Heat", "  Spaced Out  ", "AC/DC: Live\\Wire", "Amélie", "", ".", "..", "Tom & Jerry (Remastered) [4K]",
		"Who? What! *Stars* <x> |pipe|", "Movie\x00Nul", "{braces} - dashes -", "A  double  space"}
	for _, title := range titles {
		for _, year := range []int{0, 1999} {
			intent := &Intent{MediaType: MediaTypeMovie, Title: title, Year: year, RootFolderPath: "/media/movies/"}
			for _, source := range []string{"/dl/x.MKV", "/dl/x.mp4"} {
				got, err := importDestination(intent, source)
				if want := legacyMovieDestination(intent, source); err != nil || got != want {
					t.Errorf("movie %q (%d): got %q, %v; want %q", title, year, got, err, want)
				}
			}
		}
	}
	episodes := [][]parser.EpisodeRef{
		{{Season: 1, Episode: 2}},
		{{Season: 0, Episode: 5}},
		{{Season: 3, Episode: 1}, {Season: 3, Episode: 2}},
		{{Season: 12, Episode: 99}, {Season: 12, Episode: 100}, {Season: 12, Episode: 101}},
	}
	showTitles := []string{"Show S01E02", "Show", "The Office (US) S02E03", "AC/DC Story S01E01", " S01E01", "Slash\\Show S00E05",
		"Show S", "", "Who? What! S01E01", "Seasons S Show S01E01", "{x} - y S01E01"}
	for _, title := range showTitles {
		for _, eps := range episodes {
			intent := &Intent{MediaType: MediaTypeEpisode, Title: title, RootFolderPath: "/media/tv"}
			got, err := tvImportDestination(intent, "/dl/x.MKV", eps)
			if want := legacyTVDestination(intent, "/dl/x.MKV", eps); err != nil || got != want {
				t.Errorf("tv %q %v: got %q, %v; want %q", title, eps, got, err, want)
			}
		}
	}
}

func TestDefaultNamingRejectsBadRootAndExtension(t *testing.T) {
	for _, intent := range []*Intent{{MediaType: MediaTypeMovie, Title: "X", RootFolderPath: "relative"}, {MediaType: MediaTypeMovie, Title: "X"}} {
		if _, err := importDestination(intent, "/dl/x.mkv"); err == nil {
			t.Errorf("root %q accepted", intent.RootFolderPath)
		}
	}
	if _, err := tvImportDestination(&Intent{Title: "X", RootFolderPath: "/tv"}, "/dl/noext", nil); err == nil {
		t.Error("source without extension accepted")
	}
}

type stubResolver struct {
	destination string
	err         error
	calls       []string
}

func (r *stubResolver) Destination(_ context.Context, intent *Intent, attemptID int64, source string, eps []parser.EpisodeRef, root string) (string, error) {
	r.calls = append(r.calls, fmt.Sprintf("%d:%d:%s:%v:%s", intent.ID, attemptID, filepath.Base(source), eps, root))
	return r.destination, r.err
}

func TestImporterUsesDestinationResolver(t *testing.T) {
	repo, _, _, importer, intent, attempt, _ := newImportFixture(t)
	custom := filepath.Join(intent.RootFolderPath, "Custom", "Name.mkv")
	resolver := &stubResolver{destination: custom}
	importer.SetDestinationResolver(resolver)
	if _, err := importer.Import(context.Background(), attempt.ID); err != nil {
		t.Fatal(err)
	}
	plan, err := repo.GetImportPlanByAttempt(attempt.ID)
	if err != nil || plan.DestinationPath != custom || plan.State != "committed" {
		t.Fatalf("plan = %#v, %v", plan, err)
	}
	if len(resolver.calls) != 1 || !strings.HasSuffix(resolver.calls[0], ":"+intent.RootFolderPath) || !strings.HasPrefix(resolver.calls[0], fmt.Sprintf("%d:%d:", intent.ID, attempt.ID)) {
		t.Fatalf("resolver calls = %v", resolver.calls)
	}
}

func TestImporterRejectsResolverDestinationOutsideRoot(t *testing.T) {
	for name, resolver := range map[string]*stubResolver{
		"escapes":  {destination: "/elsewhere/x.mkv"},
		"dotdot":   {destination: "LIBRARY/../../x.mkv"},
		"relative": {destination: "Custom/x.mkv"},
		"root":     {destination: "LIBRARY"},
		"error":    {err: errors.New("db down")},
	} {
		t.Run(name, func(t *testing.T) {
			repo, _, _, importer, intent, attempt, source := newImportFixture(t)
			resolver.destination = strings.Replace(resolver.destination, "LIBRARY", intent.RootFolderPath, 1)
			importer.SetDestinationResolver(resolver)
			if _, err := importer.Import(context.Background(), attempt.ID); err == nil {
				t.Fatal("import accepted a bad destination")
			}
			if _, err := repo.GetImportPlanByAttempt(attempt.ID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("plan created for a bad destination: %v", err)
			}
			if got, _ := repo.GetIntent(intent.ID); got.State == IntentFulfilled {
				t.Fatal("intent fulfilled")
			}
			if _, err := filepath.Abs(source); err != nil {
				t.Fatal(err)
			}
		})
	}
}

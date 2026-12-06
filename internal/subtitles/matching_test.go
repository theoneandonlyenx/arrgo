package subtitles

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
)

var englishFull = Variant{Language: "en", Kind: TrackFull}

func match(media Media, candidate Candidate) MatchResult {
	if candidate.Language == "" {
		candidate.Language = "en"
	}
	if candidate.Kind == "" {
		candidate.Kind = TrackFull
	}
	return Match(MatchInput{Candidate: candidate, Media: media, Wanted: englishFull})
}

func hasReason(result MatchResult, prefix string) bool {
	return slices.ContainsFunc(result.Reasons, func(r string) bool { return strings.HasPrefix(r, prefix) })
}

// The library renames every import to "Title (Year)", so the release name the
// media was grabbed under is what release similarity is judged against.
var renamedMovie = Media{
	Title: "Film", Year: 2024, TMDbID: 42,
	Path:        "/library/Film (2024)/Film (2024).mkv",
	ReleaseName: "Film.2024.1080p.BluRay.x264.DTS-GRP",
}

func TestMatchHardFilters(t *testing.T) {
	for name, candidate := range map[string]Candidate{
		"language mismatch":                    {Language: "fr", Title: "Film", Year: 2024},
		"track kind mismatch":                  {Kind: TrackForced, Title: "Film", Year: 2024},
		"hearing-impaired preference mismatch": {HearingImpaired: true, Title: "Film", Year: 2024},
	} {
		got := match(renamedMovie, candidate)
		if !got.Rejected || !HardFiltered(got) || got.Reasons[0] != name {
			t.Errorf("%s: %#v", name, got)
		}
	}
	episode := Media{Title: "Show", Season: 1, Episode: 2}
	if got := match(episode, Candidate{Title: "Show", Season: 1, Episode: 3}); !HardFiltered(got) {
		t.Errorf("wrong episode must be hard filtered: %#v", got)
	}
}

func TestMatchSharedTMDbIDConfirmsIdentityWithoutReleaseEvidence(t *testing.T) {
	got := match(renamedMovie, Candidate{TMDbID: 42, Title: "Film: The Localised Name"})
	if got.Rejected || got.Confidence != "high" || got.Score != identityScore {
		t.Fatalf("a shared TMDb id must download automatically even with no release name: %#v", got)
	}
}

func TestMatchDifferentTMDbIDIsRejectedButOverridable(t *testing.T) {
	got := match(renamedMovie, Candidate{TMDbID: 43, Title: "Film", Year: 2024})
	if !got.Rejected || got.Confidence != "low" || HardFiltered(got) || !hasReason(got, "different TMDb id") {
		t.Fatalf("a different TMDb id outranks an agreeing title: %#v", got)
	}
}

func TestMatchTitleAndYearConfirmIdentityWhenNoIDIsShared(t *testing.T) {
	media := renamedMovie
	media.TMDbID = 0
	for year, want := range map[int]string{2024: "high", 2023: "high", 2025: "high", 2010: "low", 0: "medium"} {
		got := match(media, Candidate{Title: "FILM", Year: year})
		if got.Confidence != want || got.Rejected != (want != "high") {
			t.Errorf("year %d: want %s, got %#v", year, want, got)
		}
	}
	if got := match(media, Candidate{Title: "Another Film", Year: 2024}); got.Confidence != "low" || !hasReason(got, "different title") {
		t.Errorf("a different title must be refused: %#v", got)
	}
	if got := match(Media{}, Candidate{}); got.Confidence != "medium" || !hasReason(got, "title unknown") || HardFiltered(got) {
		t.Errorf("an unknown identity needs an operator, not a hard refusal: %#v", got)
	}
}

func TestMatchComparesNonLatinTitles(t *testing.T) {
	media := Media{Title: "千と千尋の神隠し", Year: 2001}
	if got := match(media, Candidate{Title: "千と千尋の神隠し", Year: 2001}); got.Confidence != "high" {
		t.Fatalf("identical non-Latin titles must match: %#v", got)
	}
	if got := match(media, Candidate{Title: "もののけ姫", Year: 2001}); got.Confidence != "low" {
		t.Fatalf("different non-Latin titles must not both normalise to nothing: %#v", got)
	}
}

func TestMatchScoresReleaseSimilarityFromTheGrabbedReleaseName(t *testing.T) {
	exact := match(renamedMovie, Candidate{TMDbID: 42, ReleaseName: "Film.2024.1080p.BluRay.x264.DTS-GRP"})
	if exact.Score != MaxMatchScore || exact.Rejected {
		t.Fatalf("the same release must score in full: %#v", exact)
	}
	for _, reason := range []string{"release source matches (BluRay)", "release group matches (GRP)", "edition matches (theatrical)", "resolution matches", "video codec matches", "audio codec matches"} {
		if !hasReason(exact, reason) {
			t.Errorf("missing %q in %v", reason, exact.Reasons)
		}
	}
	web := match(renamedMovie, Candidate{TMDbID: 42, ReleaseName: "Film.2024.1080p.WEBRip.x264-GRP"})
	if web.Score >= exact.Score || hasReason(web, "release group matches") {
		t.Fatalf("a group without its source must not score: %#v", web)
	}
	if web.Rejected {
		t.Fatalf("a different release of the confirmed title is still downloadable: %#v", web)
	}
}

func TestMatchPenalisesADifferentEdition(t *testing.T) {
	theatrical := match(renamedMovie, Candidate{TMDbID: 42, ReleaseName: "Film.2024.1080p.BluRay.x264-OTHER"})
	extended := match(renamedMovie, Candidate{TMDbID: 42, ReleaseName: "Film.2024.EXTENDED.1080p.BluRay.x264-OTHER"})
	if extended.Score >= theatrical.Score || !hasReason(extended, "different edition") {
		t.Fatalf("a different cut must rank below the same cut: theatrical=%#v extended=%#v", theatrical, extended)
	}
}

func TestMatchTrustsAHashOnlyForAConfirmedIdentity(t *testing.T) {
	media := renamedMovie
	media.MovieHash = "abc"
	trusted := match(media, Candidate{TMDbID: 42, MediaHash: "ABC"})
	if trusted.Score != MaxMatchScore || !hasReason(trusted, "media hash matches") {
		t.Fatalf("a provider-verified hash of the confirmed title is a perfect match: %#v", trusted)
	}
	untrusted := match(media, Candidate{TMDbID: 7, MediaHash: "abc"})
	if !untrusted.Rejected || hasReason(untrusted, "media hash matches") {
		t.Fatalf("a hash must not override a contradicted identity: %#v", untrusted)
	}
}

func TestMatchEpisodeUsesSeriesIdentityNotAirYear(t *testing.T) {
	media := Media{Title: "Show", Year: 2019, TMDbID: 9, Season: 3, Episode: 4, ReleaseName: "Show.S03E04.1080p.WEB-DL.DDP5.1.H.264-Grp"}
	byID := match(media, Candidate{TMDbID: 9, Title: "Show", Year: 2023, Season: 3, Episode: 4, ReleaseName: "Show.S03E04.1080p.WEB-DL.DDP5.1.H.264-Grp"})
	if byID.Rejected || byID.Confidence != "high" || !hasReason(byID, "release group matches (Grp)") {
		t.Fatalf("a later season's air year must not block the episode: %#v", byID)
	}
	media.TMDbID = 0
	byTitle := match(media, Candidate{Title: "Show", Year: 2023, Season: 3, Episode: 4})
	if byTitle.Rejected || !hasReason(byTitle, "series matches") {
		t.Fatalf("the series title confirms an episode when no id is shared: %#v", byTitle)
	}
}

func TestRankResultsPrefersDownloadableThenScoreThenPopularity(t *testing.T) {
	results := []MatchResult{
		{Candidate: Candidate{ProviderID: "refused"}, Score: 100, Rejected: true},
		{Candidate: Candidate{ProviderID: "popular", DownloadCount: 900}, Score: 65},
		{Candidate: Candidate{ProviderID: "best"}, Score: 85},
		{Candidate: Candidate{ProviderID: "obscure", DownloadCount: 3}, Score: 65},
	}
	RankResults(results)
	var order []string
	for _, result := range results {
		order = append(order, result.Candidate.ProviderID)
	}
	if !slices.Equal(order, []string{"best", "popular", "obscure", "refused"}) {
		t.Fatalf("order=%v", order)
	}
}

func TestMediaReleaseFallsBackToTheFileName(t *testing.T) {
	release := MediaRelease(Media{Path: "/downloads/Film.2024.2160p.WEB-DL.x265-GRP/film.mkv", ReleaseName: "Film.2024.2160p.WEB-DL.x265-GRP"})
	if release.Source == "" || release.Group != "GRP" || release.Resolution == "" {
		t.Fatalf("release metadata lost: %#v", release)
	}
	onlyPath := MediaRelease(Media{Path: "/downloads/Film 2024 BluRay-GRP.mkv"})
	if onlyPath.Group != "GRP" || onlyPath.Year != 2024 {
		t.Fatalf("a media without a release name must still read its file name: %#v", onlyPath)
	}
}

func TestFixturePayloadProducesAutomaticDownload(t *testing.T) {
	provider := fixtureProvider(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(fixture(t, "opensubtitles_search_harbor.json"))
	})
	media := Media{Title: "Harbor Light", Year: 2001, TMDbID: 4242, Path: "/movies/Harbor Light (2001)/Harbor Light (2001).mkv", ReleaseName: "Harbor.Light.2001.1080p.BluRay.x264.AAC5.1-GROUP"}
	profile := SubtitleProfile{Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}}
	results, err := (&Monitor{Provider: provider}).Search(context.Background(), media, profile)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) == 0 || results[0].Rejected || results[0].Candidate.ReleaseName != media.ReleaseName {
		t.Fatalf("the subtitle for the same release must rank first and download: %+v", results)
	}
}

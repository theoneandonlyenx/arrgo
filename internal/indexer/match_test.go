package indexer

import (
	"slices"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

func TestMatchTarget(t *testing.T) {
	movie := func(year int, titles ...string) Target {
		return Target{Kind: TargetMovie, Titles: titles, Year: year}
	}
	episode := func(season, episode int, titles ...string) Target {
		return Target{Kind: TargetEpisode, Titles: titles, Season: season, Episode: episode}
	}
	with := func(target Target, edit func(*Target)) Target {
		edit(&target)
		return target
	}
	tests := []struct {
		name     string
		target   Target
		release  string
		imdbID   string
		expected []string
	}{
		{"title ending in a number", movie(2017, "Steel Walker 2049"), "Steel.Walker.2049.2017.1080p.BluRay.x264-SPARKX", "", nil},
		{"title starting with a year", movie(1968, "2001: A Space Odyssey"), "2001.A.Space.Odyssey.1968.1080p.BluRay.x264-GRP", "", nil},
		{"title that is a year", movie(2019, "1917"), "1917.2019.1080p.BluRay.x264-SPARKX", "", nil},
		{"title containing a year", movie(2020, "Wonder Woman 1984"), "Wonder.Woman.1984.2020.1080p.WEB-DL.x264-GRP", "", nil},
		{"alias title", movie(1995, "Se7en", "Seven"), "Seven.1995.1080p.BluRay.x264-GRP", "", nil},
		{"no alias", movie(1995, "Se7en"), "Seven.1995.1080p.BluRay.x264-GRP", "", []string{"identity_mismatch"}},
		{"long alias", movie(1977, "Star Wars", "Star Wars: Episode IV - A New Hope"), "Star.Wars.Episode.IV.A.New.Hope.1977.1080p.BluRay.x264-GRP", "", nil},
		{"original title alias", movie(2001, "Drifting Away", "Sen to Chihiro no Kamikakushi"), "Sen.to.Chihiro.no.Kamikakushi.2001.1080p.BluRay.x264-GRP", "", nil},
		{"diacritics", movie(2001, "Aurélie"), "Aurelie.2001.1080p.BluRay.x264-GRP", "", nil},
		{"site prefix", movie(2026, "Project Hail Mary"), "www.1TamilMV.immo - Project Hail Mary (2026) 1080p WEB-DL x264", "", nil},
		{"missing year", movie(1999, "The Lattice"), "The.Lattice.1080p.BluRay.x264-GRP", "", nil},
		{"edition suffix", movie(1982, "Steel Walker"), "Steel.Walker.The.Final.Cut.1982.1080p.BluRay.x264-GRP", "", nil},
		{"other volume", movie(2003, "Kill Bill: Vol. 1"), "Kill.Bill.Vol.2.2004.1080p.BluRay.x264-GRP", "", []string{"identity_mismatch"}},
		{"other part", movie(2010, "Harry Potter and the Deathly Hallows: Part 1"), "Harry.Potter.and.the.Deathly.Hallows.Part.2.2011.1080p.BluRay.x264-GRP", "", []string{"identity_mismatch"}},
		{"other sequel numeral", movie(2005, "Saw II"), "Saw.III.2006.1080p.BluRay.x264-GRP", "", []string{"identity_mismatch"}},
		{"sequel of the target", movie(2022, "Scream"), "Scream.VI.2023.1080p.BluRay.x264-GRP", "", []string{"identity_mismatch"}},
		{"one letter more", movie(2021, "Old"), "Gold.2022.1080p.BluRay.x264-GRP", "", []string{"identity_mismatch"}},
		{"one letter different", movie(2022, "Nope"), "Hope.2022.1080p.WEB-DL.x264-GRP", "", []string{"identity_mismatch"}},
		{"sibling sequel", movie(2022, "Halloween Ends"), "Halloween.Kills.2021.1080p.BluRay.x264-GRP", "", []string{"identity_mismatch"}},
		{"remake year", movie(2021, "Ardent"), "Ardent.1984.1080p.BluRay.x264-GRP", "", []string{"year_mismatch"}},
		{"episode for a movie", movie(1996, "Fjordo"), "Fjordo.S01E01.1080p.BluRay.x264-GRP", "", []string{"media_kind_mismatch"}},
		{"season pack for a movie", movie(1996, "Fjordo"), "Fjordo.S01.1080p.BluRay.x264-GRP", "", []string{"media_kind_mismatch"}},
		{"indexer imdb id", with(movie(2021, "Ardent"), func(t *Target) { t.ImdbID = "tt1160419" }), "Arrakis.Chronicles.1999.1080p.WEB-DL.x264-GRP", "tt1160419", nil},
		{"other indexer imdb id", with(movie(2021, "Ardent"), func(t *Target) { t.ImdbID = "tt1160419" }), "Arrakis.Chronicles.1999.1080p.WEB-DL.x264-GRP", "tt0087182", []string{"identity_mismatch"}},
		{"country suffix allowed", with(episode(2, 5, "The Cubicle"), func(t *Target) { t.OriginCountries = []string{"US"} }), "The.Cubicle.US.S02E05.1080p.BluRay.x264-GRP", "", nil},
		{"country suffix of another origin", with(episode(2, 5, "The Cubicle"), func(t *Target) { t.OriginCountries = []string{"US"} }), "The.Cubicle.UK.S02E05.1080p.BluRay.x264-GRP", "", []string{"identity_mismatch"}},
		{"uk suffix for GB origin", with(episode(2, 5, "The Cubicle"), func(t *Target) { t.OriginCountries = []string{"GB"} }), "The.Cubicle.UK.S02E05.1080p.BluRay.x264-GRP", "", nil},
		{"plain episode", episode(2, 5, "The Cubicle"), "The.Cubicle.S02E05.1080p.BluRay.x264-GRP", "", nil},
		{"season pack", episode(2, 5, "The Cubicle"), "The.Cubicle.S02.1080p.BluRay.x264-GRP", "", nil},
		{"spelled-out season pack", episode(2, 5, "The Cubicle"), "The Cubicle Season 2 Complete 1080p BluRay x264", "", nil},
		{"multi-season pack", episode(2, 5, "The Cubicle"), "The.Cubicle.S01-S09.Complete.1080p.BluRay.x264-GRP", "", []string{"multi_season_pack"}},
		{"other episode", episode(2, 6, "The Cubicle"), "The.Cubicle.S02.E05.1080p.WEB.h264-GRP", "", []string{"episode_mismatch"}},
		{"show year", with(episode(1, 3, "Doctor Zed"), func(t *Target) { t.Year = 2005 }), "Doctor.Zed.2005.S01E03.1080p.BluRay.x264-GRP", "", nil},
		{"other show year", with(episode(1, 3, "Doctor Zed"), func(t *Target) { t.Year = 2005 }), "Doctor.Zed.1963.S01E03.1080p.BluRay.x264-GRP", "", []string{"year_mismatch"}},
		{"diacritic show", with(episode(1, 1, "Daimyō"), func(t *Target) { t.Year = 2024 }), "Daimyo.2024.S01E01.1080p.WEB.h264-GRP", "", nil},
		{"dotted acronym", with(episode(1, 1, "S.W.A.T."), func(t *Target) { t.Year = 2017 }), "S.W.A.T.2017.S01E01.1080p.WEB.h264-GRP", "", nil},
		{"four-digit episode", episode(21, 1000, "One Piece"), "One.Piece.S21E1000.1080p.WEB.x264-GRP", "", nil},
		{"absolute episode with romaji alias", episode(1, 5, "Marenka: Beyond Journey's End", "Sousou no Marenka"), "[SubsPlaza] Sousou no Marenka - 05 (1080p) [ABCD1234].mkv", "", nil},
		{"fansub season marker", episode(2, 3, "Kisei Kaiden"), "[SubsPlaza] Kisei Kaiden S2 - 03 (1080p) [ABCD1234].mkv", "", nil},
		{"fansub other episode", episode(2, 7, "Kisei Kaiden"), "[SubsPlaza] Kisei Kaiden S2 - 03 (1080p) [ABCD1234].mkv", "", []string{"episode_mismatch"}},
		{"absolute batch", with(episode(1, 7, "Vinland Saga"), func(t *Target) { t.AbsoluteEpisode = 7 }), "[Jubal] Vinland Saga - 01-24 (1080p) [Batch]", "", nil},
		{"air date", with(episode(29, 10, "The Daily Show"), func(t *Target) { t.AirDate = "2024-01-15" }), "The.Daily.Show.2024.01.15.1080p.WEB.h264-GRP", "", nil},
		{"other air date", with(episode(29, 10, "The Daily Show"), func(t *Target) { t.AirDate = "2024-01-16" }), "The.Daily.Show.2024.01.15.1080p.WEB.h264-GRP", "", []string{"episode_mismatch"}},
		{"spin-off", episode(1, 1, "American Horror Story"), "American.Horror.Stories.S01E01.1080p.WEB.h264-GRP", "", []string{"identity_mismatch"}},
		{"sequel series", episode(1, 1, "Planet Earth"), "Planet.Earth.II.S01E01.1080p.BluRay.x264-GRP", "", []string{"identity_mismatch"}},
		{"sibling series", episode(1, 1, "Dragon Ball Z"), "Dragon.Ball.GT.S01E01.1080p.BluRay.x264-GRP", "", []string{"identity_mismatch"}},
		{"translated alias", episode(1, 1, "Money Heist", "La Casa de Cartas"), "La.Casa.de.Cartas.S01E01.1080p.WEB.h264-GRP", "", nil},
		{"bracketed year after a season marker", with(episode(4, 1, "Strange Tides"), func(t *Target) { t.Year = 2016 }), "Strange Tides Season 4 (2022) 1080p WEB-DL", "", nil},
		{"bracketed year after a dotted season marker", with(episode(4, 1, "Strange Tides"), func(t *Target) { t.Year = 2016 }), "Strange.Tides.S04.(2022).1080p.NF.WEB-DL", "", nil},
		{"square-bracketed year after an episode marker", with(episode(4, 1, "Strange Tides"), func(t *Target) { t.Year = 2016 }), "Strange Tides S04E01 [2022] 1080p", "", nil},
		{"air year after an episode marker", with(episode(5, 1, "Show"), func(t *Target) { t.Year = 2008 }), "Show S05E01 (2012) 1080p WEB h264", "", nil},
		{"stop words differ without a year", movie(2009, "Fast & Furious"), "The.Fast.and.the.Furious.1080p.BluRay.x264-GRP", "", []string{"identity_mismatch"}},
		{"stop words differ with another year", movie(2009, "Fast & Furious"), "The.Fast.and.the.Furious.2001.1080p.BluRay.x264-GRP", "", []string{"year_mismatch"}},
		{"ampersand spelled out", movie(2009, "Fast & Furious"), "Fast.and.Furious.1080p.BluRay.x264-GRP", "", nil},
		{"stop word dropped with a year", movie(2009, "Fast & Furious"), "Fast.Furious.2009.1080p.BluRay.x264-GRP", "", nil},
		{"article dropped without a year", movie(1999, "The Lattice"), "Lattice.1080p.BluRay.x264-GRP", "", []string{"identity_mismatch"}},
		{"article dropped with a year", movie(1999, "The Lattice"), "Lattice.1999.1080p.BluRay.x264-GRP", "", nil},
		{"article dropped from an episode", episode(2, 5, "The Cubicle"), "Cubicle.S02E05.1080p.WEB.h264-GRP", "", nil},
		{"article added to an episode", episode(1, 5, "Marenka: Beyond Journey's End"), "Marenka Beyond the Journeys End S01E05 Phantoms of the Dead 1080p NF WEB-DL AAC2.0 H 264-VARYG", "", nil},
		{"ampersand in an episode release", episode(3, 4, "Law & Order"), "Law.&.Order.S03E04.1080p.WEB.h264-GRP", "", nil},
		{"title ending in a year-like number without a year", movie(2017, "Steel Walker 2049"), "Steel Walker 2049.1080p.WEB-DL.H264.AC3-EVX", "", nil},
		{"title containing a year without a year", movie(2020, "Wonder Woman 1984"), "Wonder.Woman.1984.1080p.WEB-DL.x264-GRP", "", nil},
		{"sequel number read as a year", movie(1982, "Steel Walker"), "Steel.Walker.2049.1080p.WEB-DL.x264-GRP", "", []string{"year_mismatch"}},
		{"junk prefixes", movie(2024, "Ardent: Part Two"), "【高清影视之家发布 www.HDBTHD.com】沙丘2[简繁字幕].Ardent.Part.Two.2024.1080p.WEB-DL.H264.AAC-HDBTHD", "", nil},
		{"adult marker prefix", movie(2017, "Steel Walker 2049"), "18+.Steel.Walker.2049.2017.1080p.BluRay.x264.LLG", "", nil},
		{"pipe-separated alias", movie(2001, "Drifting Away"), "Drifting Away | Le Voyage de Chihiro | 千と千尋の神隠し 1080p BDRip MULTI", "", nil},
		{"bracketed quality tag", movie(2001, "Drifting Away"), "[REVX]Drifting Away[BD,1080p]", "", nil},
		{"absolute episode for a movie", movie(2016, "Your Name"), "[Group] Your Name - 01 (1080p)", "", []string{"media_kind_mismatch"}},
		{"year after a slash alias", movie(1990, "Total Recall"), "Total Recall / Вспомнить всё (2012) 1080p BluRay x264", "", []string{"year_mismatch"}},
		{"year after an AKA alias", movie(1994, "The Lion King"), "The.Lion.King.AKA.Le.Roi.Lion.2019.1080p.WEB-DL.x264-GRP", "", []string{"year_mismatch"}},
		{"year inside a quality bracket for another year", movie(1984, "Ardent"), "Ardent [2021, BDRip 1080p]", "", []string{"year_mismatch"}},
		{"year inside a quality bracket", movie(2021, "Ardent"), "Ardent [2021, BDRip 1080p]", "", nil},
		{"latin run after a number", movie(2011, "The Awakening"), "Underworld.4.Awakening.2012.1080p.BluRay.x264-GRP", "", []string{"identity_mismatch"}},
		{"latin run after a leading number", movie(2014, "Jump Street"), "22.Jump.Street.2014.1080p.BluRay.x264-GRP", "", []string{"identity_mismatch"}},
		{"numbered sequel with a bracketed year", movie(2004, "Spider-Man 2"), "Spider-Man - 2 (2004)", "", nil},
		{"plus is not and", movie(1996, "Romeo + Juliet"), "Romeo.and.Juliet.1080p.BluRay.x264-GRP", "", []string{"identity_mismatch"}},
		{"movie-shaped release for an episode", episode(1, 1, "Fjordo"), "Fjordo.2014.1080p.BluRay.x264-GRP", "", []string{"media_kind_mismatch"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			candidate := NormalizedCandidate{Parsed: parser.Parse(test.release), Provenance: []Torrent{{Name: test.release, ImdbID: test.imdbID}}}
			got := MatchTarget(candidate, test.target)
			if !slices.Equal(got, test.expected) {
				t.Fatalf("MatchTarget(%q) = %v, want %v", test.release, got, test.expected)
			}
		})
	}
}

func TestMatchTargetBlankTitlesSkipIdentity(t *testing.T) {
	candidate := NormalizedCandidate{Parsed: parser.Parse("Anything.2021.1080p.WEB-DL.x264-GRP")}
	for _, titles := range [][]string{nil, {""}, {" ", "\t"}} {
		if got := MatchTarget(candidate, Target{Kind: TargetMovie, Titles: titles, Year: 1990}); len(got) != 0 {
			t.Fatalf("titles %q: MatchTarget = %v, want no reasons", titles, got)
		}
	}
}

func TestMatchTargetIndexerIDsKeepEpisodeChecks(t *testing.T) {
	target := Target{Kind: TargetEpisode, Titles: []string{"The Cubicle"}, TvdbID: 73244, TmdbID: 2316, Season: 2, Episode: 5}
	for _, torrent := range []Torrent{{TvdbID: 73244}, {TmdbID: 2316}} {
		candidate := NormalizedCandidate{Parsed: parser.Parse("Unrelated.Name.S02E06.1080p.WEB.h264-GRP"), Provenance: []Torrent{{}, torrent}}
		if got := MatchTarget(candidate, target); !slices.Equal(got, []string{"episode_mismatch"}) {
			t.Fatalf("MatchTarget with provenance %+v = %v, want [episode_mismatch]", torrent, got)
		}
	}
}

func TestEvaluatePolicyAppendsTargetReasons(t *testing.T) {
	policy := Policy{Target: &Target{Kind: TargetMovie, Titles: []string{"Ardent"}, Year: 2021}}
	got := EvaluatePolicy(NormalizedCandidate{Parsed: parser.Parse("Ardent.1984.1080p.BluRay.x264-GRP")}, policy)
	if got.Accepted || !slices.Equal(got.Rejections, []string{"year_mismatch"}) {
		t.Fatalf("evaluation = %+v, want rejected with [year_mismatch]", got)
	}
	if got := EvaluatePolicy(NormalizedCandidate{Parsed: parser.Parse("Ardent.1984.1080p.BluRay.x264-GRP")}, Policy{}); !got.Accepted {
		t.Fatalf("nil target must skip identity checks, got %+v", got)
	}
}

// A long-running variety show that TMDb files as one season of 800+ episodes,
// while releases number it by running episode, batch, or air year.
func TestMatchTargetSingleSeasonLongRunner(t *testing.T) {
	target := Target{Kind: TargetEpisode, Titles: []string{"Dash Club"}, Year: 2010, Season: 1, Episode: 829,
		AbsoluteEpisode: 829, AirDate: "2026-11-29", YearEpisode: 47, YearEpisodeCount: 48}
	for _, test := range []struct {
		release  string
		expected []string
	}{
		{"Dash Club - 829 [261129].mp4", nil},
		{"Dash.Club.E829.Mission.Island.1080p.WEB-DL.H264.AAC-GRP.mkv", nil},
		{"Dash Club Ep 829 [Eng Sub]", nil},
		{"Dash.Club.S01E829.1080p.WEB-DL-GRP", nil},
		{"Dash.Club.2010.S2026E829.1080p.H264.AAC.WEB-DL-GRP.mkv", nil},
		{"Dash Club 820-829 English sub 720p", nil},
		{"Dash Club 821-830", nil},
		{"Dash Club Episode 801-829 English Subbed 720P", nil},
		{"Dash Club (2010, E801-E830) (720p)", nil},
		{"Dash Club[第829集][中文字幕].Dash.Club.S01.2010.1080p.WEB-DL.H264.AAC-GRP", nil},
		{"Dash Club[第828集][中文字幕].Dash.Club.S01.2010.1080p.WEB-DL.H264.AAC-GRP", []string{"episode_mismatch"}},
		{"Dash Club Episode 1-129 English Subbed 720P", []string{"episode_mismatch"}},
		{"Dash Club - 828 [261122].mp4", []string{"episode_mismatch"}},
		{"Dash.Club.E830.1080p.WEB-DL-GRP", []string{"episode_mismatch"}},
		{"Dash.Club.2010.S2026E828.1080p.WEB-DL-GRP", []string{"episode_mismatch"}},
		{"Dash.Club.2010.S2025E829.1080p.WEB-DL-GRP", []string{"episode_mismatch"}},
		{"Dash.Club.2010.S2026E47.1080p.WEB-DL-GRP", nil},
		{"Dash.Club.2010.S2026E48.1080p.WEB-DL-GRP", []string{"episode_mismatch"}},
		{"Dash.Club.2010.S2025E47.1080p.WEB-DL-GRP", []string{"episode_mismatch"}},
		{"Dash Club 830-839", []string{"episode_mismatch"}},
		{"The Dash Club (2025)", []string{"year_mismatch", "media_kind_mismatch"}},
	} {
		candidate := NormalizedCandidate{Parsed: parser.Parse(test.release), Provenance: []Torrent{{Name: test.release}}}
		if got := MatchTarget(candidate, target); !slices.Equal(got, test.expected) {
			t.Errorf("MatchTarget(%q) = %v, want %v", test.release, got, test.expected)
		}
	}
}

func TestEvaluatePolicySizesEpisodeBatchByItsLength(t *testing.T) {
	allowMulti := true
	policy := Policy{AllowMultiLanguage: &allowMulti, Target: &Target{Kind: TargetEpisode, Titles: []string{"Dash Club"}, Season: 1, Episode: 825,
		AbsoluteEpisode: 825, RuntimeMinutes: 80, SeasonEpisodeCount: 833, SeasonWantedCount: 833}}
	candidate := NormalizeCandidates([]Torrent{{Name: "Dash Club 820-829 1080p WEB-DL", SizeBytes: 12 << 30}})[0]
	got := EvaluatePolicy(candidate, policy)
	if !got.Accepted {
		t.Fatalf("12 GB ten-episode batch rejections = %v, want accepted", got.Rejections)
	}
	if coverage := component(got, "coverage"); coverage.Score != -200 {
		t.Fatalf("coverage = %+v, want the multi-episode score", coverage)
	}
}

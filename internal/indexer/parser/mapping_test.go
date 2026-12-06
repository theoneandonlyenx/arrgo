package parser

import "testing"

type stubEpisode struct {
	season, episode      int
	abs                  *int
	airDate              string
	special              bool
	yearIndex, yearCount int
}

func (s stubEpisode) SeasonNumber() int  { return s.season }
func (s stubEpisode) EpisodeNumber() int { return s.episode }
func (s stubEpisode) AbsoluteNumber() (int, bool) {
	if s.abs == nil {
		return 0, false
	}
	return *s.abs, true
}
func (s stubEpisode) AirDate() string { return s.airDate }
func (s stubEpisode) IsSpecial() bool { return s.special }
func (s stubEpisode) YearEpisode() (int, int) {
	return s.yearIndex, s.yearCount
}

func stub(ns ...stubEpisode) []EpisodeDescriptor {
	out := make([]EpisodeDescriptor, 0, len(ns))
	for _, s := range ns {
		out = append(out, s)
	}
	return out
}

func TestMapFiles(t *testing.T) {
	eps := stub(
		stubEpisode{season: 1, episode: 1, abs: iptr(1)},
		stubEpisode{season: 1, episode: 2, abs: iptr(2)},
		stubEpisode{season: 1, episode: 3, abs: iptr(3)},
		stubEpisode{season: 2, episode: 1},
		stubEpisode{season: 2, episode: 2},
	)

	t.Run("single-episode", func(t *testing.T) {
		fm := MapFiles([]string{"Show.Name.S01E02.720p.mkv"}, eps)[0]
		if len(fm.Episodes) != 1 || fm.Episodes[0] != (EpisodeRef{1, 2}) {
			t.Fatalf("episodes = %v, want [S1E2]", fm.Episodes)
		}
		if fm.Confidence < 0.6 {
			t.Fatalf("confidence = %f, want >= 0.6", fm.Confidence)
		}
	})

	t.Run("season-pack", func(t *testing.T) {
		fm := MapFiles([]string{"Show.Name.S02.1080p.mkv"}, eps)[0]
		if !fm.SeasonPack {
			t.Fatal("not marked season pack")
		}
		// A single filename with a season token maps no physical file to any
		// episode: expanding it to every episode would fabricate coverage.
		if len(fm.Episodes) != 0 {
			t.Fatalf("season-pack episodes = %v, want none", fm.Episodes)
		}
		if fm.Season != 2 {
			t.Fatalf("pack season = %d, want 2", fm.Season)
		}
		if !contains(fm.Warnings, "season_pack_unverified") {
			t.Fatalf("warnings = %v, missing season_pack_unverified", fm.Warnings)
		}
	})

	t.Run("multi-episode-repeated", func(t *testing.T) {
		fm := MapFiles([]string{"Show.Name.S01E01E02.720p.mkv"}, eps)[0]
		if len(fm.Episodes) != 2 || fm.Episodes[0] != (EpisodeRef{1, 1}) || fm.Episodes[1] != (EpisodeRef{1, 2}) {
			t.Fatalf("episodes = %v, want [S1E1 S1E2]", fm.Episodes)
		}
	})

	t.Run("absolute-number", func(t *testing.T) {
		fm := MapFiles([]string{"Anime.Show.03.720p.mkv"}, eps)[0]
		if len(fm.Episodes) != 1 || fm.Episodes[0] != (EpisodeRef{1, 3}) {
			t.Fatalf("absolute episodes = %v, want [S1E3]", fm.Episodes)
		}
	})

	t.Run("unmatched-file", func(t *testing.T) {
		fm := MapFiles([]string{"Some.File.720p.mkv"}, eps)[0]
		if len(fm.Episodes) != 0 {
			t.Fatalf("unmatched episodes = %v, want none", fm.Episodes)
		}
		if fm.Confidence >= 0.5 {
			t.Fatalf("unmatched confidence = %f, want low", fm.Confidence)
		}
		if len(fm.Warnings) == 0 {
			t.Fatal("unmatched file has no warning")
		}
	})

	t.Run("sample-file", func(t *testing.T) {
		fm := MapFiles([]string{"Show.Name.S01E01.SAMPLE.mkv"}, eps)[0]
		if len(fm.Episodes) != 0 {
			t.Fatalf("sample episodes = %v, want none", fm.Episodes)
		}
		if !contains(fm.Warnings, "sample_file") {
			t.Fatalf("warnings = %v, missing sample_file", fm.Warnings)
		}
	})

	t.Run("episode-not-in-metadata", func(t *testing.T) {
		fm := MapFiles([]string{"Show.Name.S03E99.1080p.mkv"}, eps)[0]
		if !contains(fm.Warnings, "episode_not_in_metadata") {
			t.Fatalf("warnings = %v, missing episode_not_in_metadata", fm.Warnings)
		}
		if len(fm.Episodes) != 0 {
			t.Fatalf("unknown episode claimed: %v", fm.Episodes)
		}
		if fm.Confidence >= 0.5 {
			t.Fatalf("unresolved confidence = %f, want low", fm.Confidence)
		}
	})

	t.Run("partial-multi-episode-drops-unknown", func(t *testing.T) {
		// S01E01E99: E1 resolves, E99 is dropped from the claim entirely.
		fm := MapFiles([]string{"Show.Name.S01E01E99.720p.mkv"}, eps)[0]
		if len(fm.Episodes) != 1 || fm.Episodes[0] != (EpisodeRef{1, 1}) {
			t.Fatalf("episodes = %v, want only [S1E1]", fm.Episodes)
		}
		if !contains(fm.Warnings, "episode_not_in_metadata") {
			t.Fatalf("warnings = %v, missing episode_not_in_metadata", fm.Warnings)
		}
	})

	t.Run("conflicting-forms-no-claim", func(t *testing.T) {
		fm := MapFiles([]string{"Show.Name.S01E02.2024.01.15.mkv"}, eps)[0]
		if len(fm.Episodes) != 0 {
			t.Fatalf("conflicting forms claimed: %v", fm.Episodes)
		}
		if !contains(fm.Warnings, "conflicting_episode_forms") {
			t.Fatalf("warnings = %v, missing conflicting_episode_forms", fm.Warnings)
		}
	})

	t.Run("ambiguous-absolute-no-claim", func(t *testing.T) {
		// Two metadata episodes claim absolute number 1: the filename cannot
		// resolve uniquely, so nothing is claimed.
		amb := stub(
			stubEpisode{season: 1, episode: 1, abs: iptr(1)},
			stubEpisode{season: 2, episode: 1, abs: iptr(1)},
		)
		fm := MapFiles([]string{"Anime.Show.01.720p.mkv"}, amb)[0]
		if len(fm.Episodes) != 0 {
			t.Fatalf("ambiguous absolute claimed: %v", fm.Episodes)
		}
		if !contains(fm.Warnings, "ambiguous_absolute_episode") {
			t.Fatalf("warnings = %v, missing ambiguous_absolute_episode", fm.Warnings)
		}
	})

	t.Run("deduplicated-multi-episode", func(t *testing.T) {
		fm := MapFiles([]string{"Show.Name.S01E01E01.720p.mkv"}, eps)[0]
		if len(fm.Episodes) != 1 || fm.Episodes[0] != (EpisodeRef{1, 1}) {
			t.Fatalf("episodes = %v, want single deduped [S1E1]", fm.Episodes)
		}
	})

	t.Run("air-date", func(t *testing.T) {
		dated := stub(
			stubEpisode{season: 1, episode: 5, airDate: "2024-01-15"},
			stubEpisode{season: 1, episode: 6, airDate: "2024-01-16"},
		)
		fm := MapFiles([]string{"The.Daily.Show.2024.01.15.720p.mkv"}, dated)[0]
		if len(fm.Episodes) != 1 || fm.Episodes[0] != (EpisodeRef{1, 5}) {
			t.Fatalf("air-date episodes = %v, want [S1E5]", fm.Episodes)
		}
	})

	t.Run("nested-directory", func(t *testing.T) {
		fm := MapFiles([]string{"Show.Name.S01.1080p.WEB-DL/Show.Name.S01E03.mkv"}, eps)[0]
		if len(fm.Episodes) != 1 || fm.Episodes[0] != (EpisodeRef{1, 3}) {
			t.Fatalf("nested episodes = %v, want [S1E3]", fm.Episodes)
		}
	})
}

func iptr(n int) *int { return &n }

func TestMapFilesYearSeasonNumbering(t *testing.T) {
	eps := stub(
		stubEpisode{season: 1, episode: 48, abs: iptr(48), airDate: "2011-06-12", yearIndex: 23, yearCount: 50},
		stubEpisode{season: 1, episode: 828, abs: iptr(828), airDate: "2026-11-22", yearIndex: 46, yearCount: 48},
		stubEpisode{season: 1, episode: 829, abs: iptr(829), airDate: "2026-11-29", yearIndex: 47, yearCount: 48},
	)
	for _, test := range []struct {
		file string
		want []EpisodeRef
	}{
		{"Running.Man.2010.S2026E829.1080p.WEB-DL-GRP.mkv", []EpisodeRef{{Season: 1, Episode: 829}}},
		{"Running.Man.2010.S2026E828.1080p.WEB-DL-GRP.mkv", []EpisodeRef{{Season: 1, Episode: 828}}},
		{"Running.Man.2010.S2026E47.1080p.WEB-DL-GRP.mkv", []EpisodeRef{{Season: 1, Episode: 829}}},
		{"Running.Man.2010.S2011E23.1080p.WEB-DL-GRP.mkv", []EpisodeRef{{Season: 1, Episode: 48}}},
		{"Running.Man.2010.S2011E48.1080p.WEB-DL-GRP.mkv", nil},
		{"Running.Man.2010.S2026E48.1080p.WEB-DL-GRP.mkv", nil},
		{"Running.Man.2010.S2025E829.1080p.WEB-DL-GRP.mkv", nil},
	} {
		got := MapFiles([]string{test.file}, eps)[0].Episodes
		if len(got) != len(test.want) || len(got) == 1 && got[0] != test.want[0] {
			t.Errorf("%s episodes = %v, want %v", test.file, got, test.want)
		}
	}
}

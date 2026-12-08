package migration

import (
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/naming"
)

func TestNormalizeNamingConfigTrashRadarrAndSonarr(t *testing.T) {
	in := naming.Config{
		MovieFolder:     "{Movie CleanTitle} ({Release Year}) {tmdb-{TmdbId}}",
		MovieFile:       "{Movie CleanTitle} {(Release Year)} {tmdb-{TmdbId}} - {Edition Tags }{[Custom Formats]}{[Quality Full]}{[MediaInfo 3D]}{[MediaInfo VideoDynamicRangeType]}[{MediaInfo AudioCodec} {MediaInfo AudioChannels}]{[MediaInfo VideoCodec]}{-Release Group}",
		SeriesFolder:    "{Series TitleYear} {tvdb-{TvdbId}}",
		SeasonFolder:    "Season {season:00}",
		StandardEpisode: "{Series TitleYear} - S{season:00}E{episode:00} - {Episode CleanTitle:90} {[Custom Formats]}{[Quality Full]}{[MediaInfo VideoDynamicRangeType]}[{MediaInfo AudioCodec} {MediaInfo AudioChannels}][{MediaInfo VideoCodec}]{-Release Group}",
		DailyEpisode:    "{Series CleanTitleYear} - {Air-Date} - {Episode Title:80} [{Quality Proper} {Quality Full}]",
		AnimeEpisode:    "{Series TitleYear} - S{season:00}E{episode:00} - {absolute:000} - {Episode CleanTitle:60} {[Custom Formats]}{[MediaInfo VideoBitDepth]}{[MediaInfo VideoCodec]}",
	}

	got, warnings := NormalizeNamingConfig(in)
	if errs := got.Validate(); errs != nil {
		t.Fatalf("normalized config failed naming.Config.Validate(): %v\nconfig: %+v", errs, got)
	}

	if got.MovieFolder != in.MovieFolder {
		t.Errorf("MovieFolder changed unexpectedly:\n got: %q\nwant: %q", got.MovieFolder, in.MovieFolder)
	}
	wantMovieFile := "{Movie CleanTitle} {(Release Year)} {tmdb-{TmdbId}} - {Edition Tags }{[Quality Full]}{[MediaInfo VideoCodec]}{-Release Group}"
	if got.MovieFile != wantMovieFile {
		t.Errorf("MovieFile mismatch:\n got: %q\nwant: %q", got.MovieFile, wantMovieFile)
	}

	wantStd := "{Series TitleYear} - S{season:00}E{episode:00} - {Episode CleanTitle} {[Quality Full]}[{MediaInfo VideoCodec}]{-Release Group}"
	if got.StandardEpisode != wantStd {
		t.Errorf("StandardEpisode mismatch:\n got: %q\nwant: %q", got.StandardEpisode, wantStd)
	}

	wantDaily := "{Series TitleYear} - {Air-Date} - {Episode Title} [{Quality Full}]"
	if got.DailyEpisode != wantDaily {
		t.Errorf("DailyEpisode mismatch:\n got: %q\nwant: %q", got.DailyEpisode, wantDaily)
	}

	wantAnime := "{Series TitleYear} - S{season:00}E{episode:00} - {absolute:000} - {Episode CleanTitle} {[MediaInfo VideoCodec]}"
	if got.AnimeEpisode != wantAnime {
		t.Errorf("AnimeEpisode mismatch:\n got: %q\nwant: %q", got.AnimeEpisode, wantAnime)
	}

	// Verify warnings captured dropped & adapted tokens.
	var sawDroppedCF, sawDroppedAudio, sawDroppedHDR, sawAdaptedTrunc, sawAdaptedAlias bool
	for _, w := range warnings {
		switch {
		case w.Action == "dropped" && strings.Contains(w.Token, "Custom Formats"):
			sawDroppedCF = true
		case w.Action == "dropped" && strings.Contains(w.Token, "MediaInfo AudioCodec"):
			sawDroppedAudio = true
		case w.Action == "dropped" && strings.Contains(w.Token, "MediaInfo VideoDynamicRangeType"):
			sawDroppedHDR = true
		case w.Action == "adapted" && strings.Contains(w.Token, "Episode CleanTitle:90"):
			sawAdaptedTrunc = true
		case w.Action == "adapted" && strings.Contains(w.Token, "Series CleanTitleYear"):
			sawAdaptedAlias = true
		}
	}
	if !sawDroppedCF || !sawDroppedAudio || !sawDroppedHDR || !sawAdaptedTrunc || !sawAdaptedAlias {
		t.Fatalf("missing expected warnings: cf=%v audio=%v hdr=%v trunc=%v alias=%v\nwarnings: %+v",
			sawDroppedCF, sawDroppedAudio, sawDroppedHDR, sawAdaptedTrunc, sawAdaptedAlias, warnings)
	}
}

func TestNormalizeNamingFieldEdgeCasesAlwaysValidate(t *testing.T) {
	cases := []struct {
		name     string
		field    string
		raw      string
		want     string
		wantWarn string // expected action
	}{
		{
			name:     "original title only falls back to default",
			field:    "movieFile",
			raw:      "{Original Title}",
			want:     naming.Default().MovieFile,
			wantWarn: "fallback",
		},
		{
			name:     "dot separated Radarr template adapted",
			field:    "movieFile",
			raw:      "{Movie.CleanTitle}.{Release.Year}.{Custom.Formats}.{Quality.Full}",
			want:     "{Movie CleanTitle}.{Release Year}.{Quality Full}",
			wantWarn: "dropped",
		},
		{
			name:     "orphan brackets and dashes cleaned",
			field:    "movieFile",
			raw:      "{Movie Title} ({Release Year}) - [{Custom Formats}] - [{MediaInfo AudioCodec} {MediaInfo VideoCodec}] - ",
			want:     "{Movie Title} ({Release Year}) - [{MediaInfo VideoCodec}]",
			wantWarn: "dropped",
		},
		{
			name:     "unbalanced braces and slashes sanitized",
			field:    "seriesFolder",
			raw:      "{Series Title}/Season {broken",
			want:     "{Series Title} - Season broken",
			wantWarn: "adapted",
		},
		{
			name:     "MediaInfo Full adapted to MediaInfo Simple",
			field:    "movieFile",
			raw:      "{Movie Title} ({Release Year}) [{MediaInfo Full}]",
			want:     "{Movie Title} ({Release Year}) [{MediaInfo Simple}]",
			wantWarn: "adapted",
		},
		{
			name:     "negative truncation suffix stripped",
			field:    "movieFile",
			raw:      "{Movie Title:-50} ({Release Year})",
			want:     "{Movie Title} ({Release Year})",
			wantWarn: "adapted",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, warnings := NormalizeNamingField(tc.field, tc.raw)
			if got != tc.want {
				t.Errorf("NormalizeNamingField(%q, %q) = %q, want %q", tc.field, tc.raw, got, tc.want)
			}
			cfg := naming.Default()
			switch tc.field {
			case "movieFile":
				cfg.MovieFile = got
			case "seriesFolder":
				cfg.SeriesFolder = got
			}
			if errs := cfg.Validate(); errs != nil {
				t.Fatalf("result %q failed Validate(): %v", got, errs)
			}
			foundAction := false
			for _, w := range warnings {
				if w.Action == tc.wantWarn {
					foundAction = true
				}
			}
			if !foundAction {
				t.Errorf("expected warning action %q, got %+v", tc.wantWarn, warnings)
			}
		})
	}
}

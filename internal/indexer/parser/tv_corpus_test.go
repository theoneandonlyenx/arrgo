package parser

import (
	"testing"
)

func TestTVCorpus(t *testing.T) {
	for _, release := range loadCorpus(t, "testdata/tv-corpus.json") {
		t.Run(release.Name, func(t *testing.T) {
			parsed := Parse(release.Input)
			checkCorpusRelease(t, release, parsed)
			if contains(release.Warnings, "ambiguous_episode_range") && parsed.Confidence >= 0.8 {
				t.Errorf("ambiguous case claimed high confidence: %f", parsed.Confidence)
			}
		})
	}
}

func TestMultiEpisodeSetExpansion(t *testing.T) {
	parsed := Parse("Show.Name.S01E01-E03.720p")
	if len(parsed.EpisodeSet) != 3 {
		t.Fatalf("range EpisodeSet = %v, want 3 entries", parsed.EpisodeSet)
	}
	if parsed.EpisodeSet[0] != (EpisodeRef{1, 1}) || parsed.EpisodeSet[2] != (EpisodeRef{1, 3}) {
		t.Fatalf("range EpisodeSet = %v", parsed.EpisodeSet)
	}

	parsed = Parse("Show.Name.S02E05E06E07.1080p")
	if len(parsed.EpisodeSet) != 3 {
		t.Fatalf("repeated EpisodeSet = %v, want 3 entries", parsed.EpisodeSet)
	}
	if parsed.EpisodeEnd != 7 {
		t.Fatalf("repeated EpisodeEnd = %d, want 7", parsed.EpisodeEnd)
	}

	parsed = Parse("Show.Name.S03.2160p")
	if parsed.MediaKind != MediaKindSeasonPack || len(parsed.EpisodeSet) != 0 {
		t.Fatalf("season pack = kind %s set %v", parsed.MediaKind, parsed.EpisodeSet)
	}
}

func TestAirDateParsing(t *testing.T) {
	for _, input := range []string{"The.Daily.Show.2024.01.15.1080p", "The.Daily.Show.20240115.720p"} {
		parsed := Parse(input)
		if parsed.MediaKind != MediaKindEpisode || parsed.AirDate == "" {
			t.Fatalf("Parse(%q) kind=%s airDate=%q", input, parsed.MediaKind, parsed.AirDate)
		}
		if parsed.AirDate != "2024-01-15" {
			t.Fatalf("Parse(%q) airDate=%q, want 2024-01-15", input, parsed.AirDate)
		}
	}
}

func TestSpecialDetection(t *testing.T) {
	parsed := Parse("Show.Name.S00E05.720p")
	if !parsed.IsSpecial {
		t.Fatal("S00E05 not marked special")
	}
}

func TestAbsoluteEpisodeHook(t *testing.T) {
	parsed := Parse("Anime.Show.101.1080p.WEB-DL")
	if parsed.AbsoluteEpisode != 101 {
		t.Fatalf("absolute = %d, want 101", parsed.AbsoluteEpisode)
	}
	if parsed.MediaKind != MediaKindEpisode {
		t.Fatalf("kind = %s, want episode", parsed.MediaKind)
	}
}

func contains(haystack []string, needle string) bool {
	for _, h := range haystack {
		if h == needle {
			return true
		}
	}
	return false
}

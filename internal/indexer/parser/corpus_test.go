package parser

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

type corpusRelease struct {
	Name            string    `json:"name"`
	Input           string    `json:"input"`
	Title           string    `json:"title"`
	Year            int       `json:"year"`
	MediaKind       MediaKind `json:"mediaKind"`
	Resolution      string    `json:"resolution"`
	Season          int       `json:"season"`
	Episode         int       `json:"episode"`
	EpisodeEnd      int       `json:"episodeEnd"`
	Warnings        []string  `json:"warnings"`
	Source          string    `json:"source"`
	Codec           string    `json:"codec"`
	Group           string    `json:"group"`
	AbsoluteEpisode int       `json:"absoluteEpisode"`
	AirDate         string    `json:"airDate"`
	SeasonEnd       int       `json:"seasonEnd"`
	Languages       []string  `json:"languages"`
	RawDisc         bool      `json:"rawDisc"`
}

func loadCorpus(t *testing.T, path string) []corpusRelease {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read corpus: %v", err)
	}
	var corpus []corpusRelease
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatalf("decode corpus: %v", err)
	}
	return corpus
}

func checkCorpusRelease(t *testing.T, release corpusRelease, parsed *ParsedRelease) {
	t.Helper()
	if parsed.Title != release.Title || parsed.Year != release.Year || parsed.MediaKind != release.MediaKind || parsed.Resolution != release.Resolution || parsed.Season != release.Season || parsed.Episode != release.Episode || parsed.EpisodeEnd != release.EpisodeEnd {
		t.Fatalf("Parse(%q) = title=%q year=%d kind=%s res=%s S%dE%d-%d, want %+v",
			release.Input, parsed.Title, parsed.Year, parsed.MediaKind, parsed.Resolution,
			parsed.Season, parsed.Episode, parsed.EpisodeEnd, release)
	}
	for _, warning := range release.Warnings {
		if !slices.Contains(parsed.Warnings, warning) {
			t.Errorf("warnings = %v, missing %q", parsed.Warnings, warning)
		}
	}
	if release.Source != "" {
		expect(t, "Source", parsed.Source, release.Source)
	}
	if release.Codec != "" {
		expect(t, "Codec", parsed.Codec, release.Codec)
	}
	if release.Group != "" {
		expect(t, "Group", parsed.Group, release.Group)
	}
	if release.AbsoluteEpisode != 0 {
		expect(t, "AbsoluteEpisode", parsed.AbsoluteEpisode, release.AbsoluteEpisode)
	}
	if release.AirDate != "" {
		expect(t, "AirDate", parsed.AirDate, release.AirDate)
	}
	if release.SeasonEnd != 0 {
		expect(t, "SeasonEnd", parsed.SeasonEnd, release.SeasonEnd)
	}
	if release.Languages != nil {
		expectSlice(t, "Languages", parsed.Languages, release.Languages)
	}
	if release.RawDisc {
		expect(t, "IsRawDisc", parsed.IsRawDisc, true)
	}
}

func TestReleaseCorpus(t *testing.T) {
	for _, release := range loadCorpus(t, "testdata/release-corpus.json") {
		t.Run(release.Name, func(t *testing.T) {
			checkCorpusRelease(t, release, Parse(release.Input))
		})
	}
}

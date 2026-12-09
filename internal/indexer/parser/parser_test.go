package parser

import (
	"slices"
	"testing"
)

func TestParse_MovieTitle(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected ParsedRelease
	}{
		{
			name:  "standard movie release",
			input: "The.Lattice.1999.1080p.BluRay.x264-GROUP",
			expected: ParsedRelease{
				Title:      "The Lattice",
				Year:       1999,
				Resolution: "1080p",
				Source:     "BluRay",
				Codec:      "x264",
				Group:      "GROUP",
			},
		},
		{
			name:  "4K HDR release",
			input: "Origination.2010.2160p.UHD.BluRay.HDR.x265.DTS-HD-RELEASE",
			expected: ParsedRelease{
				Title:      "Origination",
				Year:       2010,
				Resolution: "2160p",
				Source:     "BluRay",
				Codec:      "x265",
				IsHDR:      true,
			},
		},
		{
			name:  "WEB-DL release",
			input: "The Falconer 2022 1080p WEB-DL DD5.1 H.264-NOGRP",
			expected: ParsedRelease{
				Title:      "The Falconer",
				Year:       2022,
				Resolution: "1080p",
				Source:     "WEB-DL",
				Codec:      "x264",
			},
		},
		{
			name:  "CAM release",
			input: "New.Movie.2024.CAM.x264-BADCAM",
			expected: ParsedRelease{
				Title:  "New Movie",
				Year:   2024,
				Source: "CAM",
				Codec:  "x264",
				Group:  "BADCAM",
			},
		},
		{
			name:  "3D movie",
			input: "Incarnate.2009.3D.1080p.BluRay.x264-3DGROUP",
			expected: ParsedRelease{
				Title:      "Incarnate",
				Year:       2009,
				Resolution: "1080p",
				Source:     "BluRay",
				Codec:      "x264",
				Is3D:       true,
			},
		},
		{
			name:  "proper release",
			input: "Movie.Title.2023.1080p.BluRay.x264.PROPER-GRP",
			expected: ParsedRelease{
				Title:      "Movie Title",
				Year:       2023,
				Resolution: "1080p",
				Source:     "BluRay",
				Codec:      "x264",
				IsProper:   true,
			},
		},
		{
			name:  "extended edition",
			input: "Lord.of.the.Bands.2001.EXTENDED.1080p.BluRay.x264-LOTR",
			expected: ParsedRelease{
				Title:      "Lord of the Bands",
				Year:       2001,
				Resolution: "1080p",
				Source:     "BluRay",
				Codec:      "x264",
				Edition:    "extended",
			},
		},
		{
			name:  "Dolby Vision release",
			input: "Some.Movie.2023.2160p.WEB-DL.DV.HDR.DTS-HD-DVGroup",
			expected: ParsedRelease{
				Title:      "Some Movie",
				Year:       2023,
				Resolution: "2160p",
				Source:     "WEB-DL",
				IsHDR:      true,
				IsDV:       true,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := Parse(tt.input)

			if result.Title != tt.expected.Title {
				t.Errorf("Title: got %q, want %q", result.Title, tt.expected.Title)
			}
			if result.Year != tt.expected.Year {
				t.Errorf("Year: got %d, want %d", result.Year, tt.expected.Year)
			}
			if result.Resolution != tt.expected.Resolution {
				t.Errorf("Resolution: got %q, want %q", result.Resolution, tt.expected.Resolution)
			}
			if result.Source != tt.expected.Source {
				t.Errorf("Source: got %q, want %q", result.Source, tt.expected.Source)
			}
			if result.Codec != tt.expected.Codec {
				t.Errorf("Codec: got %q, want %q", result.Codec, tt.expected.Codec)
			}
			if result.IsHDR != tt.expected.IsHDR {
				t.Errorf("IsHDR: got %v, want %v", result.IsHDR, tt.expected.IsHDR)
			}
			if result.IsDV != tt.expected.IsDV {
				t.Errorf("IsDV: got %v, want %v", result.IsDV, tt.expected.IsDV)
			}
			if result.Is3D != tt.expected.Is3D {
				t.Errorf("Is3D: got %v, want %v", result.Is3D, tt.expected.Is3D)
			}
			if result.IsProper != tt.expected.IsProper {
				t.Errorf("IsProper: got %v, want %v", result.IsProper, tt.expected.IsProper)
			}
			if result.Edition != tt.expected.Edition {
				t.Errorf("Edition: got %q, want %q", result.Edition, tt.expected.Edition)
			}
		})
	}
}

func TestParse_TVShow(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected ParsedRelease
	}{
		{
			name:  "standard episode",
			input: "Falling.Good.S01E01.1080p.BluRay.x264-DEMAND",
			expected: ParsedRelease{
				Title:      "Falling Good",
				Season:     1,
				Episode:    1,
				Resolution: "1080p",
				Source:     "BluRay",
				Codec:      "x264",
			},
		},
		{
			name:  "season pack",
			input: "Realm.of.Crowns.S08.2160p.WEB-DL.x265-PACK",
			expected: ParsedRelease{
				Title:      "Realm of Crowns",
				Season:     8,
				Episode:    0, // No specific episode
				Resolution: "2160p",
				Source:     "WEB-DL",
				Codec:      "x265",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := Parse(tt.input)

			if result.Season != tt.expected.Season {
				t.Errorf("Season: got %d, want %d", result.Season, tt.expected.Season)
			}
			if result.Episode != tt.expected.Episode {
				t.Errorf("Episode: got %d, want %d", result.Episode, tt.expected.Episode)
			}
		})
	}
}

func TestParse_LanguageDetection(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		language    string
		languages   []string
		isDubbed    bool
		isMultiLang bool
		hasSubsOnly bool
	}{
		{
			name:        "English release",
			input:       "Movie.2024.1080p.BluRay.English.x264-GROUP",
			language:    "English",
			languages:   []string{"English"},
			isDubbed:    false,
			isMultiLang: false,
			hasSubsOnly: false,
		},
		{
			name:        "German dubbed release",
			input:       "Movie.2024.German.DUBBED.1080p.BluRay.x264-GROUP",
			language:    "German",
			languages:   []string{"German"},
			isDubbed:    true,
			isMultiLang: false,
			hasSubsOnly: false,
		},
		{
			name:        "DUAL audio release",
			input:       "Movie.2024.DUAL.1080p.BluRay.x264-GROUP",
			language:    "Multi",
			languages:   []string{"Multi"},
			isDubbed:    false,
			isMultiLang: true,
			hasSubsOnly: false,
		},
		{
			name:        "MULTI audio release",
			input:       "Movie.2024.MULTi.1080p.BluRay.x264-GROUP",
			language:    "Multi",
			languages:   []string{"Multi"},
			isDubbed:    false,
			isMultiLang: true,
			hasSubsOnly: false,
		},
		{
			name:        "TRUEFRENCH release",
			input:       "Movie.2024.TRUEFRENCH.1080p.BluRay.x264-GROUP",
			language:    "French",
			languages:   []string{"French"},
			isDubbed:    true,
			isMultiLang: false,
			hasSubsOnly: false,
		},
		{
			name:        "VOSTFR (foreign with subs)",
			input:       "Movie.2024.VOSTFR.1080p.BluRay.x264-GROUP",
			language:    "",
			languages:   nil,
			isDubbed:    false,
			isMultiLang: false,
			hasSubsOnly: true,
		},
		{
			name:        "SUBBED release",
			input:       "Movie.2024.1080p.SUBBED.BluRay.x264-GROUP",
			language:    "",
			languages:   nil,
			isDubbed:    false,
			isMultiLang: false,
			hasSubsOnly: true,
		},
		{
			name:        "Hindi dubbed",
			input:       "Movie.2024.Hindi.DUBBED.1080p.WEB-DL.x264-GROUP",
			language:    "Hindi",
			languages:   []string{"Hindi"},
			isDubbed:    true,
			isMultiLang: false,
			hasSubsOnly: false,
		},
		{
			name:        "Multiple languages mentioned",
			input:       "Movie.2024.English.French.1080p.BluRay.x264-GROUP",
			language:    "English",
			languages:   []string{"English", "French"},
			isDubbed:    false,
			isMultiLang: false,
			hasSubsOnly: false,
		},
		{
			name:        "No language (assume English scene release)",
			input:       "Movie.2024.1080p.BluRay.x264-GROUP",
			language:    "",
			languages:   nil,
			isDubbed:    false,
			isMultiLang: false,
			hasSubsOnly: false,
		},
		{
			name:        "Dual.Audio explicit",
			input:       "Movie.2024.1080p.BluRay.Dual.Audio.x264-GROUP",
			language:    "Multi",
			languages:   []string{"Multi"},
			isDubbed:    false,
			isMultiLang: true,
			hasSubsOnly: false,
		},
		{
			name:        "Latino Spanish",
			input:       "Movie.2024.Latino.1080p.WEB-DL.x264-GROUP",
			language:    "Spanish",
			languages:   []string{"Spanish"},
			isDubbed:    false,
			isMultiLang: false,
			hasSubsOnly: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := Parse(tt.input)

			if result.Language != tt.language {
				t.Errorf("Language: got %q, want %q", result.Language, tt.language)
			}

			if len(result.Languages) != len(tt.languages) {
				t.Errorf("Languages count: got %d, want %d (got: %v)", len(result.Languages), len(tt.languages), result.Languages)
			} else {
				for i, lang := range tt.languages {
					if i < len(result.Languages) && result.Languages[i] != lang {
						t.Errorf("Languages[%d]: got %q, want %q", i, result.Languages[i], lang)
					}
				}
			}

			if result.IsDubbed != tt.isDubbed {
				t.Errorf("IsDubbed: got %v, want %v", result.IsDubbed, tt.isDubbed)
			}

			if result.IsMultiLang != tt.isMultiLang {
				t.Errorf("IsMultiLang: got %v, want %v", result.IsMultiLang, tt.isMultiLang)
			}

			if result.HasSubsOnly != tt.hasSubsOnly {
				t.Errorf("HasSubsOnly: got %v, want %v", result.HasSubsOnly, tt.hasSubsOnly)
			}
		})
	}
}

func TestParseCodecAVCIsH264(t *testing.T) {
	cases := map[string]string{
		"Iron.Pitch.S01.BluRay.Remux.1080p.AVC.FLAC.2.0-BMF": "x264",
		"Show.S01E01.1080p.BluRay.avc.DTS-GRP":               "x264",
		"Show.S01E01.1080p.BluRay.x264-GRP":                  "x264",
		"Show.S01E01.1080p.BluRay.x265-GRP":                  "x265",
	}
	for title, want := range cases {
		if got := Parse(title).Codec; got != want {
			t.Errorf("Parse(%q).Codec = %q, want %q", title, got, want)
		}
	}
	// "avc" must be a whole word: it appears inside unrelated group names.
	if got := Parse("Show.S01E01.1080p.WEB-DL.DDP5.1-AVCLAB").Codec; got == "x264" {
		t.Errorf("substring inside a group name must not be read as a codec, got %q", got)
	}
}

func TestParseMustHold(t *testing.T) {
	tests := []struct {
		input string
		check func(t *testing.T, p *ParsedRelease)
	}{
		{"Steel.Walker.2049.2017.1080p.BluRay.x264-SPARKX", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Steel Walker 2049")
			expect(t, "Year", p.Year, 2017)
			expectCandidate(t, p, "Steel Walker", 2049)
			expect(t, "Group", p.Group, "SPARKX")
		}},
		{"Strange Tides Season 4 (2022) 1080p WEB-DL", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Strange Tides")
			expect(t, "Year", p.Year, 0)
			expect(t, "Season", p.Season, 4)
		}},
		{"Strange.Tides.S04.(2022).1080p.NF.WEB-DL", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Strange Tides")
			expect(t, "Year", p.Year, 0)
			expect(t, "Season", p.Season, 4)
		}},
		{"Strange Tides S04E01 [2022] 1080p", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Strange Tides")
			expect(t, "Year", p.Year, 0)
			expect(t, "Episode", p.Episode, 1)
		}},
		{"Show S05E01 (2012) 1080p WEB h264", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Show")
			expect(t, "Year", p.Year, 0)
			expect(t, "Episode", p.Episode, 1)
		}},
		{"Doctor Zed (2005) S01E03 1080p", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Doctor Zed")
			expect(t, "Year", p.Year, 2005)
			expect(t, "Episode", p.Episode, 3)
		}},
		{"2001.A.Space.Odyssey.1968.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "2001 A Space Odyssey")
			expect(t, "Year", p.Year, 1968)
		}},
		{"1917.2019.1080p.BluRay.x264-SPARKX", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "1917")
			expect(t, "Year", p.Year, 2019)
		}},
		{"2012.2009.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "2012")
			expect(t, "Year", p.Year, 2009)
		}},
		{"Wonder.Woman.1984.2020.1080p.WEB-DL.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Wonder Woman 1984")
			expect(t, "Year", p.Year, 2020)
		}},
		{"Ardent.1984.2021.1080p.WEB-DL.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Ardent 1984")
			expect(t, "Year", p.Year, 2021)
			expectCandidate(t, p, "Ardent", 1984)
			expectContains(t, "Warnings", p.Warnings, "ambiguous_year")
		}},
		{"Project Hail Mary (2026) 1080p WEB-DL x264", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Project Hail Mary")
			expect(t, "Year", p.Year, 2026)
		}},
		{"www.1TamilMV.immo - Project Hail Mary (2026) HQ PreDVD - 720p - x264 - [Tam + Eng] - AAC - 1.4GB.mkv", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Project Hail Mary")
			expect(t, "Year", p.Year, 2026)
			expect(t, "Source", p.Source, "TS")
			expect(t, "PreRetail", p.PreRetail, true)
			expectContains(t, "Languages", p.Languages, "Tamil", "English")
		}},
		{"-    Project Hail Mary 2026 1080p WEB-DL x264 AAC2 0-Kora in", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Project Hail Mary")
			expect(t, "Source", p.Source, "WEB-DL")
			expect(t, "Codec", p.Codec, "x264")
		}},
		{"Project Hail Mary 2026 1080p WEB-DL DDP5 1 Atmos H 264-RDNYB", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Codec", p.Codec, "x264")
			expect(t, "Group", p.Group, "RDNYB")
		}},
		{"Project Hail Mary 2026 1080p WEBRip DDP 5 1 Atmos 10bit H 265-iVy", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Codec", p.Codec, "x265")
			expect(t, "Is10Bit", p.Is10Bit, true)
			expect(t, "Source", p.Source, "WEBRip")
		}},
		{"Project Hail Mary (2026) [IMAX] [1080p] [WEBRip] [5 1] [ZZA BZ]", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Project Hail Mary")
			expect(t, "Source", p.Source, "WEBRip")
			expect(t, "Resolution", p.Resolution, "1080p")
			expect(t, "Group", p.Group, "ZZA")
		}},
		{"Project Hail Mary 2026 NORDiC 1080p AMZN WEB-DL AV1-NORViNX", func(t *testing.T, p *ParsedRelease) {
			expectContains(t, "Languages", p.Languages, "Nordic")
			expect(t, "Codec", p.Codec, "AV1")
		}},
		{"L'ultima missione Project Hail Mary (2026) WEBRip 1080p x264 EAC3 ITA ENG SUB ITA ENG - Lullozzo", func(t *testing.T, p *ParsedRelease) {
			expectSlice(t, "Languages", p.Languages, []string{"Italian", "English"})
			expectContains(t, "SubtitleLanguages", p.SubtitleLanguages, "Italian")
		}},
		{"Project Hail Mary (2026) (UHD BDRip IMAX 1080p AV1 HDR10 EAC3 Atmos) [OEP][81E3E3A2] mkv", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Resolution", p.Resolution, "1080p")
			expect(t, "Source", p.Source, "BluRay")
			expect(t, "Codec", p.Codec, "AV1")
			expect(t, "IsHDR", p.IsHDR, true)
		}},
		{"Project Hail Mary 2026 1080p TELESYNC HC x264-SyncUX", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "TS")
			expect(t, "PreRetail", p.PreRetail, true)
			expect(t, "HardcodedSubs", p.HardcodedSubs, true)
		}},
		{"Project Hail Mary (2026) HDTS Clean Audios - 1080p - x264 - [Tel + Tam + Eng] - AAC - 2 9GB mkv", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "TS")
			expect(t, "PreRetail", p.PreRetail, true)
			expectContains(t, "Languages", p.Languages, "Telugu", "Tamil", "English")
		}},
		{"Project Hail Mary 2026 60fps REMASTER 60fps AI RIFE DV HDR10 TrueHD Atmos 7 1 HEVC-WoodrowsPoo69", func(t *testing.T, p *ParsedRelease) {
			expect(t, "IsUpscaled", p.IsUpscaled, true)
			expect(t, "Codec", p.Codec, "x265")
			expect(t, "IsDV", p.IsDV, true)
			expect(t, "IsHDR", p.IsHDR, true)
		}},
		{"Movie.2020.1080p.BluRay.REMUX.AVC.DTS-HD.MA.5.1-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "Remux")
			expect(t, "Codec", p.Codec, "x264")
			expect(t, "MediaKind", p.MediaKind, MediaKindMovie)
		}},
		{"Movie.2020.2160p.UHD.BluRay.REMUX.HDR.HEVC.TrueHD.7.1-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "Remux")
			expect(t, "Resolution", p.Resolution, "2160p")
			expect(t, "MediaKind", p.MediaKind, MediaKindMovie)
		}},
		{"Movie.2020.1080p.BDRemux.AVC-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "Remux")
		}},
		{"Movie.2020.BDRip.1080p.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "BluRay")
		}},
		{"Movie.2020.1080p.BRRip.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "BluRay")
		}},
		{"Movie.2020.DVDRip.XviD-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "DVD")
			expect(t, "Resolution", p.Resolution, "480p")
		}},
		{"Movie.2020.1080p.WEB.DL.H264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "WEB-DL")
			expect(t, "Codec", p.Codec, "x264")
		}},
		{"Movie.2020.1080p.HDCAM.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "CAM")
			expect(t, "PreRetail", p.PreRetail, true)
		}},
		{"Movie.2020.1080i.HDTV.MPEG2-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Resolution", p.Resolution, "1080p")
			expect(t, "Source", p.Source, "HDTV")
		}},
		{"Movie.2020.1080p.BluRay.DTS.5.1.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "MediaKind", p.MediaKind, MediaKindMovie)
			expect(t, "Season", p.Season, 0)
			expect(t, "Episode", p.Episode, 0)
		}},
		{"Madame.Web.2024.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Madame Web")
			expect(t, "Source", p.Source, "BluRay")
		}},
		{"Charlottes.Web.2006.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Charlottes Web")
			expect(t, "Source", p.Source, "BluRay")
		}},
		{"The.French.Dispatch.2021.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "The French Dispatch")
			expectSlice(t, "Languages", p.Languages, nil)
		}},
		{"Ardent.2021.German.DL.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expectSlice(t, "Languages", p.Languages, []string{"German"})
			expect(t, "IsMultiLang", p.IsMultiLang, true)
		}},
		{"Marenka Beyond Journeys End S01 German Dubbed DL AAC 1080p WEB h264-snk", func(t *testing.T, p *ParsedRelease) {
			expect(t, "IsMultiLang", p.IsMultiLang, true)
		}},
		{"Ardent.2021.iTALiAN.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expectSlice(t, "Languages", p.Languages, []string{"Italian"})
			expect(t, "IsMultiLang", p.IsMultiLang, false)
		}},
		{"Incarnate.2009.3D.HSBS.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Is3D", p.Is3D, true)
		}},
		{"Ardent.2021.1080p.BluRay.x264-GRP.Sample", func(t *testing.T, p *ParsedRelease) {
			expect(t, "IsSample", p.IsSample, true)
		}},
		{"Ardent.2021.Trailer.1080p.WEB-DL.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "IsTrailer", p.IsTrailer, true)
		}},
		{"Ardent.2021.PROPER.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Revision", p.Revision, 2)
			expect(t, "IsProper", p.IsProper, true)
		}},
		{"Steel.Walker.The.Final.Cut.1982.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expectCandidate(t, p, "Steel Walker", 1982)
			expectCandidate(t, p, "Steel Walker The Final Cut", 1982)
		}},
		{"The.Cubicle.US.S02E05.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "The Cubicle US")
			expect(t, "Season", p.Season, 2)
			expect(t, "Episode", p.Episode, 5)
			expect(t, "MediaKind", p.MediaKind, MediaKindEpisode)
		}},
		{"The Cubicle Season 2 Complete 1080p BluRay x264", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "The Cubicle")
			expect(t, "MediaKind", p.MediaKind, MediaKindSeasonPack)
			expect(t, "Season", p.Season, 2)
		}},
		{"The.Cubicle.Season.2.1080p.BluRay.AAC.5.1.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "The Cubicle")
			expect(t, "MediaKind", p.MediaKind, MediaKindSeasonPack)
			expect(t, "Season", p.Season, 2)
			expect(t, "Episode", p.Episode, 0)
		}},
		{"The.Cubicle.S01-S09.Complete.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "MediaKind", p.MediaKind, MediaKindSeasonPack)
			expect(t, "Season", p.Season, 1)
			expect(t, "SeasonEnd", p.SeasonEnd, 9)
		}},
		{"The Cubicle (US) (2005) Complete Series 1080p BluRay x264", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "The Cubicle US")
			expect(t, "Year", p.Year, 2005)
			expect(t, "CompleteSeries", p.CompleteSeries, true)
			expect(t, "MediaKind", p.MediaKind, MediaKindSeasonPack)
		}},
		{"The.Cubicle.S02.E05.1080p.WEB.h264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "MediaKind", p.MediaKind, MediaKindEpisode)
			expect(t, "Season", p.Season, 2)
			expect(t, "Episode", p.Episode, 5)
		}},
		{"Doctor.Zed.2005.S01E03.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Doctor Zed")
			expect(t, "Year", p.Year, 2005)
			expect(t, "Season", p.Season, 1)
			expect(t, "Episode", p.Episode, 3)
		}},
		{"S.W.A.T.2017.S01E01.1080p.WEB.h264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "S W A T")
			expect(t, "Year", p.Year, 2017)
			expect(t, "Season", p.Season, 1)
			expect(t, "Episode", p.Episode, 1)
		}},
		{"One.Piece.S21E1000.1080p.WEB.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "One Piece")
			expect(t, "Season", p.Season, 21)
			expect(t, "Episode", p.Episode, 1000)
		}},
		{"[SubsPlaza] Sousou no Marenka - 05 (1080p) [ABCD1234].mkv", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Sousou no Marenka")
			expect(t, "Group", p.Group, "SubsPlaza")
			expect(t, "AbsoluteEpisode", p.AbsoluteEpisode, 5)
			expect(t, "MediaKind", p.MediaKind, MediaKindEpisode)
			expect(t, "Resolution", p.Resolution, "1080p")
		}},
		{"[SubsPlaza] Kisei Kaiden S2 - 03 (1080p) [ABCD1234].mkv", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Kisei Kaiden")
			expect(t, "Season", p.Season, 2)
			expect(t, "Episode", p.Episode, 3)
			expect(t, "MediaKind", p.MediaKind, MediaKindEpisode)
		}},
		{"[Jubal] Vinland Saga - 01-24 (1080p) [Batch]", func(t *testing.T, p *ParsedRelease) {
			expect(t, "AbsoluteEpisode", p.AbsoluteEpisode, 1)
			expect(t, "AbsoluteEpisodeEnd", p.AbsoluteEpisodeEnd, 24)
			expect(t, "MediaKind", p.MediaKind, MediaKindSeasonPack)
		}},
		{"The.Daily.Show.2024.01.15.1080p.WEB.h264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "The Daily Show")
			expect(t, "AirDate", p.AirDate, "2024-01-15")
			expect(t, "MediaKind", p.MediaKind, MediaKindEpisode)
		}},
		{"Anime.Show.101.1080p.WEB-DL", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Anime Show")
			expect(t, "AbsoluteEpisode", p.AbsoluteEpisode, 101)
			expect(t, "MediaKind", p.MediaKind, MediaKindEpisode)
		}},
		{"Apollo.13.1995.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Apollo 13")
			expect(t, "Year", p.Year, 1995)
			expect(t, "MediaKind", p.MediaKind, MediaKindMovie)
			expect(t, "AbsoluteEpisode", p.AbsoluteEpisode, 0)
		}},
		{"The.Lattice.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "The Lattice")
			expect(t, "Year", p.Year, 0)
		}},
		{"Spider-Man", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Spider Man")
			expect(t, "Group", p.Group, "")
		}},
		{"X-Men", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "X Men")
			expect(t, "Group", p.Group, "")
		}},
		{"WALL-E", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "WALL E")
			expect(t, "Group", p.Group, "")
		}},
		{"Web-Man.No.Way.Home.2021.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Web Man No Way Home")
			expect(t, "Group", p.Group, "GRP")
		}},
		{"Artifact.2024-GROUP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Artifact")
			expect(t, "Group", p.Group, "GROUP")
		}},
		{"Show.S02E03.The.Cam.720p.HDTV.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "HDTV")
			expect(t, "PreRetail", p.PreRetail, false)
		}},
		{"Show.S01E05.Sample.Size.1080p.WEB.h264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "IsSample", p.IsSample, false)
			expect(t, "Source", p.Source, "WEB-DL")
		}},
		{"Show.S01E02.Web.of.Lies.720p.HDTV.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "HDTV")
		}},
		{"Show.S01E04.French.Toast.1080p.WEB.h264-GRP", func(t *testing.T, p *ParsedRelease) {
			expectSlice(t, "Languages", p.Languages, nil)
		}},
		{"Show.S01E01.Proper.Introductions.1080p.WEB.h264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Revision", p.Revision, 1)
		}},
		{"Show.S01E01.PROPER.1080p.WEB.h264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Revision", p.Revision, 2)
		}},
		{"Show.S01E01.FRENCH.1080p.WEB.h264-GRP", func(t *testing.T, p *ParsedRelease) {
			expectSlice(t, "Languages", p.Languages, []string{"French"})
		}},
		{"Show.S01E01.1080p.WEB.h264-GRP.Sample", func(t *testing.T, p *ParsedRelease) {
			expect(t, "IsSample", p.IsSample, true)
		}},
		{"Show.S01E01.CAM", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "CAM")
			expect(t, "PreRetail", p.PreRetail, true)
		}},
		{"Hollingworth.2023.COMPLETE.UHD.BLURAY-SURCODX", func(t *testing.T, p *ParsedRelease) {
			expect(t, "IsRawDisc", p.IsRawDisc, true)
		}},
		{"Star.Wars.Episode.1.The.Phantom.Menace.1999.1080p.BluRay.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "MediaKind", p.MediaKind, MediaKindMovie)
			expect(t, "Title", p.Title, "Star Wars Episode 1 The Phantom Menace")
			expect(t, "Year", p.Year, 1999)
			expect(t, "AbsoluteEpisode", p.AbsoluteEpisode, 0)
		}},
		{"[Group] Some Anime Episode 5 [1080p]", func(t *testing.T, p *ParsedRelease) {
			expect(t, "AbsoluteEpisode", p.AbsoluteEpisode, 5)
		}},
		{"Ardent Part Two 2024 1080p HQCAM x264 ESub AAC - HushRips.mkv", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "CAM")
			expect(t, "PreRetail", p.PreRetail, true)
		}},
		{"Movie.2024.HQ-CAM.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "PreRetail", p.PreRetail, true)
		}},
		{"Movie.2024.HDCAMRip.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "CAM")
		}},
		{"Movie 2024 1080p HQ TS x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "TS")
		}},
		{"Movie.2024.HDTeleSync.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "TS")
		}},
		{"Movie.2024.HDTCRip.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Source", p.Source, "TC")
		}},
		{"Ardent.Part.Two.2024.PLDUB.MD.1080p.WEB-DL.H264-DSiTE.mkv", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Ardent Part Two")
			expectSlice(t, "Languages", p.Languages, []string{"Polish"})
			expect(t, "IsDubbed", p.IsDubbed, true)
		}},
		{"Steel Walker 2049 2017 (1080p) DUBLADO WWW.BLUDV.COM", func(t *testing.T, p *ParsedRelease) {
			expectSlice(t, "Languages", p.Languages, []string{"Portuguese"})
			expect(t, "IsDubbed", p.IsDubbed, true)
		}},
		{"Movie.2020.DUB.PL.1080p.WEB-DL.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expectSlice(t, "Languages", p.Languages, []string{"Polish"})
			expect(t, "IsDubbed", p.IsDubbed, true)
		}},
		{"Movie.2020.PL.LEKTOR.1080p.WEB-DL.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expectSlice(t, "Languages", p.Languages, []string{"Polish"})
			expect(t, "IsDubbed", p.IsDubbed, true)
		}},
		{"Movie.2020.Polish.DUBBING.1080p.WEB-DL.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "IsDubbed", p.IsDubbed, true)
		}},
		{"Movie.2020.1080p.MD.WEB-DL.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "IsDubbed", p.IsDubbed, false)
		}},
		{"Steel Walker 2049.1080p.WEB-DL.H264.AC3-EVX", func(t *testing.T, p *ParsedRelease) {
			expectCandidate(t, p, "Steel Walker", 2049)
			expectCandidate(t, p, "Steel Walker 2049", 0)
		}},
		{"Wonder.Woman.1984.1080p.WEB-DL.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expectCandidate(t, p, "Wonder Woman 1984", 0)
		}},
		{"[REVX]Drifting Away[BD,1080p]", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Drifting Away")
			expect(t, "Source", p.Source, "BluRay")
		}},
		{"[Kamigami] Drifting Away [BD 1080p x264 DTS-HD(5.1)]", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Drifting Away")
			expect(t, "Source", p.Source, "BluRay")
		}},
		{"Ardent [2021, BDRip 1080p]", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Ardent")
			if p.Year != 2021 {
				t.Errorf("Year = %d, want 2021", p.Year)
			}
		}},
		{"[Coalgirls]_Drifting_Away_(1920x1038_Blu-ray_FLAC)_[92372194].mkv", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Drifting Away")
			expect(t, "Resolution", p.Resolution, "1080p")
		}},
		{"[Omar Hidan] Drifting.Away.2001[BDRip.1920X1036][X264]", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Resolution", p.Resolution, "1080p")
		}},
		{"Movie.2020.BDRip.1440x1080.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Resolution", p.Resolution, "1080p")
		}},
		{"Movie.2020.DVDRip.720x576.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Resolution", p.Resolution, "480p")
		}},
		{"【高清影视之家发布 www.HDBTHD.com】沙丘2[简繁字幕].Ardent.Part.Two.2024.1080p.WEB-DL.H264.AAC-HDBTHD", func(t *testing.T, p *ParsedRelease) {
			expectCandidate(t, p, "Ardent Part Two", 2024)
			expect(t, "Group", p.Group, "HDBTHD")
		}},
		{"18+.Steel.Walker.2049.2017.1080p.BluRay.x264.LLG", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Steel Walker 2049")
			expect(t, "Year", p.Year, 2017)
		}},
		{"[www.example.org] Movie.2020.1080p.WEB-DL.x264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Movie")
		}},
		{"Drifting Away | Le Voyage de Chihiro | 千と千尋の神隠し 1080p BDRip MULTI", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Drifting Away")
			expectSlice(t, "AltTitles", p.AltTitles, []string{"Le Voyage de Chihiro", "千と千尋の神隠し"})
		}},
		{"Law.&.Order.S03E04.1080p.WEB.h264-GRP", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Law and Order")
		}},
		{"Spider-Man - 2 (2004)", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Spider Man 2")
			expect(t, "Year", p.Year, 2004)
			expect(t, "AbsoluteEpisode", p.AbsoluteEpisode, 0)
		}},
		{"Mission Impossible - 6 (2018)", func(t *testing.T, p *ParsedRelease) {
			expect(t, "Title", p.Title, "Mission Impossible 6")
			expect(t, "Year", p.Year, 2018)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			tt.check(t, Parse(tt.input))
		})
	}
}

func expect[T comparable](t *testing.T, field string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", field, got, want)
	}
}

func expectSlice(t *testing.T, field string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %q, want %q", field, got, want)
	}
}

func expectContains(t *testing.T, field string, got []string, want ...string) {
	t.Helper()
	for _, value := range want {
		if !slices.Contains(got, value) {
			t.Errorf("%s = %q, missing %q", field, got, value)
		}
	}
}

func expectCandidate(t *testing.T, p *ParsedRelease, title string, year int) {
	t.Helper()
	if !slices.Contains(p.TitleCandidates, TitleYear{Title: title, Year: year}) {
		t.Errorf("TitleCandidates = %+v, missing (%q, %d)", p.TitleCandidates, title, year)
	}
}

func TestParseMixedCaseSceneLanguageCodes(t *testing.T) {
	got := Parse("Movie 2002 1080p H264 iTA EnG AC3").Languages
	if len(got) != 2 || got[0] != "Italian" || got[1] != "English" {
		t.Fatalf("languages = %v, want [Italian English]", got)
	}
	if langs := Parse("Ben Is Back 2018 1080p WEB-DL x264").Languages; len(langs) != 0 {
		t.Fatalf("title word read as a language: %v", langs)
	}
}

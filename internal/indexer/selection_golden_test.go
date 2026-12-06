package indexer

import (
	"slices"
	"sort"
	"testing"
)

var goldenComponentNames = []string{"swarm_viability", "quality", "codec", "user_score", "audio", "custom_formats", "swarm", "size", "verified_source"}

type goldenRow struct {
	name       string
	sizeGB     float64
	seeds      int
	rejections []string
	scores     []float64
	total      float64
}

func duneProfile() Policy {
	allowMulti := true
	return Policy{
		Version: 1, AllowMultiLanguage: &allowMulti, EnforceQualityIDs: true,
		AllowedQualityIDs: []int{8, 9, 10, 11}, PreferredQualityIDs: []int{11, 10, 9, 8},
		AllowedCodecs: []string{"x264"}, PreferredCodecs: []string{"x264"},
		BlockHDR: true, BlockDV: true, Block10Bit: true, BlockForeignOnly: true,
		Target:  &Target{Kind: TargetMovie, Titles: []string{"Ardent"}, Year: 2021, RuntimeMinutes: 155, OriginalLanguage: "English"},
		Formats: []ScoredFormat{{Format: mustCompileFormat(CustomFormat{Name: "Repack/Proper", Specifications: []FormatSpecification{{Implementation: SpecReleaseTitle, Value: `\b(repack|proper|rerip)\b`}}}), Score: 100}},
	}
}

func clearedDuneProfile() Policy {
	policy := duneProfile()
	policy.AllowedCodecs, policy.Block10Bit, policy.BlockHDR, policy.BlockDV = nil, false, false, false
	return policy
}

func evaluateGolden(name string, sizeGB float64, seeds int, policy Policy) PolicyEvaluation {
	candidate := NormalizeCandidates([]Torrent{{Name: name, SizeBytes: int64(sizeGB * (1 << 30)), ReportedSeeds: &seeds}})[0]
	return EvaluatePolicy(candidate, policy)
}

func TestSelectionGoldenDune(t *testing.T) {
	rows := []goldenRow{
		{"Ardent.2021.1080p.BluRay.x264-SPARKX", 12, 400, []string{}, []float64{30, 30000, 6000, 0, 0, 0, 30, 282.04, 0}, 36342.04},
		{"Ardent.2021.1080p.BluRay.REMUX.AVC.TrueHD.7.1.Atmos-FGX", 32, 180, []string{}, []float64{30, 40000, 6000, 0, 0, 0, 20, 275.81, 0}, 46325.81},
		{"Ardent.2021.1080p.WEB-DL.DDP5.1.Atmos.H.264-EVX", 9, 1200, []string{}, []float64{30, 20000, 6000, 0, 0, 0, 30, 242.81, 0}, 26302.81},
		{"Ardent (2021) [1080p] [BluRay] [5.1] [ZZA.MX]", 2.8, 9000, []string{}, []float64{30, 30000, 3000, 0, 0, 0, 40, 108, 0}, 33178},
		{"Ardent.2021.1080p.BluRay.x265.10bit-TIGOLE", 8, 900, []string{"codec_not_allowed:x265", "ten_bit_blocked"}, []float64{30, 30000, 0, 0, 0, 0, 30, 259.46, 0}, 30319.46},
		{"Ardent.2021.2160p.UHD.BluRay.x265.HDR-GRP", 25, 700, []string{"quality_not_allowed:14", "codec_not_allowed:x265", "hdr_blocked"}, []float64{30, 0, 0, 0, 0, 0, 30, 253.92, 0}, 313.92},
		{"Ardent.2021.1080p.WEB-DL.DV.HDR-GRP", 9, 300, []string{"codec_presumed_incompatible", "hdr_blocked", "dolby_vision_blocked"}, []float64{30, 20000, 3000, 0, 0, 0, 20, 242.81, 0}, 23292.81},
		{"Ardent.2021.1080p.HDCAM.x264-GRP", 3, 5000, []string{"pre_retail_source", "missing_quality"}, []float64{30, 0, 6000, 0, 0, 0, 40, 150, 0}, 6220},
		{"Ardent.2021.1080p.HDTS.x264-GRP", 3, 5000, []string{"pre_retail_source", "missing_quality"}, []float64{30, 0, 6000, 0, 0, 0, 40, 150, 0}, 6220},
		{"Ardent.2021.German.DL.1080p.BluRay.x264-GRP", 9, 600, []string{}, []float64{30, 30000, 6000, 0, 0, 0, 30, 276.45, 0}, 36336.45},
		{"Ardent.2021.GERMAN.1080p.BluRay.x264-GRP", 9, 600, []string{"foreign_only_audio"}, []float64{30, 30000, 6000, 0, 0, 0, 30, 276.45, 0}, 36336.45},
		{"Ardent.2021.iTALiAN.1080p.BluRay.x264-GRP", 9, 600, []string{"foreign_only_audio"}, []float64{30, 30000, 6000, 0, 0, 0, 30, 276.45, 0}, 36336.45},
		{"Ardent.2021.3D.HSBS.1080p.BluRay.x264-GRP", 9, 600, []string{"stereoscopic_3d"}, []float64{30, 30000, 6000, 0, 0, 0, 30, 276.45, 0}, 36336.45},
		{"Ardent.2021.1080p.BluRay.x264-GRP.Sample", 0.05, 600, []string{"not_main_feature", "size_below_minimum"}, []float64{30, 30000, 6000, 0, 0, 0, 30, 0, 0}, 36060},
		{"Ardent.2021.1080p.HC.WEB-DL.x264-GRP", 4, 600, []string{"hardcoded_subtitles"}, []float64{30, 20000, 6000, 0, 0, 0, 30, 240.19, 0}, 26300.19},
		{"Ardent.2021.1080p.WEB-DL.x264-TINY", 0.4, 600, []string{"size_below_minimum"}, []float64{30, 20000, 6000, 0, 0, 0, 30, 0, 0}, 26060},
		{"Ardent.2021.1080p.BluRay.x264-HUGE", 60, 600, []string{"size_above_maximum"}, []float64{30, 30000, 6000, 0, 0, 0, 30, 49.85, 0}, 36109.85},
		{"Ardent.2021.720p.BluRay.x264-GRP", 4, 800, []string{"quality_not_allowed:7"}, []float64{30, 0, 6000, 0, 0, 0, 30, 281.7, 0}, 6341.7},
		{"Ardent.2021.1080p.WEB-DL.x264-DEADSEED", 6, 0, []string{"below_minimum_seeders"}, []float64{-3000000, 20000, 6000, 0, 0, 0, 0, 298.69, 0}, -2973701.31},
		{"Ardent.2021.1080p.HDTV.x264-WEAK", 5, 3, []string{}, []float64{-1000000, 10000, 6000, 0, 0, 0, 10, 272.39, 0}, -983717.61},
		{"Ardent.2021.PROPER.1080p.BluRay.x264-GRP", 12, 400, []string{}, []float64{30, 30000, 6000, 0, 0, 100, 30, 282.04, 0}, 36442.04},
	}
	policy := duneProfile()
	totals := map[string]float64{}
	accepted := []string{}
	for _, row := range rows {
		got := evaluateGolden(row.name, row.sizeGB, row.seeds, policy)
		names := make([]string, len(got.Components))
		scores := make([]float64, len(got.Components))
		for i, component := range got.Components {
			names[i], scores[i] = component.Name, component.Score
			if component.Detail == "" {
				t.Errorf("%s: component %s has empty detail", row.name, component.Name)
			}
		}
		if got.Accepted != (len(row.rejections) == 0) || !slices.Equal(got.Rejections, row.rejections) {
			t.Errorf("%s: accepted=%v rejections=%v, want %v", row.name, got.Accepted, got.Rejections, row.rejections)
		}
		if !slices.Equal(names, goldenComponentNames) || !slices.Equal(scores, row.scores) || got.Total != row.total {
			t.Errorf("%s: components %v %v total %v, want %v %v total %v", row.name, names, scores, got.Total, goldenComponentNames, row.scores, row.total)
		}
		if got.Accepted {
			accepted = append(accepted, row.name)
			totals[row.name] = got.Total
		}
	}
	if got := component(evaluateGolden(rows[1].name, rows[1].sizeGB, rows[1].seeds, policy), "quality"); got.Detail != "quality 11 is preference 1 of 4" {
		t.Errorf("remux quality = %+v, want quality 11", got)
	}
	sort.SliceStable(accepted, func(i, j int) bool { return totals[accepted[i]] > totals[accepted[j]] })
	wantOrder := []string{
		"Ardent.2021.1080p.BluRay.REMUX.AVC.TrueHD.7.1.Atmos-FGX",
		"Ardent.2021.PROPER.1080p.BluRay.x264-GRP",
		"Ardent.2021.1080p.BluRay.x264-SPARKX",
		"Ardent.2021.German.DL.1080p.BluRay.x264-GRP",
		"Ardent (2021) [1080p] [BluRay] [5.1] [ZZA.MX]",
		"Ardent.2021.1080p.WEB-DL.DDP5.1.Atmos.H.264-EVX",
		"Ardent.2021.1080p.HDTV.x264-WEAK",
	}
	if !slices.Equal(accepted, wantOrder) {
		t.Errorf("rank order = %v, want %v", accepted, wantOrder)
	}
}

func TestSelectionGoldenClearedCodecGuards(t *testing.T) {
	policy := clearedDuneProfile()
	for _, name := range []string{"Ardent.2021.1080p.BluRay.x265.10bit-TIGOLE", "Ardent.2021.1080p.WEB-DL.DV.HDR-GRP"} {
		if got := evaluateGolden(name, 8, 900, policy); !got.Accepted {
			t.Errorf("%s with cleared guards = %+v, want accepted", name, got)
		}
	}
	policy.PreferredCodecs = []string{"x265", "x264"}
	if got := component(evaluateGolden("Ardent.2021.1080p.BluRay.x265.10bit-TIGOLE", 8, 900, policy), "codec"); got.Score != 6000 {
		t.Errorf("x265 codec component = %+v, want 6000", got)
	}
	if got := component(evaluateGolden("Ardent.2021.1080p.BluRay.x264-SPARKX", 12, 400, policy), "codec"); got.Score != 4500 {
		t.Errorf("x264 codec component = %+v, want 4500", got)
	}

	blocked := clearedDuneProfile()
	blocked.BlockedCodecs = []string{"x265"}
	if got := evaluateGolden("Ardent.2021.1080p.BluRay.x265.10bit-TIGOLE", 8, 900, blocked); got.Accepted || !slices.Equal(got.Rejections, []string{"codec_blocked:x265"}) {
		t.Errorf("blocked x265 = %+v, want codec_blocked:x265", got)
	}
	if got := evaluateGolden("Ardent.2021.1080p.WEB-DL.AV1-GRP", 6, 400, blocked); !got.Accepted {
		t.Errorf("AV1 with x265 blocked = %+v, want accepted", got)
	}
}

func TestSelectionGoldenJapaneseOriginal(t *testing.T) {
	policy := duneProfile()
	policy.Target = &Target{Kind: TargetMovie, Titles: []string{"Kazuma"}, Year: 1988, RuntimeMinutes: 124, OriginalLanguage: "Japanese"}
	for name, want := range map[string][]string{
		"Kazuma.1988.JAPANESE.1080p.BluRay.x264-GRP":              {},
		"Kazuma.1988.Japanese.English.DUAL.1080p.BluRay.x264-GRP": {},
		"Kazuma.1988.FRENCH.1080p.BluRay.x264-GRP":                {"foreign_only_audio"},
	} {
		if got := evaluateGolden(name, 9, 300, policy); !slices.Equal(got.Rejections, want) {
			t.Errorf("%s rejections = %v, want %v", name, got.Rejections, want)
		}
	}
}

func TestSelectionGoldenEpisodeCoverageAndPackSize(t *testing.T) {
	const packName, episodeName = "Show.S02.1080p.WEB-DL.x264-GRP", "Show.S02E03.1080p.WEB-DL.x264-GRP"
	packGB, episodeGB := float64(40*45*10)/1024, float64(40*45)/1024
	episodeProfile := func(wanted, count int) Policy {
		policy := duneProfile()
		policy.Target = &Target{Kind: TargetEpisode, Titles: []string{"Show"}, Season: 2, Episode: 3, RuntimeMinutes: 45, SeasonEpisodeCount: count, SeasonWantedCount: wanted}
		return policy
	}

	most := episodeProfile(8, 10)
	pack, episode := evaluateGolden(packName, packGB, 100, most), evaluateGolden(episodeName, episodeGB, 100, most)
	if !pack.Accepted || !episode.Accepted || pack.Total <= episode.Total || component(pack, "coverage").Score != 800 || component(episode, "coverage").Score != 0 {
		t.Errorf("most-wanted season: pack %+v, episode %+v, want pack first", pack, episode)
	}
	one := episodeProfile(1, 10)
	pack, episode = evaluateGolden(packName, packGB, 100, one), evaluateGolden(episodeName, episodeGB, 100, one)
	if !pack.Accepted || !episode.Accepted || episode.Total <= pack.Total || component(pack, "coverage").Score != -800 {
		t.Errorf("single wanted episode: pack %+v, episode %+v, want episode first", pack, episode)
	}
	if got := component(evaluateGolden("Show.S02E03E04.1080p.WEB-DL.x264-GRP", episodeGB*2, 100, most), "coverage"); got.Score != -200 {
		t.Errorf("multi-episode coverage = %+v, want -200", got)
	}

	if got := evaluateGolden(packName, 1, 100, most); !slices.Equal(got.Rejections, []string{"size_below_minimum"}) {
		t.Errorf("1 GB pack rejections = %v, want size_below_minimum", got.Rejections)
	}
	unknownCount := evaluateGolden(packName, 1, 100, episodeProfile(8, 0))
	if !unknownCount.Accepted || component(unknownCount, "size").Score != 150 || component(unknownCount, "size").Detail != "season episode count unknown" {
		t.Errorf("pack with unknown episode count = %+v, want unsized and accepted", unknownCount)
	}
}

func TestSelectionGoldenMultiEpisodeRangeSize(t *testing.T) {
	policy := duneProfile()
	policy.Target = &Target{Kind: TargetEpisode, Titles: []string{"Show"}, Season: 1, Episode: 3, RuntimeMinutes: 45, SeasonEpisodeCount: 10, SeasonWantedCount: 1}
	if got := evaluateGolden("Show.S01E01-E10.1080p.WEB.h264-GRP", 15, 100, policy); !got.Accepted {
		t.Errorf("10-episode range at 15 GB = %+v, want accepted", got)
	}
	if got := evaluateGolden("Show.S01E03.1080p.WEB.h264-GRP", 15, 100, policy); !slices.Equal(got.Rejections, []string{"size_above_maximum"}) {
		t.Errorf("single episode at 15 GB rejections = %v, want size_above_maximum", got.Rejections)
	}
}

func TestSelectionGoldenMultiLanguageProvenanceIsConsistent(t *testing.T) {
	hash := "magnet:?xt=urn:btih:" + testInfoHash
	candidate := NormalizeCandidates([]Torrent{
		{Name: "Ardent.2021.GERMAN.1080p.BluRay.x264-GRP", Magnet: hash, SizeBytes: 9 << 30},
		{Name: "Ardent.2021.German.DL.1080p.BluRay.x264-GRP", Magnet: hash, SizeBytes: 9 << 30},
	})[0]
	if got := EvaluatePolicy(candidate, duneProfile()); slices.Contains(got.Rejections, "foreign_only_audio") {
		t.Errorf("multi-language provenance rejections = %v, want no foreign_only_audio", got.Rejections)
	}
	disallowed := duneProfile()
	allowMulti := false
	disallowed.AllowMultiLanguage = &allowMulti
	if got := EvaluatePolicy(candidate, disallowed); !slices.Equal(got.Rejections, []string{"multi_language_not_allowed"}) {
		t.Errorf("multi-language provenance with multi disallowed = %v, want multi_language_not_allowed", got.Rejections)
	}
}

func mustCompileFormat(format CustomFormat) *CompiledFormat {
	compiled, err := CompileFormat(format)
	if err != nil {
		panic(err)
	}
	return compiled
}

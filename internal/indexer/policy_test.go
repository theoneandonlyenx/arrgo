package indexer

import (
	"math"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

func TestEvaluatePolicyGolden(t *testing.T) {
	allowMulti := true
	published := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	verified := true
	reportedSeeds := 100
	base := NormalizedCandidate{
		QualityID: 10,
		Parsed: &parser.ParsedRelease{
			Resolution: "1080p", Source: "BluRay", Codec: "x264", Languages: []string{"English"},
			IsHDR: true, IsDV: true, Edition: "extended", Group: "GROUP",
		},
		Provenance: []Torrent{{SizeBytes: 3 << 30, Source: "trusted", PublishedAt: &published, Verified: &verified, ReportedSeeds: &reportedSeeds}},
	}
	policy := Policy{
		Version: 4, EvaluatedAt: published.AddDate(0, 0, 10), AllowMultiLanguage: &allowMulti,
		AllowedQualityIDs: []int{10}, AllowedResolutions: []string{"1080p"}, AllowedSources: []string{"BluRay"},
		AllowedCodecs: []string{"x264"}, RequiredLanguages: []string{"English"}, RequireHDR: true, RequireDV: true,
		AllowedEditions: []string{"extended"}, MinSizeBytes: 2 << 30, MaxSizeBytes: 4 << 30,
		PreferredCodecs: []string{"x264"}, PreferredQualityIDs: []int{10},
		SourceScores: map[string]float64{"trusted": 2}, GroupScores: map[string]float64{"group": -1},
	}

	tests := []struct {
		name       string
		candidate  NormalizedCandidate
		policy     Policy
		accepted   bool
		rejections []string
		total      float64
	}{
		{"all constraints and preferences", base, policy, true, []string{}, 16291.18},
		{"missing required metadata", NormalizedCandidate{Parsed: &parser.ParsedRelease{}, Provenance: []Torrent{{}}}, policy, false, []string{"missing_quality", "missing_resolution", "missing_source", "missing_edition", "missing_language", "hdr_required", "dolby_vision_required", "missing_size"}, 3160},
		{"foreign-only audio", withParsed(base, func(parsed *parser.ParsedRelease) { parsed.Languages = []string{"German"}; parsed.IsDubbed = true }), policy, false, []string{"language_not_allowed:german"}, 16291.18},
		{"no perfect preference still accepted", base, Policy{Version: 4, EvaluatedAt: policy.EvaluatedAt, AllowMultiLanguage: &allowMulti, AllowedQualityIDs: []int{10}, PreferredCodecs: []string{"av1"}, PreferredQualityIDs: []int{15}}, true, []string{}, 281.18},
		{"unknown swarm evidence stays viable", withoutSwarm(base), Policy{Version: 4, EvaluatedAt: policy.EvaluatedAt, AllowMultiLanguage: &allowMulti}, true, []string{}, 241.18},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := EvaluatePolicy(test.candidate, test.policy)
			if got.Accepted != test.accepted || !slices.Equal(got.Rejections, test.rejections) || got.Total != test.total {
				t.Fatalf("evaluation = %+v, want accepted=%v rejections=%v total=%v", got, test.accepted, test.rejections, test.total)
			}
			if got.PolicyVersion != 4 || len(got.Components) != 9 {
				t.Fatalf("evaluation explanation = %+v, want version 4 and nine components", got)
			}
		})
	}
}

func TestEvaluatePolicyRejectsWrongTVShowAndEpisode(t *testing.T) {
	allowMulti := true
	policy := Policy{AllowMultiLanguage: &allowMulti, Target: &Target{Kind: TargetEpisode, Titles: []string{"IRON PITCH"}, Year: 2022, Season: 1, Episode: 1}}
	wrongShow := NormalizedCandidate{Parsed: parser.Parse("Blue.Therapy.S01E01.1080p.WEB.h264-EDITH")}
	if got := EvaluatePolicy(wrongShow, policy); got.Accepted || !slices.Contains(got.Rejections, "identity_mismatch") {
		t.Fatalf("wrong show must be rejected, got %+v", got)
	}
	wrongEpisode := NormalizedCandidate{Parsed: parser.Parse("IRON.PITCH.S01E02.1080p.WEB.h264-EDITH")}
	if got := EvaluatePolicy(wrongEpisode, policy); got.Accepted || !slices.Contains(got.Rejections, "episode_mismatch") {
		t.Fatalf("wrong episode must be rejected, got %+v", got)
	}
	right := NormalizedCandidate{Parsed: parser.Parse("IRON.PITCH.S01E01.1080p.WEB.h264-EDITH")}
	if got := EvaluatePolicy(right, policy); !got.Accepted {
		t.Fatalf("matching show and episode must be accepted, got %+v", got)
	}
}

func TestEvaluatePolicyAcceptsUntaggedSourceReleaseByResolution(t *testing.T) {
	allowMulti := true
	// WebDL-1080p per qualityIDFor's table; the profile allows it but not
	// Unknown (id 1).
	policy := Policy{AllowMultiLanguage: &allowMulti, Target: &Target{Kind: TargetEpisode, Titles: []string{"IRON PITCH"}, Season: 1, Episode: 1}, EnforceQualityIDs: true, AllowedQualityIDs: []int{9}}
	untaggedSource := NormalizedCandidate{Parsed: parser.Parse("[Group] Iron Pitch - S01E01 [1080p x264 AAC][EA][Multiple Subtitles] mkv")}
	if got := EvaluatePolicy(untaggedSource, policy); !got.Accepted || slices.Contains(got.Rejections, "missing_quality") {
		t.Fatalf("release with known resolution but no source tag must default to webdl quality, not be rejected as missing_quality, got %+v", got)
	}
	trulyUnknown := NormalizedCandidate{Parsed: parser.Parse("Iron Pitch - S01E01 [EA][Multiple Subtitles] mkv")}
	if got := EvaluatePolicy(trulyUnknown, policy); got.Accepted || !slices.Contains(got.Rejections, "missing_quality") {
		t.Fatalf("release with no resolution and no source must still be rejected as missing_quality, got %+v", got)
	}
}

func TestEvaluatePolicyEnforcesEpisodeIdentityForSpecials(t *testing.T) {
	allowMulti := true
	// Specials live in season 0, so Target.Season == 0 is a real, valid
	// target and must still be enforced against the episode number.
	policy := Policy{AllowMultiLanguage: &allowMulti, Target: &Target{Kind: TargetEpisode, Titles: []string{"IRON PITCH"}, Season: 0, Episode: 2}}
	wrongSpecial := NormalizedCandidate{Parsed: parser.Parse("IRON.PITCH.S00E01.1080p.WEB.h264-EDITH")}
	if got := EvaluatePolicy(wrongSpecial, policy); got.Accepted || !slices.Contains(got.Rejections, "episode_mismatch") {
		t.Fatalf("wrong special episode must be rejected, got %+v", got)
	}
	right := NormalizedCandidate{Parsed: parser.Parse("IRON.PITCH.S00E02.1080p.WEB.h264-EDITH")}
	if got := EvaluatePolicy(right, policy); !got.Accepted {
		t.Fatalf("matching special episode must be accepted, got %+v", got)
	}
}

func TestEvaluatePolicyAcceptsSeasonPackAndMultiEpisodeRangeCoveringRequiredEpisode(t *testing.T) {
	allowMulti := true
	policy := Policy{AllowMultiLanguage: &allowMulti, Target: &Target{Kind: TargetEpisode, Titles: []string{"IRON PITCH"}, Season: 1, Episode: 3}}

	seasonPack := NormalizedCandidate{Parsed: parser.Parse("IRON.PITCH.S01.1080p.WEB.h264-EDITH")}
	if got := EvaluatePolicy(seasonPack, policy); !got.Accepted {
		t.Fatalf("season pack covering the required season must be accepted, got %+v", got)
	}

	wrongSeasonPack := NormalizedCandidate{Parsed: parser.Parse("IRON.PITCH.S02.1080p.WEB.h264-EDITH")}
	if got := EvaluatePolicy(wrongSeasonPack, policy); got.Accepted || !slices.Contains(got.Rejections, "episode_mismatch") {
		t.Fatalf("season pack for the wrong season must be rejected, got %+v", got)
	}

	multiEpisodeRange := NormalizedCandidate{Parsed: parser.Parse("IRON.PITCH.S01E02-E04.1080p.WEB.h264-EDITH")}
	if got := EvaluatePolicy(multiEpisodeRange, policy); !got.Accepted {
		t.Fatalf("multi-episode range covering the required episode must be accepted, got %+v", got)
	}

	multiEpisodeRepeated := NormalizedCandidate{Parsed: parser.Parse("IRON.PITCH.S01E03E04.1080p.WEB.h264-EDITH")}
	if got := EvaluatePolicy(multiEpisodeRepeated, policy); !got.Accepted {
		t.Fatalf("repeated multi-episode form covering the required episode must be accepted, got %+v", got)
	}

	nonCoveringRange := NormalizedCandidate{Parsed: parser.Parse("IRON.PITCH.S01E04-E05.1080p.WEB.h264-EDITH")}
	if got := EvaluatePolicy(nonCoveringRange, policy); got.Accepted || !slices.Contains(got.Rejections, "episode_mismatch") {
		t.Fatalf("range not covering the required episode must be rejected, got %+v", got)
	}
}

func component(evaluation PolicyEvaluation, name string) ScoreComponent {
	for _, component := range evaluation.Components {
		if component.Name == name {
			return component
		}
	}
	return ScoreComponent{}
}

func TestSizeComponentPrefersConfiguredSize(t *testing.T) {
	allowMulti := true
	policy := Policy{AllowMultiLanguage: &allowMulti, PreferredSizeBytes: 6 << 30}
	bySize := func(bytes int64) NormalizedCandidate {
		return NormalizedCandidate{QualityID: 10, Parsed: &parser.ParsedRelease{}, Provenance: []Torrent{{SizeBytes: bytes}}}
	}
	tests := []struct {
		name      string
		size      int64
		wantScore float64
	}{
		{"exactly preferred", 6 << 30, 300},
		{"half preferred", 3 << 30, 200},
		{"double preferred", 12 << 30, 200},
		{"far below", 1 << 30, 41.5},
		{"eight times preferred is oversized", 48 << 30, -oversizePenalty},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			evaluation := EvaluatePolicy(bySize(test.size), policy)
			for _, component := range evaluation.Components {
				if component.Name == "size" {
					if component.Score != test.wantScore {
						t.Fatalf("size component score = %v, want %v (detail %q)", component.Score, test.wantScore, component.Detail)
					}
					return
				}
			}
			t.Fatalf("no size component in evaluation %+v", evaluation.Components)
		})
	}
}

func TestSameQualityAndCodecPrefersSizeNearerPreferred(t *testing.T) {
	allowMulti := true
	policy := Policy{AllowMultiLanguage: &allowMulti, PreferredSizeBytes: 6 << 30, PreferredCodecs: []string{"x264"}, PreferredQualityIDs: []int{10}}
	seeds := 40
	release := func(name string, bytes int64) PolicyEvaluation {
		return EvaluatePolicy(NormalizedCandidate{QualityID: 10, Parsed: parser.Parse(name), Provenance: []Torrent{{Name: name, SizeBytes: bytes, ReportedSeeds: &seeds}}}, policy)
	}
	small := release("Movie 2002 1080p BluRay x264 DTS-GRP", 5<<30)
	large := release("Movie 2002 1080p BluRay x264 DTS-GRP", 14<<30)
	if !small.Accepted || !large.Accepted {
		t.Fatalf("both releases should be accepted: small %v %v, large %v %v", small.Accepted, small.Rejections, large.Accepted, large.Rejections)
	}
	if small.Total <= large.Total {
		t.Fatalf("5 GB total %v should beat 14 GB total %v", small.Total, large.Total)
	}
}

func TestOversizedMovieRanksBelowInRangeLowerQuality(t *testing.T) {
	allowMulti := true
	policy := Policy{AllowMultiLanguage: &allowMulti, PreferredSizeBytes: 6 << 30, PreferredCodecs: []string{"x264"}, PreferredQualityIDs: []int{10, 9}}
	seeds := 15
	evaluate := func(name string, quality int, bytes int64) PolicyEvaluation {
		return EvaluatePolicy(NormalizedCandidate{QualityID: quality, Parsed: parser.Parse(name), Provenance: []Torrent{{Name: name, SizeBytes: bytes, ReportedSeeds: &seeds}}}, policy)
	}
	bluray := evaluate("Movie 1999 1080p BluRay x264 DTS-GRP", 10, 13<<30)
	webdl := evaluate("Movie 1999 1080p WEB-DL H 264-GRP", 9, 7<<30)
	if bluray.Total >= webdl.Total {
		t.Fatalf("13 GB BluRay total %v should rank below 7 GB WEB-DL total %v", bluray.Total, webdl.Total)
	}
	dead := 0
	gone := EvaluatePolicy(NormalizedCandidate{QualityID: 10, Parsed: parser.Parse("Movie 1999 1080p BluRay x264-GRP"), Provenance: []Torrent{{SizeBytes: 6 << 30, ReportedSeeds: &dead}}}, policy)
	if bluray.Total <= gone.Total {
		t.Fatalf("oversized total %v should still beat a dead release %v", bluray.Total, gone.Total)
	}
	episode := policy
	episode.Target = &Target{Kind: TargetEpisode}
	if oversizeLimit(episode) != 0 {
		t.Fatalf("episodes must not get the movie oversize limit")
	}
}

func TestDisagreeingIndexersUseTheLowestSeedCount(t *testing.T) {
	high, low := 10, 1
	candidate := NormalizedCandidate{Provenance: []Torrent{{ReportedSeeds: &high}, {ReportedSeeds: &low}, {}}}
	if seeds, known := reportedSeeds(candidate); !known || seeds != 1 {
		t.Fatalf("reportedSeeds = %d, %v; want 1, true", seeds, known)
	}
	if _, known := reportedSeeds(NormalizedCandidate{Provenance: []Torrent{{}}}); known {
		t.Fatal("no reported counts must stay unknown")
	}
}

func TestSizeComponentIsNeutralWithoutEvidence(t *testing.T) {
	unknownQuality := EvaluatePolicy(NormalizedCandidate{Parsed: &parser.ParsedRelease{}, Provenance: []Torrent{{SizeBytes: 3 << 30}}}, DefaultPolicy())
	if got := component(unknownQuality, "size"); got.Score != 150 || got.Detail != "no size table for quality" {
		t.Fatalf("unknown-quality size component = %+v, want neutral 150", got)
	}
	unknownSize := EvaluatePolicy(NormalizedCandidate{QualityID: 10, Parsed: &parser.ParsedRelease{}}, DefaultPolicy())
	if got := component(unknownSize, "size"); got.Score != 150 || got.Detail != "size unknown" {
		t.Fatalf("unknown-size component = %+v, want neutral 150", got)
	}
}

func TestValidatePolicyRejectsConflicts(t *testing.T) {
	if err := ValidatePolicy(Policy{AllowedCodecs: []string{"x264"}, BlockedCodecs: []string{"x264"}}); err == nil {
		t.Fatal("conflicting codec policy was accepted")
	}
	if err := ValidatePolicy(Policy{RequireHDR: true, BlockHDR: true}); err == nil {
		t.Fatal("conflicting HDR policy was accepted")
	}
	if err := ValidatePolicy(Policy{MinSizeBytes: 2, MaxSizeBytes: 1}); err == nil {
		t.Fatal("reversed size bounds were accepted")
	}
	if err := ValidatePolicy(Policy{SourceScores: map[string]float64{"Trusted": 1, "trusted": 2}}); err == nil {
		t.Fatal("case-variant source score keys were accepted")
	}
}

func TestPolicyScanToleratesRemovedWeightKeys(t *testing.T) {
	var policy Policy
	if err := policy.Scan(`{"allowMultiLanguage":true,"preferredCodecs":["x264"],"qualityWeight":20,"codecCompatibilityWeight":15,"sizeWeight":10,"reportedSwarmWeight":5,"ageWeight":3,"verifiedSourceWeight":2}`); err != nil {
		t.Fatalf("scan legacy policy: %v", err)
	}
	if !slices.Equal(policy.PreferredCodecs, []string{"x264"}) {
		t.Fatalf("scanned policy = %+v", policy)
	}
}

func TestNormalizePolicyNormalizesScoreKeys(t *testing.T) {
	policy := Policy{
		SourceScores: map[string]float64{" Trusted ": 1},
		GroupScores:  map[string]float64{"GROUP": 2},
	}
	if err := NormalizePolicy(&policy); err != nil {
		t.Fatal(err)
	}
	if len(policy.SourceScores) != 1 || policy.SourceScores["trusted"] != 1 || len(policy.GroupScores) != 1 || policy.GroupScores["group"] != 2 {
		t.Fatalf("normalized scores = %#v %#v", policy.SourceScores, policy.GroupScores)
	}
	evaluation := EvaluatePolicy(NormalizedCandidate{
		Parsed:     &parser.ParsedRelease{Group: "GROUP"},
		Provenance: []Torrent{{Source: "Trusted"}},
	}, policy)
	if got := component(evaluation, "user_score"); got.Score != 30 || got.Detail != "source Trusted +1, group GROUP +2" {
		t.Fatalf("normalized user score = %+v, want 30", got)
	}
}

func TestEvaluatePolicyPrefersStableConfigurationSourceScore(t *testing.T) {
	policy := DefaultPolicy()
	policy.SourceScores = map[string]float64{"configuration:42": 7, "specific tracker": 5, "torznab": 1}
	specific := Torrent{Source: "other", SourceConfigurationID: 42, SourceName: "Specific tracker"}
	generic := Torrent{Source: "torznab"}
	for _, provenance := range [][]Torrent{{generic, specific}, {specific, generic}} {
		evaluation := EvaluatePolicy(NormalizedCandidate{Parsed: &parser.ParsedRelease{}, Provenance: provenance}, policy)
		if got := component(evaluation, "user_score"); got.Score != 70 || got.Detail != "source configuration:42 +7" {
			t.Fatalf("source score for provenance %#v = %+v, want stable configuration score", provenance, got)
		}
	}

	named := Torrent{Source: "other", SourceName: "Specific tracker"}
	for _, provenance := range [][]Torrent{{generic, named}, {named, generic}} {
		evaluation := EvaluatePolicy(NormalizedCandidate{Parsed: &parser.ParsedRelease{}, Provenance: provenance}, policy)
		if got := component(evaluation, "user_score"); got.Score != 50 || got.Detail != "source Specific tracker +5" {
			t.Fatalf("source score for provenance %#v = %+v, want configured-name score", provenance, got)
		}
	}
}

func TestEvaluatePolicyGoldenHardConstraints(t *testing.T) {
	allowMulti := true
	policy := Policy{
		AllowMultiLanguage: &allowMulti, AllowedQualityIDs: []int{10}, AllowedResolutions: []string{"1080p"},
		AllowedSources: []string{"BluRay"}, AllowedCodecs: []string{"x264"}, RequiredLanguages: []string{"English"},
		RequireHDR: true, RequireDV: true, AllowedEditions: []string{"extended"}, MinSizeBytes: 2 << 30, MaxSizeBytes: 4 << 30,
	}
	candidate := NormalizedCandidate{QualityID: 10, Parsed: &parser.ParsedRelease{
		Resolution: "1080p", Source: "BluRay", Codec: "x264", Languages: []string{"English"}, IsHDR: true, IsDV: true, Edition: "extended",
	}, Provenance: []Torrent{{SizeBytes: 3 << 30}}}
	tests := []struct {
		name   string
		update func(*NormalizedCandidate, *Policy)
		reason string
	}{
		{"quality", func(candidate *NormalizedCandidate, _ *Policy) { candidate.QualityID = 9 }, "quality_not_allowed:9"},
		{"resolution", func(candidate *NormalizedCandidate, _ *Policy) { candidate.Parsed.Resolution = "720p" }, "resolution_not_allowed:720p"},
		{"source", func(candidate *NormalizedCandidate, _ *Policy) { candidate.Parsed.Source = "WEB-DL" }, "source_not_allowed:WEB-DL"},
		{"unsupported codec", func(candidate *NormalizedCandidate, _ *Policy) { candidate.Parsed.Codec = "av1" }, "codec_not_allowed:av1"},
		{"foreign-only audio", func(candidate *NormalizedCandidate, policy *Policy) {
			policy.RequiredLanguages = nil
			policy.BlockForeignOnly = true
			candidate.Parsed.Languages = []string{"German"}
			candidate.Parsed.IsDubbed = true
		}, "foreign_only_audio"},
		{"hdr", func(candidate *NormalizedCandidate, _ *Policy) { candidate.Parsed.IsHDR = false }, "hdr_required"},
		{"dolby vision", func(candidate *NormalizedCandidate, _ *Policy) { candidate.Parsed.IsDV = false }, "dolby_vision_required"},
		{"edition", func(candidate *NormalizedCandidate, _ *Policy) { candidate.Parsed.Edition = "theatrical" }, "edition_not_allowed:theatrical"},
		{"minimum size", func(candidate *NormalizedCandidate, _ *Policy) { candidate.Provenance[0].SizeBytes = 1 << 30 }, "size_below_minimum"},
		{"maximum size", func(candidate *NormalizedCandidate, _ *Policy) { candidate.Provenance[0].SizeBytes = 5 << 30 }, "size_above_maximum"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			candidateCopy := copyCandidate(candidate)
			policyCopy := policy
			test.update(&candidateCopy, &policyCopy)
			got := EvaluatePolicy(candidateCopy, policyCopy)
			if got.Accepted || !slices.Contains(got.Rejections, test.reason) {
				t.Fatalf("evaluation = %+v, want rejection %q", got, test.reason)
			}
		})
	}
}

func TestEvaluatePolicyRequiredLanguageDoesNotTrustGenericMulti(t *testing.T) {
	allowMulti := true
	policy := Policy{RequiredLanguages: []string{"English"}, AllowMultiLanguage: &allowMulti}
	genericMulti := NormalizedCandidate{Parsed: &parser.ParsedRelease{
		Language: "Multi", Languages: []string{"Multi"}, IsMultiLang: true,
	}}
	if evaluation := EvaluatePolicy(genericMulti, policy); evaluation.Accepted || !slices.Contains(evaluation.Rejections, "language_not_allowed:multi") {
		t.Fatalf("generic multi evaluation = %+v, want required language rejection", evaluation)
	}
	knownEnglish := genericMulti
	knownEnglish.Parsed = &parser.ParsedRelease{
		Language: "Multi", Languages: []string{"English", "German"}, IsMultiLang: true,
	}
	if evaluation := EvaluatePolicy(knownEnglish, policy); !evaluation.Accepted {
		t.Fatalf("English multi-language evaluation = %+v, want accepted", evaluation)
	}
}

func TestEvaluatePolicyRejectsMultiLanguageWhenDisabledWithoutRequirement(t *testing.T) {
	allowMulti := false
	candidate := NormalizedCandidate{Parsed: &parser.ParsedRelease{Language: "Multi", Languages: []string{"English", "German"}, IsMultiLang: true}}
	if evaluation := EvaluatePolicy(candidate, Policy{AllowMultiLanguage: &allowMulti}); evaluation.Accepted || !slices.Contains(evaluation.Rejections, "multi_language_not_allowed") {
		t.Fatalf("multi-language evaluation = %+v, want rejection", evaluation)
	}
}

func TestEvaluatePolicyRejectsMultiLanguageInNonPrimaryProvenance(t *testing.T) {
	allowMulti := false
	candidate := NormalizeCandidates([]Torrent{
		{Name: "Movie.2025.1080p.BluRay.x264", Magnet: "magnet:?xt=urn:btih:" + testInfoHash},
		{Name: "Movie.2025.MULTI.1080p.BluRay.x264", Magnet: "magnet:?xt=urn:btih:" + testInfoHash},
	})[0]
	if evaluation := EvaluatePolicy(candidate, Policy{AllowMultiLanguage: &allowMulti}); evaluation.Accepted || !slices.Contains(evaluation.Rejections, "multi_language_not_allowed") {
		t.Fatalf("multi-language provenance evaluation = %+v, want rejection", evaluation)
	}
}

func TestEvaluatePolicyEvaluatesConflictedProvenanceByWorstReading(t *testing.T) {
	candidate := NormalizeCandidates([]Torrent{
		{Name: "Movie.2025.1080p.BluRay.x264", Source: "indexer", SizeBytes: 3 << 30, Magnet: "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"},
		{Name: "Movie.2025.720p.WEB-DL.x264", Source: "indexer", SizeBytes: 1 << 30, Magnet: "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"},
	})[0]
	evaluation := EvaluatePolicy(candidate, Policy{
		AllowedQualityIDs: []int{10}, AllowedResolutions: []string{"1080p"}, AllowedSources: []string{"BluRay"}, MinSizeBytes: 2 << 30,
	})
	if want := []string{"quality_not_allowed:6", "resolution_not_allowed:720p", "source_not_allowed:WEB-DL", "size_below_minimum"}; !slices.Equal(evaluation.Rejections, want) {
		t.Errorf("rejections = %v, want %v", evaluation.Rejections, want)
	}
	if !slices.Contains(candidate.Warnings, "conflicting_resolution") || !slices.Contains(candidate.Warnings, "conflicting_size_bytes") {
		t.Errorf("warnings = %v, want the conflicts kept visible", candidate.Warnings)
	}
}

func TestEvaluatePolicyAllowsExplicitUnknownQuality(t *testing.T) {
	missing := NormalizedCandidate{Parsed: &parser.ParsedRelease{}}
	allowed := Policy{EnforceQualityIDs: true, AllowedQualityIDs: []int{1}}
	if evaluation := EvaluatePolicy(missing, allowed); !evaluation.Accepted {
		t.Fatalf("explicit unknown evaluation = %+v, want accepted", evaluation)
	}
	notAllowed := Policy{EnforceQualityIDs: true, AllowedQualityIDs: []int{10}}
	if evaluation := EvaluatePolicy(missing, notAllowed); evaluation.Accepted || !slices.Contains(evaluation.Rejections, "missing_quality") {
		t.Fatalf("missing quality evaluation = %+v, want rejection", evaluation)
	}
}

func withParsed(candidate NormalizedCandidate, update func(*parser.ParsedRelease)) NormalizedCandidate {
	parsed := *candidate.Parsed
	parsed.Languages = append([]string(nil), candidate.Parsed.Languages...)
	update(&parsed)
	candidate.Parsed = &parsed
	return candidate
}

func withoutSwarm(candidate NormalizedCandidate) NormalizedCandidate {
	candidate.Provenance = append([]Torrent(nil), candidate.Provenance...)
	candidate.Provenance[0].ReportedSeeds = nil
	return candidate
}

func copyCandidate(candidate NormalizedCandidate) NormalizedCandidate {
	parsed := *candidate.Parsed
	parsed.Languages = append([]string(nil), candidate.Parsed.Languages...)
	candidate.Parsed = &parsed
	candidate.Provenance = append([]Torrent(nil), candidate.Provenance...)
	return candidate
}

func TestEvaluatePolicySceneSeasonOffsets(t *testing.T) {
	// TMDb can keep one continuous season while the scene restarts at S02E01, so
	// scene season 2 here trails the show by 24.
	offsets := map[int]int{2: 24}
	cases := []struct {
		name    string
		parsed  *parser.ParsedRelease
		want    int
		accepts bool
	}{
		{"scene season two maps onto the wanted episode", &parser.ParsedRelease{Season: 2, Episode: 5}, 29, true},
		{"scene season two maps onto a different episode", &parser.ParsedRelease{Season: 2, Episode: 7}, 29, false},
		{"native numbering still matches", &parser.ParsedRelease{Season: 1, Episode: 12}, 12, true},
		{"first-season pack stops at the mapped boundary", &parser.ParsedRelease{Season: 1, MediaKind: parser.MediaKindSeasonPack}, 29, false},
		{"first-season pack still covers its own range", &parser.ParsedRelease{Season: 1, MediaKind: parser.MediaKindSeasonPack}, 12, true},
		{"second-season pack covers the mapped range", &parser.ParsedRelease{Season: 2, MediaKind: parser.MediaKindSeasonPack}, 29, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			policy := Policy{Version: 1, Target: &Target{Kind: TargetEpisode, Season: 1, Episode: tc.want, SceneEpisodeOffsets: offsets}}
			got := EvaluatePolicy(NormalizedCandidate{Parsed: tc.parsed}, policy)
			rejected := false
			for _, r := range got.Rejections {
				if r == "episode_mismatch" {
					rejected = true
				}
			}
			if rejected == tc.accepts {
				t.Fatalf("episode_mismatch rejected=%v, want accepted=%v (rejections %v)", rejected, tc.accepts, got.Rejections)
			}
		})
	}
}

func TestEvaluatePolicyWithoutSceneMappingIsUnchanged(t *testing.T) {
	policy := Policy{Version: 1, Target: &Target{Kind: TargetEpisode, Season: 1, Episode: 29}}
	pack := EvaluatePolicy(NormalizedCandidate{Parsed: &parser.ParsedRelease{Season: 1, MediaKind: parser.MediaKindSeasonPack}}, policy)
	for _, r := range pack.Rejections {
		if r == "episode_mismatch" {
			t.Fatal("a show with no scene mapping must keep the original season-pack behaviour")
		}
	}
	scene := EvaluatePolicy(NormalizedCandidate{Parsed: &parser.ParsedRelease{Season: 2, Episode: 5}}, policy)
	found := false
	for _, r := range scene.Rejections {
		if r == "episode_mismatch" {
			found = true
		}
	}
	if !found {
		t.Fatal("without a mapping a season 2 release must not satisfy a season 1 episode")
	}
}

func TestQualityIDFor(t *testing.T) {
	for _, test := range []struct {
		source, resolution string
		want               int
	}{
		{"BluRay", "1080p", 10},
		{"Remux", "2160p", 15},
		{"WEB-DL", "720p", 6},
		{"WEBRip", "720p", 6},
		{"HDTV", "1080p", 8},
		{"WEBRip", "576p", 3},
		{"HDTV", "540p", 2},
		{"WEB-DL", "360p", 3},
		{"DVD", "", 4},
		{"DVD", "576p", 4},
		{"", "1080p", 9},
		{"", "", 0},
		{"HDRip", "1080p", 9},
		{"CAM", "1080p", 0},
		{"TS", "", 0},
	} {
		if got := qualityIDFor(test.source, test.resolution); got != test.want {
			t.Errorf("qualityIDFor(%q, %q) = %d, want %d", test.source, test.resolution, got, test.want)
		}
	}
	preRetail := EvaluatePolicy(NormalizedCandidate{QualityID: 9, Parsed: &parser.ParsedRelease{Resolution: "1080p", PreRetail: true}}, Policy{AllowedQualityIDs: []int{9}})
	if !slices.Contains(preRetail.Rejections, "missing_quality") {
		t.Errorf("pre-retail release kept a WEB tier: %+v", preRetail)
	}
}

func TestExpectedSizeTable(t *testing.T) {
	movie := &Target{Kind: TargetMovie, RuntimeMinutes: 120}
	episode := &Target{Kind: TargetEpisode, Season: 1, Episode: 1, SeasonEpisodeCount: 8}
	single := &parser.ParsedRelease{}
	pack := &parser.ParsedRelease{MediaKind: parser.MediaKindSeasonPack}
	for _, test := range []struct {
		name    string
		quality int
		parsed  *parser.ParsedRelease
		policy  Policy
		want    sizeBounds
		sized   bool
	}{
		{"sd movie", 2, single, Policy{Target: movie}, sizeBounds{240 * megabyte, 960 * megabyte, 4800 * megabyte}, true},
		{"720p web", 6, single, Policy{Target: movie}, sizeBounds{600 * megabyte, 2400 * megabyte, 8400 * megabyte}, true},
		{"bluray 720p", 7, single, Policy{Target: movie}, sizeBounds{840 * megabyte, 3600 * megabyte, 12000 * megabyte}, true},
		{"1080p tv", 8, single, Policy{Target: movie}, sizeBounds{960 * megabyte, 4800 * megabyte, 19200 * megabyte}, true},
		{"bluray 1080p", 10, single, Policy{Target: movie}, sizeBounds{1200 * megabyte, 8400 * megabyte, 30000 * megabyte}, true},
		{"remux 1080p", 11, single, Policy{Target: movie}, sizeBounds{12000 * megabyte, 30000 * megabyte, 60000 * megabyte}, true},
		{"2160p web", 13, single, Policy{Target: movie}, sizeBounds{3000 * megabyte, 14400 * megabyte, 60000 * megabyte}, true},
		{"remux 2160p", 15, single, Policy{Target: movie}, sizeBounds{24000 * megabyte, 60000 * megabyte, 120000 * megabyte}, true},
		{"nil target uses movie runtime", 10, single, Policy{}, sizeBounds{1000 * megabyte, 7000 * megabyte, math.MaxInt64}, true},
		{"movie preferred size override", 10, single, Policy{Target: movie, PreferredSizeBytes: 5 << 30}, sizeBounds{1200 * megabyte, 5 << 30, 30000 * megabyte}, true},
		{"episode default runtime", 9, single, Policy{Target: episode, PreferredSizeBytes: 5 << 30}, sizeBounds{320 * megabyte, 1600 * megabyte, 6400 * megabyte}, true},
		{"season pack multiplies", 9, pack, Policy{Target: episode}, sizeBounds{4800 * megabyte, 12800 * megabyte, 51200 * megabyte}, true},
		{"movie with unknown runtime has no maximum", 10, single, Policy{Target: &Target{Kind: TargetMovie}}, sizeBounds{1000 * megabyte, 7000 * megabyte, math.MaxInt64}, true},
		{"season pack without count", 9, pack, Policy{Target: &Target{Kind: TargetEpisode}}, sizeBounds{}, false},
		{"unknown quality", 1, single, Policy{Target: movie}, sizeBounds{}, false},
	} {
		got, _, sized := expectedSize(test.quality, test.parsed, test.policy)
		if got != test.want || sized != test.sized {
			t.Errorf("%s: expectedSize = %+v %v, want %+v %v", test.name, got, sized, test.want, test.sized)
		}
	}
}

func TestEvaluatePolicyForeignOnlyLanguageRule(t *testing.T) {
	allowMulti := true
	english := &Target{Kind: TargetMovie, OriginalLanguage: "English"}
	japanese := &Target{Kind: TargetMovie, OriginalLanguage: "Japanese"}
	for _, test := range []struct {
		name     string
		parsed   parser.ParsedRelease
		target   *Target
		required []string
		rejected bool
	}{
		{"unlabelled release", parser.ParsedRelease{}, english, nil, false},
		{"english audio", parser.ParsedRelease{Languages: []string{"English"}}, english, nil, false},
		{"foreign audio", parser.ParsedRelease{Languages: []string{"German"}}, english, nil, true},
		{"nordic audio", parser.ParsedRelease{Languages: []string{"Nordic"}}, english, nil, true},
		{"nordic wanted", parser.ParsedRelease{Languages: []string{"Nordic"}}, english, []string{"Nordic"}, false},
		{"german dual language keeps the original track", parser.ParsedRelease{Languages: []string{"German"}, IsMultiLang: true}, english, nil, false},
		{"multi naming only foreign languages", parser.ParsedRelease{Languages: []string{"Multi", "German"}, IsMultiLang: true}, english, nil, true},
		{"dual language naming english", parser.ParsedRelease{Languages: []string{"German", "English"}, IsMultiLang: true}, english, nil, false},
		{"dual language naming nothing", parser.ParsedRelease{Languages: []string{"Multi"}, IsMultiLang: true}, english, nil, false},
		{"original language audio", parser.ParsedRelease{Languages: []string{"Japanese"}}, japanese, nil, false},
		{"english dub of foreign original", parser.ParsedRelease{Languages: []string{"English"}, IsDubbed: true}, japanese, nil, false},
		{"foreign dub of foreign original", parser.ParsedRelease{Languages: []string{"French"}, IsDubbed: true}, japanese, nil, true},
		{"bare dub of english original", parser.ParsedRelease{IsDubbed: true}, english, nil, true},
		{"bare dub of foreign original", parser.ParsedRelease{IsDubbed: true}, japanese, nil, false},
		{"bare dub without target", parser.ParsedRelease{IsDubbed: true}, nil, nil, false},
		{"subtitle-only release", parser.ParsedRelease{Languages: []string{"French"}, HasSubsOnly: true}, english, nil, true},
		{"subbed foreign original keeps its audio", parser.ParsedRelease{Languages: []string{"English"}, HasSubsOnly: true}, japanese, nil, false},
		{"subbed release of unknown original", parser.ParsedRelease{Languages: []string{"English"}, HasSubsOnly: true}, nil, nil, true},
		{"nil target wants english", parser.ParsedRelease{Languages: []string{"Japanese"}}, nil, nil, true},
	} {
		parsed := test.parsed
		policy := Policy{AllowMultiLanguage: &allowMulti, BlockForeignOnly: test.required == nil, RequiredLanguages: test.required, Target: test.target}
		got := checkLanguageReasons(NormalizedCandidate{Parsed: &parsed}, policy)
		if rejected := len(got) > 0; rejected != test.rejected {
			t.Errorf("%s: rejections %v, want rejected=%v", test.name, got, test.rejected)
		}
		if test.rejected && test.required == nil && !slices.Equal(got, []string{"foreign_only_audio"}) {
			t.Errorf("%s: rejections %v, want foreign_only_audio", test.name, got)
		}
	}
}

func checkLanguageReasons(candidate NormalizedCandidate, policy Policy) []string {
	evaluation := PolicyEvaluation{Rejections: []string{}}
	checkLanguage(&evaluation, candidateIsMultiLanguage(candidate, candidate.Parsed), []*parser.ParsedRelease{candidate.Parsed}, policy)
	return evaluation.Rejections
}

func TestEvaluatePolicyAlwaysAppliedRejections(t *testing.T) {
	for _, test := range []struct {
		reason string
		update func(*parser.ParsedRelease)
	}{
		{"pre_retail_source", func(parsed *parser.ParsedRelease) { parsed.PreRetail = true }},
		{"not_main_feature", func(parsed *parser.ParsedRelease) { parsed.IsSample = true }},
		{"not_main_feature", func(parsed *parser.ParsedRelease) { parsed.IsTrailer = true }},
		{"raw_disc", func(parsed *parser.ParsedRelease) { parsed.IsRawDisc = true }},
		{"stereoscopic_3d", func(parsed *parser.ParsedRelease) { parsed.Is3D = true }},
		{"hardcoded_subtitles", func(parsed *parser.ParsedRelease) { parsed.HardcodedSubs = true }},
		{"upscaled", func(parsed *parser.ParsedRelease) { parsed.IsUpscaled = true }},
	} {
		parsed := parser.ParsedRelease{Source: "BluRay", Resolution: "1080p", Codec: "x264"}
		test.update(&parsed)
		got := EvaluatePolicy(NormalizedCandidate{Parsed: &parsed}, DefaultPolicy())
		if got.Accepted || !slices.Equal(got.Rejections, []string{test.reason}) {
			t.Errorf("%s: evaluation %+v, want only that rejection", test.reason, got)
		}
	}
	seeds := 0
	deadCandidate := NormalizedCandidate{Parsed: &parser.ParsedRelease{}, Provenance: []Torrent{{ReportedSeeds: &seeds}}}
	if dead := EvaluatePolicy(deadCandidate, DefaultPolicy()); dead.Accepted || !slices.Equal(dead.Rejections, []string{"below_minimum_seeders"}) {
		t.Errorf("zero reported seeders = %+v, want below_minimum_seeders by default", dead)
	}
	allowDead := DefaultPolicy()
	allowDead.MinSeeders = new(int)
	if dead := EvaluatePolicy(deadCandidate, allowDead); !dead.Accepted || component(dead, "swarm_viability").Score != -3*swarmTier {
		t.Errorf("zero reported seeders with minimum 0 = %+v, want accepted, ranked last", dead)
	}
}

func TestEvaluatePolicyCodecGuards(t *testing.T) {
	allowX264 := Policy{AllowedCodecs: []string{"x264"}}
	blockX265 := Policy{BlockedCodecs: []string{"x265"}}
	for _, test := range []struct {
		name   string
		parsed parser.ParsedRelease
		policy Policy
		want   []string
	}{
		{"allowed codec", parser.ParsedRelease{Codec: "x264"}, allowX264, []string{}},
		{"codec alias in profile", parser.ParsedRelease{Codec: "x264"}, Policy{AllowedCodecs: []string{"H.264"}}, []string{}},
		{"disallowed codec", parser.ParsedRelease{Codec: "AV1"}, allowX264, []string{"codec_not_allowed:AV1"}},
		{"blocked codec", parser.ParsedRelease{Codec: "x265"}, blockX265, []string{"codec_blocked:x265"}},
		{"unknown codec plain", parser.ParsedRelease{Resolution: "1080p"}, allowX264, []string{}},
		{"unknown codec 2160p", parser.ParsedRelease{Resolution: "2160p"}, allowX264, []string{"codec_presumed_incompatible"}},
		{"unknown codec hdr", parser.ParsedRelease{IsHDR: true}, blockX265, []string{"codec_presumed_incompatible"}},
		{"unknown codec dolby vision", parser.ParsedRelease{IsDV: true}, allowX264, []string{"codec_presumed_incompatible"}},
		{"unknown codec 10-bit", parser.ParsedRelease{Is10Bit: true}, allowX264, []string{"codec_presumed_incompatible"}},
		{"unknown 2160p codec with x265 allowed", parser.ParsedRelease{Resolution: "2160p"}, Policy{AllowedCodecs: []string{"x265"}}, []string{}},
		{"no codec guards", parser.ParsedRelease{Codec: "x265", Resolution: "2160p"}, Policy{}, []string{}},
		{"ten bit blocked", parser.ParsedRelease{Codec: "x264", Is10Bit: true}, Policy{Block10Bit: true}, []string{"ten_bit_blocked"}},
	} {
		parsed := test.parsed
		if got := EvaluatePolicy(NormalizedCandidate{Parsed: &parsed}, test.policy); !slices.Equal(got.Rejections, test.want) {
			t.Errorf("%s: rejections %v, want %v", test.name, got.Rejections, test.want)
		}
	}
}

func TestEvaluatePolicyRankingComponents(t *testing.T) {
	verified := true
	for _, test := range []struct {
		name  string
		build func(*NormalizedCandidate, *Policy)
		comp  string
		score float64
	}{
		{"weak swarm viability", func(c *NormalizedCandidate, _ *Policy) { seeds := 4; c.Provenance[0].ReportedSeeds = &seeds }, "swarm_viability", -1000000},
		{"large swarm capped", func(c *NormalizedCandidate, _ *Policy) { seeds := 500000; c.Provenance[0].ReportedSeeds = &seeds }, "swarm", 40},
		{"user score clamped", func(c *NormalizedCandidate, p *Policy) {
			c.Parsed.Group = "GRP"
			p.SourceScores, p.GroupScores = map[string]float64{"tracker": 80}, map[string]float64{"grp": 70}
		}, "user_score", 1000},
		{"third preferred codec", func(c *NormalizedCandidate, p *Policy) { p.PreferredCodecs = []string{"av1", "x265", "VP9", "x264"} }, "codec", 3000},
		{"non-preferred codec", func(c *NormalizedCandidate, p *Policy) { p.PreferredCodecs = []string{"x265"} }, "codec", 0},
		{"verified source", func(c *NormalizedCandidate, _ *Policy) { c.Provenance[0].Verified = &verified }, "verified_source", 50},
		{"unlisted allowed quality", func(c *NormalizedCandidate, p *Policy) { p.PreferredQualityIDs = []int{11} }, "quality", 0},
	} {
		candidate := NormalizedCandidate{QualityID: 10, Parsed: &parser.ParsedRelease{Codec: "x264"}, Provenance: []Torrent{{Source: "tracker"}}}
		policy := DefaultPolicy()
		test.build(&candidate, &policy)
		if got := component(EvaluatePolicy(candidate, policy), test.comp); got.Score != test.score || got.Detail == "" {
			t.Errorf("%s: %s = %+v, want %v", test.name, test.comp, got, test.score)
		}
	}
}

func TestEvaluatePolicyConflictingProvenanceTakesTheWorstReading(t *testing.T) {
	hash := "magnet:?xt=urn:btih:" + testInfoHash
	candidate := NormalizeCandidates([]Torrent{
		{Name: "[zolerejiju] Drifting Away 2001 (BD Remux 1080p FLAC H.264)", Source: "first", Magnet: hash, SizeBytes: 30 << 30},
		{Name: "Drifting.Away.2001.1080p.BluRay.x264.HDR-GRP", Source: "second", Magnet: hash, SizeBytes: 30 << 30},
	})[0]
	allowMulti := true
	policy := Policy{AllowMultiLanguage: &allowMulti, EnforceQualityIDs: true, AllowedQualityIDs: []int{10, 11}, PreferredQualityIDs: []int{11, 10},
		Target: &Target{Kind: TargetMovie, Titles: []string{"Drifting Away"}, Year: 2001, RuntimeMinutes: 125, OriginalLanguage: "Japanese"}}
	got := EvaluatePolicy(candidate, policy)
	if !got.Accepted || component(got, "quality").Detail != "quality 10 is preference 2 of 2" {
		t.Fatalf("conflicting provenance = %+v, want accepted at quality 10", got)
	}
	if !slices.Contains(candidate.Warnings, "conflicting_source") {
		t.Fatalf("warnings = %v, want the conflict kept visible", candidate.Warnings)
	}
	for _, test := range []struct {
		update func(*Policy)
		want   []string
	}{
		{func(p *Policy) { p.AllowedSources = []string{"BluRay"} }, []string{"source_not_allowed:Remux"}},
		{func(p *Policy) { p.BlockedSources = []string{"Remux"} }, []string{"source_blocked:Remux"}},
		{func(p *Policy) { p.RequireHDR = true }, []string{"hdr_required"}},
		{func(p *Policy) { p.BlockHDR = true }, []string{"hdr_blocked"}},
		{func(p *Policy) { p.AllowedCodecs = []string{"x264"} }, []string{}},
	} {
		policyCopy := policy
		test.update(&policyCopy)
		if got := EvaluatePolicy(candidate, policyCopy); !slices.Equal(got.Rejections, test.want) {
			t.Errorf("policy %+v rejections = %v, want %v", policyCopy, got.Rejections, test.want)
		}
	}

	sizes := NormalizeCandidates([]Torrent{
		{Name: "Drifting.Away.2001.1080p.BluRay.x264-GRP", Magnet: hash, SizeBytes: 1 << 30},
		{Name: "Drifting.Away.2001.1080p.BluRay.x264-GRP", Magnet: hash, SizeBytes: 9 << 30},
	})[0]
	sized := EvaluatePolicy(sizes, Policy{AllowMultiLanguage: &allowMulti, MinSizeBytes: 2 << 30, MaxSizeBytes: 8 << 30, Target: policy.Target})
	if !slices.Equal(sized.Rejections, []string{"size_below_minimum", "size_above_maximum"}) || component(sized, "size").Score != 150 {
		t.Fatalf("conflicting sizes = %+v, want worst-size bounds and no size table", sized)
	}
}

func TestEvaluatePolicyRejectsNamedForeignDubs(t *testing.T) {
	allowMulti := true
	policy := Policy{AllowMultiLanguage: &allowMulti, BlockForeignOnly: true}
	for _, test := range []struct {
		name   string
		target *Target
	}{
		{"Ardent.Part.Two.2024.PLDUB.MD.1080p.WEB-DL.H264-DSiTE.mkv", &Target{Kind: TargetMovie, Titles: []string{"Ardent: Part Two"}, Year: 2024, OriginalLanguage: "English"}},
		{"Steel Walker 2049 2017 (1080p) DUBLADO WWW.BLUDV.COM", &Target{Kind: TargetMovie, Titles: []string{"Steel Walker 2049"}, Year: 2017, OriginalLanguage: "English"}},
	} {
		policy.Target = test.target
		candidate := NormalizeCandidates([]Torrent{{Name: test.name}})[0]
		if got := EvaluatePolicy(candidate, policy); !slices.Equal(got.Rejections, []string{"foreign_only_audio"}) {
			t.Errorf("%s rejections = %v, want foreign_only_audio", test.name, got.Rejections)
		}
	}
}

func TestEvaluatePolicyRanksForeignOriginalDubBelowOriginalAudio(t *testing.T) {
	allowMulti := true
	policy := Policy{AllowMultiLanguage: &allowMulti, BlockForeignOnly: true,
		Target: &Target{Kind: TargetEpisode, Titles: []string{"Marenka: Beyond Journey's End"}, Season: 1, Episode: 5, OriginalLanguage: "Japanese"}}
	seeds := 50
	evaluate := func(name string) PolicyEvaluation {
		return EvaluatePolicy(NormalizeCandidates([]Torrent{{Name: name, ReportedSeeds: &seeds}})[0], policy)
	}
	dubbed := evaluate("Marenka.Beyond.Journeys.End.S01E05.DUBBED.1080p.WEB.H264-SKYANiME")
	original := evaluate("Marenka.Beyond.Journeys.End.S01E05.1080p.WEB.H264-SKYANiME")
	if !dubbed.Accepted || component(dubbed, "audio").Score != -2500 || component(dubbed, "audio").Detail != "English dub of a Japanese original" {
		t.Fatalf("dubbed evaluation = %+v, want accepted with the audio penalty", dubbed)
	}
	if !original.Accepted || component(original, "audio").Score != 0 || dubbed.Total >= original.Total {
		t.Fatalf("original %v must rank above dubbed %v", original.Total, dubbed.Total)
	}
}

func TestEvaluatePolicyRejectsUndersizedSeasonPack(t *testing.T) {
	allowMulti := true
	policy := Policy{AllowMultiLanguage: &allowMulti,
		Target: &Target{Kind: TargetEpisode, Titles: []string{"Attrition"}, Season: 2, Episode: 3, RuntimeMinutes: 50, SeasonEpisodeCount: 10, SeasonWantedCount: 10}}
	candidate := NormalizeCandidates([]Torrent{{Name: "Attrition.S02.1080p.ATVP.WEB-DL.DDP5.1.H.264-GRP", SizeBytes: 4 << 30}})[0]
	if got := EvaluatePolicy(candidate, policy); !slices.Equal(got.Rejections, []string{"size_below_minimum"}) {
		t.Fatalf("4 GB season pack rejections = %v, want size_below_minimum", got.Rejections)
	}
}

func TestEvaluatePolicyMultiAudioMustNameAWantedLanguage(t *testing.T) {
	allowMulti := true
	english := &Target{Kind: TargetMovie, Titles: []string{"Movie"}, Year: 2017, OriginalLanguage: "English"}
	japanese := &Target{Kind: TargetMovie, Titles: []string{"Movie"}, Year: 2001, OriginalLanguage: "Japanese"}
	for _, test := range []struct {
		name   string
		target *Target
		want   []string
	}{
		{"Movie (2017) 1080p BluRay x264 Dual Audio Hindi English AC3 - GRP", english, []string{}},
		{"Movie.2017.Multi.1080p.BluRay.x264-GRP", english, []string{}},
		{"Movie (2017) 1080p BluRay x264 Dual Audio Hindi Tamil - GRP", english, []string{"foreign_only_audio"}},
		{"Movie.2017.MULTi.FRENCH.GERMAN.1080p.BluRay.x264-GRP", english, []string{"foreign_only_audio"}},
		{"Movie.2017.German.DL.1080p.BluRay.x264-GRP", english, []string{}},
		{"Movie (2001) 1080p BluRay x264 Multi Audio Hindi Japanese - GRP", japanese, []string{}},
	} {
		policy := Policy{AllowMultiLanguage: &allowMulti, BlockForeignOnly: true, Target: test.target}
		got := EvaluatePolicy(NormalizeCandidates([]Torrent{{Name: test.name}})[0], policy)
		if !slices.Equal(got.Rejections, test.want) {
			t.Errorf("%s rejections = %v, want %v", test.name, got.Rejections, test.want)
		}
		if got.Accepted && component(got, "audio").Score != 0 {
			t.Errorf("%s audio = %+v, want no preference", test.name, component(got, "audio"))
		}
	}
}

func TestEvaluatePolicyConflictingResolutionReadingsMustAllBeAllowed(t *testing.T) {
	hash := "magnet:?xt=urn:btih:" + testInfoHash
	candidate := NormalizeCandidates([]Torrent{
		{Name: "Movie.2021.1080p.BluRay.x264-GRP", Magnet: hash},
		{Name: "Movie.2021.2160p.BluRay.x264-GRP", Magnet: hash},
	})[0]
	policy := Policy{EnforceQualityIDs: true, AllowedQualityIDs: []int{9}}
	got := EvaluatePolicy(candidate, policy)
	if !slices.Contains(got.Rejections, "quality_not_allowed:10") {
		t.Fatalf("rejections = %v, want quality_not_allowed:10", got.Rejections)
	}
}

func TestEvaluatePolicySmallMovieEncodeAccepted(t *testing.T) {
	policy := Policy{Target: &Target{Kind: TargetMovie, Titles: []string{"Movie"}, Year: 2019, RuntimeMinutes: 120}}
	candidate := NormalizeCandidates([]Torrent{{Name: "Movie.2019.1080p.BluRay.x264-ZZA", SizeBytes: 1_600 << 20}})[0]
	if got := EvaluatePolicy(candidate, policy); !got.Accepted {
		t.Fatalf("1.6 GB 1080p movie = %+v, want accepted", got)
	}
}

func TestEvaluatePolicyBatchesNeedAHealthySwarm(t *testing.T) {
	allowMulti, noMin := true, 0
	policy := Policy{AllowMultiLanguage: &allowMulti, MinSeeders: &noMin, Target: &Target{Kind: TargetEpisode, Titles: []string{"Dash Club"}, Season: 1, Episode: 5,
		AbsoluteEpisode: 5, SeasonEpisodeCount: 833, SeasonWantedCount: 833}}
	evaluate := func(name string, seeds int, gb int64) PolicyEvaluation {
		return EvaluatePolicy(NormalizeCandidates([]Torrent{{Name: name, ReportedSeeds: &seeds, SizeBytes: gb << 30}})[0], policy)
	}
	for _, test := range []struct {
		name  string
		seeds int
		gb    int64
		want  float64
	}{
		{"Dash Club - 005 720p", 2, 1, -1000000},
		{"Dash Club Episode 1-129 720p", 2, 200, -2000000},
		{"Dash Club Episode 1-129 720p", 40, 200, 30},
		{"Dash Club Episode 1-129 720p", 0, 200, -3000000},
		{"Dash.Club.S01E04-E06.720p.WEB-DL", 3, 3, -2000000},
		{"Dash.Club.S01.720p.WEB-DL", 4, 900, -2000000},
	} {
		got := evaluate(test.name, test.seeds, test.gb)
		if !got.Accepted || component(got, "swarm_viability").Score != test.want {
			t.Errorf("%s with %d seeders: accepted=%v %v swarm_viability=%+v, want %v", test.name, test.seeds, got.Accepted, got.Rejections, component(got, "swarm_viability"), test.want)
		}
	}
	if single, batch := evaluate("Dash Club - 005 720p", 2, 1), evaluate("Dash Club Episode 1-129 720p", 2, 200); single.Total <= batch.Total {
		t.Fatalf("single %v must outrank a batch with as few seeders %v", single.Total, batch.Total)
	}
	if weak, dead := evaluate("Dash Club Episode 1-129 720p", 2, 200), evaluate("Dash Club Episode 1-129 1080p", 0, 200); weak.Total <= dead.Total {
		t.Fatalf("a seeded batch %v must outrank an unseeded better-quality one %v", weak.Total, dead.Total)
	}
}

func TestRoundedSizesFromTwoIndexersKeepSizeChecks(t *testing.T) {
	allowMulti := true
	policy := Policy{AllowMultiLanguage: &allowMulti, PreferredSizeBytes: 6 << 30}
	seeds := 40
	name := "Movie 1999 1080p BluRay x264-GRP"
	listed := func(sizes ...int64) PolicyEvaluation {
		var torrents []Torrent
		for i, size := range sizes {
			torrents = append(torrents, Torrent{Name: name, Source: "indexer-" + strconv.Itoa(i), SizeBytes: size, ReportedSeeds: &seeds, Magnet: "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"})
		}
		return EvaluatePolicy(NormalizeCandidates(torrents)[0], policy)
	}
	one := listed(40 << 30)
	two := listed(40<<30, 40<<30+12<<10)
	if got, want := component(two, "size").Score, component(one, "size").Score; got != want {
		t.Fatalf("size score on two indexers = %v, on one = %v; rounding must not switch size checks off", got, want)
	}
}

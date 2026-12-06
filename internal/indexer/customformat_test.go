package indexer

import (
	"slices"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

func mustCompile(t *testing.T, name string, specs ...FormatSpecification) *CompiledFormat {
	t.Helper()
	compiled, err := CompileFormat(CustomFormat{Name: name, Specifications: specs})
	if err != nil {
		t.Fatal(err)
	}
	return compiled
}

func formatInput(title string) FormatInput {
	return FormatInput{Title: title, Parsed: parser.Parse(title), SizeBytes: 5 << 30}
}

func TestCompileFormatValidates(t *testing.T) {
	for name, format := range map[string]CustomFormat{
		"no name":      {Specifications: []FormatSpecification{{Implementation: SpecReleaseTitle, Value: "x"}}},
		"bad regex":    {Name: "f", Specifications: []FormatSpecification{{Name: "broken", Implementation: SpecReleaseTitle, Value: "("}}},
		"unknown impl": {Name: "f", Specifications: []FormatSpecification{{Implementation: "Nope"}}},
		"bad enum":     {Name: "f", Specifications: []FormatSpecification{{Implementation: SpecSource, Value: "vhs"}}},
		"bad size":     {Name: "f", Specifications: []FormatSpecification{{Implementation: SpecSize, MinGB: 5, MaxGB: 2}}},
		"negative":     {Name: "f", Specifications: []FormatSpecification{{Implementation: SpecSize, MinGB: -1}}},
	} {
		if _, err := CompileFormat(format); err == nil {
			t.Errorf("%s: compiled", name)
		}
	}
	_, err := CompileFormat(CustomFormat{Name: "f", Specifications: []FormatSpecification{{Name: "broken", Implementation: SpecReleaseTitle, Value: "("}}})
	if err == nil || !strings.Contains(err.Error(), "broken") {
		t.Errorf("error does not name the specification: %v", err)
	}
}

func TestFormatEngineSemantics(t *testing.T) {
	title := func(value string, negate, required bool) FormatSpecification {
		return FormatSpecification{Implementation: SpecReleaseTitle, Value: value, Negate: negate, Required: required}
	}
	input := formatInput("Movie.2020.1080p.BluRay.x265-GRP")
	for _, test := range []struct {
		name  string
		specs []FormatSpecification
		want  bool
	}{
		{"no specifications never match", nil, false},
		{"one of several in a group", []FormatSpecification{title("x264", false, false), title("x265", false, false)}, true},
		{"required failing blocks the group", []FormatSpecification{title("x264", false, true), title("x265", false, false)}, false},
		{"required all pass", []FormatSpecification{title("1080p", false, true), title("x265", false, true)}, true},
		{"negate inverts", []FormatSpecification{title("x264", true, false)}, true},
		{"negate required", []FormatSpecification{title("x265", true, true)}, false},
		{"every implementation group must match", []FormatSpecification{title("x265", false, false), {Implementation: SpecResolution, Value: "2160"}}, false},
		{"groups combine", []FormatSpecification{title("x265", false, false), {Implementation: SpecResolution, Value: "1080"}, {Implementation: SpecSource, Value: "bluray"}}, true},
		{"case insensitive and lookaround", []FormatSpecification{title(`(?<=\.)X265(?=-)`, false, false)}, true},
	} {
		if got := mustCompile(t, "f", test.specs...).Matches(input); got != test.want {
			t.Errorf("%s: matches = %v, want %v", test.name, got, test.want)
		}
	}
}

func TestFormatSpecifications(t *testing.T) {
	match := func(input FormatInput, specs ...FormatSpecification) bool {
		return mustCompile(t, "f", specs...).Matches(input)
	}
	remux := formatInput("Movie.2020.2160p.UHD.BluRay.REMUX-GRP")
	if !match(remux, FormatSpecification{Implementation: SpecQualityModifier, Value: "remux"}, FormatSpecification{Implementation: SpecSource, Value: "bluray"}) {
		t.Error("remux not recognised as bluray remux")
	}
	if !match(formatInput("Movie.2020.1080p.HDRip.x264-GRP"), FormatSpecification{Implementation: SpecSource, Value: "webdl"}) {
		t.Error("HDRip is not web-dl")
	}
	if !match(formatInput("Movie.2020.1080p.WEB-DL.DDP5.1.x264-GRP"), FormatSpecification{Implementation: SpecReleaseGroup, Value: "^GRP$"}) {
		t.Error("release group")
	}
	flagged := formatInput("Movie.2020.1080p.WEB-DL-GRP")
	flagged.IndexerFlags = []string{"freeleech"}
	if !match(flagged, FormatSpecification{Implementation: SpecIndexerFlag, Value: "freeleech"}) || match(formatInput("Movie.2020.1080p.WEB-DL-GRP"), FormatSpecification{Implementation: SpecIndexerFlag, Value: "freeleech"}) {
		t.Error("indexer flag")
	}
	sized := formatInput("Movie.2020.1080p.WEB-DL-GRP")
	if !match(sized, FormatSpecification{Implementation: SpecSize, MinGB: 4, MaxGB: 6}) || match(sized, FormatSpecification{Implementation: SpecSize, MinGB: 6}) {
		t.Error("size bounds")
	}
	sized.SizeBytes = 0
	if match(sized, FormatSpecification{Implementation: SpecSize, MaxGB: 6}) {
		t.Error("unknown size matched")
	}
	german := formatInput("Movie.2020.German.1080p.WEB-DL-GRP")
	german.OriginalLanguage = "English"
	if !match(german, FormatSpecification{Implementation: SpecLanguage, Value: "German"}) || match(german, FormatSpecification{Implementation: SpecLanguage, Value: "Original"}) ||
		!match(german, FormatSpecification{Implementation: SpecLanguage, Value: "English", ExceptLanguage: true}) {
		t.Error("language")
	}
	if !match(formatInput("Show.S01.1080p.WEB-DL-GRP"), FormatSpecification{Implementation: SpecReleaseType, Value: "season_pack"}) ||
		!match(formatInput("Show.S01E01.1080p.WEB-DL-GRP"), FormatSpecification{Implementation: SpecReleaseType, Value: "single_episode"}) {
		t.Error("release type")
	}
}

func TestFormatRegexTimeoutIsNotAMatch(t *testing.T) {
	input := formatInput(strings.Repeat("a", 40) + "b")
	slow := FormatSpecification{Implementation: SpecReleaseTitle, Value: `^(a+)+$`, Negate: true}
	if mustCompile(t, "f", slow).Matches(input) {
		t.Error("negated timeout matched")
	}
	slow.Required = true
	if mustCompile(t, "f", slow, FormatSpecification{Implementation: SpecReleaseTitle, Value: "a"}).Matches(input) {
		t.Error("required timeout passed")
	}
}

func TestFormatSourceKeepsScreenersOutOfDVD(t *testing.T) {
	dvd := FormatSpecification{Implementation: SpecSource, Value: "dvd"}
	for _, title := range []string{"Movie.2020.SCR.x264-GRP", "Movie.2020.R5.x264-GRP"} {
		if mustCompile(t, "f", dvd).Matches(formatInput(title)) {
			t.Errorf("%s matched dvd", title)
		}
	}
}

func TestMatchFormatsSumsScores(t *testing.T) {
	a := mustCompile(t, "A", FormatSpecification{Implementation: SpecReleaseTitle, Value: "x265"})
	b := mustCompile(t, "B", FormatSpecification{Implementation: SpecReleaseTitle, Value: "1080p"})
	c := mustCompile(t, "C", FormatSpecification{Implementation: SpecReleaseTitle, Value: "av1"})
	names, score := MatchFormats([]ScoredFormat{{a, 10}, {b, -3}, {c, 99}}, formatInput("Movie.1080p.x265-GRP"))
	if !slices.Equal(names, []string{"A", "B"}) || score != 7 {
		t.Fatalf("names=%v score=%d", names, score)
	}
}

func formatPolicy(t *testing.T, minScore int, formats ...ScoredFormat) Policy {
	allow := true
	return Policy{AllowMultiLanguage: &allow, Formats: formats, MinFormatScore: minScore}
}

func evaluateTitle(title string, seeds int, policy Policy) PolicyEvaluation {
	return EvaluatePolicy(NormalizeCandidates([]Torrent{{Name: title, ReportedSeeds: &seeds, SizeBytes: 3 << 30}})[0], policy)
}

func TestEvaluatePolicyCustomFormats(t *testing.T) {
	x265 := ScoredFormat{mustCompile(t, "x265", FormatSpecification{Implementation: SpecReleaseTitle, Value: "x265"}), 50}
	lq := ScoredFormat{mustCompile(t, "LQ", FormatSpecification{Implementation: SpecReleaseGroup, Value: "^BAD$"}), -10000}
	policy := formatPolicy(t, 0, x265, lq)

	got := evaluateTitle("Movie.2020.1080p.WEB-DL.x265-GRP", 20, policy)
	if c := component(got, "custom_formats"); c.Score != 50 || c.Detail != "x265" || got.FormatScore != 50 || !slices.Equal(got.Formats, []string{"x265"}) || !got.Accepted {
		t.Fatalf("matched: %+v %+v", c, got)
	}
	if c := component(evaluateTitle("Movie.2020.1080p.WEB-DL.x264-GRP", 20, policy), "custom_formats"); c.Score != 0 || c.Detail != "no custom formats matched" {
		t.Fatalf("unmatched: %+v", c)
	}
	rejected := evaluateTitle("Movie.2020.1080p.WEB-DL.x264-BAD", 20, policy)
	if rejected.Accepted || !slices.Contains(rejected.Rejections, "format_score_below_minimum") {
		t.Fatalf("LQ accepted: %+v", rejected)
	}
	if c := component(evaluateTitle("Movie.2020.1080p.WEB-DL-GRP", 20, Policy{}), "custom_formats"); c.Detail != "no custom formats configured" {
		t.Fatalf("unconfigured: %+v", c)
	}
	// Without configured formats the minimum cannot reject anything.
	if got := evaluateTitle("Movie.2020.1080p.WEB-DL-GRP", 20, Policy{MinFormatScore: 100}); slices.Contains(got.Rejections, "format_score_below_minimum") {
		t.Fatalf("min score applied without formats: %+v", got)
	}
	if component(evaluateTitle("Movie.2020.1080p.WEB-DL-GRP", 20, Policy{}), "revision").Name != "" {
		t.Fatal("revision component still present")
	}
}

func TestEvaluatePolicyMinimumSeedersAndSwarmTiers(t *testing.T) {
	const title = "Movie.2020.1080p.WEB-DL-GRP"
	zero := 0
	if got := evaluateTitle(title, 0, Policy{}); got.Accepted || !slices.Contains(got.Rejections, "below_minimum_seeders") {
		t.Fatalf("zero seeders accepted by default: %+v", got)
	}
	if got := evaluateTitle(title, 0, Policy{MinSeeders: &zero}); !got.Accepted || component(got, "swarm_viability").Score != -3*swarmTier {
		t.Fatalf("min seeders 0: %+v", got)
	}
	three := 3
	if got := evaluateTitle(title, 2, Policy{MinSeeders: &three}); got.Accepted {
		t.Fatalf("2 seeders passed a minimum of 3: %+v", got)
	}
	if ValidatePolicy(Policy{MinSeeders: func() *int { n := -1; return &n }()}) == nil {
		t.Fatal("negative minimum seeders valid")
	}
	for seeds, want := range map[int]float64{1: -swarmTier, 4: -swarmTier, 5: healthySwarmScore, 50: healthySwarmScore} {
		if got := component(evaluateTitle(title, seeds, Policy{}), "swarm_viability").Score; got != want {
			t.Errorf("%d seeders viability = %v, want %v", seeds, got, want)
		}
	}
	unknown := EvaluatePolicy(NormalizeCandidates([]Torrent{{Name: title, SizeBytes: 3 << 30}})[0], Policy{})
	if !unknown.Accepted || !unknown.HealthySwarm() || component(unknown, "swarm_viability").Score != unknownSwarmScore || component(unknown, "swarm").Score != 0 {
		t.Fatalf("unknown seeders: %+v", unknown)
	}
	if !evaluateTitle(title, 5, Policy{}).HealthySwarm() {
		t.Fatal("5 seeders not healthy")
	}
}

func TestEvaluatePolicyHDRipIsWebDL(t *testing.T) {
	got := evaluateTitle("Movie.2020.1080p.HDRip.x264-GRP", 20, Policy{})
	if got.QualityID != 9 {
		t.Fatalf("HDRip quality id = %d, want WEB-DL 1080p (9)", got.QualityID)
	}
}

func TestExpectedSizeUsesQualityDefinitionOverride(t *testing.T) {
	parsed := &parser.ParsedRelease{}
	movie := &Target{Kind: TargetMovie, RuntimeMinutes: 100}
	def, _, ok := expectedSize(9, parsed, Policy{Target: movie})
	if !ok || def.max != int64(DefaultQualitySizes()[9].Max*100*1024*1024) {
		t.Fatalf("default bounds = %+v", def)
	}
	over, _, _ := expectedSize(9, parsed, Policy{Target: movie, QualitySizes: map[int]QualitySize{9: {Min: 1, Preferred: 2, Max: 3}}})
	if over.min != 100<<20 || over.preferred != 200<<20 || over.max != 300<<20 {
		t.Fatalf("override bounds = %+v", over)
	}
	open, _, _ := expectedSize(9, parsed, Policy{Target: movie, QualitySizes: map[int]QualitySize{9: {Min: 1, Preferred: 2}}})
	if open.max < 1<<60 {
		t.Fatalf("Max 0 should be unlimited: %+v", open)
	}
}

func TestSwarmTiersGateButFormatScoreOutranksSeedersAmongHealthy(t *testing.T) {
	proper := Policy{Formats: []ScoredFormat{{mustCompile(t, "Proper", FormatSpecification{Implementation: SpecReleaseTitle, Value: `\bproper\b`}), 100}}}
	few := evaluateTitle("Movie.2020.PROPER.1080p.WEB-DL-GRP", 5, proper)
	many := evaluateTitle("Movie.2020.1080p.WEB-DL-GRP", 5000, proper)
	if few.Total <= many.Total {
		t.Fatalf("proper with 5 seeders %v must outrank a plain release with 5000 %v", few.Total, many.Total)
	}
	weak := evaluateTitle("Movie.2020.PROPER.2160p.WEB-DL-GRP", 4, proper)
	if weak.Total >= many.Total {
		t.Fatalf("a poorly seeded release %v must lose to any healthy one %v", weak.Total, many.Total)
	}
}

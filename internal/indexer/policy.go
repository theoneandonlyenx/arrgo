package indexer

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

// Policy is an immutable candidate-evaluation contract stored with a quality
// profile. Empty constraints are permissive.
type Policy struct {
	Version             int                `json:"-"`
	EvaluatedAt         time.Time          `json:"-"`
	EnforceQualityIDs   bool               `json:"-"`
	AllowedQualityIDs   []int              `json:"allowedQualityIds,omitempty"`
	AllowedResolutions  []string           `json:"allowedResolutions,omitempty"`
	BlockedResolutions  []string           `json:"blockedResolutions,omitempty"`
	AllowedSources      []string           `json:"allowedSources,omitempty"`
	BlockedSources      []string           `json:"blockedSources,omitempty"`
	AllowedCodecs       []string           `json:"allowedCodecs,omitempty"`
	BlockedCodecs       []string           `json:"blockedCodecs,omitempty"`
	RequiredLanguages   []string           `json:"requiredLanguages,omitempty"`
	AllowMultiLanguage  *bool              `json:"allowMultiLanguage,omitempty"`
	BlockForeignOnly    bool               `json:"blockForeignOnly,omitempty"`
	RequireHDR          bool               `json:"requireHdr,omitempty"`
	BlockHDR            bool               `json:"blockHdr,omitempty"`
	RequireDV           bool               `json:"requireDv,omitempty"`
	BlockDV             bool               `json:"blockDv,omitempty"`
	Block10Bit          bool               `json:"block10Bit,omitempty"`
	AllowedEditions     []string           `json:"allowedEditions,omitempty"`
	BlockedEditions     []string           `json:"blockedEditions,omitempty"`
	MinSizeBytes        int64              `json:"minSizeBytes,omitempty"`
	MaxSizeBytes        int64              `json:"maxSizeBytes,omitempty"`
	PreferredSizeBytes  int64              `json:"preferredSizeBytes,omitempty"`
	PreferredCodecs     []string           `json:"preferredCodecs,omitempty"`
	PreferredQualityIDs []int              `json:"preferredQualityIds,omitempty"`
	SourceScores        map[string]float64 `json:"sourceScores,omitempty"`
	GroupScores         map[string]float64 `json:"groupScores,omitempty"`
	// MinSeeders rejects releases whose indexers report fewer seeders; nil means 1. Unknown counts pass.
	MinSeeders *int `json:"minSeeders,omitempty"`
	// Formats, MinFormatScore and QualitySizes are projected from the quality profile, its custom
	// formats and the quality definitions at evaluation time; they are not stored in the policy JSON.
	Formats        []ScoredFormat      `json:"-"`
	MinFormatScore int                 `json:"-"`
	QualitySizes   map[int]QualitySize `json:"-"`
	Target         *Target             `json:"-"`
}

// QualitySize is a quality definition's size limits in megabytes per minute of runtime. Max 0 means
// no upper limit.
type QualitySize struct {
	Min       float64 `json:"minSize"`
	Preferred float64 `json:"preferredSize"`
	Max       float64 `json:"maxSize"`
}

// DefaultPolicy allows multi-language releases explicitly, so a language
// requirement added later does not silently reject them.
func DefaultPolicy() Policy {
	allowMultiLanguage := true
	return Policy{AllowMultiLanguage: &allowMultiLanguage}
}

func (p Policy) Value() (driver.Value, error) { return json.Marshal(p) }

func (p *Policy) Scan(value any) error {
	var data []byte
	switch value := value.(type) {
	case []byte:
		data = value
	case string:
		data = []byte(value)
	case nil:
		*p = DefaultPolicy()
		return nil
	default:
		return fmt.Errorf("unsupported type for Policy: %T", value)
	}
	if len(data) == 0 {
		*p = DefaultPolicy()
		return nil
	}
	if err := json.Unmarshal(data, p); err != nil {
		return fmt.Errorf("decode policy: %w", err)
	}
	if p.AllowMultiLanguage == nil {
		p.AllowMultiLanguage = DefaultPolicy().AllowMultiLanguage
	}
	if err := NormalizePolicy(p); err != nil {
		return fmt.Errorf("normalize policy: %w", err)
	}
	return nil
}

// ValidatePolicy rejects contradictory or unsafe policy records before they are
// persisted. Values are intentionally constrained to bounded score points.
func ValidatePolicy(policy Policy) error {
	if policy.MinSizeBytes < 0 || policy.MaxSizeBytes < 0 || policy.PreferredSizeBytes < 0 {
		return fmt.Errorf("size limits cannot be negative")
	}
	if policy.MaxSizeBytes > 0 && policy.MinSizeBytes > policy.MaxSizeBytes {
		return fmt.Errorf("minimum size exceeds maximum size")
	}
	if policy.MinSeeders != nil && *policy.MinSeeders < 0 {
		return fmt.Errorf("minimum seeders cannot be negative")
	}
	if policy.RequireHDR && policy.BlockHDR || policy.RequireDV && policy.BlockDV {
		return fmt.Errorf("HDR or Dolby Vision requirement conflicts with block")
	}
	for _, pair := range []struct {
		allowed []string
		blocked []string
		name    string
	}{
		{policy.AllowedResolutions, policy.BlockedResolutions, "resolution"},
		{policy.AllowedSources, policy.BlockedSources, "source"},
		{policy.AllowedCodecs, policy.BlockedCodecs, "codec"},
		{policy.AllowedEditions, policy.BlockedEditions, "edition"},
	} {
		if overlappingStrings(pair.allowed, pair.blocked) {
			return fmt.Errorf("%s cannot be both allowed and blocked", pair.name)
		}
	}
	for _, scores := range []map[string]float64{policy.SourceScores, policy.GroupScores} {
		if _, err := normalizedScoreMap(scores); err != nil {
			return err
		}
	}
	return nil
}

// NormalizePolicy makes user-score lookup deterministic before a policy is
// stored. Case variants would otherwise make map iteration choose a score.
func NormalizePolicy(policy *Policy) error {
	if err := ValidatePolicy(*policy); err != nil {
		return err
	}
	var err error
	if policy.SourceScores, err = normalizedScoreMap(policy.SourceScores); err != nil {
		return err
	}
	if policy.GroupScores, err = normalizedScoreMap(policy.GroupScores); err != nil {
		return err
	}
	return nil
}

// ScoreComponent gives a stable, named explanation for one preference. Score
// is its signed contribution to Total; zero means neutral or missing evidence.
type ScoreComponent struct {
	Name   string  `json:"name"`
	Score  float64 `json:"score"`
	Detail string  `json:"detail"`
}

// PolicyEvaluation keeps hard rejection separate from soft preferences.
type PolicyEvaluation struct {
	PolicyVersion int              `json:"policyVersion"`
	Accepted      bool             `json:"accepted"`
	Rejections    []string         `json:"rejections"`
	Components    []ScoreComponent `json:"components"`
	Total         float64          `json:"total"`
	QualityID     int              `json:"qualityId"`
	FormatScore   int              `json:"formatScore"`
	Formats       []string         `json:"formats,omitempty"`
}

// EvaluatePolicy deterministically evaluates one normalized candidate without
// selecting, persisting, or starting a download.
func EvaluatePolicy(candidate NormalizedCandidate, policy Policy) PolicyEvaluation {
	if policy.AllowMultiLanguage == nil {
		policy.AllowMultiLanguage = DefaultPolicy().AllowMultiLanguage
	}
	evaluation := PolicyEvaluation{PolicyVersion: policy.Version, Accepted: true, Rejections: []string{}, Components: []ScoreComponent{}}
	parsed := candidate.Parsed
	if parsed == nil {
		parsed = &parser.ParsedRelease{}
	}
	readings := candidateReadings(candidate, parsed)
	qualityID := candidate.QualityID
	if qualityID == 0 {
		qualityID = qualityIDFor(parsed.Source, parsed.Resolution)
	}
	for _, reading := range readings[1:] {
		if id := qualityIDFor(reading.Source, reading.Resolution); id != 0 && (qualityID == 0 || id < qualityID) {
			qualityID = id
		}
	}
	preRetail := slices.ContainsFunc(readings, func(reading *parser.ParsedRelease) bool { return reading.PreRetail })
	if qualityID == 0 || preRetail {
		qualityID = 1 // Unknown is an explicit quality definition.
	}
	evaluation.QualityID = qualityID
	sizeBytes := candidateSize(candidate)
	smallest, largest := sizeBytes, sizeBytes
	sizeConflict := false
	if candidateHasConflict(candidate, "size") {
		smallest, largest = candidateSizeRange(candidate)
		// Indexers round sizes differently ("5.19 GB" vs exact bytes) for the same info hash;
		// only a real disagreement may switch off the size checks.
		sizeConflict = smallest > 0 && largest > smallest+smallest/10
	}
	if policy.Target != nil {
		evaluation.Rejections = append(evaluation.Rejections, MatchTarget(candidate, *policy.Target)...)
	}
	for _, check := range []struct {
		failed bool
		reason string
	}{
		{preRetail, "pre_retail_source"},
		{parsed.IsSample || parsed.IsTrailer, "not_main_feature"},
		{parsed.IsRawDisc, "raw_disc"},
		{parsed.Is3D, "stereoscopic_3d"},
		{parsed.HardcodedSubs, "hardcoded_subtitles"},
		{parsed.IsUpscaled, "upscaled"},
	} {
		if check.failed {
			evaluation.Rejections = append(evaluation.Rejections, check.reason)
		}
	}

	if policy.EnforceQualityIDs || len(policy.AllowedQualityIDs) > 0 {
		ids := []int{qualityID}
		for _, reading := range readings[1:] {
			if id := qualityIDFor(reading.Source, reading.Resolution); id != 0 && !preRetail && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		for _, id := range ids {
			if id == 1 && !containsInt(policy.AllowedQualityIDs, 1) {
				evaluation.Rejections = append(evaluation.Rejections, "missing_quality")
			} else if !containsInt(policy.AllowedQualityIDs, id) {
				evaluation.Rejections = append(evaluation.Rejections, fmt.Sprintf("quality_not_allowed:%d", id))
			}
		}
	}
	checkAllowed(&evaluation, "resolution", readingValues(readings, func(r *parser.ParsedRelease) string { return r.Resolution }), policy.AllowedResolutions, policy.BlockedResolutions)
	checkAllowed(&evaluation, "source", readingValues(readings, func(r *parser.ParsedRelease) string { return r.Source }), policy.AllowedSources, policy.BlockedSources)
	checkCodec(&evaluation, readings, policy)
	if policy.Block10Bit && slices.ContainsFunc(readings, func(r *parser.ParsedRelease) bool { return r.Is10Bit }) {
		evaluation.Rejections = append(evaluation.Rejections, "ten_bit_blocked")
	}
	checkAllowed(&evaluation, "edition", readingValues(readings, func(r *parser.ParsedRelease) string { return r.Edition }), policy.AllowedEditions, policy.BlockedEditions)
	checkLanguage(&evaluation, candidateIsMultiLanguage(candidate, parsed), readings, policy)
	for _, flag := range []struct {
		required, blocked bool
		value             func(*parser.ParsedRelease) bool
		name              string
	}{
		{policy.RequireHDR, policy.BlockHDR, func(r *parser.ParsedRelease) bool { return r.IsHDR }, "hdr"},
		{policy.RequireDV, policy.BlockDV, func(r *parser.ParsedRelease) bool { return r.IsDV }, "dolby_vision"},
	} {
		if flag.required && slices.ContainsFunc(readings, func(r *parser.ParsedRelease) bool { return !flag.value(r) }) {
			evaluation.Rejections = append(evaluation.Rejections, flag.name+"_required")
		}
		if flag.blocked && slices.ContainsFunc(readings, flag.value) {
			evaluation.Rejections = append(evaluation.Rejections, flag.name+"_blocked")
		}
	}
	if (policy.MinSizeBytes > 0 || policy.MaxSizeBytes > 0) && sizeBytes == 0 {
		evaluation.Rejections = append(evaluation.Rejections, "missing_size")
	}
	if policy.MinSizeBytes > 0 && smallest > 0 && smallest < policy.MinSizeBytes {
		evaluation.Rejections = append(evaluation.Rejections, "size_below_minimum")
	}
	if policy.MaxSizeBytes > 0 && largest > policy.MaxSizeBytes {
		evaluation.Rejections = append(evaluation.Rejections, "size_above_maximum")
	}
	bounds, skipped, sized := expectedSize(qualityID, parsed, policy)
	if sizeConflict {
		bounds, skipped, sized = sizeBounds{}, "indexers disagree on size", false
	}
	if sized && sizeBytes > 0 {
		if sizeBytes < bounds.min && !containsString(evaluation.Rejections, "size_below_minimum") {
			evaluation.Rejections = append(evaluation.Rejections, "size_below_minimum")
		}
		if sizeBytes > bounds.max && !containsString(evaluation.Rejections, "size_above_maximum") {
			evaluation.Rejections = append(evaluation.Rejections, "size_above_maximum")
		}
	}

	seeds, seedsKnown := reportedSeeds(candidate)
	minSeeders := 1
	if policy.MinSeeders != nil {
		minSeeders = *policy.MinSeeders
	}
	if seedsKnown && seeds < minSeeders {
		evaluation.Rejections = append(evaluation.Rejections, "below_minimum_seeders")
	}
	viability := swarmViabilityComponent(seeds, seedsKnown)
	if policy.Target != nil && policy.Target.Kind == TargetEpisode && coversSeveralEpisodes(parsed) && viability.Score == -swarmTier {
		// A batch is many times the size of one episode, so a few seeders rarely
		// finish it: it ranks below a single episode as poorly seeded, but above
		// a release nobody seeds.
		viability.Score, viability.Detail = -2*swarmTier, viability.Detail+" for a multi-episode release"
	}
	formats, formatNames := formatComponent(candidate, readings, sizeBytes, policy)
	evaluation.FormatScore, evaluation.Formats = int(formats.Score), formatNames
	if len(policy.Formats) > 0 {
		if evaluation.FormatScore < policy.MinFormatScore {
			evaluation.Rejections = append(evaluation.Rejections, "format_score_below_minimum")
		}
	}
	evaluation.Components = append(evaluation.Components,
		viability,
		qualityComponent(qualityID, policy),
		codecComponent(parsed.Codec, policy),
		userScoreComponent(candidate, parsed, policy),
		audioComponent(candidate, parsed, policy.Target),
	)
	if policy.Target != nil && policy.Target.Kind == TargetEpisode {
		evaluation.Components = append(evaluation.Components, coverageComponent(parsed, *policy.Target))
	}
	evaluation.Components = append(evaluation.Components,
		formats,
		swarmComponent(seeds, seedsKnown),
		sizeComponent(sizeBytes, bounds, skipped, sized, oversizeLimit(policy)),
		verifiedComponent(candidate),
	)
	for _, component := range evaluation.Components {
		evaluation.Total += component.Score
	}
	evaluation.Total = roundScore(evaluation.Total)
	evaluation.Accepted = len(evaluation.Rejections) == 0
	return evaluation
}

func checkAllowed(evaluation *PolicyEvaluation, field string, values, allowed, blocked []string) {
	if len(allowed) > 0 && len(values) == 0 {
		evaluation.Rejections = append(evaluation.Rejections, "missing_"+field)
	}
	for _, value := range values {
		if len(allowed) > 0 && !containsFold(allowed, value) {
			evaluation.Rejections = append(evaluation.Rejections, field+"_not_allowed:"+value)
		}
		if containsFold(blocked, value) {
			evaluation.Rejections = append(evaluation.Rejections, field+"_blocked:"+value)
		}
	}
}

func checkLanguage(evaluation *PolicyEvaluation, multi bool, readings []*parser.ParsedRelease, policy Policy) {
	if multi && !*policy.AllowMultiLanguage {
		evaluation.Rejections = append(evaluation.Rejections, "multi_language_not_allowed")
		return
	}
	if len(policy.RequiredLanguages) == 0 && !policy.BlockForeignOnly {
		return
	}
	for _, reading := range readings {
		if reason := languageRejection(multi, reading, policy); reason != "" && !containsString(evaluation.Rejections, reason) {
			evaluation.Rejections = append(evaluation.Rejections, reason)
		}
	}
}

func languageRejection(multi bool, parsed *parser.ParsedRelease, policy Policy) string {
	languages := append([]string(nil), parsed.Languages...)
	if len(languages) == 0 && parsed.Language != "" {
		languages = append(languages, parsed.Language)
	}
	if len(languages) == 0 {
		if len(policy.RequiredLanguages) > 0 {
			return "missing_language"
		}
		if parsed.IsDubbed && policy.Target != nil && strings.EqualFold(policy.Target.OriginalLanguage, "English") {
			return "foreign_only_audio"
		}
		return ""
	}
	if len(policy.RequiredLanguages) > 0 {
		for _, language := range languages {
			if !strings.EqualFold(language, "multi") && containsLanguage(policy.RequiredLanguages, language) {
				return ""
			}
		}
		return "language_not_allowed:" + strings.ToLower(languages[0])
	}
	wanted := []string{"English"}
	if policy.Target != nil && policy.Target.OriginalLanguage != "" {
		wanted = append(wanted, policy.Target.OriginalLanguage)
	}
	hasWanted := slices.ContainsFunc(languages, func(language string) bool {
		return !strings.EqualFold(language, "multi") && containsLanguage(wanted, language)
	})
	if multi {
		if !slices.ContainsFunc(languages, func(language string) bool { return strings.EqualFold(language, "multi") }) {
			return ""
		}
		named := slices.ContainsFunc(languages, func(language string) bool { return !strings.EqualFold(language, "multi") })
		if named && !hasWanted {
			return "foreign_only_audio"
		}
		return ""
	}
	if parsed.HasSubsOnly {
		// SUBBED/VOSTFR keeps the original audio, so a language it names is a subtitle track.
		if policy.Target != nil && policy.Target.OriginalLanguage != "" && !strings.EqualFold(policy.Target.OriginalLanguage, "English") {
			return ""
		}
		return "foreign_only_audio"
	}
	if !hasWanted {
		return "foreign_only_audio"
	}
	return ""
}

func candidateReadings(candidate NormalizedCandidate, parsed *parser.ParsedRelease) []*parser.ParsedRelease {
	readings := []*parser.ParsedRelease{parsed}
	names := []string{}
	for _, torrent := range candidate.Provenance {
		if torrent.Name != "" && !slices.Contains(names, torrent.Name) {
			names = append(names, torrent.Name)
		}
	}
	if len(names) < 2 {
		return readings
	}
	for _, name := range names {
		readings = append(readings, parser.Parse(name))
	}
	return readings
}

func readingValues(readings []*parser.ParsedRelease, value func(*parser.ParsedRelease) string) []string {
	values := []string{}
	for _, reading := range readings {
		if item := value(reading); item != "" && !containsFold(values, item) {
			values = append(values, item)
		}
	}
	return values
}

func candidateIsMultiLanguage(candidate NormalizedCandidate, parsed *parser.ParsedRelease) bool {
	if parsed.IsMultiLang {
		return true
	}
	for _, torrent := range candidate.Provenance {
		if parser.Parse(torrent.Name).IsMultiLang {
			return true
		}
	}
	return false
}

func checkCodec(evaluation *PolicyEvaluation, readings []*parser.ParsedRelease, policy Policy) {
	if len(policy.AllowedCodecs) == 0 && len(policy.BlockedCodecs) == 0 {
		return
	}
	codecs := readingValues(readings, func(r *parser.ParsedRelease) string { return r.Codec })
	if len(codecs) == 0 {
		parsed := readings[0]
		presumed := parsed.Resolution == "2160p" || parsed.IsHDR || parsed.IsDV || parsed.Is10Bit
		if presumed && (len(policy.AllowedCodecs) > 0 && !containsCodec(policy.AllowedCodecs, "x265") || containsCodec(policy.BlockedCodecs, "x265")) {
			evaluation.Rejections = append(evaluation.Rejections, "codec_presumed_incompatible")
		}
		return
	}
	for _, codec := range codecs {
		if len(policy.AllowedCodecs) > 0 && !containsCodec(policy.AllowedCodecs, codec) {
			evaluation.Rejections = append(evaluation.Rejections, "codec_not_allowed:"+codec)
		}
		if containsCodec(policy.BlockedCodecs, codec) {
			evaluation.Rejections = append(evaluation.Rejections, "codec_blocked:"+codec)
		}
	}
}

// reportedSeeds trusts the lowest count when indexers disagree: a stale high
// count on one indexer must not rank a dead swarm as healthy.
func reportedSeeds(candidate NormalizedCandidate) (int, bool) {
	reported, known := 0, false
	for _, torrent := range candidate.Provenance {
		if torrent.ReportedSeeds != nil && (!known || *torrent.ReportedSeeds < reported) {
			reported, known = *torrent.ReportedSeeds, true
		}
	}
	return reported, known
}

// swarmTier is a gate, not a ranking key: a poorly seeded release loses to any
// healthy one whatever its quality or format score (the tier exceeds their widest
// spread), while among healthy releases the viability bonus is only a small
// tie-breaker. Order: healthy, unknown seeders, poorly seeded single episode,
// poorly seeded batch, nobody seeding.
const (
	swarmTier         = 1000000
	healthySwarmScore = 30
	unknownSwarmScore = 10
)

// HealthySwarm reports whether the evaluated release is in the top
// swarm_viability tier.
func (e PolicyEvaluation) HealthySwarm() bool {
	for _, component := range e.Components {
		if component.Name == "swarm_viability" {
			return component.Score >= unknownSwarmScore
		}
	}
	return false
}

func swarmViabilityComponent(seeds int, known bool) ScoreComponent {
	component := ScoreComponent{Name: "swarm_viability"}
	switch {
	case !known:
		component.Score, component.Detail = unknownSwarmScore, "reported seeders unknown"
	case seeds >= 5:
		component.Score, component.Detail = healthySwarmScore, fmt.Sprintf("%d reported seeders", seeds)
	case seeds >= 1:
		component.Score, component.Detail = -swarmTier, fmt.Sprintf("only %d reported seeders", seeds)
	default:
		component.Score, component.Detail = -3*swarmTier, "no reported seeders"
	}
	return component
}

func coversSeveralEpisodes(parsed *parser.ParsedRelease) bool {
	return parsed.MediaKind == parser.MediaKindSeasonPack || parsed.AbsoluteEpisodeEnd > parsed.AbsoluteEpisode || len(parsed.EpisodeSet) > 1
}

func qualityComponent(qualityID int, policy Policy) ScoreComponent {
	component := ScoreComponent{Name: "quality", Detail: "no preferred qualities"}
	count := len(policy.PreferredQualityIDs)
	if count == 0 {
		return component
	}
	for index, preferred := range policy.PreferredQualityIDs {
		if qualityID == preferred {
			component.Score = float64(10000 * (count - index))
			component.Detail = fmt.Sprintf("quality %d is preference %d of %d", qualityID, index+1, count)
			return component
		}
	}
	component.Detail = fmt.Sprintf("quality %d not in preferred list", qualityID)
	return component
}

func codecComponent(codec string, policy Policy) ScoreComponent {
	component := ScoreComponent{Name: "codec", Detail: "no preferred codecs"}
	if len(policy.PreferredCodecs) == 0 {
		return component
	}
	if codec == "" {
		component.Score, component.Detail = 3000, "codec unknown"
		return component
	}
	for index, preferred := range policy.PreferredCodecs {
		if CanonicalCodec(codec) == CanonicalCodec(preferred) {
			component.Score = []float64{6000, 4500, 3000}[min(index, 2)]
			component.Detail = fmt.Sprintf("%s is preferred codec %d of %d", codec, index+1, len(policy.PreferredCodecs))
			return component
		}
	}
	component.Detail = codec + " not preferred"
	return component
}

func audioComponent(candidate NormalizedCandidate, parsed *parser.ParsedRelease, target *Target) ScoreComponent {
	component := ScoreComponent{Name: "audio", Detail: "not dubbed"}
	if !parsed.IsDubbed {
		return component
	}
	if candidateIsMultiLanguage(candidate, parsed) {
		component.Detail = "dubbed with multiple audio tracks"
		return component
	}
	dub := "English"
	for _, language := range parsed.Languages {
		if language != "Multi" {
			dub = language
			break
		}
	}
	switch {
	case target == nil || target.OriginalLanguage == "":
		component.Detail = dub + " dub, original language unknown"
	case strings.EqualFold(dub, target.OriginalLanguage):
		component.Detail = dub + " dub in the original language"
	default:
		component.Score, component.Detail = -2500, fmt.Sprintf("%s dub of a %s original", dub, target.OriginalLanguage)
	}
	return component
}

func userScoreComponent(candidate NormalizedCandidate, parsed *parser.ParsedRelease, policy Policy) ScoreComponent {
	component := ScoreComponent{Name: "user_score", Detail: "not configured"}
	if len(policy.SourceScores) == 0 && len(policy.GroupScores) == 0 {
		return component
	}
	parts := []string{}
	total := 0.0
	for _, source := range candidateSources(candidate) {
		if score, ok := lookupFold(policy.SourceScores, source); ok {
			total += score
			parts = append(parts, fmt.Sprintf("source %s %+g", source, score))
			break
		}
	}
	if score, ok := lookupFold(policy.GroupScores, parsed.Group); ok && parsed.Group != "" {
		total += score
		parts = append(parts, fmt.Sprintf("group %s %+g", parsed.Group, score))
	}
	if len(parts) == 0 {
		component.Detail = "no matching source or group score"
		return component
	}
	component.Score = roundScore(10 * math.Max(-100, math.Min(100, total)))
	component.Detail = strings.Join(parts, ", ")
	return component
}

func coverageComponent(parsed *parser.ParsedRelease, target Target) ScoreComponent {
	component := ScoreComponent{Name: "coverage", Detail: "exact single episode"}
	switch {
	case parsed.AbsoluteEpisodeEnd > parsed.AbsoluteEpisode || len(parsed.EpisodeSet) > 1:
		component.Score, component.Detail = -200, "multi-episode release"
	case parsed.MediaKind == parser.MediaKindSeasonPack:
		threshold := max(2, (target.SeasonEpisodeCount+1)/2)
		component.Score, component.Detail = 800, fmt.Sprintf("season pack, %d of %d episodes wanted", target.SeasonWantedCount, target.SeasonEpisodeCount)
		if target.SeasonWantedCount < threshold {
			component.Score = -800
		}
	}
	return component
}

// formatComponent scores custom formats; with conflicting readings across indexers it keeps the lowest
// score, so a release cannot win on a name only one indexer reported.
func formatComponent(candidate NormalizedCandidate, readings []*parser.ParsedRelease, sizeBytes int64, policy Policy) (ScoreComponent, []string) {
	component := ScoreComponent{Name: "custom_formats", Detail: "no custom formats configured"}
	if len(policy.Formats) == 0 {
		return component, nil
	}
	var matched []string
	flags := []string{}
	for _, torrent := range candidate.Provenance {
		flags = append(flags, torrent.IndexerFlags...)
	}
	original := ""
	if policy.Target != nil {
		original = policy.Target.OriginalLanguage
	}
	for index, reading := range readings {
		title := reading.RawTitle
		if title == "" && len(candidate.Provenance) > 0 {
			title = candidate.Provenance[0].Name
		}
		names, score := MatchFormats(policy.Formats, FormatInput{Title: title, Parsed: reading, SizeBytes: sizeBytes, IndexerFlags: flags, OriginalLanguage: original})
		if index == 0 || float64(score) < component.Score {
			component.Score, matched = float64(score), names
		}
	}
	component.Detail = strings.Join(matched, ", ")
	if len(matched) == 0 {
		component.Detail, matched = "no custom formats matched", nil
	}
	return component, matched
}

func swarmComponent(seeds int, known bool) ScoreComponent {
	if !known {
		return ScoreComponent{Name: "swarm", Detail: "reported seeders unknown"}
	}
	score := 10 * math.Min(4, math.Round(math.Log10(float64(seeds)+1)))
	return ScoreComponent{Name: "swarm", Score: score, Detail: fmt.Sprintf("%d reported seeders (untrusted)", seeds)}
}

// oversizePenalty outweighs any quality, codec or format preference but stays
// far below swarmTier, so an oversized release still beats a dead one.
const oversizePenalty = 100000

// oversizeLimit is twice an operator-set movie preferred size; zero means no limit.
func oversizeLimit(policy Policy) int64 {
	if policy.PreferredSizeBytes <= 0 || policy.Target != nil && policy.Target.Kind == TargetEpisode {
		return 0
	}
	return 2 * policy.PreferredSizeBytes
}

func sizeComponent(sizeBytes int64, bounds sizeBounds, skipped string, sized bool, limit int64) ScoreComponent {
	component := ScoreComponent{Name: "size", Score: 150}
	switch {
	case !sized:
		component.Detail = skipped
	case sizeBytes == 0:
		component.Detail = "size unknown"
	case limit > 0 && sizeBytes > limit:
		component.Score = -oversizePenalty
		component.Detail = fmt.Sprintf("size %s is over twice the preferred %s", formatBytes(sizeBytes), formatBytes(bounds.preferred))
	default:
		distance := math.Abs(math.Log(float64(sizeBytes) / float64(bounds.preferred)))
		component.Score = roundScore(300 * math.Max(0, 1-distance/math.Log(8)))
		component.Detail = fmt.Sprintf("size %s, preferred %s", formatBytes(sizeBytes), formatBytes(bounds.preferred))
	}
	return component
}

func verifiedComponent(candidate NormalizedCandidate) ScoreComponent {
	for _, torrent := range candidate.Provenance {
		if torrent.Verified != nil && *torrent.Verified {
			return ScoreComponent{Name: "verified_source", Score: 50, Detail: "indexer reported verified source"}
		}
	}
	return ScoreComponent{Name: "verified_source", Detail: "no verified-source evidence"}
}

func candidateSize(candidate NormalizedCandidate) int64 {
	for _, torrent := range candidate.Provenance {
		if torrent.SizeBytes > 0 {
			return torrent.SizeBytes
		}
		if bytes, ok := ParseSizeBytes(torrent.Size); ok {
			return bytes
		}
	}
	return 0
}

func candidateSizeRange(candidate NormalizedCandidate) (smallest, largest int64) {
	for _, torrent := range candidate.Provenance {
		for _, size := range []int64{torrent.SizeBytes, parsedSize(torrent.Size)} {
			if size <= 0 {
				continue
			}
			if smallest == 0 || size < smallest {
				smallest = size
			}
			largest = max(largest, size)
		}
	}
	return smallest, largest
}

func parsedSize(size string) int64 {
	bytes, _ := ParseSizeBytes(size)
	return bytes
}

func candidateSources(candidate NormalizedCandidate) []string {
	values := make([]string, 0, len(candidate.Provenance)*3)
	for _, torrent := range candidate.Provenance {
		if torrent.SourceConfigurationID != 0 {
			values = append(values, "configuration:"+strconv.FormatInt(torrent.SourceConfigurationID, 10))
		}
	}
	for _, torrent := range candidate.Provenance {
		if torrent.SourceName != "" {
			values = append(values, torrent.SourceName)
		}
	}
	for _, torrent := range candidate.Provenance {
		if torrent.Source != "" {
			values = append(values, torrent.Source)
		}
	}
	return values
}

// QualityIDFor maps a parsed release to its quality definition ID; Unknown (1)
// when the release is missing, pre-retail or unmapped.
func QualityIDFor(parsed *parser.ParsedRelease) int {
	if parsed == nil || parsed.PreRetail {
		return 1
	}
	if id := qualityIDFor(parsed.Source, parsed.Resolution); id != 0 {
		return id
	}
	return 1
}

func qualityIDFor(source, resolution string) int {
	source = strings.ToLower(strings.ReplaceAll(source, "-", ""))
	resolution = strings.ToLower(resolution)
	switch resolution {
	case "576p", "540p", "360p":
		resolution = "480p"
	}
	switch source {
	case "hdtv":
		source = "tv"
	case "webrip", "hdrip":
		source = "webdl"
	}
	if source == "dvd" && resolution == "" {
		resolution = "480p"
	}
	// Fansub and scene-less releases often state a resolution but no source tag;
	// treat them as web rips instead of Unknown so profiles don't hard-reject them.
	if source == "" && resolution != "" {
		source = "webdl"
	}
	qualityBySource := map[string]map[string]int{
		"tv":     {"480p": 2, "720p": 5, "1080p": 8, "2160p": 12},
		"webdl":  {"480p": 3, "720p": 6, "1080p": 9, "2160p": 13},
		"dvd":    {"480p": 4},
		"bluray": {"720p": 7, "1080p": 10, "2160p": 14},
		"remux":  {"1080p": 11, "2160p": 15},
	}
	return qualityBySource[source][resolution]
}

func containsInt(values []int, wanted int) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func containsFold(values []string, wanted string) bool {
	for _, value := range values {
		if strings.EqualFold(value, wanted) {
			return true
		}
	}
	return false
}

func containsLanguage(values []string, wanted string) bool {
	for _, value := range values {
		if isLanguageMatch(wanted, value) || isLanguageMatch(value, wanted) {
			return true
		}
	}
	return false
}

// CanonicalCodec folds a codec name from a release, a profile or a probe to
// its canonical lower-case form.
func CanonicalCodec(codec string) string {
	codec = strings.ToLower(strings.NewReplacer(".", "", "-", "", "_", "").Replace(strings.Join(strings.Fields(codec), "")))
	switch codec {
	case "h264", "avc":
		return "x264"
	case "h265", "hevc":
		return "x265"
	case "mpeg2video":
		return "mpeg2"
	}
	return codec
}

func containsCodec(values []string, codec string) bool {
	return slices.ContainsFunc(values, func(value string) bool { return CanonicalCodec(value) == CanonicalCodec(codec) })
}

func lookupFold(scores map[string]float64, wanted string) (float64, bool) {
	score, ok := scores[normalizedScoreKey(wanted)]
	return score, ok
}

func normalizedScoreMap(scores map[string]float64) (map[string]float64, error) {
	if len(scores) == 0 {
		return nil, nil
	}
	normalized := make(map[string]float64, len(scores))
	for name, score := range scores {
		key := normalizedScoreKey(name)
		if key == "" || math.IsNaN(score) || math.IsInf(score, 0) || score < -100 || score > 100 {
			return nil, fmt.Errorf("user scores require a name and must be between -100 and 100")
		}
		if _, exists := normalized[key]; exists {
			return nil, fmt.Errorf("user scores contain duplicate normalized key %q", key)
		}
		normalized[key] = score
	}
	return normalized, nil
}

func normalizedScoreKey(value string) string { return strings.ToLower(strings.TrimSpace(value)) }

func candidateHasConflict(candidate NormalizedCandidate, fields ...string) bool {
	for _, field := range fields {
		if containsString(candidate.Warnings, "conflicting_"+field) {
			return true
		}
		if field == "size" && containsString(candidate.Warnings, "conflicting_size_bytes") {
			return true
		}
	}
	return false
}

func overlappingStrings(first, second []string) bool {
	for _, value := range first {
		if containsFold(second, value) {
			return true
		}
	}
	return false
}

func roundScore(value float64) float64 { return math.Round(value*100) / 100 }

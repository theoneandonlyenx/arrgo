package indexer

import (
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

// EncodeParsedRelease builds the persisted parsed payload of a candidate:
// {"release": ..., "warnings": ..., "confidence": ...}.
func EncodeParsedRelease(candidate NormalizedCandidate) ([]byte, error) {
	return json.Marshal(struct {
		Release    any      `json:"release"`
		Warnings   []string `json:"warnings"`
		Confidence float64  `json:"confidence"`
	}{Release: candidate.Parsed, Warnings: candidate.Warnings, Confidence: candidate.Confidence})
}

// DecodeParsedRelease reads a persisted parsed payload, either the wrapper
// EncodeParsedRelease writes or a flat ParsedRelease.
func DecodeParsedRelease(raw []byte) (parser.ParsedRelease, error) {
	var wrapped struct {
		Release *json.RawMessage `json:"release"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil && wrapped.Release != nil {
		raw = *wrapped.Release
	}
	var parsed parser.ParsedRelease
	err := json.Unmarshal(raw, &parsed)
	return parsed, err
}

// NormalizedCandidate is an observation-only grouping of raw indexer records.
// It intentionally does not rank, reject, or persist a release.
type NormalizedCandidate struct {
	InfoHash   string                `json:"infoHash,omitempty"`
	Parsed     *parser.ParsedRelease `json:"parsed"`
	QualityID  int                   `json:"qualityId"`
	Confidence float64               `json:"confidence"`
	Warnings   []string              `json:"warnings"`
	Provenance []Torrent             `json:"provenance"`
	Evaluation *PolicyEvaluation     `json:"evaluation,omitempty"`
}

// CanonicalInfoHash converts a 40-character hexadecimal or 32-character Base32
// BTIH identity to lowercase hexadecimal.
func CanonicalInfoHash(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if len(value) == 40 {
		decoded, err := hex.DecodeString(value)
		if err == nil && len(decoded) == 20 {
			return strings.ToLower(value), true
		}
	}
	if len(value) == 32 {
		decoded, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(value))
		if err == nil && len(decoded) == 20 {
			return hex.EncodeToString(decoded), true
		}
	}
	return "", false
}

// NormalizeCandidates groups only records with the same canonical BTIH.
// Missing or invalid BTIH records remain independent so title or size cannot
// manufacture an identity.
func NormalizeCandidates(torrents []Torrent) []NormalizedCandidate {
	raw := append([]Torrent(nil), torrents...)
	for i := range raw {
		raw[i].SourceURL = SafeProvenanceURL(raw[i].SourceURL, "")
	}
	sort.SliceStable(raw, func(i, j int) bool { return torrentKey(raw[i]) < torrentKey(raw[j]) })

	groups := make(map[string][]Torrent)
	invalid := make([]Torrent, 0)
	for _, torrent := range raw {
		if infoHash, ok := CanonicalInfoHash(infoHashFromMagnet(torrent.Magnet)); ok {
			groups[infoHash] = append(groups[infoHash], torrent)
			continue
		}
		invalid = append(invalid, torrent)
	}

	hashes := make([]string, 0, len(groups))
	for infoHash := range groups {
		hashes = append(hashes, infoHash)
	}
	sort.Strings(hashes)
	candidates := make([]NormalizedCandidate, 0, len(hashes)+len(invalid))
	for _, infoHash := range hashes {
		candidates = append(candidates, normalizedCandidate(infoHash, groups[infoHash]))
	}
	for _, torrent := range invalid {
		warning := "missing_info_hash"
		if infoHashFromMagnet(torrent.Magnet) != "" {
			warning = "invalid_info_hash"
		}
		candidate := normalizedCandidate("", []Torrent{torrent})
		candidate.Warnings = appendUnique(candidate.Warnings, warning)
		candidates = append(candidates, candidate)
	}
	return candidates
}

func normalizedCandidate(infoHash string, provenance []Torrent) NormalizedCandidate {
	parsed := parser.Parse(provenance[0].Name)
	warnings := append([]string(nil), parsed.Warnings...)
	for _, field := range []struct {
		name   string
		values func(Torrent) string
	}{
		{"name", func(t Torrent) string { return t.Name }},
		{"size", func(t Torrent) string { return t.Size }},
		{"size_bytes", func(t Torrent) string {
			if t.SizeBytes <= 0 {
				return ""
			}
			return strconv.FormatInt(t.SizeBytes, 10)
		}},
		{"source", func(t Torrent) string { return t.Source }},
		{"category", func(t Torrent) string { return t.Category }},
		{"uploader", func(t Torrent) string { return t.Uploader }},
		{"tracker", func(t Torrent) string { return t.Tracker }},
	} {
		if conflicting(provenance, field.values) {
			warnings = appendUnique(warnings, "conflicting_"+field.name)
		}
	}
	for _, field := range []struct {
		name   string
		values func(*parser.ParsedRelease) string
	}{
		{"resolution", func(p *parser.ParsedRelease) string { return p.Resolution }},
		{"source", func(p *parser.ParsedRelease) string { return p.Source }},
		{"codec", func(p *parser.ParsedRelease) string { return p.Codec }},
		{"language", parsedLanguageEvidence},
		{"edition", func(p *parser.ParsedRelease) string { return p.Edition }},
	} {
		if conflictingParsed(provenance, field.values) {
			warnings = appendUnique(warnings, "conflicting_"+field.name)
		}
	}
	for _, field := range []struct {
		name  string
		value func(*parser.ParsedRelease) bool
	}{
		{"hdr", func(p *parser.ParsedRelease) bool { return p.IsHDR }},
		{"dolby_vision", func(p *parser.ParsedRelease) bool { return p.IsDV }},
	} {
		if conflictingParsedBool(provenance, field.value) {
			warnings = appendUnique(warnings, "conflicting_"+field.name)
		}
	}
	return NormalizedCandidate{
		InfoHash:   infoHash,
		Parsed:     parsed,
		QualityID:  qualityIDFor(parsed.Source, parsed.Resolution),
		Confidence: parsingConfidence(parsed),
		Warnings:   warnings,
		Provenance: append([]Torrent(nil), provenance...),
	}
}

func infoHashFromMagnet(magnet string) string {
	parsed, err := url.Parse(magnet)
	if err != nil || !strings.EqualFold(parsed.Scheme, "magnet") {
		return ""
	}
	for _, xt := range parsed.Query()["xt"] {
		if len(xt) > len("urn:btih:") && strings.EqualFold(xt[:len("urn:btih:")], "urn:btih:") {
			return xt[len("urn:btih:"):]
		}
	}
	return ""
}

func parsingConfidence(parsed *parser.ParsedRelease) float64 {
	parts := 0
	if parsed.Title != "" {
		parts++
	}
	if parsed.MediaKind != parser.MediaKindUnknown {
		parts++
	}
	if parsed.Year != 0 {
		parts++
	}
	if parsed.Resolution != "" || parsed.Source != "" || parsed.Codec != "" {
		parts++
	}
	return float64(parts) / 4
}

func conflicting(torrents []Torrent, value func(Torrent) string) bool {
	values := make(map[string]struct{})
	for _, torrent := range torrents {
		if item := value(torrent); item != "" {
			values[item] = struct{}{}
		}
	}
	return len(values) > 1
}

func conflictingParsed(torrents []Torrent, value func(*parser.ParsedRelease) string) bool {
	values := make(map[string]struct{})
	for _, torrent := range torrents {
		if item := value(parser.Parse(torrent.Name)); item != "" {
			values[item] = struct{}{}
		}
	}
	return len(values) > 1
}

func conflictingParsedBool(torrents []Torrent, value func(*parser.ParsedRelease) bool) bool {
	if len(torrents) < 2 {
		return false
	}
	first := value(parser.Parse(torrents[0].Name))
	for _, torrent := range torrents[1:] {
		if value(parser.Parse(torrent.Name)) != first {
			return true
		}
	}
	return false
}

func parsedLanguageEvidence(parsed *parser.ParsedRelease) string {
	languages := append([]string(nil), parsed.Languages...)
	if len(languages) == 0 && parsed.Language != "" {
		languages = append(languages, parsed.Language)
	}
	for i := range languages {
		languages[i] = strings.ToLower(languages[i])
	}
	sort.Strings(languages)
	return strings.Join(languages, ",")
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func torrentKey(t Torrent) string {
	var key strings.Builder
	writeString := func(value string) {
		key.WriteString(strconv.Itoa(len(value)))
		key.WriteByte(':')
		key.WriteString(value)
		key.WriteByte(';')
	}
	writeInt := func(value int64) { writeString(strconv.FormatInt(value, 10)) }
	writeOptionalInt := func(value *int) {
		if value == nil {
			writeString("nil")
			return
		}
		writeString("value")
		writeInt(int64(*value))
	}
	writeOptionalBool := func(value *bool) {
		if value == nil {
			writeString("nil")
			return
		}
		writeString("value")
		writeString(strconv.FormatBool(*value))
	}

	writeString(t.Name)
	writeString(t.Size)
	writeInt(t.SizeBytes)
	writeInt(int64(t.Seeds))
	writeInt(int64(t.Leeches))
	writeString(t.Magnet)
	writeString(t.Source)
	writeInt(t.SourceConfigurationID)
	writeString(t.SourceName)
	writeString(t.Category)
	writeString(t.SourceURL)
	if t.PublishedAt != nil {
		writeString("value")
		writeString(t.PublishedAt.UTC().Format("2006-01-02T15:04:05.999999999Z"))
	} else {
		writeString("nil")
	}
	writeOptionalBool(t.Verified)
	writeString(t.Tracker)
	writeString(t.Uploader)
	writeOptionalInt(t.ReportedSeeds)
	writeOptionalInt(t.ReportedLeeches)
	writeString(t.ImdbID)
	writeInt(int64(t.TmdbID))
	writeInt(int64(t.TvdbID))
	return key.String()
}

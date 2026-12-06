package indexer

import (
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	CategoryMovies = "movies"
	CategoryTV     = "tv"
	defaultLimit   = 50
	maxLimit       = 100
)

var sizeRE = regexp.MustCompile(`(?i)^\s*([0-9]+(?:[.,][0-9]+)?)\s*([kmgtpe]?i?b|bytes?)\s*$`)

// NormalizeSearchOptions applies ArrGo's category and one-based pagination
// contract before an adapter translates it to a remote protocol.
func NormalizeSearchOptions(options SearchOptions, defaultCategory string, supported ...string) (SearchOptions, error) {
	options.Category = strings.ToLower(strings.TrimSpace(options.Category))
	switch options.Category {
	case "2":
		options.Category = CategoryMovies
	case "3":
		options.Category = CategoryTV
	}
	if options.Category == "" {
		options.Category = defaultCategory
	}
	for _, category := range supported {
		if options.Category == category {
			goto categoryOK
		}
	}
	return SearchOptions{}, &Error{Kind: ErrKindMalformed, Op: "search", Msg: "unsupported category"}

categoryOK:
	if options.Page < 1 {
		options.Page = 1
	}
	if options.Limit < 1 {
		options.Limit = defaultLimit
	}
	if options.Limit > maxLimit {
		options.Limit = maxLimit
	}
	return options, nil
}

// SafeProvenanceURL removes credentials and request-specific data from a source
// URL. Invalid source URLs fall back to the configured adapter endpoint.
func SafeProvenanceURL(source, baseURL string) string {
	if safeURL, ok := safeProvenanceURL(source); ok {
		return safeURL
	}
	if safeURL, ok := safeProvenanceURL(baseURL); ok {
		return safeURL
	}
	return ""
}

func safeProvenanceURL(value string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", false
	}
	return (&url.URL{Scheme: parsed.Scheme, Host: parsed.Host, Path: parsed.Path}).String(), true
}

// ValidMagnet returns true only when a magnet contains a non-empty BTIH value.
func ValidMagnet(value string) bool {
	parsed, err := url.Parse(value)
	if err != nil || !strings.EqualFold(parsed.Scheme, "magnet") {
		return false
	}
	for _, xt := range parsed.Query()["xt"] {
		if strings.HasPrefix(strings.ToLower(xt), "urn:btih:") && len(xt) > len("urn:btih:") {
			return true
		}
	}
	return false
}

// MagnetForInfoHash builds a display-name magnet when a feed supplies only a hash.
func MagnetForInfoHash(infoHash, name string) string {
	infoHash = strings.TrimSpace(infoHash)
	if infoHash == "" {
		return ""
	}
	return "magnet:?xt=urn:btih:" + url.QueryEscape(infoHash) + "&dn=" + url.QueryEscape(name)
}

// ParseSizeBytes parses common decimal and binary size labels without guessing.
func ParseSizeBytes(value string) (int64, bool) {
	matches := sizeRE.FindStringSubmatch(strings.TrimSpace(value))
	if len(matches) != 3 {
		return 0, false
	}
	number, err := strconv.ParseFloat(strings.ReplaceAll(matches[1], ",", "."), 64)
	if err != nil || number <= 0 {
		return 0, false
	}
	unit := strings.ToLower(matches[2])
	multipliers := map[string]float64{
		"b": 1, "byte": 1, "bytes": 1,
		"kb": 1e3, "mb": 1e6, "gb": 1e9, "tb": 1e12, "pb": 1e15,
		"kib": 1 << 10, "mib": 1 << 20, "gib": 1 << 30, "tib": 1 << 40, "pib": 1 << 50,
	}
	bytes, ok := multipliers[unit]
	if !ok || number > float64(math.MaxInt64)/bytes {
		return 0, false
	}
	return int64(number * bytes), true
}

// NormalizeSwarm preserves reported swarm data while preventing negative claims.
func NormalizeSwarm(value *int) (*int, int) {
	if value == nil {
		return nil, 0
	}
	normalized := *value
	if normalized < 0 {
		normalized = 0
	}
	return &normalized, normalized
}

// ParsePublication accepts common JSON, RSS, and HTML timestamps.
func ParsePublication(value string) *time.Time {
	value = strings.TrimSpace(value)
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, time.RFC1123Z, time.RFC1123, "2006-01-02 15:04:05 MST", "2006-01-02"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			parsed = parsed.UTC()
			return &parsed
		}
	}
	return nil
}

// NormalizeByteSize rejects non-positive source values while retaining their raw label.
func NormalizeByteSize(bytes int64) (int64, string) {
	if bytes <= 0 {
		return 0, ""
	}
	return bytes, formatBytes(bytes)
}

func formatBytes(bytes int64) string {
	const (
		kb = 1024
		mb = kb * 1024
		gb = mb * 1024
		tb = gb * 1024
	)
	switch {
	case bytes >= tb:
		return fmt.Sprintf("%.2f TB", float64(bytes)/tb)
	case bytes >= gb:
		return fmt.Sprintf("%.2f GB", float64(bytes)/gb)
	case bytes >= mb:
		return fmt.Sprintf("%.2f MB", float64(bytes)/mb)
	case bytes >= kb:
		return fmt.Sprintf("%.2f KB", float64(bytes)/kb)
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

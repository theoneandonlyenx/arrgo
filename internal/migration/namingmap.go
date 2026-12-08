package migration

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/theoneandonlyenx/arrgo/internal/naming"
)

var (
	namingMovieTokens  = buildNamingTokenSet(naming.MovieTokens)
	namingSeriesTokens = buildNamingTokenSet(naming.SeriesTokens)
	namingPaddedRe     = regexp.MustCompile(`^(season|episode|absolute):0+$`)
	namingTruncateRe   = regexp.MustCompile(`^(.+?):-?[0-9]+$`)

	namingEmptyBracketsRe = regexp.MustCompile(`\(\s*[-._]*\s*\)|\[\s*[-._]*\s*\]|\{\s*[-._]*\s*\}`)
	namingOpenBracketRe   = regexp.MustCompile(`([(\[])[\s-]+`)
	namingCloseBracketRe  = regexp.MustCompile(`[\s-]+([)\]])`)
	namingSpacesRe        = regexp.MustCompile(`\s{2,}`)
	namingRepeatedDashRe  = regexp.MustCompile(`-(\s*-)+`)
	namingRepeatedDotRe   = regexp.MustCompile(`\.{2,}`)
)

// namingTokenAliases maps lowercased, space-normalized Radarr/Sonarr token
// names to their closest ArrGo-supported canonical token name.
var namingTokenAliases = map[string]string{
	"series cleantitleyear":        "Series TitleYear",
	"series titlewithoutyear":      "Series Title",
	"series cleantitlewithoutyear": "Series CleanTitle",
	"series cleantitlethe":         "Series TitleThe",
	"movie cleantitlethe":          "Movie TitleThe",
	"mediainfo full":               "MediaInfo Simple",
	"tmdbid-{tmdbid}":              "tmdb-{TmdbId}",
	"tvdbid-{tvdbid}":              "tvdb-{TvdbId}",
	"imdbid-{imdbid}":              "imdb-{ImdbId}",
}

func buildNamingTokenSet(tokens []string) map[string]string {
	m := make(map[string]string, len(tokens))
	for _, t := range tokens {
		inner := t[1 : len(t)-1]
		m[strings.ToLower(inner)] = inner
	}
	return m
}

func allowedNamingTokensForField(field string) (tokens map[string]string, allowPadded bool) {
	switch field {
	case "movieFolder", "movieFile":
		return namingMovieTokens, false
	default:
		return namingSeriesTokens, true
	}
}

func defaultNamingFieldValue(field string) string {
	d := naming.Default()
	switch field {
	case "movieFolder":
		return d.MovieFolder
	case "movieFile":
		return d.MovieFile
	case "seriesFolder":
		return d.SeriesFolder
	case "seasonFolder":
		return d.SeasonFolder
	case "standardEpisode":
		return d.StandardEpisode
	case "dailyEpisode":
		return d.DailyEpisode
	case "animeEpisode":
		return d.AnimeEpisode
	default:
		return d.MovieFile
	}
}

// NormalizeNamingConfig sanitizes every field of in so that unsupported
// Radarr/Sonarr tokens are adapted or stripped cleanly and the returned
// naming.Config is guaranteed to pass naming.Config.Validate().
func NormalizeNamingConfig(in naming.Config) (naming.Config, []NamingWarning) {
	var out naming.Config
	var warnings []NamingWarning

	normalize := func(field, raw string) string {
		if strings.TrimSpace(raw) == "" {
			return defaultNamingFieldValue(field)
		}
		v, w := NormalizeNamingField(field, raw)
		warnings = append(warnings, w...)
		return v
	}

	out.MovieFolder = normalize("movieFolder", in.MovieFolder)
	out.MovieFile = normalize("movieFile", in.MovieFile)
	out.SeriesFolder = normalize("seriesFolder", in.SeriesFolder)
	out.SeasonFolder = normalize("seasonFolder", in.SeasonFolder)
	out.StandardEpisode = normalize("standardEpisode", in.StandardEpisode)
	out.DailyEpisode = normalize("dailyEpisode", in.DailyEpisode)
	out.AnimeEpisode = normalize("animeEpisode", in.AnimeEpisode)

	// Final invariant guard: ensure every field passes naming.Config.Validate().
	if errs := out.Validate(); errs != nil {
		for field, msg := range errs {
			fallback := defaultNamingFieldValue(field)
			switch field {
			case "movieFolder":
				out.MovieFolder = fallback
			case "movieFile":
				out.MovieFile = fallback
			case "seriesFolder":
				out.SeriesFolder = fallback
			case "seasonFolder":
				out.SeasonFolder = fallback
			case "standardEpisode":
				out.StandardEpisode = fallback
			case "dailyEpisode":
				out.DailyEpisode = fallback
			case "animeEpisode":
				out.AnimeEpisode = fallback
			}
			warnings = append(warnings, NamingWarning{
				Field:   field,
				Action:  "fallback",
				Message: fmt.Sprintf("fell back to ArrGo default because normalized template failed validation (%s)", msg),
			})
		}
	}

	return out, warnings
}

// NormalizeNamingField normalizes a single Radarr/Sonarr naming template field,
// returning an ArrGo-valid template and per-token warnings.
func NormalizeNamingField(field, raw string) (string, []NamingWarning) {
	var warnings []NamingWarning
	s := strings.TrimSpace(raw)
	if s == "" {
		fallback := defaultNamingFieldValue(field)
		warnings = append(warnings, NamingWarning{
			Field:   field,
			Action:  "fallback",
			Message: "empty template replaced with ArrGo default",
		})
		return fallback, warnings
	}

	if strings.ContainsAny(s, "/\\\x00") {
		s = strings.ReplaceAll(s, "\x00", "")
		s = strings.ReplaceAll(s, "/", " - ")
		s = strings.ReplaceAll(s, "\\", " - ")
		warnings = append(warnings, NamingWarning{
			Field:   field,
			Action:  "adapted",
			Message: "replaced path separators (/ or \\) with '-' so template stays a single path segment",
		})
	}

	tokens, allowPadded := allowedNamingTokensForField(field)

	var skeleton strings.Builder
	var keptTokens []string
	i := 0
	for i < len(s) {
		switch s[i] {
		case '}':
			warnings = append(warnings, NamingWarning{
				Field:   field,
				Token:   "}",
				Action:  "adapted",
				Message: "removed unmatched closing brace '}'",
			})
			i++
		case '{':
			depth, end := 0, -1
			for j := i; j < len(s); j++ {
				if s[j] == '{' {
					depth++
				} else if s[j] == '}' {
					depth--
					if depth == 0 {
						end = j
						break
					}
				}
			}
			if end < 0 {
				warnings = append(warnings, NamingWarning{
					Field:   field,
					Token:   "{",
					Action:  "adapted",
					Message: "removed unmatched opening brace '{'",
				})
				i++
				continue
			}

			body := s[i+1 : end]
			replacement, w := normalizeNamingToken(field, body, tokens, allowPadded)
			if w != nil {
				warnings = append(warnings, *w)
			}
			if replacement != "" {
				fmt.Fprintf(&skeleton, "\x00%d\x00", len(keptTokens))
				keptTokens = append(keptTokens, replacement)
			}
			i = end + 1
		default:
			skeleton.WriteByte(s[i])
			i++
		}
	}

	cleaned := cleanNamingSkeleton(skeleton.String())
	for idx, tok := range keptTokens {
		cleaned = strings.Replace(cleaned, "\x00"+strconv.Itoa(idx)+"\x00", tok, 1)
	}
	cleaned = strings.TrimSpace(cleaned)

	if cleaned == "" || !validateSingleNamingField(field, cleaned) {
		fallback := defaultNamingFieldValue(field)
		warnings = append(warnings, NamingWarning{
			Field:   field,
			Action:  "fallback",
			Message: "no supported tokens remained after normalization; using ArrGo default",
		})
		return fallback, warnings
	}

	return cleaned, warnings
}

func normalizeNamingToken(field, body string, allowed map[string]string, allowPadded bool) (string, *NamingWarning) {
	name := strings.TrimLeftFunc(body, namingNotAlnum)
	prefix := body[:len(body)-len(name)]
	name = strings.TrimRightFunc(name, func(r rune) bool { return namingNotAlnum(r) && r != '}' })
	suffix := body[len(prefix)+len(name):]
	lower := strings.ToLower(name)

	// 1. Exact ArrGo match (including padded season/episode/absolute tokens).
	if _, ok := allowed[lower]; ok || (allowPadded && namingPaddedRe.MatchString(lower)) {
		return "{" + body + "}", nil
	}

	// 2. Strip text truncation suffix like ":90" or ":-90".
	candidate := lower
	truncated := false
	if m := namingTruncateRe.FindStringSubmatch(candidate); m != nil && !(allowPadded && namingPaddedRe.MatchString(candidate)) {
		candidate = strings.TrimSpace(m[1])
		truncated = true
		if canonical, ok := allowed[candidate]; ok {
			return "{" + prefix + canonical + suffix + "}", &NamingWarning{
				Field:   field,
				Token:   "{" + body + "}",
				Action:  "adapted",
				Message: fmt.Sprintf("removed truncation suffix from {%s}; mapped to {%s}", body, prefix+canonical+suffix),
			}
		}
	}

	// 3. Normalize separator characters (., _, -) and check direct matches + aliases.
	spaceNorm := normalizeTokenSeparators(candidate)
	if canonical, ok := allowed[spaceNorm]; ok {
		return "{" + prefix + canonical + suffix + "}", &NamingWarning{
			Field:   field,
			Token:   "{" + body + "}",
			Action:  "adapted",
			Message: fmt.Sprintf("adapted {%s} to {%s}", body, prefix+canonical+suffix),
		}
	}
	if aliasTarget, ok := namingTokenAliases[candidate]; ok {
		if _, valid := allowed[strings.ToLower(aliasTarget)]; valid {
			return "{" + prefix + aliasTarget + suffix + "}", &NamingWarning{
				Field:   field,
				Token:   "{" + body + "}",
				Action:  "adapted",
				Message: fmt.Sprintf("adapted {%s} to {%s}", body, prefix+aliasTarget+suffix),
			}
		}
	}
	if aliasTarget, ok := namingTokenAliases[spaceNorm]; ok {
		if _, valid := allowed[strings.ToLower(aliasTarget)]; valid {
			return "{" + prefix + aliasTarget + suffix + "}", &NamingWarning{
				Field:   field,
				Token:   "{" + body + "}",
				Action:  "adapted",
				Message: fmt.Sprintf("adapted {%s} to {%s}", body, prefix+aliasTarget+suffix),
			}
		}
	}

	// 4. Unsupported token: drop cleanly and emit a per-token warning.
	reason := fmt.Sprintf("unsupported token {%s} is not supported by ArrGo and was dropped", body)
	if truncated {
		reason = fmt.Sprintf("unsupported token {%s} (even without truncation suffix) was dropped", body)
	}
	return "", &NamingWarning{
		Field:   field,
		Token:   "{" + body + "}",
		Action:  "dropped",
		Message: reason,
	}
}

func normalizeTokenSeparators(s string) string {
	// Keep nested ID braces intact for alias lookups like tmdbid-{tmdbid}.
	if strings.ContainsAny(s, "{}") {
		return s
	}
	r := strings.NewReplacer(".", " ", "_", " ", "-", " ")
	return strings.Join(strings.Fields(r.Replace(s)), " ")
}

func namingNotAlnum(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

func cleanNamingSkeleton(s string) string {
	for prev := ""; prev != s; {
		prev = s
		s = namingEmptyBracketsRe.ReplaceAllString(s, "")
		s = namingOpenBracketRe.ReplaceAllString(s, "$1")
		s = namingCloseBracketRe.ReplaceAllString(s, "$1")
		s = namingRepeatedDotRe.ReplaceAllString(s, ".")
		s = namingSpacesRe.ReplaceAllString(s, " ")
		s = namingRepeatedDashRe.ReplaceAllString(s, "-")
		s = strings.Trim(s, " -.")
	}
	return s
}

func validateSingleNamingField(field, value string) bool {
	cfg := naming.Default()
	switch field {
	case "movieFolder":
		cfg.MovieFolder = value
	case "movieFile":
		cfg.MovieFile = value
	case "seriesFolder":
		cfg.SeriesFolder = value
	case "seasonFolder":
		cfg.SeasonFolder = value
	case "standardEpisode":
		cfg.StandardEpisode = value
	case "dailyEpisode":
		cfg.DailyEpisode = value
	case "animeEpisode":
		cfg.AnimeEpisode = value
	default:
		return false
	}
	return cfg.Validate() == nil
}

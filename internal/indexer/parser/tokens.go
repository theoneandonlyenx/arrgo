package parser

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

type tokenAlt struct {
	value     string
	pattern   string
	ambiguous bool
}

type tokenHit struct {
	value     string
	ambiguous bool
	start     int
	end       int
}

type tokenFamily struct {
	re   *regexp.Regexp
	alts []tokenAlt
}

func newFamily(alts ...tokenAlt) tokenFamily {
	parts := make([]string, len(alts))
	for i, alt := range alts {
		parts[i] = "(" + alt.pattern + ")"
	}
	return tokenFamily{re: regexp.MustCompile(`(?i)\b(?:` + strings.Join(parts, "|") + `)\b`), alts: alts}
}

func (f tokenFamily) hits(s string) []tokenHit {
	var out []tokenHit
	for _, m := range f.re.FindAllStringSubmatchIndex(s, -1) {
		for i, alt := range f.alts {
			if m[2+2*i] >= 0 {
				out = append(out, tokenHit{value: alt.value, ambiguous: alt.ambiguous, start: m[0], end: m[1]})
				break
			}
		}
	}
	return out
}

func (f tokenFamily) first(s string) string {
	if hits := f.hits(s); len(hits) > 0 {
		return hits[0].value
	}
	return ""
}

func (f tokenFamily) matchesWhole(s string) bool {
	loc := f.re.FindStringIndex(s)
	return loc != nil && loc[0] == 0 && loc[1] == len(s)
}

const (
	sourceCAM       = "CAM"
	sourceTS        = "TS"
	sourceTC        = "TC"
	sourceSCR       = "SCR"
	sourceR5        = "R5"
	sourceWorkprint = "WORKPRINT"
)

var (
	resolutionFamily = newFamily(
		tokenAlt{value: "explicit", pattern: `(?:4320|2160|1080|720|576|540|480|360)[pi]`},
		tokenAlt{value: "2160p", pattern: `4k|uhd`},
		tokenAlt{value: "dimension", pattern: `\d{3,4}x\d{3,4}`},
	)

	sourceFamily = newFamily(
		tokenAlt{value: "", pattern: `video[ ._-]?ts`},
		tokenAlt{value: "Remux", pattern: `(?:bd[ ._-]?)?remux`},
		tokenAlt{value: sourceSCR, pattern: `(?:bd|dvd)[ ._-]?scr|screener`},
		tokenAlt{value: sourceSCR, pattern: `scr`, ambiguous: true},
		tokenAlt{value: "BluRay", pattern: `blu[ ._-]?ray|bd[ ._-]?rip|br[ ._-]?rip|hd[ ._-]?dvd`},
		tokenAlt{value: "BluRay", pattern: `bd`, ambiguous: true},
		tokenAlt{value: "WEBRip", pattern: `web[ ._-]?dl[ ._-]?rip|web[ ._-]?rip`},
		tokenAlt{value: "WEB-DL", pattern: `web[ ._-]?dl`},
		tokenAlt{value: "WEB-DL", pattern: `web`, ambiguous: true},
		tokenAlt{value: "HDTV", pattern: `hdtv(?:[ ._-]?rip)?|pdtv|sdtv|dsr|tv[ ._-]?rip`},
		tokenAlt{value: sourceTS, pattern: `pre[ ._-]?dvd|pdvd`},
		tokenAlt{value: "DVD", pattern: `dvd[ ._-]?rip|dvd[ ._-]?r|dvd`},
		tokenAlt{value: "HDRip", pattern: `hd[ ._-]?rip`},
		tokenAlt{value: sourceCAM, pattern: `h[dq][ ._-]?cam(?:[ ._-]?rip)?|cam[ ._-]?rip`},
		tokenAlt{value: sourceCAM, pattern: `cam`, ambiguous: true},
		tokenAlt{value: sourceTS, pattern: `h[dq][ ._-]?ts|(?:hd[ ._-]?)?telesync`},
		tokenAlt{value: sourceTS, pattern: `ts`, ambiguous: true},
		tokenAlt{value: sourceTC, pattern: `h[dq][ ._-]?tc(?:[ ._-]?rip)?|(?:hd[ ._-]?)?telecine`},
		tokenAlt{value: sourceTC, pattern: `tc`, ambiguous: true},
		tokenAlt{value: sourceR5, pattern: `r5`, ambiguous: true},
		tokenAlt{value: sourceWorkprint, pattern: `workprint`},
		tokenAlt{value: sourceWorkprint, pattern: `wp`, ambiguous: true},
	)

	codecFamily = newFamily(
		tokenAlt{value: "x264", pattern: `[xh][ ._-]?264|avc`},
		tokenAlt{value: "x265", pattern: `[xh][ ._-]?265|hevc`},
		tokenAlt{value: "AV1", pattern: `av1`},
		tokenAlt{value: "XviD", pattern: `xvid`},
		tokenAlt{value: "DivX", pattern: `divx`},
		tokenAlt{value: "MPEG2", pattern: `mpeg[ ._-]?2`},
		tokenAlt{value: "VP9", pattern: `vp9`},
		tokenAlt{value: "VC1", pattern: `vc[ ._-]?1`},
	)

	audioFamily = newFamily(
		tokenAlt{value: "DTS-HD", pattern: `dts[ ._-]?hd(?:[ ._-]?ma)?`},
		tokenAlt{value: "DTS", pattern: `dts(?:[ ._-]?(?:x|es))?`},
		tokenAlt{value: "TRUEHD", pattern: `true[ ._-]?hd`},
		tokenAlt{value: "ATMOS", pattern: `atmos`},
		tokenAlt{value: "EAC3", pattern: `e[ ._-]?ac[ ._-]?3|ddp(?:[ ._]?\d[ ._]?\d)?`},
		tokenAlt{value: "AC3", pattern: `ac3|dd(?:[ ._]?\d[ ._]?\d)?`},
		tokenAlt{value: "AAC", pattern: `aac(?:[ ._]?\d[ ._]?\d)?`},
		tokenAlt{value: "FLAC", pattern: `flac(?:[ ._]?\d[ ._]?\d)?`},
		tokenAlt{value: "LPCM", pattern: `l?pcm`},
		tokenAlt{value: "OPUS", pattern: `opus`},
		tokenAlt{value: "MP3", pattern: `mp3`},
	)

	sourcePriority = []string{"Remux", "BluRay", "WEB-DL", "WEBRip", "HDTV", "DVD", "HDRip"}
	preRetail      = map[string]bool{sourceCAM: true, sourceTS: true, sourceTC: true, sourceSCR: true, sourceR5: true, sourceWorkprint: true}

	explicitResolutionRe = regexp.MustCompile(`\d+`)
	dimensionRe          = regexp.MustCompile(`(?i)^(\d+)x(\d+)$`)

	rawDiscRe     = regexp.MustCompile(`(?i)\b(?:bdmv|iso|video[ ._-]?ts|complete[ ._-]?(?:uhd[ ._-]?)?blu[ ._-]?ray)\b`)
	tenBitRe      = regexp.MustCompile(`(?i)\b(?:10[ ._-]?bit|hi10p?|main10)\b`)
	properRe      = regexp.MustCompile(`(?i)\bproper\b`)
	realProperRe  = regexp.MustCompile(`(?i)\breal[ ._-]?proper\b`)
	repackRe      = regexp.MustCompile(`(?i)\brepack\b`)
	reripRe       = regexp.MustCompile(`(?i)\brerip\b`)
	versionRe     = regexp.MustCompile(`(?i)\b\d{1,4}v(\d)\b`)
	threeDRe      = regexp.MustCompile(`(?i)\b(?:3d|3-d|h?sbs|h-sbs|hou|h-ou|half[ ._-]?(?:ou|sbs))\b`)
	hdrRe         = regexp.MustCompile(`(?i)\b(?:hdr10\+?|hdr10plus|hdr|hlg)\b`)
	dvRe          = regexp.MustCompile(`(?i)\b(?:dv|dovi|dolby[ ._-]?vision)\b`)
	sampleRe      = regexp.MustCompile(`(?i)\bsample\b`)
	trailerRe     = regexp.MustCompile(`(?i)\b(?:trailer|teaser)\b`)
	hardcodedRe   = regexp.MustCompile(`(?i)\b(?:hc|hardcoded|hardsub(?:s|bed)?|korsub(?:s|bed)?)\b`)
	upscaledRe    = regexp.MustCompile(`(?i)\b(?:upscaled?|ai[ ._-]?enhanced|rife|regrade)\b`)
	subsOnlyRe    = regexp.MustCompile(`(?i)\b(?:subbed|vostfr|subfrench)\b`)
	dubbedRe      = regexp.MustCompile(`(?i)\b(?:dubbed|dub|dubbing|dublado|lektor|truefrench|[a-z]{2,3}dub)\b`)
	editionRe     = regexp.MustCompile(`(?i)\b(extended|director'?s?[ ._-]?cut|final[ ._-]?cut|unrated|uncut|theatrical|remastered|anniversary|collector'?s?|ultimate|special[ ._-]?edition|criterion|imax)\b`)
	bracketTagRe  = regexp.MustCompile(`\[[^\[\]]*\]`)
	subtitleWords = map[string]bool{"sub": true, "subs": true, "esub": true, "esubs": true, "msub": true, "msubs": true, "subtitle": true, "subtitles": true}
)

var languageNames = map[string]string{
	"english": "English", "nordic": "Nordic", "german": "German", "french": "French", "truefrench": "French",
	"spanish": "Spanish", "castellano": "Spanish", "latino": "Spanish", "italian": "Italian",
	"portuguese": "Portuguese", "brazilian": "Portuguese", "russian": "Russian", "hindi": "Hindi",
	"tamil": "Tamil", "telugu": "Telugu", "malayalam": "Malayalam", "kannada": "Kannada", "bengali": "Bengali",
	"japanese": "Japanese", "korean": "Korean", "chinese": "Chinese", "swedish": "Swedish", "danish": "Danish",
	"norwegian": "Norwegian", "finnish": "Finnish", "dutch": "Dutch", "polish": "Polish", "czech": "Czech",
	"hungarian": "Hungarian", "turkish": "Turkish", "arabic": "Arabic", "hebrew": "Hebrew",
	"ukrainian": "Ukrainian", "thai": "Thai", "vietnamese": "Vietnamese", "indonesian": "Indonesian",
	"greek": "Greek", "romanian": "Romanian",
}

var dubLanguages = map[string]string{"dublado": "Portuguese", "lektor": "Polish"}

var languageCodes = map[string]string{
	"ENG": "English", "GER": "German", "DEU": "German", "FRE": "French", "FRA": "French", "VFF": "French",
	"VFQ": "French", "VF2": "French", "SPA": "Spanish", "ESP": "Spanish", "ITA": "Italian", "POR": "Portuguese",
	"RUS": "Russian", "HIN": "Hindi", "TAM": "Tamil", "TEL": "Telugu", "MAL": "Malayalam", "KAN": "Kannada",
	"BEN": "Bengali", "JPN": "Japanese", "JAP": "Japanese", "KOR": "Korean", "CHI": "Chinese", "CHN": "Chinese",
	"SWE": "Swedish", "DAN": "Danish", "NOR": "Norwegian", "FIN": "Finnish", "DUT": "Dutch", "NLD": "Dutch",
	"NL": "Dutch", "POL": "Polish", "PL": "Polish", "CZE": "Czech", "HUN": "Hungarian", "TUR": "Turkish",
	"ARA": "Arabic", "HEB": "Hebrew", "UKR": "Ukrainian", "THA": "Thai", "VIE": "Vietnamese", "IND": "Indonesian",
}

func qualityStart(body string) int {
	start := len(body)
	for _, family := range []tokenFamily{resolutionFamily, sourceFamily, codecFamily} {
		for _, hit := range family.hits(body) {
			if hit.start > 0 && !hit.ambiguous && hit.value != "" && hit.start < start {
				start = hit.start
			}
		}
	}
	for _, loc := range bracketTagRe.FindAllStringIndex(body, -1) {
		if loc[0] > 0 && loc[0] < start && hasQualityToken(body[loc[0]:loc[1]]) && !yearRe.MatchString(body[loc[0]:loc[1]]) {
			return loc[0]
		}
	}
	return start
}

func hasQualityToken(s string) bool {
	for _, family := range []tokenFamily{resolutionFamily, sourceFamily, codecFamily} {
		for _, hit := range family.hits(s) {
			if hit.value != "" {
				return true
			}
		}
	}
	return false
}

func unambiguousQualityStart(body string, from int) int {
	start := len(body)
	for _, family := range []tokenFamily{resolutionFamily, sourceFamily, codecFamily, audioFamily} {
		for _, hit := range family.hits(body) {
			if hit.start >= from && !hit.ambiguous && hit.value != "" && hit.start < start {
				start = hit.start
			}
		}
	}
	return start
}

func onlyQualityWords(s string) bool {
	for _, re := range []*regexp.Regexp{sourceFamily.re, codecFamily.re, audioFamily.re, rawDiscRe, tenBitRe, realProperRe, properRe, repackRe, reripRe, threeDRe, hdrRe, dvRe, sampleRe, trailerRe, hardcodedRe, upscaledRe, subsOnlyRe, dubbedRe, editionRe} {
		s = re.ReplaceAllString(s, " ")
	}
	for _, word := range strings.FieldsFunc(s, notAlphanumeric) {
		lower := strings.ToLower(word)
		if languageOf(strings.ToUpper(word)) == "" && !subtitleWords[lower] && lower != "multi" && lower != "dual" && lower != "dl" && lower != "audio" {
			return false
		}
	}
	return true
}

func isQualityToken(s string) bool {
	for _, family := range []tokenFamily{resolutionFamily, sourceFamily, codecFamily, audioFamily} {
		if family.matchesWhole(s) {
			return true
		}
	}
	return false
}

func readMedia(p *ParsedRelease, q string) {
	best := len(sourcePriority)
	for _, hit := range sourceFamily.hits(q) {
		if preRetail[hit.value] && !p.PreRetail {
			p.PreRetail = true
			p.Source = hit.value
		} else if rank := slices.Index(sourcePriority, hit.value); rank >= 0 && rank < best && !p.PreRetail {
			best = rank
			p.Source = hit.value
		}
	}
	p.Codec = codecFamily.first(q)
	p.Audio = audioFamily.first(q)
	p.Resolution = readResolution(q)
	if p.Resolution == "" && (p.Source == "DVD" || p.Codec == "XviD" || p.Codec == "DivX") {
		p.Resolution = "480p"
	}
}

func readResolution(q string) string {
	byKind := map[string]string{}
	for _, hit := range resolutionFamily.hits(q) {
		if _, seen := byKind[hit.value]; !seen {
			byKind[hit.value] = q[hit.start:hit.end]
		}
	}
	if text, ok := byKind["explicit"]; ok {
		return explicitResolutionRe.FindString(text) + "p"
	}
	if _, ok := byKind["2160p"]; ok {
		return "2160p"
	}
	if text, ok := byKind["dimension"]; ok {
		return dimensionResolution(text)
	}
	return ""
}

func dimensionResolution(text string) string {
	m := dimensionRe.FindStringSubmatch(text)
	width, _ := strconv.Atoi(m[1])
	height, _ := strconv.Atoi(m[2])
	switch width {
	case 3840:
		return "2160p"
	case 1920:
		return "1080p"
	case 1280:
		return "720p"
	case 720, 704, 640:
		return "480p"
	}
	nearest := 480
	for _, tier := range []int{2160, 1080, 720} {
		if abs(height-tier) < abs(height-nearest) {
			nearest = tier
		}
	}
	return strconv.Itoa(nearest) + "p"
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func readFlags(p *ParsedRelease, q string) {
	p.IsRawDisc = rawDiscRe.MatchString(q)
	p.Is10Bit = tenBitRe.MatchString(q)
	p.IsProper = properRe.MatchString(q)
	p.IsRepack = repackRe.MatchString(q)
	p.Revision = 1
	if p.IsProper || p.IsRepack || reripRe.MatchString(q) {
		p.Revision = 2
	}
	if realProperRe.MatchString(q) {
		p.Revision = 3
	}
	if m := versionRe.FindStringSubmatch(q); m != nil {
		if v, _ := strconv.Atoi(m[1]); v > p.Revision {
			p.Revision = v
		}
	}
	p.Is3D = threeDRe.MatchString(q)
	p.IsHDR = hdrRe.MatchString(q)
	p.IsDV = dvRe.MatchString(q)
	p.IsSample = sampleRe.MatchString(q)
	p.IsTrailer = trailerRe.MatchString(q)
	p.HardcodedSubs = hardcodedRe.MatchString(q)
	p.IsUpscaled = upscaledRe.MatchString(q)
	p.HasSubsOnly = subsOnlyRe.MatchString(q)
	p.IsDubbed = dubbedRe.MatchString(q)
	if m := editionRe.FindStringSubmatch(q); m != nil {
		p.Edition = strings.ToLower(m[1])
	}
}

func readLanguages(p *ParsedRelease, q string) {
	q = bracketTagRe.ReplaceAllStringFunc(q, func(tag string) string {
		if isLanguageList(tag) {
			return strings.ToUpper(tag)
		}
		return tag
	})
	inSubs := false
	previous, previousDub := "", false
	tokens := strings.FieldsFunc(q, notAlphanumeric)
	for i, token := range tokens {
		lower := strings.ToLower(token)
		language := languageOf(token)
		if dub := dubbedRe.MatchString(token); dub || lower == "md" && (previous != "" || previousDub || i+1 < len(tokens) && (dubbedRe.MatchString(tokens[i+1]) || languageOf(tokens[i+1]) != "")) {
			p.IsDubbed = true
			if name, ok := dubLanguages[lower]; ok {
				language = name
			} else if strings.HasSuffix(lower, "dub") {
				language = languageOf(strings.ToUpper(strings.TrimSuffix(lower, "dub")))
			}
			if language != "" {
				p.Languages = appendUnique(p.Languages, language)
			}
			inSubs = false
			if language != "" {
				previous = language
			}
			previousDub = true
			continue
		}
		previousDub = false
		switch {
		case subtitleWords[lower]:
			inSubs = true
			if strings.HasPrefix(lower, "esub") {
				p.SubtitleLanguages = appendUnique(p.SubtitleLanguages, "English")
			}
		case lower == "multi" || lower == "dual":
			p.IsMultiLang = true
			p.Languages = appendUnique(p.Languages, "Multi")
			inSubs = false
		case lower == "dl" && previous == "German":
			p.IsMultiLang = true
		case language == "":
			inSubs = false
		case inSubs:
			p.SubtitleLanguages = appendUnique(p.SubtitleLanguages, language)
		default:
			p.Languages = appendUnique(p.Languages, language)
		}
		previous = language
	}
	for _, language := range p.Languages {
		if language == "Multi" {
			p.Language = "Multi"
			return
		}
	}
	if len(p.Languages) > 0 {
		p.Language = p.Languages[0]
	}
}

func languageOf(token string) string {
	if name, ok := languageNames[strings.ToLower(token)]; ok {
		return name
	}
	scene := strings.ReplaceAll(token, "i", "I")
	if code, ok := languageCodes[scene]; ok {
		return code
	}
	// Scene names also mix case ("EnG"). Two or more capitals keep title words
	// such as "Ben" or "Pol" from reading as language codes.
	if upperCount(token) >= 2 {
		if code, ok := languageCodes[strings.ToUpper(token)]; ok {
			return code
		}
	}
	return ""
}

func upperCount(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsUpper(r) {
			n++
		}
	}
	return n
}

func isLanguageList(tag string) bool {
	tokens := strings.FieldsFunc(tag, notAlphanumeric)
	for _, token := range tokens {
		if languageOf(strings.ToUpper(token)) == "" {
			return false
		}
	}
	return len(tokens) > 0
}

func notAlphanumeric(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsNumber(r)
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

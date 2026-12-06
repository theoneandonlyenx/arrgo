package parser

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type yearToken struct {
	year   int
	start  int
	paren  bool
	usable bool
}

var (
	textNoise         = strings.NewReplacer("\u00c2\u00a0", " ", "\u00a0", " ", "\u202f", " ", "\u2007", " ", "\u200b", "", "\ufeff", "", "_", " ")
	containerRe       = regexp.MustCompile(`(?i)[ .](?:mkv|mp4|avi|m4v|webm|ts|wmv)$`)
	leadingJunkRe     = regexp.MustCompile(`(?i)^(?:【[^】]*】|\[[^\[\]]*(?:www\.|https?://)[^\[\]]*\]|18\+(?:[ ._-]|$))`)
	sitePrefixRe      = regexp.MustCompile(`(?i)^(?:\[\s*(?:www\.)?[a-z0-9-]+(?:\.[a-z0-9-]+)*\.[a-z]{2,}\s*\]\s*-?\s*|www\.[a-z0-9-]+(?:\.[a-z0-9-]+)*\.[a-z]{2,}\s+-\s+)`)
	leadingTagRe      = regexp.MustCompile(`^\[([^\[\]]+)\]\s*`)
	trailingTagRe     = regexp.MustCompile(`\s*\[[^\[\]]*\]\s*$`)
	dashGroupRe       = regexp.MustCompile(`(?:-|\s-\s)([A-Za-z0-9]+)$`)
	wordBeforeRe      = regexp.MustCompile(`[A-Za-z0-9]+$`)
	notGroupRe        = regexp.MustCompile(`(?i)^(?:\d+|[se]\d+(?:e\d+)*)$`)
	tagGroupRe        = regexp.MustCompile(`(?i)^\s*([a-z][a-z0-9]*)[ .](?:mx|am|ag|lt|bz|pm|to|me|se|com|org|net)\s*$`)
	yearRe            = regexp.MustCompile(`\b(?:19|20)\d{2}\b`)
	akaRe             = regexp.MustCompile(`(?i)[ .]aka[ .]| / | \| `)
	multiSpaceRegex   = regexp.MustCompile(`\s+`)
	trailingEditionRe = regexp.MustCompile(`(?i)(?:\s+the)?\s+(?:final cut|directors?(?: s)? cut|extended(?: cut| edition)?|unrated|uncut|theatrical(?: cut)?|remastered|special edition|ultimate edition|anniversary edition|collectors?(?: s)? edition|criterion(?: collection)?|imax(?: edition)?)$`)
)

func splitPath(path string) []string {
	var segments []string
	start := 0
	for i := 0; i < len(path); i++ {
		if path[i] != '/' && path[i] != '\\' {
			continue
		}
		if i > 0 && i+1 < len(path) && path[i-1] == ' ' && path[i+1] == ' ' {
			continue
		}
		segments = append(segments, path[start:i])
		start = i + 1
	}
	return append(segments, path[start:])
}

func preClean(name string) string {
	name = strings.TrimSpace(textNoise.Replace(name))
	name = containerRe.ReplaceAllString(name, "")
	name = strings.TrimLeft(name, "- \t")
	for loc := leadingJunkRe.FindStringIndex(name); loc != nil; loc = leadingJunkRe.FindStringIndex(name) {
		name = strings.TrimLeft(name[loc[1]:], "-. \t")
	}
	name = sitePrefixRe.ReplaceAllString(name, "")
	return strings.TrimSpace(strings.TrimLeft(name, "- \t"))
}

func splitGroup(name string) (group, body string) {
	if m := leadingTagRe.FindStringSubmatchIndex(name); m != nil {
		return strings.TrimSpace(name[m[2]:m[3]]), name[m[1]:]
	}
	tagsStart := len(name)
	for {
		loc := trailingTagRe.FindStringIndex(name[:tagsStart])
		if loc == nil {
			break
		}
		tagsStart = loc[0]
	}
	core := name[:tagsStart]
	if m := dashGroupRe.FindStringSubmatchIndex(core); m != nil && isGroupName(core, m[0], core[m[2]:m[3]]) {
		return core[m[2]:m[3]], core[:m[0]] + name[tagsStart:]
	}
	tags := bracketTagRe.FindAllString(name[tagsStart:], -1)
	for i := len(tags) - 1; i >= 0; i-- {
		content := strings.Trim(tags[i], "[]")
		if m := tagGroupRe.FindStringSubmatch(content); m != nil && !isQualityToken(m[1]) && languageOf(strings.ToUpper(m[1])) == "" {
			return m[1], name
		}
	}
	return "", name
}

func isGroupName(core string, dash int, group string) bool {
	if notGroupRe.MatchString(group) || isQualityToken(group) || !startsQualityRegion(core[:dash]) {
		return false
	}
	if core[dash] == '-' {
		if before := wordBeforeRe.FindString(core[:dash]); before != "" && isQualityToken(before+"-"+group) {
			return false
		}
	}
	return true
}

func startsQualityRegion(prefix string) bool {
	if qualityStart(prefix) < len(prefix) || yearRe.MatchString(prefix) {
		return true
	}
	dates := airDates(prefix)
	return (&ParsedRelease{}).readNumbering(prefix, len(prefix), yearTokens(prefix, dates), dates) != nil
}

func yearTokens(body string, dates [][]int) []yearToken {
	var years []yearToken
	for _, loc := range yearRe.FindAllStringIndex(body, -1) {
		if insideAny(loc[0], dates) {
			continue
		}
		year, _ := strconv.Atoi(body[loc[0]:loc[1]])
		paren := loc[0] > 0 && loc[1] < len(body) && strings.ContainsRune("([", rune(body[loc[0]-1])) && strings.ContainsRune(")]", rune(body[loc[1]]))
		years = append(years, yearToken{year: year, start: loc[0], paren: paren, usable: cleanTitle(body[:loc[0]]) != ""})
	}
	return years
}

func insideAny(pos int, spans [][]int) bool {
	for _, span := range spans {
		if pos >= span[0] && pos < span[1] {
			return true
		}
	}
	return false
}

func preferredYear(years []yearToken, boundary int, marker []int) *yearToken {
	for i := range years {
		if years[i].paren && years[i].usable && (marker == nil || years[i].start < marker[0]) {
			return &years[i]
		}
	}
	var preferred *yearToken
	for i := range years {
		if years[i].usable && years[i].start < boundary {
			preferred = &years[i]
		}
	}
	return preferred
}

func titleCandidates(body string, years []yearToken, preferred *yearToken, boundary, regionStart int) ([]TitleYear, []string) {
	var raw []string
	var candidates []TitleYear
	add := func(text string, year int) {
		title := cleanTitle(firstAKA(text))
		if title == "" {
			return
		}
		for _, existing := range candidates {
			if existing.Title == title && existing.Year == year {
				return
			}
		}
		raw = append(raw, text)
		candidates = append(candidates, TitleYear{Title: title, Year: year})
	}
	if preferred == nil {
		add(body[:regionStart], 0)
	} else {
		add(body[:min(preferred.start, regionStart)], preferred.year)
		if latin := latinRunBefore(body[:min(preferred.start, regionStart)]); latin != "" {
			add(latin, preferred.year)
		}
		if end := preferred.start + 4; len(years) == 1 && end <= boundary && cleanTitle(body[end:boundary]) == "" && !akaRe.MatchString(bracketTagRe.ReplaceAllString(body[:end], " ")) {
			add(body[:boundary], 0)
		}
	}
	for _, y := range years {
		if y.usable && y.start < boundary && (preferred == nil || y.start != preferred.start) {
			add(body[:y.start], y.year)
		}
	}
	for _, c := range candidates {
		if loc := trailingEditionRe.FindStringIndex(c.Title); loc != nil && loc[0] > 0 {
			add(c.Title[:loc[0]], c.Year)
		}
	}
	var alts []string
	if len(raw) > 0 {
		for _, part := range akaRe.Split(bracketTagRe.ReplaceAllString(raw[0], " "), -1)[1:] {
			if alt := cleanTitle(part); alt != "" {
				alts = append(alts, alt)
			}
		}
	}
	return candidates, alts
}

func firstAKA(text string) string {
	return akaRe.Split(bracketTagRe.ReplaceAllString(text, " "), 2)[0]
}

func latinRunBefore(text string) string {
	words := strings.Fields(cleanTitle(firstAKA(text)))
	start := len(words)
	for start > 0 && isLatinWord(words[start-1]) {
		start--
	}
	if start == 0 || start == len(words) || !strings.ContainsFunc(words[start-1], unicode.IsLetter) {
		return ""
	}
	return strings.Join(words[start:], " ")
}

func isLatinWord(word string) bool {
	latin := false
	for _, r := range word {
		if unicode.IsLetter(r) && !unicode.Is(unicode.Latin, r) {
			return false
		}
		latin = latin || unicode.Is(unicode.Latin, r)
	}
	return latin
}

func cleanTitle(text string) string {
	text = normalizePunctuation(bracketTagRe.ReplaceAllString(strings.ReplaceAll(text, "&", " and "), " "))
	return strings.TrimSpace(multiSpaceRegex.ReplaceAllString(text, " "))
}

package parser

import (
	"regexp"
	"strconv"
	"time"
)

var (
	seasonEpisodeRe      = regexp.MustCompile(`(?i)\bS(\d{1,4})[ ._-]?E(\d{1,4})((?:E\d{1,4})*)(?:\s*-\s*E?(\d{1,4}))?\b`)
	seasonEpisodeWordsRe = regexp.MustCompile(`(?i)\bSeason[ ._-]?(\d{1,4})[ ._-]?(?:Episode|Ep)[ ._-]?(\d{1,4})\b`)
	repeatedEpisodeRe    = regexp.MustCompile(`(?i)E(\d{1,4})`)
	seasonXEpisodeRe     = regexp.MustCompile(`(?i)\b(\d{1,2})x(\d{1,3})(?:-(\d{1,3}))?\b`)
	multiSeasonRe        = regexp.MustCompile(`(?i)\bS(\d{1,4})(?:-S?|[ ._]to[ ._]S?)(\d{1,4})\b|\bSeasons?[ ._-]?(\d{1,2})(?:-|[ ._]to[ ._])(\d{1,2})\b`)
	completeSeriesRe     = regexp.MustCompile(`(?i)\b(?:the[ ._-]?)?(?:complete[ ._-]?(?:series|collection)|full[ ._-]?series|all[ ._-]?seasons)\b|\bint[eé]grale\b`)
	animeSeasonEpisodeRe = regexp.MustCompile(`(?i)\bS(\d{1,2}) - (\d{1,4})(?:v\d)?\b`)
	seasonPackRe         = regexp.MustCompile(`(?i)\b(?:S(\d{1,4})|(?:Season|Saison|Temporada|Series)[ ._-]?(\d{1,2}))\b`)
	dailyDateRe          = regexp.MustCompile(`\b((?:19|20)\d{2})[ ._-]?(\d{2})[ ._-]?(\d{2})\b`)
	absoluteRangeRe      = regexp.MustCompile(`(?i) - (\d{1,4})(?:v\d)?\s*[-~]\s*(\d{1,4})(?:v\d)?\b|\b(\d{1,4})\s*~\s*(\d{1,4})\b|\b(?:Episodes?|Ep|E)[ ._-]?(\d{1,4})\s*-\s*(?:Ep?[ ._-]?)?(\d{1,4})\b|(?:^|[ .])(\d{1,4})-(\d{1,4})(?:[ .]|$)`)
	cjkEpisodeRe         = regexp.MustCompile(`第(\d{1,4})[集话話]`)
	absoluteEpisodeRe    = regexp.MustCompile(`(?i) - (\d{1,4})(?:v\d)?\b|\b(?:Episode|Ep)[ ._-]?(\d{1,4})(?:v\d)?\b|\bE(\d{1,4})(?:v\d)?\b`)
	seasonDotEpisodeRe   = regexp.MustCompile(`\b(\d{1,2})\.(\d{1,3})(?:-(\d{1,3}))?\b`)
	followingYearRe      = regexp.MustCompile(`^\s*[(\[](?:19|20)\d{2}[)\]]`)
	trailingAbsoluteRe   = regexp.MustCompile(`[ .-](\d{2,4})[ .-]*$`)
	audioChannels        = map[string]bool{"1.0": true, "2.0": true, "2.1": true, "5.1": true, "6.1": true, "7.1": true}
)

func airDates(body string) [][]int {
	var dates [][]int
	for offset := 0; offset < len(body); {
		m := dailyDateRe.FindStringSubmatchIndex(body[offset:])
		if m == nil {
			break
		}
		for i := range m {
			m[i] += offset
		}
		_, err := time.Parse("2006-01-02", dateText(body, m))
		if err == nil && (m[0] == 0 || notAlphanumeric(rune(body[m[0]-1]))) {
			dates = append(dates, m)
			offset = m[1]
		} else {
			offset = m[0] + 1
		}
	}
	return dates
}

func dateText(body string, m []int) string {
	return body[m[2]:m[3]] + "-" + body[m[4]:m[5]] + "-" + body[m[6]:m[7]]
}

func submatchInt(body string, m []int, group int) (int, bool) {
	if m[2*group] < 0 {
		return 0, false
	}
	n, _ := strconv.Atoi(body[m[2*group]:m[2*group+1]])
	return n, true
}

func firstSubmatchInt(body string, m []int, groups ...int) int {
	for _, group := range groups {
		if n, ok := submatchInt(body, m, group); ok {
			return n
		}
	}
	return 0
}

func (p *ParsedRelease) readNumbering(body string, limit int, years []yearToken, dates [][]int) []int {
	find := func(re *regexp.Regexp) []int {
		if m := re.FindStringSubmatchIndex(body); m != nil && m[0] < limit {
			return m
		}
		return nil
	}
	if m := find(seasonEpisodeRe); m != nil {
		p.Season, _ = submatchInt(body, m, 1)
		p.Episode, _ = submatchInt(body, m, 2)
		p.MediaKind = MediaKindEpisode
		p.IsSpecial = p.Season == 0
		if m[6] < m[7] {
			p.EpisodeSet = []EpisodeRef{{Season: p.Season, Episode: p.Episode}}
			for _, e := range repeatedEpisodeRe.FindAllStringSubmatch(body[m[6]:m[7]], -1) {
				episode, _ := strconv.Atoi(e[1])
				p.EpisodeSet = append(p.EpisodeSet, EpisodeRef{Season: p.Season, Episode: episode})
			}
			p.EpisodeEnd = p.EpisodeSet[len(p.EpisodeSet)-1].Episode
			p.addEvidence("season_episode_repeated", body[m[0]:m[1]])
			return m[:2]
		}
		if end, ok := submatchInt(body, m, 4); ok {
			p.EpisodeEnd = end
			if end < p.Episode {
				p.Warnings = append(p.Warnings, "ambiguous_episode_range")
			}
		}
		p.expandEpisodeSet()
		p.addEvidence("season_episode", body[m[0]:m[1]])
		return m[:2]
	}
	if m := find(seasonEpisodeWordsRe); m != nil {
		p.Season, _ = submatchInt(body, m, 1)
		p.Episode, _ = submatchInt(body, m, 2)
		p.MediaKind = MediaKindEpisode
		p.IsSpecial = p.Season == 0
		p.expandEpisodeSet()
		p.addEvidence("season_episode", body[m[0]:m[1]])
		return m[:2]
	}
	if m := find(seasonXEpisodeRe); m != nil {
		p.Season, _ = submatchInt(body, m, 1)
		p.Episode, _ = submatchInt(body, m, 2)
		p.EpisodeEnd, _ = submatchInt(body, m, 3)
		p.MediaKind = MediaKindEpisode
		p.expandEpisodeSet()
		p.addEvidence("season_x_episode", body[m[0]:m[1]])
		return m[:2]
	}
	if m := find(cjkEpisodeRe); m != nil {
		p.AbsoluteEpisode, _ = submatchInt(body, m, 1)
		p.MediaKind = MediaKindEpisode
		p.addEvidence("absolute_episode", body[m[0]:m[1]])
		return m[:2]
	}
	if m := find(multiSeasonRe); m != nil {
		p.Season = firstSubmatchInt(body, m, 1, 3)
		p.SeasonEnd = firstSubmatchInt(body, m, 2, 4)
		p.MediaKind = MediaKindSeasonPack
		p.addEvidence("season_pack", body[m[0]:m[1]])
		return m[:2]
	}
	if m := find(completeSeriesRe); m != nil && find(seasonPackRe) == nil {
		p.CompleteSeries = true
		p.MediaKind = MediaKindSeasonPack
		p.addEvidence("season_pack", body[m[0]:m[1]])
		return m[:2]
	}
	if m := find(animeSeasonEpisodeRe); m != nil {
		p.Season, _ = submatchInt(body, m, 1)
		p.Episode, _ = submatchInt(body, m, 2)
		p.MediaKind = MediaKindEpisode
		p.expandEpisodeSet()
		p.addEvidence("season_episode", body[m[0]:m[1]])
		return m[:2]
	}
	if m := find(seasonPackRe); m != nil {
		p.Season = firstSubmatchInt(body, m, 1, 2)
		p.MediaKind = MediaKindSeasonPack
		p.addEvidence("season_pack", body[m[0]:m[1]])
		return m[:2]
	}
	if len(dates) > 0 && dates[0][0] < limit {
		p.AirDate = dateText(body, dates[0])
		p.MediaKind = MediaKindEpisode
		p.addEvidence("air_date", body[dates[0][0]:dates[0][1]])
		return dates[0][:2]
	}
	if m := find(absoluteRangeRe); m != nil && validAbsoluteRange(body, m) {
		p.AbsoluteEpisode = firstSubmatchInt(body, m, 1, 3, 5, 7)
		p.AbsoluteEpisodeEnd = firstSubmatchInt(body, m, 2, 4, 6, 8)
		p.MediaKind = MediaKindSeasonPack
		p.addEvidence("absolute_episode", body[m[0]:m[1]])
		return m[:2]
	}
	if m := find(absoluteEpisodeRe); m != nil && (m[2] >= 0 && !followingYearRe.MatchString(body[m[1]:]) || m[2] < 0 && !yearBetween(years, m[1], limit)) {
		p.AbsoluteEpisode = firstSubmatchInt(body, m, 1, 2, 3)
		p.MediaKind = MediaKindEpisode
		p.addEvidence("absolute_episode", body[m[0]:m[1]])
		return m[:2]
	}
	for _, m := range seasonDotEpisodeRe.FindAllStringSubmatchIndex(body, -1) {
		if m[0] >= limit || (len(years) > 0 && m[0] >= years[0].start) {
			break
		}
		if audioChannels[body[m[2]:m[5]]] {
			continue
		}
		p.Season, _ = submatchInt(body, m, 1)
		p.Episode, _ = submatchInt(body, m, 2)
		p.EpisodeEnd, _ = submatchInt(body, m, 3)
		p.MediaKind = MediaKindEpisode
		p.expandEpisodeSet()
		p.addEvidence("season_dot_episode", body[m[0]:m[1]])
		return m[:2]
	}
	return nil
}

// validAbsoluteRange keeps an "Episode 1-129" or bare "820-829" batch only
// when it counts upward and cannot be a span of years.
func validAbsoluteRange(body string, m []int) bool {
	start, end := firstSubmatchInt(body, m, 5, 7), firstSubmatchInt(body, m, 6, 8)
	if m[10] < 0 && m[14] < 0 {
		return true
	}
	return start < end && start < 1900
}

func yearBetween(years []yearToken, from, to int) bool {
	for _, y := range years {
		if y.start >= from && y.start < to {
			return true
		}
	}
	return false
}

func (p *ParsedRelease) readTrailingAbsolute(body string, qualityStart int) int {
	if qualityStart >= len(body) {
		return -1
	}
	m := trailingAbsoluteRe.FindStringSubmatchIndex(body[:qualityStart])
	if m == nil || cleanTitle(body[:m[0]]) == "" {
		return -1
	}
	p.AbsoluteEpisode, _ = submatchInt(body, m, 1)
	p.MediaKind = MediaKindEpisode
	p.addEvidence("absolute_episode", body[m[2]:m[3]])
	return m[0]
}

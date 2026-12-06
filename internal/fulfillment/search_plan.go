package fulfillment

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

const maxAliasQueries = 3

type plannedQuery struct {
	text    string
	options indexer.SearchOptions
}

type searchPlan struct {
	primary []plannedQuery
	broaden []plannedQuery
}

func planSearch(target indexer.Target) searchPlan {
	title := indexer.CleanQuery(firstTitle(target))
	kind := indexer.SearchOptions{MediaKind: string(target.Kind), Page: 1}
	identified := kind
	identified.ImdbID, identified.TmdbID, identified.TvdbID = target.ImdbID, target.TmdbID, target.TvdbID

	var plan searchPlan
	suffix := ""
	if target.Kind == indexer.TargetEpisode {
		if target.Episode > 0 {
			episode, season := identified, identified
			episode.Season, episode.Episode = target.Season, target.Episode
			season.Season = target.Season
			suffix = fmt.Sprintf("S%02dE%02d", target.Season, target.Episode)
			plan.primary = append(plan.primary,
				plannedQuery{text: title + " " + suffix, options: episode},
				plannedQuery{text: fmt.Sprintf("%s S%02d", title, target.Season), options: season})
		}
		plan.primary = append(plan.primary, plannedQuery{text: title, options: kind})
	} else {
		if target.Year > 0 {
			dated := identified
			dated.Year = target.Year
			suffix = fmt.Sprint(target.Year)
			plan.primary = append(plan.primary, plannedQuery{text: title + " " + suffix, options: dated})
		}
		plan.primary = append(plan.primary, plannedQuery{text: title, options: kind})
	}

	if title == "" {
		plan.primary = nil
	}
	if target.Kind == indexer.TargetEpisode && title != "" {
		plan.broaden = append(plan.broaden, numberQueries(title, target, kind)...)
	}
	for _, query := range plan.primary {
		query.options.Page = 2
		plan.broaden = append(plan.broaden, query)
	}
	seen := map[string]bool{strings.ToLower(title): true}
	aliases := 0
	for _, alias := range target.Titles[min(1, len(target.Titles)):] {
		cleaned := indexer.CleanQuery(alias)
		if aliases == maxAliasQueries || cleaned == "" || seen[strings.ToLower(cleaned)] || !latinScript(cleaned) {
			continue
		}
		seen[strings.ToLower(cleaned)] = true
		aliases++
		plan.broaden = append(plan.broaden, plannedQuery{text: strings.TrimSpace(cleaned + " " + suffix), options: kind})
	}
	return plan
}

// numberQueries searches by the episode's running number and air date, the way
// anime and long-running variety releases name it ("Show - 829", "Show E829",
// "Show 2026 11 29", "Show 261129"). Indexers match whole words, so the number
// is padded to the width the show's numbering uses.
func numberQueries(title string, target indexer.Target, kind indexer.SearchOptions) []plannedQuery {
	var queries []plannedQuery
	if target.AbsoluteEpisode > 0 {
		width := max(2, len(strconv.Itoa(max(target.SeasonEpisodeCount, target.AbsoluteEpisode))))
		number := fmt.Sprintf("%0*d", width, target.AbsoluteEpisode)
		queries = append(queries, plannedQuery{text: title + " " + number, options: kind}, plannedQuery{text: title + " E" + number, options: kind})
	}
	if date, err := time.Parse("2006-01-02", target.AirDate); err == nil {
		queries = append(queries, plannedQuery{text: title + " " + date.Format("2006 01 02"), options: kind}, plannedQuery{text: title + " " + date.Format("060102"), options: kind})
	}
	return queries
}

func (plan searchPlan) firstQuery() string {
	for _, stage := range [][]plannedQuery{plan.primary, plan.broaden} {
		if len(stage) > 0 {
			return stage[0].text
		}
	}
	return ""
}

func firstTitle(target indexer.Target) string {
	if len(target.Titles) == 0 {
		return ""
	}
	return target.Titles[0]
}

func latinScript(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) && !unicode.Is(unicode.Latin, r) {
			return false
		}
	}
	return true
}

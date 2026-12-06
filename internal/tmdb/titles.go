package tmdb

import "strings"

const maxAlternateTitles = 60

func (d *MovieDetails) AlternateTitles() []string {
	candidates := []string{d.OriginalTitle}
	for _, t := range d.AlternativeTitles.Titles {
		candidates = append(candidates, t.Title)
	}
	for _, t := range d.Translations.Translations {
		candidates = append(candidates, t.Data.Title)
	}
	return distinctTitles(d.Title, candidates)
}

func (d *TVShowDetails) AlternateTitles() []string {
	candidates := []string{d.OriginalName}
	for _, t := range d.AlternativeTitles.Results {
		candidates = append(candidates, t.Title)
	}
	for _, t := range d.Translations.Translations {
		candidates = append(candidates, t.Data.Name)
	}
	return distinctTitles(d.Name, candidates)
}

func distinctTitles(primary string, candidates []string) []string {
	seen := map[string]bool{titleKey(primary): true}
	var titles []string
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		key := titleKey(candidate)
		if candidate == "" || seen[key] {
			continue
		}
		seen[key] = true
		titles = append(titles, candidate)
		if len(titles) == maxAlternateTitles {
			break
		}
	}
	return titles
}

func titleKey(title string) string {
	return strings.ToLower(strings.TrimSpace(title))
}

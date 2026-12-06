package subtitles

import "context"

type Monitor struct {
	Provider Provider
}

// Search asks the provider once for every profile language and judges each
// subtitle against every variant the profile wants in that language.
func (m *Monitor) Search(ctx context.Context, media Media, profile SubtitleProfile) ([]MatchResult, error) {
	if m.Provider == nil {
		return nil, ErrProviderDown
	}
	languages := make([]string, 0, len(profile.Languages))
	for _, language := range profile.Languages {
		languages = append(languages, language.Code)
	}
	release := MediaRelease(media)
	request := SearchRequest{
		Languages: languages,
		TMDbID:    media.TMDbID,
		Title:     firstNonEmpty(media.Title, release.Title),
		Year:      firstNonZero(media.Year, release.Year),
		Season:    media.Season,
		Episode:   media.Episode,
		MediaHash: media.MovieHash,
	}
	candidates, err := m.Provider.Search(ctx, request)
	if err != nil {
		return nil, err
	}
	results := make([]MatchResult, 0, len(candidates))
	for _, candidate := range candidates {
		for _, language := range profile.Languages {
			if NormalizeLanguage(language.Code) != NormalizeLanguage(candidate.Language) {
				continue
			}
			for _, kind := range profile.Kinds {
				results = append(results, Match(MatchInput{Candidate: candidate, Media: media, Wanted: canonicalVariant(Variant{Language: language.Code, Kind: kind, HearingImpaired: profile.HearingImpaired})}))
			}
		}
	}
	RankResults(results)
	return results, nil
}

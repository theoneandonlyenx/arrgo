package movies

import (
	"context"
	"fmt"
	"log"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

// SearchTarget is a fulfillment.TargetResolver that fills a movie target from
// the library's persisted identity metadata.
func (s *Service) SearchTarget(ctx context.Context, intent *fulfillment.Intent, target *indexer.Target) error {
	if intent.MediaType != fulfillment.MediaTypeMovie || target.TmdbID <= 0 {
		return nil
	}
	movie, err := s.repo.GetByTmdbID(target.TmdbID)
	if err != nil || movie == nil {
		return err
	}
	if movie.IdentitySyncedAt.IsZero() && s.tmdb != nil && !fulfillment.StoredIdentityOnly(ctx) {
		if _, tried := s.identityTried.LoadOrStore(movie.TmdbID, true); !tried {
			if err := s.SyncIdentity(ctx, movie.TmdbID); err != nil {
				s.warnIdentity(fmt.Sprintf("Identity sync for TMDb %d failed; searching with stored metadata: %v", movie.TmdbID, err))
			} else if movie, err = s.repo.GetByTmdbID(target.TmdbID); err != nil || movie == nil {
				return err
			}
		}
	}
	if titles := indexer.TargetTitles(movie.Title, movie.OriginalTitle, movie.AlternateTitles); len(titles) > 0 {
		target.Titles = titles
	}
	if movie.Year > 0 {
		target.Year = movie.Year
	}
	target.OriginalLanguage = indexer.LanguageName(movie.OriginalLanguage)
	target.RuntimeMinutes = movie.RuntimeMinutes
	target.ImdbID = movie.ImdbID
	target.TmdbID = movie.TmdbID
	return nil
}

func (s *Service) warnIdentity(message string) {
	if s.loggerSvc != nil {
		s.loggerSvc.Warn("Movies", message)
		return
	}
	log.Printf("Warning: %s", message)
}

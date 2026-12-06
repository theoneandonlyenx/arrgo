package importlists

import (
	"context"
	"fmt"

	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
)

// ServiceLibrary adds titles through the same movie and show services the UI
// add sheet uses.
type ServiceLibrary struct {
	Movies *movies.Service
	Shows  *shows.Service
	// ShowsRoot returns the default shows folder; unlike movies, the show add
	// path leaves defaults to its callers.
	ShowsRoot func() string
}

const defaultQualityProfileID = 1

func (l ServiceLibrary) Has(mediaType MediaType, tmdbID int) (bool, error) {
	if mediaType == MediaShow {
		if l.Shows == nil {
			return false, fmt.Errorf("shows are unavailable")
		}
		show, err := l.Shows.GetByTmdbID(tmdbID)
		return show != nil, err
	}
	if l.Movies == nil {
		return false, fmt.Errorf("movies are unavailable")
	}
	movie, err := l.Movies.GetByTmdbID(tmdbID)
	return movie != nil, err
}

func (l ServiceLibrary) Add(_ context.Context, list List, item Item) error {
	monitored := list.Monitor != MonitorNone
	if list.MediaType == MediaShow {
		if l.Shows == nil {
			return fmt.Errorf("shows are unavailable")
		}
		profile, root := list.QualityProfileID, list.RootFolderPath
		if profile == 0 {
			profile = defaultQualityProfileID
		}
		if root == "" && l.ShowsRoot != nil {
			root = l.ShowsRoot()
		}
		mode := shows.MonitoringMode(list.Monitor)
		if !monitored {
			mode = shows.MonitoringModeAll
		}
		_, err := l.Shows.Add(&shows.Show{
			TmdbID: item.TmdbID, TvdbID: item.TvdbID, Title: item.Title, Year: item.Year, Monitored: monitored,
			QualityProfileID: profile, RootFolderPath: root,
			WatchOrder: shows.WatchOrderStandard, MonitoringMode: mode,
		})
		return err
	}
	if l.Movies == nil {
		return fmt.Errorf("movies are unavailable")
	}
	return l.Movies.Add(&movies.Movie{
		TmdbID: item.TmdbID, ImdbID: item.ImdbID, Title: item.Title, Year: item.Year, Monitored: monitored,
		QualityProfileID: list.QualityProfileID, RootFolderPath: list.RootFolderPath,
	}, list.SearchOnAdd)
}

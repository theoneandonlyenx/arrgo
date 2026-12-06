// Package wanted serves the cutoff unmet list: fulfilled, monitored titles
// whose current version is below their quality profile cutoff, and the
// upgrade searches run for them.
package wanted

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
)

// Upgrades owns the durable upgrade-search schedule.
type Upgrades interface {
	SearchNow(ctx context.Context, intentID int64) (bool, error)
	MarkDue(intentIDs []int64) (int, error)
	Schedule(intentIDs []int64) (map[int64]fulfillment.UpgradeSchedule, error)
}

// Movies is implemented by *movies.Service.
type Movies interface {
	CutoffUnmet() ([]movies.CutoffUnmetMovie, error)
	WantsUpgrade(intentID int64) (bool, error)
}

// Episodes is implemented by *shows.Service.
type Episodes interface {
	CutoffUnmet() ([]shows.CutoffUnmetEpisode, error)
	WantsUpgrade(intentID int64) (bool, error)
}

type Kind string

const (
	KindAll     Kind = "all"
	KindMovie   Kind = "movie"
	KindEpisode Kind = "episode"
)

// ErrNotCutoffUnmet means the intent is unknown or does not want an upgrade.
var ErrNotCutoffUnmet = errors.New("intent is not cutoff unmet")

// ParseKind validates a kind from a request; empty means all.
func ParseKind(s string) (Kind, error) {
	switch k := Kind(s); k {
	case "":
		return KindAll, nil
	case KindAll, KindMovie, KindEpisode:
		return k, nil
	}
	return "", fmt.Errorf("unknown kind %q", s)
}

// Record is one cutoff unmet movie or episode. For episodes Title is the show title.
type Record struct {
	IntentID       int64     `json:"intentId"`
	Kind           Kind      `json:"kind"`
	MovieID        int       `json:"movieId"`
	ShowID         int       `json:"showId"`
	Season         int       `json:"season"`
	Episode        int       `json:"episode"`
	Title          string    `json:"title"`
	Year           int       `json:"year,omitempty"`
	EpisodeTitle   string    `json:"episodeTitle,omitempty"`
	CurrentQuality string    `json:"currentQuality,omitempty"`
	CutoffQuality  string    `json:"cutoffQuality,omitempty"`
	ProfileName    string    `json:"profileName,omitempty"`
	LastSearchedAt time.Time `json:"lastSearchedAt,omitzero"`
	NextSearchAt   time.Time `json:"nextSearchAt,omitzero"`
}

type Service struct {
	movies   Movies
	episodes Episodes
	upgrades Upgrades
}

// New builds the service; a nil movies or episodes source is left out of every list.
func New(movies Movies, episodes Episodes, upgrades Upgrades) *Service {
	return &Service{movies: movies, episodes: episodes, upgrades: upgrades}
}

// Cutoff lists the cutoff unmet records of kind, by title, with their upgrade schedule.
func (s *Service) Cutoff(kind Kind) ([]Record, error) {
	records, err := s.list(kind)
	if err != nil || len(records) == 0 {
		return records, err
	}
	schedule, err := s.upgrades.Schedule(intentIDs(records))
	if err != nil {
		return nil, fmt.Errorf("cutoff unmet schedule: %w", err)
	}
	for i := range records {
		if sch, ok := schedule[records[i].IntentID]; ok {
			records[i].LastSearchedAt = sch.LastSearchedAt
			records[i].NextSearchAt = sch.NextSearchAt
		}
	}
	return records, nil
}

// SearchAll marks every cutoff unmet intent of kind due for an upgrade search.
func (s *Service) SearchAll(kind Kind) (int, error) {
	records, err := s.list(kind)
	if err != nil || len(records) == 0 {
		return 0, err
	}
	n, err := s.upgrades.MarkDue(intentIDs(records))
	if err != nil {
		return 0, fmt.Errorf("mark cutoff unmet due: %w", err)
	}
	return n, nil
}

// Search runs an upgrade search for one intent now, if it is cutoff unmet.
func (s *Service) Search(ctx context.Context, intentID int64) (bool, error) {
	wants := false
	if s.movies != nil {
		ok, err := s.movies.WantsUpgrade(intentID)
		if err != nil {
			return false, err
		}
		wants = ok
	}
	if !wants && s.episodes != nil {
		ok, err := s.episodes.WantsUpgrade(intentID)
		if err != nil {
			return false, err
		}
		wants = ok
	}
	if !wants {
		return false, ErrNotCutoffUnmet
	}
	return s.upgrades.SearchNow(ctx, intentID)
}

func (s *Service) list(kind Kind) ([]Record, error) {
	var out []Record
	if s.movies != nil && kind != KindEpisode {
		list, err := s.movies.CutoffUnmet()
		if err != nil {
			return nil, err
		}
		for _, m := range list {
			out = append(out, Record{IntentID: m.IntentID, Kind: KindMovie, MovieID: m.MovieID, Title: m.Title, Year: m.Year, CurrentQuality: m.CurrentQuality, CutoffQuality: m.CutoffQuality, ProfileName: m.ProfileName})
		}
	}
	if s.episodes != nil && kind != KindMovie {
		list, err := s.episodes.CutoffUnmet()
		if err != nil {
			return nil, err
		}
		for _, e := range list {
			out = append(out, Record{IntentID: e.IntentID, Kind: KindEpisode, ShowID: e.ShowID, Season: e.Season, Episode: e.Episode, Title: e.ShowTitle, EpisodeTitle: e.EpisodeTitle, CurrentQuality: e.CurrentQuality, CutoffQuality: e.CutoffQuality, ProfileName: e.ProfileName})
		}
	}
	// Each source is already ordered; a stable sort keeps episode order within a show.
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title) })
	return out, nil
}

func intentIDs(records []Record) []int64 {
	ids := make([]int64, len(records))
	for i, r := range records {
		ids[i] = r.IntentID
	}
	return ids
}

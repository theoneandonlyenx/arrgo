package shows

import (
	"fmt"
	"time"
)

type WatchOrder string

const (
	WatchOrderStandard WatchOrder = "standard"
	WatchOrderAir      WatchOrder = "air"
	WatchOrderAbsolute WatchOrder = "absolute"
)

type MonitoringMode string

const (
	MonitoringModeAll       MonitoringMode = "all"
	MonitoringModeFuture    MonitoringMode = "future"
	MonitoringModeSeasons   MonitoringMode = "seasons"
	MonitoringModeMissing   MonitoringMode = "missing"
	MonitoringModeStartFrom MonitoringMode = "start_from"
	// MonitoringModePicked keeps exactly the episodes the operator picked.
	MonitoringModePicked MonitoringMode = "picked"
	// MonitoringModeNext keeps the next NextCount episodes in watch order after
	// the furthest one watched (or from the start point when nothing is watched).
	MonitoringModeNext MonitoringMode = "next"
)

func (m MonitoringMode) Valid() bool {
	switch m {
	case MonitoringModeAll, MonitoringModeFuture, MonitoringModeSeasons, MonitoringModeMissing, MonitoringModeStartFrom, MonitoringModePicked, MonitoringModeNext:
		return true
	}
	return false
}

// SeriesType picks the episode naming format: standard, daily or anime.
type SeriesType string

const (
	SeriesTypeStandard SeriesType = "standard"
	SeriesTypeDaily    SeriesType = "daily"
	SeriesTypeAnime    SeriesType = "anime"
)

func (t SeriesType) Valid() bool {
	return t == SeriesTypeStandard || t == SeriesTypeDaily || t == SeriesTypeAnime
}

type Show struct {
	ID                    int            `json:"id"`
	TmdbID                int            `json:"tmdbId"`
	Title                 string         `json:"title"`
	Year                  int            `json:"year"`
	Overview              string         `json:"overview"`
	PosterPath            string         `json:"posterPath"`
	BackdropPath          string         `json:"backdropPath"`
	Status                string         `json:"status"`
	Network               string         `json:"network"`
	FirstAirDate          string         `json:"firstAirDate,omitempty"`
	LastAirDate           string         `json:"lastAirDate,omitempty"`
	ImdbID                string         `json:"imdbId,omitempty"`
	TvdbID                int            `json:"tvdbId,omitempty"`
	Monitored             bool           `json:"monitored"`
	QualityProfileID      int            `json:"qualityProfileId"`
	RootFolderPath        string         `json:"rootFolderPath"`
	WatchOrder            WatchOrder     `json:"watchOrder"`
	SeriesType            SeriesType     `json:"seriesType"`
	MonitoringMode        MonitoringMode `json:"monitoringMode"`
	StartFromSeason       *int           `json:"startFromSeason,omitempty"`
	StartFromEpisode      *int           `json:"startFromEpisode,omitempty"`
	NextCount             *int           `json:"nextCount,omitempty"`
	FulfillmentIntentID   int64          `json:"fulfillmentIntentId,omitempty"`
	MetadataStatus        string         `json:"metadataStatus,omitempty"`
	AddedAt               time.Time      `json:"addedAt"`
	UpdatedAt             time.Time      `json:"updatedAt"`
	OriginalTitle         string         `json:"originalTitle,omitempty"`
	OriginalLanguage      string         `json:"originalLanguage,omitempty"`
	OriginCountries       []string       `json:"originCountries,omitempty"`
	AlternateTitles       []string       `json:"alternateTitles,omitempty"`
	EpisodeRuntimeMinutes int            `json:"episodeRuntimeMinutes,omitempty"`
	IdentitySyncedAt      time.Time      `json:"identitySyncedAt,omitempty"`

	// seasons/episodes are transient fetch results, persisted by the repository
	// after the show row is created.
	seasons  []Season
	episodes []Episode
}

func (s *Show) FolderName() string {
	return fmt.Sprintf("%s (%d)", s.Title, s.Year)
}

const (
	StatusMissingMonitored   = "Missing (Monitored)"
	StatusMissingUnmonitored = "Missing (Unmonitored)"
	StatusMetadataPending    = "Fetching metadata"
)

func (s *Show) StatusString() string {
	if s.MetadataStatus == "" || s.MetadataStatus == "legacy" {
		return StatusMetadataPending
	}
	base := "Missing"
	switch s.Status {
	case "Returning Series", "In Production", "Pilot":
		base = "Continuing"
	case "Ended", "Canceled":
		base = "Ended"
	}
	if s.Monitored {
		return base + " (Monitored)"
	}
	return base + " (Unmonitored)"
}

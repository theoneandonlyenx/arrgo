package libraryimport

import (
	"context"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

type MediaType string

const (
	MediaMovie MediaType = "movie"
	MediaShow  MediaType = "show"
)

// State is an item's place in the review and import flow.
type State string

const (
	StateUnmatched State = "unmatched" // scanned, not yet matched against TMDb
	StateMatched   State = "matched"   // matched (confidence may be none), awaiting review
	StateSkipped   State = "skipped"   // the user chose not to import it
	StateQueued    State = "queued"    // import work is enqueued
	StateImported  State = "imported"  // every importable file is registered
	StateFailed    State = "failed"    // import gave up; Reason says why
)

type Confidence string

const (
	ConfidenceHigh   Confidence = "high"
	ConfidenceMedium Confidence = "medium"
	ConfidenceLow    Confidence = "low"
	ConfidenceNone   Confidence = "none"
)

// Match sources, in the order the matcher tries them.
const (
	SourceTMDbTag   = "tmdb_tag"
	SourceTVDBTag   = "tvdb_tag"
	SourceIMDbTag   = "imdb_tag"
	SourceTitleYear = "title_year"
	SourceSearch    = "search"
	SourceManual    = "manual"
)

// WorkKindImportTitle imports one queued item; it is scoped to the title's intent.
const WorkKindImportTitle = "libraryimport.title"

// ScannedFile is one video file of an item, by absolute path.
type ScannedFile struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"sizeBytes"`
}

// Candidate is a TMDb title an item may be.
type Candidate struct {
	TmdbID     int    `json:"tmdbId"`
	Title      string `json:"title"`
	Year       int    `json:"year"`
	PosterPath string `json:"posterPath,omitempty"`
}

// Item is one title folder (or loose movie file) under a media root.
type Item struct {
	ID               int64         `json:"id"`
	MediaType        MediaType     `json:"mediaType"`
	RootPath         string        `json:"rootPath"`
	Path             string        `json:"path"`
	Name             string        `json:"name"` // base name of Path
	Files            []ScannedFile `json:"-"`
	FileCount        int           `json:"fileCount"`
	SizeBytes        int64         `json:"sizeBytes"`
	State            State         `json:"state"`
	Match            *Candidate    `json:"match"`
	MatchSource      string        `json:"matchSource,omitempty"`
	Confidence       Confidence    `json:"confidence,omitempty"`
	Alternatives     []Candidate   `json:"alternatives"`
	QualityProfileID int           `json:"qualityProfileId,omitempty"`
	Monitored        bool          `json:"monitored"`
	MonitoringMode   string        `json:"monitoringMode,omitempty"`
	IntentID         int64         `json:"intentId,omitempty"`
	Reason           string        `json:"reason,omitempty"`
	ImportedFiles    int           `json:"importedFiles"`
	CreatedAt        time.Time     `json:"createdAt"`
	UpdatedAt        time.Time     `json:"updatedAt"`
}

type Roots struct {
	Movies []string `json:"movies"`
	Shows  []string `json:"shows"`
}

type RootError struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// Overview is the whole review screen: roots, counts per state and every item.
type Overview struct {
	Roots      Roots         `json:"roots"`
	Summary    map[State]int `json:"summary"`
	Items      []*Item       `json:"items"`
	RootErrors []RootError   `json:"rootErrors,omitempty"`
}

type MatchProgress struct {
	Matched   int `json:"matched"`
	Remaining int `json:"remaining"`
}

// ItemUpdate changes one item during review. TmdbID sets a manual match; Skip
// skips (true) or restores (false) the item.
type ItemUpdate struct {
	TmdbID *int  `json:"tmdbId,omitempty"`
	Skip   *bool `json:"skip,omitempty"`
}

// QueueRequest imports the given items with one profile and monitoring choice.
// MonitoringMode applies to shows: all, future, missing or none.
type QueueRequest struct {
	ItemIDs          []int64 `json:"itemIds"`
	QualityProfileID int     `json:"qualityProfileId"`
	Monitored        bool    `json:"monitored"`
	MonitoringMode   string  `json:"monitoringMode"`
}

type QueueResult struct {
	Queued int `json:"queued"`
}

// TMDb is the slice of the TMDb client the matcher needs.
type TMDb interface {
	SearchMovies(query string) (*tmdb.SearchResult, error)
	SearchTV(query string) (*tmdb.TVSearchResult, error)
	GetMovieDetails(id int) (*tmdb.MovieDetails, error)
	GetTVShowDetails(id int) (*tmdb.TVShowDetails, error)
	FindTVByTVDBID(id int) (*tmdb.TVShowResult, error)
	FindByIMDbID(id string) (*tmdb.FindResult, error)
}

// VideoInfo is what a probe reads from a file's first video stream; zero when unknown.
type VideoInfo struct {
	Width  int
	Height int
	Codec  string
}

// Prober reads a video file's stream facts for quality detection.
type Prober interface {
	ProbeVideo(ctx context.Context, path string) (VideoInfo, error)
}

// Deps wires the service. Roots is read on every scan so root folder changes
// apply without a restart.
type Deps struct {
	DB         *database.DB
	TMDb       TMDb
	Movies     *movies.Service
	Shows      *shows.Service
	Quality    *quality.Service
	Scheduler  *fulfillment.Scheduler
	Events     fulfillment.EventPublisher
	Clock      fulfillment.Clock
	Roots      func() Roots
	Extensions []string
	Probe      Prober
}

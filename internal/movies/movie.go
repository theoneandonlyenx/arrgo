package movies

import (
	"fmt"
	"time"
)

type Movie struct {
	ID                  int       `json:"id"`
	TmdbID              int       `json:"tmdbId"`
	Title               string    `json:"title"`
	Year                int       `json:"year"`
	Overview            string    `json:"overview"`
	PosterPath          string    `json:"posterPath"`
	Monitored           bool      `json:"monitored"`
	QualityProfileID    int       `json:"qualityProfileId"`
	RootFolderPath      string    `json:"rootFolderPath"`
	AddedAt             time.Time `json:"addedAt"`
	HasFile             bool      `json:"hasFile"`
	IsAvailable         bool      `json:"isAvailable"`
	Status              string    `json:"status"`
	FulfillmentIntentID int64     `json:"fulfillmentIntentId,omitempty"`
	IntentState         string    `json:"intentState,omitempty"`
	IntentReason        string    `json:"intentReason,omitempty"`
	MetadataStatus      string    `json:"metadataStatus,omitempty"`
	ReleaseAt           time.Time `json:"releaseAt,omitempty"`
	SearchEligible      bool      `json:"searchEligible"`
	NextActionAt        time.Time `json:"nextActionAt,omitempty"`
	CurrentQualityID    int       `json:"currentQualityId,omitempty"`
	QualityProfileName  string    `json:"qualityProfileName,omitempty"`
	QualityExplanation  string    `json:"qualityExplanation,omitempty"`
	RemovalRevision     int       `json:"removalRevision,omitempty"`
	RemovedAt           time.Time `json:"removedAt,omitempty"`
	OriginalTitle       string    `json:"originalTitle,omitempty"`
	OriginalLanguage    string    `json:"originalLanguage,omitempty"`
	ImdbID              string    `json:"imdbId,omitempty"`
	RuntimeMinutes      int       `json:"runtimeMinutes,omitempty"`
	AlternateTitles     []string  `json:"alternateTitles,omitempty"`
	IdentitySyncedAt    time.Time `json:"identitySyncedAt,omitempty"`
	MinimumAvailability string    `json:"minimumAvailability"`
	InCinemasAt         time.Time `json:"inCinemasAt,omitzero"`
	DigitalReleaseAt    time.Time `json:"digitalReleaseAt,omitzero"`
	PhysicalReleaseAt   time.Time `json:"physicalReleaseAt,omitzero"`
	// SearchStartsAt is set only while automatic searching is still in the future.
	SearchStartsAt      *time.Time `json:"searchStartsAt,omitempty"`
	AwaitingReleaseDate bool       `json:"awaitingReleaseDate,omitempty"`
}

func (m *Movie) FolderName() string {
	return fmt.Sprintf("%s (%d)", m.Title, m.Year)
}

// Status strings are a stable contract with the admin UI; the Radarr API derives its own vocabulary.
const (
	StatusDownloadedMonitored        = "Downloaded (Monitored)"
	StatusDownloadedUnmonitored      = "Downloaded (Unmonitored)"
	StatusDownloadedUnverified       = "Downloaded (Unverified)"
	StatusQueued                     = "Queued"
	StatusDownloading                = "Downloading"
	StatusStalled                    = "Stalled"
	StatusPaused                     = "Paused"
	StatusMetadataPending            = "Fetching metadata"
	StatusChecking                   = "Checking files"
	StatusMoving                     = "Moving files"
	StatusAllocating                 = "Allocating space"
	StatusError                      = "Client reported an error"
	StatusDownloadMissingMonitored   = "Download Missing (Monitored)"
	StatusDownloadMissingUnmonitored = "Download Missing (Unmonitored)"
	StatusUnknown                    = "Status Unknown"
	StatusMissingMonitored           = "Missing (Monitored)"
	StatusMissingUnmonitored         = "Missing (Unmonitored)"
	StatusUnreleased                 = "Unreleased"
)

package notifications

import "encoding/json"

type EventType string

// Each event type except Test has a per-channel toggle on Notification. Movie
// and series events share toggles: OnMovieDelete also covers OnSeriesDelete,
// OnMovieFileDelete a deleted episode file.
const (
	EventTypeGrab                   EventType = "OnGrab"
	EventTypeImport                 EventType = "OnImport"
	EventTypeUpgrade                EventType = "OnUpgrade"
	EventTypeRename                 EventType = "OnRename"
	EventTypeMovieAdded             EventType = "OnMovieAdded"
	EventTypeMovieDelete            EventType = "OnMovieDelete"
	EventTypeSeriesDelete           EventType = "OnSeriesDelete"
	EventTypeMovieFileDelete        EventType = "OnMovieFileDelete"
	EventTypeMovieFileDeleteUpgrade EventType = "OnMovieFileDeleteUpgrade"
	EventTypeDownloadFailure        EventType = "OnDownloadFailure"
	EventTypeManualInteraction      EventType = "OnManualInteractionRequired"
	EventTypeHealthIssue            EventType = "OnHealthIssue"
	EventTypeApplicationUpdate      EventType = "OnApplicationUpdate"
	EventTypeTest                   EventType = "Test"
)

// Event is one delivery: providers render Subject and Message for people and
// Payload for machines. Payload is nil for Test and may be nil for health.
type Event struct {
	Type    EventType
	Subject string
	Message string
	Payload *NotificationPayload
}

// IsSeries reports whether the event is about a show rather than a movie.
func (e Event) IsSeries() bool { return e.Payload != nil && e.Payload.SeriesID != 0 }

// EpisodeInfo.ID is ArrGo's episode row id, the id the Sonarr API serves.
type EpisodeInfo struct {
	ID            int    `json:"id,omitempty"`
	SeasonNumber  int    `json:"seasonNumber"`
	EpisodeNumber int    `json:"episodeNumber"`
	Title         string `json:"title,omitempty"`
}

// FileInfo is one imported media file. ID is ArrGo's imported media id, the
// same id the Radarr/Sonarr APIs serve as movieFile.id / episodeFile.id.
type FileInfo struct {
	ID        int64  `json:"id"`
	Path      string `json:"path"`
	SizeBytes int64  `json:"sizeBytes,omitempty"`
}

type NotificationPayload struct {
	MovieID      int    `json:"movieId,omitempty"`
	MovieTitle   string `json:"movieTitle,omitempty"`
	MovieYear    int    `json:"movieYear,omitempty"`
	MoviePath    string `json:"moviePath,omitempty"`
	SeriesID     int    `json:"seriesId,omitempty"`
	SeriesTitle  string `json:"seriesTitle,omitempty"`
	SeriesYear   int    `json:"seriesYear,omitempty"`
	SeriesPath   string `json:"seriesPath,omitempty"`
	TmdbID       int    `json:"tmdbId,omitempty"`
	TvdbID       int    `json:"tvdbId,omitempty"`
	ImdbID       string `json:"imdbId,omitempty"`
	PosterURL    string `json:"posterUrl,omitempty"`
	SeasonNumber int    `json:"seasonNumber,omitempty"`
	// Episodes lists every episode the event covers: one for a single
	// episode, the whole pack for a season pack.
	Episodes []EpisodeInfo `json:"episodes,omitempty"`
	// Files lists the imported (or deleted) media files.
	Files          []FileInfo `json:"files,omitempty"`
	Quality        string     `json:"quality,omitempty"`
	Release        string     `json:"release,omitempty"`
	DownloadClient string     `json:"downloadClient,omitempty"`
	DownloadID     string     `json:"downloadId,omitempty"`
	// Reason explains a failure, a needed intervention or a deletion.
	Reason       string `json:"reason,omitempty"`
	DeletedFiles bool   `json:"deletedFiles,omitempty"`
	// HealthLevel is "error" or "warning" for OnHealthIssue.
	HealthLevel string `json:"healthLevel,omitempty"`
	// DedupKey makes Notify idempotent: a key already delivered is skipped,
	// across restarts. Empty means no dedup.
	DedupKey string `json:"-"`
}

type Notification struct {
	ID                          int             `json:"id"`
	Name                        string          `json:"name"`
	Implementation              string          `json:"implementation"`
	Config                      json.RawMessage `json:"config"`
	Tags                        string          `json:"tags"`
	Enabled                     bool            `json:"enabled"`
	OnGrab                      bool            `json:"onGrab"`
	OnImport                    bool            `json:"onImport"`
	OnUpgrade                   bool            `json:"onUpgrade"`
	OnRename                    bool            `json:"onRename"`
	OnMovieAdded                bool            `json:"onMovieAdded"`
	OnMovieDelete               bool            `json:"onMovieDelete"`
	OnMovieFileDelete           bool            `json:"onMovieFileDelete"`
	OnMovieFileDeleteUpgrade    bool            `json:"onMovieFileDeleteForUpgrade"`
	OnDownloadFailure           bool            `json:"onDownloadFailure"`
	OnManualInteractionRequired bool            `json:"onManualInteractionRequired"`
	OnHealthIssue               bool            `json:"onHealthIssue"`
	IncludeHealthWarnings       bool            `json:"includeHealthWarnings"`
	OnApplicationUpdate         bool            `json:"onApplicationUpdate"`
}

// Wants reports whether this channel is enabled and subscribed to the event.
func (n *Notification) Wants(ev Event) bool {
	if !n.Enabled {
		return false
	}
	switch ev.Type {
	case EventTypeGrab:
		return n.OnGrab
	case EventTypeImport:
		return n.OnImport
	case EventTypeUpgrade:
		return n.OnUpgrade
	case EventTypeRename:
		return n.OnRename
	case EventTypeMovieAdded:
		return n.OnMovieAdded
	case EventTypeMovieDelete, EventTypeSeriesDelete:
		return n.OnMovieDelete
	case EventTypeMovieFileDelete:
		return n.OnMovieFileDelete
	case EventTypeMovieFileDeleteUpgrade:
		return n.OnMovieFileDeleteUpgrade
	case EventTypeDownloadFailure:
		return n.OnDownloadFailure
	case EventTypeManualInteraction:
		return n.OnManualInteractionRequired
	case EventTypeHealthIssue:
		if ev.Payload != nil && ev.Payload.HealthLevel == "warning" && !n.IncludeHealthWarnings {
			return false
		}
		return n.OnHealthIssue
	case EventTypeApplicationUpdate:
		return n.OnApplicationUpdate
	}
	return false
}

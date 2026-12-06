package indexer

import (
	"context"
	"errors"
	"net"
	"time"
)

// ErrorKind is a stable, credential-safe classification for adapter failures.
type ErrorKind string

const (
	ErrKindInvalidConfiguration ErrorKind = "invalid_configuration"
	ErrKindTimeout              ErrorKind = "timeout"
	ErrKindUnauthorized         ErrorKind = "unauthorized"
	ErrKindRateLimited          ErrorKind = "rate_limited"
	ErrKindUnavailable          ErrorKind = "unavailable"
	ErrKindMalformed            ErrorKind = "malformed"
	ErrKindCancelled            ErrorKind = "cancelled"
	ErrKindInternal             ErrorKind = "internal"
)

// Error carries a typed adapter failure. Msg must be safe to display or log.
type Error struct {
	Kind ErrorKind
	Op   string
	Msg  string
	Err  error
}

func (e *Error) Error() string {
	if e.Op == "" {
		return e.Msg
	}
	return e.Op + ": " + e.Msg
}

func (e *Error) Unwrap() error { return e.Err }

func KindOf(err error) ErrorKind {
	if err == nil {
		return ""
	}
	var indexerErr *Error
	if errors.As(err, &indexerErr) {
		return indexerErr.Kind
	}
	return ErrKindInternal
}

// ClassifyTransportError maps context and transport failures without exposing
// transport text, which can include endpoint credentials or cookies.
func ClassifyTransportError(op string, err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return &Error{Kind: ErrKindCancelled, Op: op, Msg: "request cancelled", Err: err}
	case errors.Is(err, context.DeadlineExceeded):
		return &Error{Kind: ErrKindTimeout, Op: op, Msg: "request timed out", Err: err}
	}
	var networkErr net.Error
	if errors.As(err, &networkErr) && networkErr.Timeout() {
		return &Error{Kind: ErrKindTimeout, Op: op, Msg: "request timed out", Err: err}
	}
	return &Error{Kind: ErrKindUnavailable, Op: op, Msg: "request unavailable", Err: err}
}

type Torrent struct {
	Name                  string     `json:"name"`
	Size                  string     `json:"size"`
	SizeBytes             int64      `json:"sizeBytes,omitempty"`
	Seeds                 int        `json:"seeds"`
	Leeches               int        `json:"leeches"`
	Magnet                string     `json:"magnet"`
	Source                string     `json:"source"`
	SourceConfigurationID int64      `json:"sourceConfigurationId,omitempty"`
	SourceName            string     `json:"sourceName,omitempty"`
	Category              string     `json:"category,omitempty"`
	SourceURL             string     `json:"sourceUrl,omitempty"`
	PublishedAt           *time.Time `json:"publishedAt,omitempty"`
	Verified              *bool      `json:"verified,omitempty"`
	Tracker               string     `json:"tracker,omitempty"`
	Uploader              string     `json:"uploader,omitempty"`
	ReportedSeeds         *int       `json:"reportedSeeds,omitempty"`
	ReportedLeeches       *int       `json:"reportedLeeches,omitempty"`
	ImdbID                string     `json:"imdbId,omitempty"`
	TmdbID                int        `json:"tmdbId,omitempty"`
	TvdbID                int        `json:"tvdbId,omitempty"`
	IndexerFlags          []string   `json:"indexerFlags,omitempty"`
}

type SearchOptions struct {
	SortBy    string // seeders, relevance, created, size, leechers
	Category  string // movies or tv
	Page      int    // 1-based page number
	Limit     int    // results per page
	MediaKind string // movie or episode
	ImdbID    string
	TmdbID    int
	TvdbID    int
	Season    int
	Episode   int
	Year      int
}

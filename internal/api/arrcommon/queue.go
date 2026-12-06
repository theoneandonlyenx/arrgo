package arrcommon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

type QueueStatusMessage struct {
	Title    string   `json:"title"`
	Messages []string `json:"messages"`
}

// QueueFields are the queue record fields Radarr and Sonarr share. The id is the
// fulfillment download attempt id, which stays stable while the attempt lives.
type QueueFields struct {
	ID                      int64                `json:"id"`
	Title                   string               `json:"title"`
	Status                  string               `json:"status"`
	TrackedDownloadStatus   string               `json:"trackedDownloadStatus"`
	TrackedDownloadState    string               `json:"trackedDownloadState"`
	StatusMessages          []QueueStatusMessage `json:"statusMessages"`
	ErrorMessage            string               `json:"errorMessage,omitempty"`
	DownloadID              string               `json:"downloadId"`
	Protocol                string               `json:"protocol"`
	DownloadClient          string               `json:"downloadClient,omitempty"`
	Indexer                 string               `json:"indexer,omitempty"`
	OutputPath              string               `json:"outputPath,omitempty"`
	Size                    int64                `json:"size"`
	SizeLeft                int64                `json:"sizeleft"`
	TimeLeft                string               `json:"timeleft,omitempty"`
	EstimatedCompletionTime string               `json:"estimatedCompletionTime,omitempty"`
	Added                   string               `json:"added,omitempty"`
	Quality                 map[string]any       `json:"quality"`
	Languages               []map[string]any     `json:"languages"`
}

// QueueInput is one durable attempt with whatever the downloader reports for it.
// Torrent is nil when the live torrent could not be matched.
type QueueInput struct {
	Attempt  *fulfillment.DownloadAttempt
	Torrent  *downloader.Torrent
	Release  string
	Indexer  string
	Fallback string // title used when the release name is unknown
	Client   string
}

func unknownQuality() map[string]any {
	return map[string]any{
		"quality":  map[string]any{"id": 0, "name": "Unknown", "source": "unknown", "resolution": 0},
		"revision": map[string]any{"version": 1, "real": 0, "isRepack": false},
	}
}

// NewQueueFields maps an attempt's durable state, refined by live telemetry, onto
// Radarr's status, trackedDownloadStatus and trackedDownloadState.
func NewQueueFields(in QueueInput, now time.Time) QueueFields {
	a, t := in.Attempt, in.Torrent
	f := QueueFields{
		ID: a.ID, Title: in.Release, DownloadID: a.DownloaderHash, Protocol: "torrent",
		DownloadClient: in.Client, Indexer: in.Indexer, Status: "downloading",
		TrackedDownloadStatus: "ok", TrackedDownloadState: "downloading",
		StatusMessages: []QueueStatusMessage{}, Quality: unknownQuality(), Languages: []map[string]any{},
	}
	var message string
	progress := a.Progress
	if t != nil {
		if f.Title == "" {
			f.Title = t.Name
		}
		progress, f.Size = t.Progress, t.Size
		f.OutputPath = t.ContentPath
		if f.OutputPath == "" {
			f.OutputPath = t.SavePath
		}
		if !t.AddedAt.IsZero() {
			f.Added = t.AddedAt.UTC().Format(time.RFC3339)
		}
	}
	if f.Title == "" {
		f.Title = in.Fallback
	}
	switch a.State {
	case fulfillment.AttemptPending, fulfillment.AttemptQueued:
		f.Status = "queued"
	case fulfillment.AttemptAwaitingVerification, fulfillment.AttemptVerified:
		f.Status, f.TrackedDownloadState = "completed", "importPending"
		progress = 1
	case fulfillment.AttemptVerifying:
		f.Status, f.TrackedDownloadState = "completed", "importing"
		progress = 1
	default:
		if t == nil {
			break
		}
		switch t.State {
		case downloader.StatePaused:
			f.Status = "paused"
		case downloader.StateQueued, downloader.StateMetadata, downloader.StateChecking, downloader.StateAllocating:
			f.Status = "queued"
		case downloader.StateStalled:
			f.Status, f.TrackedDownloadStatus, message = "warning", "warning", "The download is stalled with no connections"
		case downloader.StateError:
			f.Status, f.TrackedDownloadStatus, f.TrackedDownloadState = "failed", "error", "failedPending"
			message = "The download client reports an error"
			f.ErrorMessage = message
		}
	}
	if message != "" {
		f.StatusMessages = []QueueStatusMessage{{Title: f.Title, Messages: []string{message}}}
	}
	if progress < 0 {
		progress = 0
	}
	if progress > 1 {
		progress = 1
	}
	f.SizeLeft = int64(float64(f.Size) * (1 - progress))
	if t != nil && t.AmountLeft >= 0 && progress < 1 {
		f.SizeLeft = t.AmountLeft
	}
	if t != nil && progress < 1 {
		seconds := int64(-1)
		switch {
		case t.Speed > 0:
			seconds = f.SizeLeft / t.Speed
		case t.ETA > 0 && t.ETA < 8640000: // qBittorrent's "unknown" sentinel
			seconds = t.ETA
		}
		if seconds >= 0 {
			f.TimeLeft = fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds%3600/60, seconds%60)
			f.EstimatedCompletionTime = now.UTC().Add(time.Duration(seconds) * time.Second).Format(time.RFC3339)
		}
	}
	return f
}

// QueueStatusResource is Radarr's and Sonarr's /queue/status.
type QueueStatusResource struct {
	TotalCount      int  `json:"totalCount"`
	Count           int  `json:"count"`
	UnknownCount    int  `json:"unknownCount"`
	Errors          bool `json:"errors"`
	Warnings        bool `json:"warnings"`
	UnknownErrors   bool `json:"unknownErrors"`
	UnknownWarnings bool `json:"unknownWarnings"`
}

func NewQueueStatus(records []QueueFields) QueueStatusResource {
	s := QueueStatusResource{TotalCount: len(records), Count: len(records)}
	for _, r := range records {
		s.Errors = s.Errors || r.TrackedDownloadStatus == "error"
		s.Warnings = s.Warnings || r.TrackedDownloadStatus == "warning"
	}
	return s
}

// QueueDeleteFlags are the DELETE /queue options of Radarr and Sonarr.
type QueueDeleteFlags struct {
	RemoveFromClient bool
	Blocklist        bool
	SkipRedownload   bool
}

// ParseQueueDeleteFlags reads the flags from the query string. Radarr and Sonarr
// default removeFromClient to true and the others to false.
func ParseQueueDeleteFlags(r *http.Request) QueueDeleteFlags {
	flag := func(name string, fallback bool) bool {
		v, err := strconv.ParseBool(r.URL.Query().Get(name))
		if err != nil {
			return fallback
		}
		return v
	}
	return QueueDeleteFlags{RemoveFromClient: flag("removeFromClient", true), Blocklist: flag("blocklist", false), SkipRedownload: flag("skipRedownload", false)}
}

// QueueBulkBody is the DELETE /queue/bulk body; a flag given there wins over the query string.
type QueueBulkBody struct {
	IDs              []int64 `json:"ids"`
	RemoveFromClient *bool   `json:"removeFromClient"`
	Blocklist        *bool   `json:"blocklist"`
	SkipRedownload   *bool   `json:"skipRedownload"`
}

func (b QueueBulkBody) Flags(base QueueDeleteFlags) QueueDeleteFlags {
	if b.RemoveFromClient != nil {
		base.RemoveFromClient = *b.RemoveFromClient
	}
	if b.Blocklist != nil {
		base.Blocklist = *b.Blocklist
	}
	if b.SkipRedownload != nil {
		base.SkipRedownload = *b.SkipRedownload
	}
	return base
}

var ErrQueueNotFound = errors.New("queue item not found")

// QueueDeleteAction picks the closest existing fulfillment intervention. None of
// them deletes a torrent from the client, so removeFromClient has no effect.
//   - skipRedownload: cancel_intent pauses the torrent, cancels the attempt and
//     the intent, so the title is no longer pursued until the user retries it.
//   - blocklist: replace blacklists the release and removes it from the client
//     without deleting data, then queues the next candidate. It only accepts an
//     attempt whose health was judged failed.
//   - otherwise: retry supersedes the live attempt (pausing its torrent) and
//     searches again, so the title stays wanted.
func QueueDeleteAction(f QueueDeleteFlags) fulfillment.InterventionAction {
	switch {
	case f.SkipRedownload:
		return fulfillment.InterventionCancelIntent
	case f.Blocklist:
		return fulfillment.InterventionBlocklist
	default:
		return fulfillment.InterventionRetry
	}
}

// DeleteQueueAttempt runs the intervention for one attempt. The idempotency key
// is derived from the attempt and flags, so repeating the same DELETE replays
// the recorded result instead of acting again. The returned status is the HTTP status to answer.
func DeleteQueueAttempt(ctx context.Context, control Control, attempt *fulfillment.DownloadAttempt, f QueueDeleteFlags) (int, string) {
	if control == nil {
		return http.StatusServiceUnavailable, "fulfillment intervention unavailable"
	}
	intent, _, err := control.Status(attempt.IntentID)
	if err != nil {
		return interventionStatus(err)
	}
	cmd := fulfillment.InterventionCommand{
		IntentID: attempt.IntentID, Version: intent.PolicyVersion, Action: QueueDeleteAction(f),
		IdempotencyKey: fmt.Sprintf("arr-queue-delete:%d:%t:%t:%t", attempt.ID, f.RemoveFromClient, f.Blocklist, f.SkipRedownload),
	}
	if cmd.Action == fulfillment.InterventionReplace || cmd.Action == fulfillment.InterventionBlocklist {
		cmd.AttemptID = attempt.ID
	}
	if _, err := control.Execute(ctx, fulfillment.ActorSystem, cmd); err != nil {
		return interventionStatus(err)
	}
	return http.StatusOK, ""
}

func interventionStatus(err error) (int, string) {
	var command *fulfillment.CommandError
	switch {
	case errors.Is(err, fulfillment.ErrInterventionUnavailable):
		return http.StatusServiceUnavailable, "fulfillment intervention unavailable"
	case errors.As(err, &command) && command.Kind == fulfillment.ErrKindNotFound:
		return http.StatusNotFound, command.Message
	case errors.As(err, &command):
		return http.StatusConflict, command.Message
	case errors.Is(err, fulfillment.ErrNotFound):
		return http.StatusNotFound, "not found"
	}
	return http.StatusInternalServerError, "fulfillment intervention failed"
}

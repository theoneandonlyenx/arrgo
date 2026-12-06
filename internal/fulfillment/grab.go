package fulfillment

import (
	"context"
	"log/slog"
)

// EventDownloaderDegraded is published once per outage, when the persisted
// downloader health turns degraded; repeated failing polls stay silent.
const EventDownloaderDegraded = "fulfillment.downloader.degraded"

type GrabbedRelease struct {
	IntentID  int64
	AttemptID int64
	Release   string // candidate release title; empty for candidate-less attempts
	// DownloadID is the torrent hash the downloader tracks the attempt by.
	DownloadID string
}

// DownloadID is the canonical torrent hash the downloader knows the attempt by.
func (a *DownloadAttempt) DownloadID() string { return canonicalOrLegacyHash(a.InfoHash) }

// GrabNotifier is deliberately post-add. Providers cannot fail or roll back a
// torrent that is already in the downloader.
type GrabNotifier interface {
	GrabAdded(context.Context, *GrabbedRelease) error
}

// SetGrabNotifier must be called during wiring, before work starts.
func (e *Engine) SetGrabNotifier(notifier GrabNotifier) { e.grabNotifier = notifier }

// notifyGrabbed is best effort: the add already happened, so a notifier error
// is logged and never surfaces to the caller.
func (e *Engine) notifyGrabbed(ctx context.Context, attempt *DownloadAttempt) {
	if e.grabNotifier == nil || attempt == nil {
		return
	}
	grab := &GrabbedRelease{IntentID: attempt.IntentID, AttemptID: attempt.ID, DownloadID: attempt.DownloadID()}
	if attempt.CandidateID != 0 {
		if candidate, err := e.repo.GetCandidate(attempt.CandidateID); err == nil && candidate != nil {
			grab.Release = candidate.Title
		}
	}
	if err := e.grabNotifier.GrabAdded(ctx, grab); err != nil {
		slog.Warn("grab notification failed", "attempt", attempt.ID, "error", err)
	}
}

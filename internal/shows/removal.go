package shows

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"
)

// RemoveOptions picks what goes besides the show itself.
type RemoveOptions struct {
	// DeleteFiles deletes the episode files, the show folder, the torrents and
	// their downloaded data, so the disk space comes back.
	DeleteFiles bool `json:"deleteFiles"`
	// CancelSeerr clears the show from Seerr so it can be requested again.
	CancelSeerr bool `json:"cancelSeerr"`
}

// RemoveResult lists what could not be done; the show is gone either way.
type RemoveResult struct {
	Warnings []string `json:"warnings"`
}

// SeerrRemover is the part of the Seerr client show removal needs.
type SeerrRemover interface {
	CancelRequest(context.Context, fulfillment.ExternalServer, string) error
	DeleteMedia(context.Context, fulfillment.ExternalServer, string) error
}

// ConfigureRemoval gives removal the downloader and Seerr client; either may be nil.
func (s *Service) ConfigureRemoval(client downloader.Client, seerr SeerrRemover) {
	if s.lifecycle != nil {
		s.lifecycle.downloader, s.lifecycle.seerr = client, seerr
	}
}

// Remove deletes a show with the chosen options.
func (s *Service) Remove(ctx context.Context, id int, opts RemoveOptions) (RemoveResult, error) {
	if s.lifecycle == nil {
		return RemoveResult{}, s.repo.Delete(id)
	}
	return s.lifecycle.RemoveWith(ctx, id, opts)
}

// RemoveWith cancels the show's downloads, optionally clears it from Seerr and
// deletes its files, then deletes the show. Steps that depend on another
// service report a warning instead of keeping the show.
func (l *Lifecycle) RemoveWith(ctx context.Context, showID int, opts RemoveOptions) (RemoveResult, error) {
	var result RemoveResult
	warn := func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		log.Printf("show %d removal: %s", showID, msg)
		result.Warnings = append(result.Warnings, msg)
	}
	show, err := l.repo.Get(showID)
	if err != nil {
		return result, err
	}
	if show == nil {
		return result, ErrShowNotFound
	}
	intents, err := l.showIntents(show)
	if err != nil {
		return result, err
	}
	released := map[int64]bool{}
	for _, intent := range intents {
		released[intent.ID] = true
		if err := l.cancelIntent(intent); err != nil {
			warn("could not cancel %s: %v", intent.ExternalKey, err)
		}
	}
	if opts.CancelSeerr {
		l.clearSeerr(ctx, intents, warn)
	}
	if opts.DeleteFiles {
		if err := l.deleteFiles(ctx, show, released, warn); err != nil {
			return result, err
		}
	}
	if err := l.repo.Delete(showID); err != nil {
		return result, err
	}
	if l.notifier != nil {
		payload := seriesPayload(show)
		payload.DeletedFiles = opts.DeleteFiles
		payload.DedupKey = fmt.Sprintf("series-delete:%d", show.ID)
		l.notifier.Notify(notifications.EventTypeSeriesDelete, "Series Removed", fmt.Sprintf("%s (%d) was removed from the library", show.Title, show.Year), payload)
	}
	return result, nil
}

func (l *Lifecycle) cancelIntent(intent *fulfillment.Intent) error {
	if intent.State == fulfillment.IntentCancelled || intent.State == fulfillment.IntentFulfilled {
		return nil
	}
	// Only the intent is cancelled: the downloader reconciler then removes each
	// in-flight torrent itself, which it skips for attempts already cancelled.
	if _, err := l.fulfillmentRepo.CancelWorkForIntent(intent.ID, l.clock.Now()); err != nil {
		return err
	}
	// The policy version makes a removal after a re-request a new cancel, not a replay of the first.
	_, _, err := l.engine.ApplyIntentTransition(fulfillment.TransitionCommand{
		EntityID:       intent.ID,
		To:             fulfillment.IntentCancelled.State(),
		Reason:         fulfillment.ReasonCancelledByUser,
		Actor:          fulfillment.ActorSystem,
		IdempotencyKey: fmt.Sprintf("remove-cancel:%d:%d", intent.ID, intent.PolicyVersion),
	})
	return err
}

// clearSeerr deletes the Seerr media item behind each linked request, which
// also drops the requests; a link without a media ID falls back to the request.
func (l *Lifecycle) clearSeerr(ctx context.Context, intents []*fulfillment.Intent, warn func(string, ...any)) {
	if l.seerr == nil {
		warn("Seerr is not connected, so its request stays")
		return
	}
	servers, err := l.fulfillmentRepo.ListExternalServers("seerr")
	if err != nil {
		warn("could not read Seerr servers: %v", err)
		return
	}
	byID := map[int64]fulfillment.ExternalServer{}
	for _, server := range servers {
		byID[server.ID] = *server
	}
	done := map[string]bool{}
	begun := false
	for _, intent := range intents {
		links, err := l.fulfillmentRepo.ListExternalLinksByIntent(intent.ID)
		if err != nil {
			warn("could not read Seerr links: %v", err)
			continue
		}
		for _, link := range links {
			server, ok := byID[link.ServerID]
			if link.Source != "seerr" || !ok {
				continue
			}
			key := fmt.Sprintf("%d/%s/%s", link.ServerID, link.MediaID, link.RequestID)
			if link.MediaID != "" {
				key = fmt.Sprintf("%d/%s", link.ServerID, link.MediaID)
			}
			if done[key] {
				continue
			}
			done[key] = true
			// One rate-limited operation covers every delete; gating each call
			// would rate-limit all but the first.
			if client, ok := l.seerr.(fulfillment.ExternalOperationClient); ok && !begun {
				if ctx, err = client.BeginOperation(ctx); err != nil {
					warn("Seerr is busy or unreachable, so its request stays: %v", err)
					return
				}
				begun = true
			}
			if link.MediaID != "" {
				err = l.seerr.DeleteMedia(ctx, server, link.MediaID)
			} else {
				err = l.seerr.CancelRequest(ctx, server, link.RequestID)
			}
			if err != nil && fulfillment.ExternalRequestKindOf(err) != fulfillment.ExternalRequestNotFound {
				warn("Seerr did not remove request %s: %v", link.RequestID, err)
			}
		}
	}
}

func (l *Lifecycle) deleteFiles(ctx context.Context, show *Show, released map[int64]bool, warn func(string, ...any)) error {
	files, err := l.fulfillmentRepo.ListImportedMediaFiles()
	if err != nil {
		return err
	}
	now := l.clock.Now()
	var removed, sources []string
	for _, file := range files {
		if !released[file.IntentID] {
			continue
		}
		path := filepath.Clean(file.Path)
		if !filepath.IsAbs(path) {
			warn("skipped a relative library path")
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := l.fulfillmentRepo.MarkImportedMediaRemoved(file.ID, 0, now); err != nil {
			return err
		}
		removed = append(removed, path)
		if source := filepath.Clean(file.SourcePath); filepath.IsAbs(source) && source != path {
			sources = append(sources, source)
		}
	}
	if show.RootFolderPath != "" {
		for _, path := range removed {
			if err := fulfillment.RemoveTitleFolder(show.RootFolderPath, path); err != nil {
				warn("show folder kept: %v", err)
				break
			}
		}
	}
	if l.downloader == nil {
		warn("no downloader is configured, so the downloaded copies stay")
		return nil
	}
	kept := 0
	seen := map[string]bool{}
	for intentID := range released {
		attempts, err := l.fulfillmentRepo.ListAttemptsByIntent(intentID)
		if err != nil {
			return err
		}
		for _, attempt := range attempts {
			if attempt.DownloaderHash == "" || seen[attempt.DownloaderHash] {
				continue
			}
			seen[attempt.DownloaderHash] = true
			err := fulfillment.RemoveReleasedDownload(ctx, l.fulfillmentRepo, l.downloader, attempt.ID, released)
			switch {
			case err == nil, downloader.KindOf(err) == downloader.ErrKindNotFound:
			case errors.Is(err, fulfillment.ErrProtectedMedia):
				kept++
			default:
				kept++
				warn("download %s was not deleted: %v", attempt.DownloaderHash, err)
			}
		}
	}
	if kept > 0 {
		warn("%d download(s) shared with another title or unreachable were kept", kept)
		return nil
	}
	// A download the downloader no longer tracks is still on disk; with no
	// torrent left to seed it, delete it directly.
	for _, source := range sources {
		if err := os.Remove(source); err != nil && !errors.Is(err, os.ErrNotExist) {
			warn("could not delete %s: %v", source, err)
		}
	}
	return nil
}

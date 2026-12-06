package fulfillment

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

// ErrProtectedMedia is returned when a removal cannot be confirmed safe:
// either the torrent's data is shared with verified imported media, or the
// torrent's content path is unknown so safety cannot be established.
var ErrProtectedMedia = errors.New("refusing to delete torrent files: verified-media protection not satisfied")

// SafeRemove removes the downloader torrent for an attempt. With deleteFiles it
// fails closed with ErrProtectedMedia unless the content path is known and holds
// no verified media of any intent; one unverifiable media row blocks every
// deletion on purpose (safety over availability). Without deleteFiles the data stays.
func SafeRemove(ctx context.Context, repo *Repository, client downloader.Client, attemptID int64, deleteFiles bool) error {
	return safeRemove(ctx, repo, client, attemptID, deleteFiles, nil)
}

// RemoveReleasedDownload deletes an attempt's torrent and its files once the
// titles in released are being removed, so a hardlinked download stops holding
// the disk space. Verified media of any other intent in the same content path
// still blocks the deletion with ErrProtectedMedia.
func RemoveReleasedDownload(ctx context.Context, repo *Repository, client downloader.Client, attemptID int64, released map[int64]bool) error {
	attempt, err := repo.GetAttempt(attemptID)
	if err != nil {
		return err
	}
	return removeWithFiles(ctx, repo, client, attempt, func(m *VerifiedMediaFile) bool { return released[m.IntentID] }, nil)
}

// RemoveTitleFolder deletes the title folder that holds file directly under
// root (root/<title>/...), taking subtitles and leftovers with it. It refuses
// anything that is not strictly inside root.
func RemoveTitleFolder(root, file string) error {
	root, file = filepath.Clean(root), filepath.Clean(file)
	if !filepath.IsAbs(root) || !filepath.IsAbs(file) || root == string(filepath.Separator) {
		return fmt.Errorf("refusing to remove a title folder outside a known library root")
	}
	rel, err := filepath.Rel(root, file)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("refusing to remove %q: not inside %q", file, root)
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) < 2 {
		return nil // the file sits in the root itself; it is already gone
	}
	return os.RemoveAll(filepath.Join(root, parts[0]))
}

// safeRemove re-checks eligible, when set, right before the remote command.
func safeRemove(ctx context.Context, repo *Repository, client downloader.Client, attemptID int64, deleteFiles bool, eligible func() error) error {
	attempt, err := repo.GetAttempt(attemptID)
	if err != nil {
		return err
	}
	if attempt.DownloaderHash == "" {
		return fmt.Errorf("attempt %d has no downloader hash", attemptID)
	}
	if !deleteFiles {
		if eligible != nil {
			if err := eligible(); err != nil {
				return err
			}
		}
		return client.Remove(ctx, attempt.DownloaderHash, downloader.RemoveOptions{DeleteFiles: false})
	}
	return removeWithFiles(ctx, repo, client, attempt, nil, eligible)
}

// removeWithFiles ignores the verified media that ignored reports. With an
// ignore filter a torrent already gone from the downloader is success.
func removeWithFiles(ctx context.Context, repo *Repository, client downloader.Client, attempt *DownloadAttempt, ignored func(*VerifiedMediaFile) bool, eligible func() error) error {
	if attempt.DownloaderHash == "" {
		return fmt.Errorf("attempt %d has no downloader hash", attempt.ID)
	}
	torrent, err := client.Inspect(ctx, attempt.DownloaderHash)
	if err != nil {
		return err
	}
	if torrent == nil {
		if ignored != nil {
			return nil // already gone from the downloader
		}
		return ErrProtectedMedia // no observable content identity: fail closed
	}
	// A torrent's content path may hold media imported by any intent
	// (shared/hardlinked), so protection checks all verified media.
	media, err := repo.ListVerifiedMediaFiles()
	if err != nil {
		return err
	}
	if ignored != nil {
		media = slices.DeleteFunc(media, ignored)
	}
	if !contentPathSafe(torrent.ContentPath, media) {
		return ErrProtectedMedia
	}
	if eligible != nil {
		if err := eligible(); err != nil {
			return err
		}
	}
	return client.Remove(ctx, attempt.DownloaderHash, downloader.RemoveOptions{DeleteFiles: true})
}

// ensureIntentAttempting prevents a stale replacement from issuing a remote
// command after cancellation or another terminal controller decision.
func ensureIntentAttempting(repo *Repository, intentID int64) error {
	intent, err := repo.GetIntent(intentID)
	if err != nil {
		return err
	}
	if intent.State != IntentAttempting {
		return fmt.Errorf("%w: intent %d is %s", ErrRetryIneligible, intentID, intent.State)
	}
	return nil
}

// contentPathSafe reports whether the content path is known and no verified
// media file is the content root or under it. Relative media paths fail closed.
func contentPathSafe(contentPath string, media []*VerifiedMediaFile) bool {
	base := filepath.Clean(contentPath)
	if base == "." || base == string(filepath.Separator) || !filepath.IsAbs(base) {
		return false // content path unknown, root, or relative: cannot verify
	}
	for _, m := range media {
		p := filepath.Clean(m.Path)
		if !filepath.IsAbs(p) {
			return false // cannot compare a relative media path
		}
		if p == base || strings.HasPrefix(p, base+string(filepath.Separator)) {
			return false
		}
	}
	return true
}

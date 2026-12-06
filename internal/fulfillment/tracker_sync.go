package fulfillment

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

// TrackerSyncer refreshes qBittorrent's auto-add tracker list daily from an
// operator-supplied URL. It is a zero-intent global work kind.
type TrackerSyncer struct {
	repo      *Repository
	clock     Clock
	client    downloader.Client
	interval  time.Duration
	scheduler *Scheduler
	http      *http.Client
}

// trackerSetter is only implemented by qBittorrent; other adapters record a
// "cannot set tracker list" health instead of failing the run.
type trackerSetter interface {
	SetTrackerList(ctx context.Context, urls []string) error
}

func NewTrackerSyncer(repo *Repository, clock Clock, client downloader.Client, interval time.Duration) (*TrackerSyncer, error) {
	if repo == nil || clock == nil || interval <= 0 {
		return nil, fmt.Errorf("tracker syncer requires repository, clock, and positive interval")
	}
	return &TrackerSyncer{
		repo: repo, clock: clock, client: client, interval: interval,
		http: &http.Client{Timeout: 30 * time.Second},
	}, nil
}

func (s *TrackerSyncer) Register(sched *Scheduler) error {
	if sched == nil {
		return fmt.Errorf("tracker syncer scheduler is required")
	}
	s.scheduler = sched
	sched.RegisterRecurringHandler(WorkKindDownloaderTrackerSync, func(ctx context.Context, _ *WorkItem) (time.Time, error) {
		return s.clock.Now().Add(s.interval), s.Sync(ctx)
	})
	return s.EnsureScheduled()
}

// EnsureScheduled guarantees one pending global tracker-sync item exists and
// reschedules an existing one so a manual edit takes effect now.
func (s *TrackerSyncer) EnsureScheduled() error {
	if s.scheduler == nil {
		return fmt.Errorf("tracker syncer is not registered")
	}
	_, err := s.scheduler.EnqueueGlobal(WorkKindDownloaderTrackerSync, nil, s.clock.Now(), 0)
	if err == ErrDuplicate {
		_, err = s.repo.ReschedulePendingWork(WorkKindDownloaderTrackerSync, SystemWorkIntentID, s.clock.Now(), s.clock.Now())
		return err
	}
	return err
}

// Sync always returns nil so the cadence survives transient network failures;
// the outcome is recorded on the connection row as health evidence.
func (s *TrackerSyncer) Sync(ctx context.Context) error {
	conn, err := s.repo.GetQbittorrentConnection()
	if errors.Is(err, ErrNotFound) {
		return nil // not configured: keep the cadence, write nothing
	}
	if err != nil {
		return nil
	}
	if !conn.Enabled || conn.TrackerListURL == "" {
		return nil
	}
	if s.client == nil {
		_ = s.repo.RecordQbittorrentTrackerSync(s.clock.Now(), "failed", "qBittorrent client is not configured")
		return nil
	}
	if !s.client.Capabilities().Has(downloader.CapabilitySetTrackers) {
		_ = s.repo.RecordQbittorrentTrackerSync(s.clock.Now(), "failed", "download adapter cannot set a tracker list")
		return nil
	}
	setter, ok := s.client.(trackerSetter)
	if !ok {
		_ = s.repo.RecordQbittorrentTrackerSync(s.clock.Now(), "failed", "download adapter cannot set a tracker list")
		return nil
	}
	urls, err := FetchTrackerList(ctx, s.http, conn.TrackerListURL)
	if err != nil {
		_ = s.repo.RecordQbittorrentTrackerSync(s.clock.Now(), "failed", "fetch tracker list: "+err.Error())
		return nil
	}
	if len(urls) == 0 {
		_ = s.repo.RecordQbittorrentTrackerSync(s.clock.Now(), "failed", "tracker list contained no valid tracker URLs")
		return nil
	}
	if err := setter.SetTrackerList(ctx, urls); err != nil {
		_ = s.repo.RecordQbittorrentTrackerSync(s.clock.Now(), "failed", "apply tracker list: "+err.Error())
		return nil
	}
	_ = s.repo.RecordQbittorrentTrackerSync(s.clock.Now(), "healthy", fmt.Sprintf("synced %d trackers", len(urls)))
	return nil
}

// FetchTrackerList returns the deduplicated tracker URLs in source order,
// keeping only udp/http/https/wss lines.
func FetchTrackerList(ctx context.Context, client *http.Client, rawURL string) ([]string, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, resp.Body)
		return nil, fmt.Errorf("tracker list HTTP %d", resp.StatusCode)
	}
	seen := make(map[string]struct{})
	var out []string
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !isTrackerTransport(line) {
			continue
		}
		if _, dup := seen[line]; dup {
			continue
		}
		seen[line] = struct{}{}
		out = append(out, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func isTrackerTransport(line string) bool {
	return strings.HasPrefix(line, "udp://") || strings.HasPrefix(line, "http://") ||
		strings.HasPrefix(line, "https://") || strings.HasPrefix(line, "wss://")
}

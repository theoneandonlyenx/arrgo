package fulfillment

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

// trackerTestClient is a capability-gated fake downloader with the tracker
// write surface the syncer consumes.
type trackerTestClient struct {
	capabilities downloader.Capabilities
	mu           sync.Mutex
	setCalls     int
	lastURLs     []string
}

func (c *trackerTestClient) Name() string { return "tracker-test" }

func (c *trackerTestClient) Capabilities() downloader.Capabilities { return c.capabilities }

func (c *trackerTestClient) Probe(context.Context) error { return nil }

func (c *trackerTestClient) Add(context.Context, string, downloader.AddOptions) error { return nil }

func (c *trackerTestClient) List(context.Context, downloader.ListFilter) ([]downloader.Torrent, error) {
	return nil, nil
}

func (c *trackerTestClient) Inspect(context.Context, string) (*downloader.Torrent, error) {
	return nil, nil
}

func (c *trackerTestClient) Pause(context.Context, ...string) error      { return nil }
func (c *trackerTestClient) Resume(context.Context, ...string) error     { return nil }
func (c *trackerTestClient) Recheck(context.Context, ...string) error    { return nil }
func (c *trackerTestClient) Reannounce(context.Context, ...string) error { return nil }

func (c *trackerTestClient) SetQueuePriority(context.Context, string, downloader.QueuePriority) error {
	return nil
}

func (c *trackerTestClient) SetFilePriority(context.Context, string, []int, downloader.FilePriority) error {
	return nil
}

func (c *trackerTestClient) Trackers(context.Context, string) ([]downloader.TrackerStatus, error) {
	return nil, nil
}

func (c *trackerTestClient) GetFiles(context.Context, string) ([]downloader.FileInfo, error) {
	return nil, nil
}

func (c *trackerTestClient) Remove(context.Context, string, downloader.RemoveOptions) error {
	return nil
}

func (c *trackerTestClient) SetTrackerList(_ context.Context, urls []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.setCalls++
	c.lastURLs = append([]string(nil), urls...)
	return nil
}

func (c *trackerTestClient) calls() (int, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.setCalls, append([]string(nil), c.lastURLs...)
}

func newTrackerSyncer(t *testing.T, client downloader.Client) (*TrackerSyncer, *Repository) {
	t.Helper()
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	syncer, err := NewTrackerSyncer(repo, &fakeClock{now: testClock}, client, 24*time.Hour)
	if err != nil {
		t.Fatalf("new tracker syncer: %v", err)
	}
	return syncer, repo
}

func seededTrackerConn(t *testing.T, repo *Repository, conn QbittorrentConnectionInput) {
	t.Helper()
	if _, err := repo.UpdateQbittorrentConnection(conn, 0, testClock); err != nil {
		t.Fatalf("seed qbittorrent connection: %v", err)
	}
}

func TestTrackerSyncerAppliesListAndRecordsHealth(t *testing.T) {
	client := &trackerTestClient{capabilities: withTrackerCapability()}
	syncer, repo := newTrackerSyncer(t, client)
	tracker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("udp://a.example:1337\n\n# comment line\ndnstxt://invalid.example\nhttps://b.example/announce\nudp://a.example:1337\nwss://c.example/ws\n"))
	}))
	defer tracker.Close()
	seededTrackerConn(t, repo, QbittorrentConnectionInput{Host: tracker.URL, APIKey: "k", TrackerListURL: tracker.URL + "/trackers.txt", Enabled: true})

	if err := syncer.Sync(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}
	calls, urls := client.calls()
	if calls != 1 {
		t.Fatalf("SetTrackerList calls = %d, want 1", calls)
	}
	want := []string{"udp://a.example:1337", "https://b.example/announce", "wss://c.example/ws"}
	if len(urls) != len(want) {
		t.Fatalf("tracker urls = %#v, want %#v", urls, want)
	}
	for i := range want {
		if urls[i] != want[i] {
			t.Fatalf("tracker urls = %#v, want %#v", urls, want)
		}
	}
	conn, err := repo.GetQbittorrentConnection()
	if err != nil {
		t.Fatalf("get connection: %v", err)
	}
	if conn.LastSyncStatus != "healthy" || conn.LastSyncAt == nil || conn.LastSyncMessage != "synced 3 trackers" {
		t.Fatalf("sync evidence = %+v", conn)
	}
}

func TestTrackerSyncerDisabledOrNoURLIsNoOp(t *testing.T) {
	client := &trackerTestClient{capabilities: withTrackerCapability()}
	syncer, repo := newTrackerSyncer(t, client)
	seededTrackerConn(t, repo, QbittorrentConnectionInput{Host: "http://qbt:8080", APIKey: "k", Enabled: true})

	if err := syncer.Sync(context.Background()); err != nil {
		t.Fatalf("sync without URL: %v", err)
	}
	if calls, _ := client.calls(); calls != 0 {
		t.Fatalf("SetTrackerList calls without URL = %d, want 0", calls)
	}
	conn, err := repo.GetQbittorrentConnection()
	if err != nil {
		t.Fatalf("get connection: %v", err)
	}
	if _, err := repo.UpdateQbittorrentConnection(QbittorrentConnectionInput{Host: "http://qbt:8080", TrackerListURL: "https://example/trackers.txt", Enabled: false}, conn.Revision, testClock); err != nil {
		t.Fatalf("disable connection: %v", err)
	}
	if err := syncer.Sync(context.Background()); err != nil {
		t.Fatalf("sync disabled: %v", err)
	}
	if calls, _ := client.calls(); calls != 0 {
		t.Fatalf("SetTrackerList calls disabled = %d, want 0", calls)
	}
	conn, err = repo.GetQbittorrentConnection()
	if err != nil {
		t.Fatalf("get connection: %v", err)
	}
	if conn.LastSyncStatus != "" {
		t.Fatalf("no-op sync recorded evidence: %+v", conn)
	}
}

func TestTrackerSyncerUnconfiguredIsNoOp(t *testing.T) {
	client := &trackerTestClient{capabilities: withTrackerCapability()}
	syncer, _ := newTrackerSyncer(t, client)
	if err := syncer.Sync(context.Background()); err != nil {
		t.Fatalf("sync unconfigured: %v", err)
	}
	if calls, _ := client.calls(); calls != 0 {
		t.Fatalf("SetTrackerList calls unconfigured = %d, want 0", calls)
	}
}

func TestTrackerSyncerMissingCapabilityRecordsFailure(t *testing.T) {
	client := &trackerTestClient{}
	syncer, repo := newTrackerSyncer(t, client)
	seededTrackerConn(t, repo, QbittorrentConnectionInput{Host: "http://qbt:8080", APIKey: "k", TrackerListURL: "https://example/trackers.txt", Enabled: true})
	if err := syncer.Sync(context.Background()); err != nil {
		t.Fatalf("sync without capability: %v", err)
	}
	conn, err := repo.GetQbittorrentConnection()
	if err != nil {
		t.Fatalf("get connection: %v", err)
	}
	if conn.LastSyncStatus != "failed" {
		t.Fatalf("sync evidence = %+v, want failed", conn)
	}
}

func TestTrackerSyncerFetchFailureRecordsHealth(t *testing.T) {
	client := &trackerTestClient{capabilities: withTrackerCapability()}
	syncer, repo := newTrackerSyncer(t, client)
	seededTrackerConn(t, repo, QbittorrentConnectionInput{Host: "http://qbt:8080", APIKey: "k", TrackerListURL: "http://127.0.0.1:1/nope.txt", Enabled: true})
	if err := syncer.Sync(context.Background()); err != nil {
		t.Fatalf("sync fetch failure: %v", err)
	}
	conn, err := repo.GetQbittorrentConnection()
	if err != nil {
		t.Fatalf("get connection: %v", err)
	}
	if conn.LastSyncStatus != "failed" {
		t.Fatalf("sync evidence = %+v, want failed", conn)
	}
}

func TestTrackerSyncerSchedulesAndReschedules(t *testing.T) {
	client := &trackerTestClient{capabilities: withTrackerCapability()}
	syncer, repo := newTrackerSyncer(t, client)
	scheduler := NewScheduler(repo, &fakeClock{now: testClock})
	if err := syncer.Register(scheduler); err != nil {
		t.Fatalf("register: %v", err)
	}
	items, err := repo.ListWorkItems()
	if err != nil {
		t.Fatalf("list work: %v", err)
	}
	if len(items) != 1 || items[0].Kind != WorkKindDownloaderTrackerSync || items[0].State != WorkPending {
		t.Fatalf("scheduled work = %#v", items)
	}
	// A second registration must not duplicate; it reschedules the pending item.
	if err := syncer.EnsureScheduled(); err != nil {
		t.Fatalf("ensure scheduled again: %v", err)
	}
	items, err = repo.ListWorkItems()
	if err != nil {
		t.Fatalf("list work: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("work after duplicate ensure = %d items, want 1", len(items))
	}
}

func TestFetchTrackerListFiltersAndDeduplicates(t *testing.T) {
	tracker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("udp://a.example:1337\n# comment\nhttps://b.example/announce\n\nudp://a.example:1337\nftp://nope.example\nwss://c.example/ws\nhttp://d.example/announce\n"))
	}))
	defer tracker.Close()
	urls, err := FetchTrackerList(context.Background(), tracker.Client(), tracker.URL)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	want := []string{"udp://a.example:1337", "https://b.example/announce", "wss://c.example/ws", "http://d.example/announce"}
	if len(urls) != len(want) {
		t.Fatalf("urls = %#v, want %#v", urls, want)
	}
	for i := range want {
		if urls[i] != want[i] {
			t.Fatalf("urls = %#v, want %#v", urls, want)
		}
	}
}

func withTrackerCapability() downloader.Capabilities {
	var caps downloader.Capabilities
	caps.Add(downloader.CapabilitySetTrackers)
	return caps
}

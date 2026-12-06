package downloader_test

import (
	"context"
	"slices"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

func newDelugeTest(t *testing.T) (*delugeFake, *downloader.DelugeClient) {
	t.Helper()
	store := newContractStore()
	seedContract(store)
	fake := newDelugeFake(store)
	srv := fake.start(t)
	t.Cleanup(srv.Close)
	c, err := downloader.NewDelugeClient(srv.URL+"/json/", contractSecret)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return fake, c
}

func TestDelugeClient_RejectsBlankPassword(t *testing.T) {
	if _, err := downloader.NewDelugeClient("http://deluge:8112", " "); err == nil {
		t.Fatal("blank password must be rejected")
	}
}

func TestDelugeClient_ReloginOnceWhenSessionExpires(t *testing.T) {
	fake, c := newDelugeTest(t)
	ctx := context.Background()
	if err := c.Probe(ctx); err != nil {
		t.Fatalf("probe: %v", err)
	}
	fake.store.mu.Lock()
	fake.session = ""
	fake.store.mu.Unlock()
	if _, err := c.Inspect(ctx, hashA); err != nil {
		t.Fatalf("inspect after expiry: %v", err)
	}
	fake.store.mu.Lock()
	defer fake.store.mu.Unlock()
	if fake.sessions != 2 {
		t.Fatalf("logins = %d, want 2", fake.sessions)
	}
}

func TestDelugeClient_ConnectsToFirstHost(t *testing.T) {
	fake, c := newDelugeTest(t)
	fake.connected = false
	fake.hosts = [][]any{{"host-1", "127.0.0.1", 58846, "localclient"}, {"host-2", "other", 58846, ""}}
	if err := c.Probe(context.Background()); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if !slices.Equal(fake.connects, []string{"host-1"}) {
		t.Fatalf("connects = %v", fake.connects)
	}
}

func TestDelugeClient_NoDaemonIsUnavailable(t *testing.T) {
	fake, c := newDelugeTest(t)
	fake.connected = false
	if got := downloader.KindOf(c.Probe(context.Background())); got != downloader.ErrKindUnavailable {
		t.Fatalf("kind = %q, want unavailable", got)
	}
}

func TestDelugeClient_AddWithoutLabelPlugin(t *testing.T) {
	fake, c := newDelugeTest(t)
	fake.labelPlugin = false
	if err := c.Add(context.Background(), magnetC, downloader.AddOptions{Tags: []string{"ArrGo"}}); err != nil {
		t.Fatalf("add: %v", err)
	}
	got, ok := fake.store.get(hashC)
	if !ok || len(got.Tags) != 0 || len(fake.labels) != 0 {
		t.Fatalf("torrent = %+v, labels = %v; want added without a label", got, fake.labels)
	}
}

func TestDelugeClient_AddLowercasesLabel(t *testing.T) {
	fake, c := newDelugeTest(t)
	if err := c.Add(context.Background(), magnetC, downloader.AddOptions{Tags: []string{"ArrGo"}, Paused: true}); err != nil {
		t.Fatalf("add: %v", err)
	}
	got, _ := fake.store.get(hashC)
	if !slices.Equal(got.Tags, []string{"arrgo"}) || !got.Paused {
		t.Fatalf("torrent = %+v", got)
	}
}

func TestDelugeClient_StateMapping(t *testing.T) {
	fake, c := newDelugeTest(t)
	for raw, want := range map[string]downloader.TorrentState{
		"Downloading": downloader.StateDownloading, "Seeding": downloader.StateSeeding,
		"Paused": downloader.StatePaused, "Checking": downloader.StateChecking,
		"Queued": downloader.StateQueued, "Allocating": downloader.StateAllocating,
		"Moving": downloader.StateMoving, "Error": downloader.StateError, "Weird": downloader.StateUnknown,
	} {
		fake.store.mu.Lock()
		fake.states[hashA] = raw
		fake.store.mu.Unlock()
		tor, err := c.Inspect(context.Background(), hashA)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if tor.State != want {
			t.Errorf("%s: state = %q, want %q", raw, tor.State, want)
		}
		if raw == "Error" && (tor.IsComplete() || tor.RawState != "Error: OK") {
			t.Errorf("error torrent = %+v; must keep the message and never be complete", tor)
		}
	}
}

func TestDelugeClient_InspectMapsFields(t *testing.T) {
	_, c := newDelugeTest(t)
	tor, err := c.Inspect(context.Background(), hashA)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if tor.Progress != 1 || tor.ContentPath != "/downloads/Movie.2020.1080p" || tor.SwarmSeeds != 7 ||
		tor.SwarmPeers != -1 || tor.Availability != -1 || tor.AddedAt.Unix() != 1700000000 {
		t.Fatalf("torrent = %+v", tor)
	}
}

func TestDelugeClient_SetFilePriority(t *testing.T) {
	fake, c := newDelugeTest(t)
	ctx := context.Background()
	if err := c.SetFilePriority(ctx, hashA, []int{1}, downloader.FilePrioritySkip); err != nil {
		t.Fatalf("set priority: %v", err)
	}
	fake.store.mu.Lock()
	got := fake.priorities[hashA]
	fake.store.mu.Unlock()
	if !slices.Equal(got, []int{4, 0}) {
		t.Fatalf("priorities = %v, want [4 0]", got)
	}
	files, err := c.GetFiles(ctx, hashA)
	if err != nil || files[0].Priority != downloader.FilePriorityNormal || files[1].Priority != downloader.FilePrioritySkip {
		t.Fatalf("files = %+v, %v", files, err)
	}
	if downloader.KindOf(c.SetFilePriority(ctx, hashA, []int{5}, downloader.FilePrioritySkip)) != downloader.ErrKindRejected {
		t.Fatal("an out-of-range index must be rejected")
	}
}

func TestDelugeClient_DefaultSavePath(t *testing.T) {
	_, c := newDelugeTest(t)
	got, err := c.DefaultSavePath(context.Background())
	if err != nil || got != "/downloads" {
		t.Fatalf("default save path = %q, %v", got, err)
	}
}

func TestDelugeClient_TrackersUnsupported(t *testing.T) {
	_, c := newDelugeTest(t)
	if c.Capabilities().Has(downloader.CapabilityTrackers) || c.Capabilities().Has(downloader.CapabilitySetTrackers) {
		t.Fatal("Deluge must not claim tracker capabilities")
	}
	if _, err := c.Trackers(context.Background(), hashA); downloader.KindOf(err) != downloader.ErrKindRejected {
		t.Fatalf("trackers error = %v", err)
	}
}

func TestDelugeClient_RemoveAbsentSucceeds(t *testing.T) {
	_, c := newDelugeTest(t)
	if err := c.Remove(context.Background(), hashC, downloader.RemoveOptions{}); err != nil {
		t.Fatalf("remove absent: %v", err)
	}
}

func TestDelugeClient_ReconnectsAfterDaemonRestart(t *testing.T) {
	fake, c := newDelugeTest(t)
	ctx := context.Background()
	if err := c.Probe(ctx); err != nil {
		t.Fatalf("probe: %v", err)
	}
	fake.store.mu.Lock()
	fake.connected = false
	fake.hosts = [][]any{{"host-1", "127.0.0.1", 58846, "localclient"}}
	fake.store.mu.Unlock()
	if _, err := c.Inspect(ctx, hashA); err != nil {
		t.Fatalf("inspect after daemon restart: %v", err)
	}
	if !slices.Equal(fake.connects, []string{"host-1"}) {
		t.Fatalf("connects = %v", fake.connects)
	}
}

func TestDelugeClient_DaemonStaysDownIsUnavailable(t *testing.T) {
	fake, c := newDelugeTest(t)
	ctx := context.Background()
	if err := c.Probe(ctx); err != nil {
		t.Fatalf("probe: %v", err)
	}
	fake.store.mu.Lock()
	fake.connected = false
	fake.hosts = [][]any{{"host-1"}}
	fake.refuseConn = true
	fake.store.mu.Unlock()
	if got := downloader.KindOf(c.Probe(ctx)); got != downloader.ErrKindUnavailable {
		t.Fatalf("kind = %q, want unavailable", got)
	}
}

func TestDelugeClient_AddSurvivesLabelFailures(t *testing.T) {
	fake, c := newDelugeTest(t)
	ctx := context.Background()
	fake.labels = []string{"arrgo"}
	fake.hideLabels = true
	if err := c.Add(ctx, magnetC, downloader.AddOptions{Tags: []string{"ArrGo"}}); err != nil {
		t.Fatalf("add with existing label: %v", err)
	}
	if got, _ := fake.store.get(hashC); !slices.Equal(got.Tags, []string{"arrgo"}) {
		t.Fatalf("torrent = %+v, want labelled", got)
	}
	const hashD = "dddddddddddddddddddddddddddddddddddddddd"
	fake.labelFails = true
	if err := c.Add(ctx, "magnet:?xt=urn:btih:"+hashD, downloader.AddOptions{Tags: []string{"ArrGo"}}); err != nil {
		t.Fatalf("add with failing label: %v", err)
	}
	if _, ok := fake.store.get(hashD); !ok {
		t.Fatal("torrent must stay added")
	}
}

func TestDelugeClient_ControlSkipsAbsentHashes(t *testing.T) {
	fake, c := newDelugeTest(t)
	ctx := context.Background()
	if err := c.Pause(ctx, hashA, hashC); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if got, _ := fake.store.get(hashA); !got.Paused {
		t.Fatal("known hash must be paused")
	}
	if err := c.Recheck(ctx, hashC); err != nil {
		t.Fatalf("recheck of only-absent hashes: %v", err)
	}
	if err := c.Reannounce(ctx, hashA, hashC); err != nil {
		t.Fatalf("reannounce: %v", err)
	}
	if !slices.Equal(fake.store.Reannounce, []string{hashA}) || len(fake.store.Rechecks) != 0 {
		t.Fatalf("reannounce = %v, rechecks = %v", fake.store.Reannounce, fake.store.Rechecks)
	}
}

func TestDelugeClient_FilePriorityValues(t *testing.T) {
	fake, c := newDelugeTest(t)
	ctx := context.Background()
	if err := c.SetFilePriority(ctx, hashA, []int{0}, downloader.FilePriorityHigh); err != nil {
		t.Fatal(err)
	}
	if err := c.SetFilePriority(ctx, hashA, []int{1}, downloader.FilePriorityMaximum); err != nil {
		t.Fatal(err)
	}
	if got := fake.priorities[hashA]; !slices.Equal(got, []int{7, 7}) {
		t.Fatalf("priorities = %v, want [7 7]", got)
	}
	if err := c.SetFilePriority(ctx, hashA, []int{0}, downloader.FilePriorityNormal); err != nil {
		t.Fatal(err)
	}
	fake.priorities[hashA] = []int{1, 5}
	files, _ := c.GetFiles(ctx, hashA)
	if files[0].Priority != downloader.FilePriorityNormal || files[1].Priority != downloader.FilePriorityHigh {
		t.Fatalf("files = %+v", files)
	}
}

package fulfillment

import (
	"errors"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

func TestDownloadClientTypeSecretAndTrackerRules(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	// Transmission's RPC password is optional, and tracker lists are
	// qBittorrent-only, so the URL is dropped.
	conn, err := repo.UpdateQbittorrentConnection(QbittorrentConnectionInput{
		ClientType: "transmission", Host: "http://tr:9091", Username: "admin",
		TrackerListURL: "https://example/trackers.txt", Enabled: true,
	}, 0, testClock)
	if err != nil {
		t.Fatal(err)
	}
	if conn.ClientType != "transmission" || conn.Username != "admin" || conn.HasAPIKey || conn.TrackerListURL != "" {
		t.Fatalf("transmission connection = %+v", conn)
	}
	conn, err = repo.UpdateQbittorrentConnection(QbittorrentConnectionInput{
		ClientType: "transmission", Host: "http://tr:9091", APIKey: "pw", Enabled: true,
	}, conn.Revision, testClock)
	if err != nil {
		t.Fatal(err)
	}
	// Switching type with a blank secret must not carry Transmission's
	// password over to Deluge.
	if _, err := repo.UpdateQbittorrentConnection(QbittorrentConnectionInput{
		ClientType: "deluge", Host: "http://deluge:8112", Enabled: true,
	}, conn.Revision, testClock); !errors.Is(err, ErrSecretRequired) {
		t.Fatalf("deluge without password = %v, want ErrSecretRequired", err)
	}
	conn, err = repo.UpdateQbittorrentConnection(QbittorrentConnectionInput{
		ClientType: "deluge", Host: "http://deluge:8112",
	}, conn.Revision, testClock)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := repo.QbittorrentConnectionCredentials()
	if err != nil || creds.ClientType != "deluge" || creds.Secret != "" || conn.HasAPIKey {
		t.Fatalf("after type switch credentials = %+v, %v", creds, err)
	}
}

func TestRemotePathMappingsReplaceAll(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	if got, err := repo.ListRemotePathMappings(); err != nil || len(got) != 0 {
		t.Fatalf("empty list = %v, %v", got, err)
	}
	saved, err := repo.ReplaceRemotePathMappings([]downloader.PathMapping{
		{Host: "http://QBT:8080", RemotePath: "/downloads/", LocalPath: "/data/downloads/"},
		{Host: "seedbox", RemotePath: `D:\Torrents\`, LocalPath: "/mnt/seedbox"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []downloader.PathMapping{
		{Host: "qbt", RemotePath: "/downloads", LocalPath: "/data/downloads"},
		{Host: "seedbox", RemotePath: `D:\Torrents`, LocalPath: "/mnt/seedbox"},
	}
	if len(saved) != 2 || saved[0] != want[0] || saved[1] != want[1] {
		t.Fatalf("saved = %+v", saved)
	}
	// An invalid list is rejected whole and leaves the saved one untouched.
	if _, err := repo.ReplaceRemotePathMappings([]downloader.PathMapping{
		{Host: "qbt", RemotePath: "/a", LocalPath: "/x"},
		{Host: "qbt", RemotePath: "/b", LocalPath: "relative"},
	}); err == nil {
		t.Fatal("relative local path accepted")
	}
	if got, _ := repo.ListRemotePathMappings(); len(got) != 2 {
		t.Fatalf("rejected replace changed the list: %+v", got)
	}
	if got, err := repo.ReplaceRemotePathMappings(nil); err != nil || len(got) != 0 {
		t.Fatalf("clear = %v, %v", got, err)
	}
}

func TestQbittorrentConnectionRedactsAndKeepsSecretOnBlank(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	created, err := repo.UpdateQbittorrentConnection(QbittorrentConnectionInput{
		Host: "http://qbt:8080", APIKey: "secret", TrackerListURL: "https://example/trackers.txt", Enabled: true,
	}, 0, testClock)
	if err != nil {
		t.Fatal(err)
	}
	if created.HasAPIKey != true || created.Revision != 1 {
		t.Fatalf("redacted config = %#v", created)
	}
	updated, err := repo.UpdateQbittorrentConnection(QbittorrentConnectionInput{
		Host: "http://qbt:8080", TrackerListURL: "https://next.example/trackers.txt", Enabled: true,
	}, created.Revision, testClock)
	if err != nil {
		t.Fatal(err)
	}
	if updated.TrackerListURL != "https://next.example/trackers.txt" || !updated.HasAPIKey || updated.Revision != 2 {
		t.Fatalf("updated config = %#v", updated)
	}
	creds, err := repo.QbittorrentConnectionCredentials()
	if err != nil {
		t.Fatal(err)
	}
	if creds.ClientType != "qbittorrent" || creds.Host != "http://qbt:8080" || creds.Secret != "secret" || !creds.Enabled {
		t.Fatalf("credentials = %+v", creds)
	}
	_, err = repo.UpdateQbittorrentConnection(QbittorrentConnectionInput{Host: "http://qbt:8080"}, 1, testClock)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("stale update error = %v, want ErrConflict", err)
	}
}

func TestQbittorrentConnectionRejectsInvalidInput(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	cases := []QbittorrentConnectionInput{
		{Host: "", APIKey: "k", Enabled: true},
		{Host: "qbt:8080", APIKey: "k"},
		{Host: "ftp://qbt:8080", APIKey: "k"},
		{Host: "http://qbt:8080", TrackerListURL: "ftp://example/trackers"},
		{ClientType: "sabnzbd", Host: "http://qbt:8080", APIKey: "k"},
		{Host: "http://qbt:8080", Enabled: true},
		{ClientType: "deluge", Host: "http://deluge:8112", Enabled: true},
	}
	for i, input := range cases {
		if _, err := repo.UpdateQbittorrentConnection(input, 0, testClock); err == nil {
			t.Fatalf("case %d accepted invalid input %#v", i, input)
		}
	}
	if _, err := repo.GetQbittorrentConnection(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unconfigured get = %v, want ErrNotFound", err)
	}
}

func TestQbittorrentTrackerSyncEvidenceAndRuntimeConfig(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	if _, err := repo.UpdateQbittorrentConnection(QbittorrentConnectionInput{
		Host: "http://qbt:8080", APIKey: "secret", Enabled: true,
	}, 0, testClock); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordQbittorrentTrackerSync(testClock, "healthy", "synced 3 trackers"); err != nil {
		t.Fatal(err)
	}
	conn, err := repo.GetQbittorrentConnection()
	if err != nil {
		t.Fatal(err)
	}
	if conn.LastSyncStatus != "healthy" || conn.LastSyncMessage != "synced 3 trackers" || conn.LastSyncAt == nil || !conn.LastSyncAt.Equal(testClock) {
		t.Fatalf("sync evidence = %+v", conn)
	}
	config, err := repo.QbittorrentConnectionRuntimeConfig()
	if err != nil {
		t.Fatal(err)
	}
	if config.APIKey != "secret" || config.Host != "http://qbt:8080" {
		t.Fatalf("runtime config = %+v", config)
	}
	// Evidence recording must not bump the revision or leak through Get.
	after, err := repo.GetQbittorrentConnection()
	if err != nil {
		t.Fatal(err)
	}
	if after.Revision != conn.Revision {
		t.Fatalf("evidence recording bumped revision: %+v", after)
	}
}

func TestQbittorrentConnectionEnvSeedOnce(t *testing.T) {
	td := newTestDB(t)
	repo := NewRepository(td.db.DB)
	// Seed on first boot (env fallback); a later Get returns ErrNotFound only
	// when nothing was ever configured.
	if _, err := repo.UpdateQbittorrentConnection(QbittorrentConnectionInput{
		Host: "http://qbt:8080", APIKey: "seed-key",
	}, 0, testClock); err != nil {
		t.Fatal(err)
	}
	config, err := repo.QbittorrentConnectionRuntimeConfig()
	if err != nil {
		t.Fatal(err)
	}
	if config.APIKey != "seed-key" || config.UpdatedAt.IsZero() {
		t.Fatalf("seeded config = %+v", config)
	}
}

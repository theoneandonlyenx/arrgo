package downloader

import "testing"

func TestNewClient(t *testing.T) {
	for _, typ := range []string{ClientQBittorrent, ""} {
		c, err := NewClient(typ, "http://qbt:8080", "", "key")
		if err != nil || c.Name() != "qBittorrent" {
			t.Fatalf("NewClient(%q) = %v, %v", typ, c, err)
		}
	}
	if c, err := NewClient(ClientQBittorrent, "http://qbt:8080", "", ""); err == nil || c != nil {
		t.Fatalf("qBittorrent without a key = %v, %v; want an error and no client", c, err)
	}
	if _, err := NewClient("sabnzbd", "http://x", "", "k"); err == nil {
		t.Fatal("unknown client type must be rejected")
	}
}

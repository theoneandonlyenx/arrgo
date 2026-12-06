package downloader

import "testing"

func TestMapToLocalAndBack(t *testing.T) {
	mappings := []PathMapping{
		{Host: "qbt", RemotePath: "/downloads", LocalPath: "/data/dl"},
		{Host: "qbt", RemotePath: "/downloads/tv", LocalPath: "/tv-dl"},
		{Host: "other", RemotePath: "/other", LocalPath: "/o"},
		{Host: "win", RemotePath: `D:\Torrents`, LocalPath: "/mnt/torrents"},
		{Host: "rooted", RemotePath: "/", LocalPath: "/srv/root"},
	}
	cases := []struct {
		name, client, remote, local string
	}{
		{"exact folder", "http://qbt:8080", "/downloads", "/data/dl"},
		{"nested", "http://QBT:8080/", "/downloads/Movie/a.mkv", "/data/dl/Movie/a.mkv"},
		{"longest prefix wins", "http://qbt:8080", "/downloads/tv/Show/e1.mkv", "/tv-dl/Show/e1.mkv"},
		{"component boundary", "http://qbt:8080", "/downloads2/x", "/downloads2/x"},
		{"no match", "http://qbt:8080", "/elsewhere/x", "/elsewhere/x"},
		{"other host ignored", "http://qbt:8080", "/other/x", "/other/x"},
		{"windows case-insensitive", "http://win:9091", `d:\torrents\Movie\a.mkv`, "/mnt/torrents/Movie/a.mkv"},
		{"windows forward slashes", "http://win:9091", `D:/Torrents/Movie`, "/mnt/torrents/Movie"},
		{"windows boundary", "http://win:9091", `D:\Torrents2\x`, `D:\Torrents2\x`},
		{"root mapping", "http://rooted", "/a/b", "/srv/root/a/b"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := MapToLocal(mappings, c.client, c.remote); got != c.local {
				t.Fatalf("MapToLocal(%q) = %q, want %q", c.remote, got, c.local)
			}
		})
	}

	back := []struct{ client, local, remote string }{
		{"http://qbt:8080", "/data/dl/Movie", "/downloads/Movie"},
		{"http://qbt:8080", "/tv-dl", "/downloads/tv"},
		{"http://qbt:8080", "/data/dl2/x", "/data/dl2/x"},
		{"http://qbt:8080", "/o/x", "/o/x"},
		{"http://win:9091", "/mnt/torrents/Movie/a.mkv", `D:\Torrents\Movie\a.mkv`},
		{"http://rooted", "/srv/root/a", "/a"},
		{"http://qbt:8080", "", ""},
	}
	for _, c := range back {
		if got := MapToRemote(mappings, c.client, c.local); got != c.remote {
			t.Errorf("MapToRemote(%q) = %q, want %q", c.local, got, c.remote)
		}
	}
}

func TestNormalizePathMappings(t *testing.T) {
	got, err := NormalizePathMappings([]PathMapping{
		{Host: "http://QBT:8080/api", RemotePath: "/downloads/", LocalPath: "/data/dl/"},
		{Host: "win", RemotePath: `C:/Torrents/`, LocalPath: "/mnt/t"},
		{Host: "root", RemotePath: "/", LocalPath: "/"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []PathMapping{
		{Host: "qbt", RemotePath: "/downloads", LocalPath: "/data/dl"},
		{Host: "win", RemotePath: `C:\Torrents`, LocalPath: "/mnt/t"},
		{Host: "root", RemotePath: "/", LocalPath: "/"},
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("mapping %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	bad := [][]PathMapping{
		{{Host: "", RemotePath: "/a", LocalPath: "/b"}},
		{{Host: "h", RemotePath: "", LocalPath: "/b"}},
		{{Host: "h", RemotePath: "/a", LocalPath: ""}},
		{{Host: "h", RemotePath: "downloads", LocalPath: "/b"}},
		{{Host: "h", RemotePath: "/a", LocalPath: "relative/b"}},
		{{Host: "h", RemotePath: "/a", LocalPath: "/b"}, {Host: "H:9091", RemotePath: "/a/", LocalPath: "/c"}},
		{{Host: "h", RemotePath: `C:\A`, LocalPath: "/b"}, {Host: "h", RemotePath: `c:\a`, LocalPath: "/c"}},
	}
	for i, in := range bad {
		if _, err := NormalizePathMappings(in); err == nil {
			t.Errorf("case %d accepted %+v", i, in)
		}
	}
}

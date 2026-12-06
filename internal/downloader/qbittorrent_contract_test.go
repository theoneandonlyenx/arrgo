package downloader_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

func TestQBittorrentClientContract(t *testing.T) {
	runClientContract(t, clientHarness{
		name:  "qbittorrent",
		serve: serveQBittorrentContract,
		connect: func(url, secret string) (downloader.Client, error) {
			return downloader.NewQBittorrentClient(url, secret)
		},
	})
}

func serveQBittorrentContract(t *testing.T, store *contractStore) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+contractSecret {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		store.mu.Lock()
		defer store.mu.Unlock()
		hashes := func() []string {
			_ = r.ParseMultipartForm(1 << 20)
			return strings.Split(r.FormValue("hashes"), "|")
		}
		switch strings.TrimPrefix(r.URL.Path, "/api/v2") {
		case "/app/preferences":
			_, _ = w.Write([]byte(`{"save_path":"/downloads"}`))
		case "/torrents/add":
			_ = r.ParseMultipartForm(1 << 20)
			hash := downloader.HashFromMagnet(r.FormValue("urls"))
			if _, ok := store.Torrents[hash]; ok {
				w.WriteHeader(http.StatusConflict)
				return
			}
			var tags []string
			if v := r.FormValue("tags"); v != "" {
				tags = strings.Split(v, ",")
			}
			store.Torrents[hash] = &contractTorrent{Hash: hash, Name: "added", SavePath: r.FormValue("savepath"), Tags: tags,
				Files: []contractFile{{Name: "added.mkv", Size: 1000}}}
		case "/torrents/info":
			if store.Malformed {
				_, _ = w.Write([]byte("not json"))
				return
			}
			filter := r.URL.Query().Get("hashes")
			out := []map[string]any{}
			for _, tor := range store.Torrents {
				if filter != "" && !strings.Contains("|"+filter+"|", "|"+tor.Hash+"|") {
					continue
				}
				state := "downloading"
				switch {
				case tor.Paused:
					state = "pausedDL"
				case tor.Progress >= 1:
					state = "uploading"
				}
				out = append(out, map[string]any{"hash": tor.Hash, "name": tor.Name, "save_path": tor.SavePath,
					"progress": tor.Progress, "state": state, "tags": strings.Join(tor.Tags, ", ")})
			}
			_ = json.NewEncoder(w).Encode(out)
		case "/torrents/files":
			tor, ok := store.Torrents[r.URL.Query().Get("hash")]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			out := []map[string]any{}
			for i, f := range tor.Files {
				out = append(out, map[string]any{"index": i, "name": f.Name, "size": f.Size, "progress": f.Progress, "priority": 1})
			}
			_ = json.NewEncoder(w).Encode(out)
		case "/torrents/delete":
			for _, h := range hashes() {
				store.Removals = append(store.Removals, contractRemoval{h, r.FormValue("deleteFiles") == "true"})
				delete(store.Torrents, h)
			}
		case "/torrents/pause", "/torrents/resume":
			for _, h := range hashes() {
				if tor, ok := store.Torrents[h]; ok {
					tor.Paused = strings.HasSuffix(r.URL.Path, "pause")
				}
			}
		case "/torrents/recheck":
			store.Rechecks = append(store.Rechecks, hashes()...)
		case "/torrents/reannounce":
			store.Reannounce = append(store.Reannounce, hashes()...)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

package downloader_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

func TestTransmissionClientContract(t *testing.T) {
	runClientContract(t, clientHarness{
		name:  "transmission",
		serve: serveTransmissionContract,
		connect: func(url, secret string) (downloader.Client, error) {
			return downloader.NewTransmissionClient(url, "admin", secret)
		},
	})
}

const contractSessionID = "contract-session"

func serveTransmissionContract(t *testing.T, store *contractStore) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/transmission/rpc" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if user, pass, ok := r.BasicAuth(); !ok || user != "admin" || pass != contractSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get("X-Transmission-Session-Id") != contractSessionID {
			w.Header().Set("X-Transmission-Session-Id", contractSessionID)
			w.WriteHeader(http.StatusConflict)
			return
		}
		var req struct {
			Method    string `json:"method"`
			Arguments struct {
				IDs             []string `json:"ids"`
				Filename        string   `json:"filename"`
				DownloadDir     string   `json:"download-dir"`
				Labels          []string `json:"labels"`
				Paused          bool     `json:"paused"`
				DeleteLocalData bool     `json:"delete-local-data"`
			} `json:"arguments"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		ids := req.Arguments.IDs
		store.mu.Lock()
		defer store.mu.Unlock()
		var args any = map[string]any{}
		switch req.Method {
		case "session-get":
			args = map[string]any{"download-dir": "/downloads"}
		case "torrent-add":
			hash := downloader.HashFromMagnet(req.Arguments.Filename)
			if _, ok := store.Torrents[hash]; ok {
				args = map[string]any{"torrent-duplicate": map[string]any{"hashString": hash}}
				break
			}
			// Like Transmission 3.x, labels on torrent-add are ignored; the
			// adapter must set them with torrent-set.
			store.Torrents[hash] = &contractTorrent{Hash: hash, Name: "added", SavePath: req.Arguments.DownloadDir,
				Paused: req.Arguments.Paused, Files: []contractFile{{Name: "added.mkv", Size: 1000}}}
			args = map[string]any{"torrent-added": map[string]any{"hashString": hash}}
		case "torrent-get":
			if store.Malformed {
				_, _ = w.Write([]byte("not json"))
				return
			}
			torrents := []map[string]any{}
			for _, tor := range store.Torrents {
				if ids != nil && !slices.Contains(ids, tor.Hash) {
					continue
				}
				status := 4
				switch {
				case tor.Paused:
					status = 0
				case tor.Progress >= 1:
					status = 6
				}
				files, stats := []map[string]any{}, []map[string]any{}
				for _, f := range tor.Files {
					files = append(files, map[string]any{"name": f.Name, "length": f.Size, "bytesCompleted": int64(float64(f.Size) * f.Progress)})
					stats = append(stats, map[string]any{"wanted": true, "priority": 0})
				}
				torrents = append(torrents, map[string]any{"hashString": tor.Hash, "name": tor.Name, "status": status,
					"percentDone": tor.Progress, "downloadDir": tor.SavePath, "labels": tor.Tags, "metadataPercentComplete": 1,
					"rateDownload": 100, "peersSendingToUs": 1, "files": files, "fileStats": stats})
			}
			args = map[string]any{"torrents": torrents}
		case "torrent-remove":
			for _, h := range ids {
				store.Removals = append(store.Removals, contractRemoval{h, req.Arguments.DeleteLocalData})
				delete(store.Torrents, h)
			}
		case "torrent-stop", "torrent-start":
			for _, h := range ids {
				if tor, ok := store.Torrents[h]; ok {
					tor.Paused = req.Method == "torrent-stop"
				}
			}
		case "torrent-set":
			for _, h := range ids {
				if tor, ok := store.Torrents[h]; ok && req.Arguments.Labels != nil {
					tor.Tags = req.Arguments.Labels
				}
			}
		case "torrent-verify":
			store.Rechecks = append(store.Rechecks, ids...)
		case "torrent-reannounce":
			store.Reannounce = append(store.Reannounce, ids...)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"result": "method name not recognized"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "arguments": args})
	}))
}

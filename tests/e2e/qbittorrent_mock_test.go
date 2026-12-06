package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

type MockTorrent struct {
	Hash     string  `json:"hash"`
	Name     string  `json:"name"`
	Progress float64 `json:"progress"`
	State    string  `json:"state"`
	SavePath string  `json:"save_path"`
	Size     int64   `json:"size"`
	Dlspeed  int64   `json:"dlspeed"`
	Eta      int64   `json:"eta"`
	Category string  `json:"category"`
	Files    []MockTorrentFile
}

type MockTorrentFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type MockQBittorrentServer struct {
	Server *httptest.Server
	mu     sync.RWMutex
	apiKey string

	Torrents map[string]*MockTorrent

	AddedCount int

	DeletedHashes []string

	t *testing.T
}

func NewMockQBittorrentServer(apiKey string, t *testing.T) *MockQBittorrentServer {
	mock := &MockQBittorrentServer{
		apiKey:   apiKey,
		Torrents: make(map[string]*MockTorrent),
		t:        t,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v2/app/version", mock.authenticate(mock.handleVersion))
	mux.HandleFunc("/api/v2/app/preferences", mock.authenticate(mock.handlePreferences))
	mux.HandleFunc("/api/v2/torrents/add", mock.authenticate(mock.handleAdd))
	mux.HandleFunc("/api/v2/torrents/info", mock.authenticate(mock.handleInfo))
	mux.HandleFunc("/api/v2/torrents/files", mock.authenticate(mock.handleFiles))
	mux.HandleFunc("/api/v2/torrents/delete", mock.authenticate(mock.handleDelete))

	mock.Server = httptest.NewServer(mux)
	return mock
}

func (m *MockQBittorrentServer) Close() {
	m.Server.Close()
}

func (m *MockQBittorrentServer) URL() string {
	return m.Server.URL
}

func (m *MockQBittorrentServer) SimulateProgress(hash string, progress float64, state string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if torrent, ok := m.Torrents[hash]; ok {
		torrent.Progress = progress
		torrent.State = state
		if progress >= 1.0 {
			torrent.Eta = 0
			torrent.Dlspeed = 0
		}
	}
}

func (m *MockQBittorrentServer) handleVersion(w http.ResponseWriter, r *http.Request) {
	_, _ = w.Write([]byte("5.0.0"))
}

func (m *MockQBittorrentServer) handlePreferences(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte("{}"))
}

func (m *MockQBittorrentServer) authenticate(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if values := r.Header.Values("Authorization"); len(values) != 1 || values[0] != "Bearer "+m.apiKey {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func (m *MockQBittorrentServer) handleAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if err := r.ParseMultipartForm(10 << 20); err != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}

	magnetURL := r.FormValue("urls")
	savePath := r.FormValue("savepath")
	category := r.FormValue("category")

	hash := extractHashFromMagnet(magnetURL)
	if hash == "" {
		hash = fmt.Sprintf("mockhash%d", m.AddedCount+1)
	}

	name := extractNameFromMagnet(magnetURL)
	if name == "" {
		name = fmt.Sprintf("Mock Torrent %d", m.AddedCount+1)
	}

	m.mu.Lock()
	m.Torrents[hash] = &MockTorrent{
		Hash:     hash,
		Name:     name,
		Progress: 0.0,
		State:    "downloading",
		SavePath: savePath,
		Size:     1024 * 1024 * 100, // 100MB mock size
		Dlspeed:  1024 * 1024,       // 1MB/s
		Eta:      100,               // 100 seconds
		Category: category,
		Files:    nil,
	}
	m.AddedCount++
	m.mu.Unlock()

	w.WriteHeader(http.StatusOK)
	w.Write([]byte("Ok."))
}

func (m *MockQBittorrentServer) handleInfo(w http.ResponseWriter, r *http.Request) {
	hashes := r.URL.Query().Get("hashes")

	m.mu.RLock()
	defer m.mu.RUnlock()

	var result []*MockTorrent

	if hashes != "" {
		for _, hash := range strings.Split(hashes, "|") {
			if torrent, ok := m.Torrents[strings.ToLower(hash)]; ok {
				result = append(result, torrent)
			}
		}
	} else {
		for _, torrent := range m.Torrents {
			result = append(result, torrent)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

func (m *MockQBittorrentServer) handleFiles(w http.ResponseWriter, r *http.Request) {
	hash := r.URL.Query().Get("hash")

	m.mu.RLock()
	defer m.mu.RUnlock()

	if torrent, ok := m.Torrents[hash]; ok {
		files := torrent.Files
		if files == nil {
			files = []MockTorrentFile{
				{Name: torrent.Name + ".mp4", Size: torrent.Size},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(files)
	} else {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte("[]"))
	}
}

func (m *MockQBittorrentServer) handleDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}

	hashes := r.FormValue("hashes")

	m.mu.Lock()
	for _, hash := range strings.Split(hashes, "|") {
		delete(m.Torrents, hash)
		m.DeletedHashes = append(m.DeletedHashes, hash)
	}
	m.mu.Unlock()

	w.WriteHeader(http.StatusOK)
}

func extractHashFromMagnet(magnetURL string) string {
	u, err := url.Parse(magnetURL)
	if err != nil {
		return ""
	}

	xt := u.Query().Get("xt")
	if xt == "" {
		return ""
	}

	if strings.HasPrefix(xt, "urn:btih:") {
		return strings.ToLower(strings.TrimPrefix(xt, "urn:btih:"))
	}

	return ""
}

func extractNameFromMagnet(magnetURL string) string {
	u, err := url.Parse(magnetURL)
	if err != nil {
		return ""
	}

	return u.Query().Get("dn")
}

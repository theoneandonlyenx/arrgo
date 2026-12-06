package downloader_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

func TestDelugeClientContract(t *testing.T) {
	runClientContract(t, clientHarness{
		name: "deluge",
		serve: func(t *testing.T, store *contractStore) *httptest.Server {
			return newDelugeFake(store).start(t)
		},
		connect: func(url, secret string) (downloader.Client, error) {
			return downloader.NewDelugeClient(url, secret)
		},
	})
}

// delugeFake speaks Deluge Web JSON-RPC over a contractStore. Its own fields
// are guarded by store.mu too.
type delugeFake struct {
	store       *contractStore
	session     string // valid session cookie; "" means expired
	sessions    int    // successful logins
	connected   bool
	hosts       [][]any
	connects    []string
	labelPlugin bool
	labels      []string
	states      map[string]string // raw Deluge state override per hash
	priorities  map[string][]int
	refuseConn  bool // web.connect fails
	hideLabels  bool // label.get_labels reports none, so label.add collides
	labelFails  bool // label.set_torrent fails
}

func newDelugeFake(store *contractStore) *delugeFake {
	return &delugeFake{store: store, connected: true, labelPlugin: true,
		states: map[string]string{}, priorities: map[string][]int{}}
}

func (f *delugeFake) start(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(f)
}

func (f *delugeFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/json" || r.Method != http.MethodPost {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var req struct {
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
		ID     int               `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	param := func(i int, v any) { _ = json.Unmarshal(req.Params[i], v) }
	reply := func(result any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"result": result, "error": nil, "id": req.ID})
	}
	fail := func(code int, msg string) {
		_ = json.NewEncoder(w).Encode(map[string]any{"result": nil, "error": map[string]any{"message": msg, "code": code}, "id": req.ID})
	}
	s := f.store
	s.mu.Lock()
	defer s.mu.Unlock()

	if req.Method == "auth.login" {
		var pw string
		param(0, &pw)
		if pw != contractSecret {
			reply(false)
			return
		}
		f.sessions++
		f.session = "s" + strconv.Itoa(f.sessions)
		http.SetCookie(w, &http.Cookie{Name: "_session_id", Value: f.session, Path: "/json"})
		reply(true)
		return
	}
	if c, err := r.Cookie("_session_id"); err != nil || f.session == "" || c.Value != f.session {
		fail(1, "Not authenticated")
		return
	}
	hashList := func(i int) []string {
		var hs []string
		param(i, &hs)
		return hs
	}
	if !f.connected && (strings.HasPrefix(req.Method, "core.") || strings.HasPrefix(req.Method, "label.")) {
		fail(2, "Unknown method")
		return
	}
	known := func(hs []string) bool {
		for _, h := range hs {
			if _, ok := s.Torrents[h]; !ok {
				fail(3, "KeyError: '"+h+"'")
				return false
			}
		}
		return true
	}
	switch req.Method {
	case "web.connected":
		reply(f.connected)
	case "web.get_hosts":
		reply(f.hosts)
	case "web.connect":
		var id string
		param(0, &id)
		if f.refuseConn {
			fail(3, "daemon unreachable")
			return
		}
		f.connects = append(f.connects, id)
		f.connected = true
		reply([]string{})
	case "core.get_config_value":
		reply("/downloads")
	case "core.add_torrent_magnet":
		var magnet string
		var opts struct {
			DownloadLocation string `json:"download_location"`
			AddPaused        bool   `json:"add_paused"`
		}
		param(0, &magnet)
		param(1, &opts)
		hash := downloader.HashFromMagnet(magnet)
		if _, ok := s.Torrents[hash]; ok {
			fail(4, "AddTorrentError: Torrent already in session ("+hash+").")
			return
		}
		if opts.DownloadLocation == "" {
			opts.DownloadLocation = "/downloads"
		}
		s.Torrents[hash] = &contractTorrent{Hash: hash, Name: "added", SavePath: opts.DownloadLocation, Paused: opts.AddPaused,
			Files: []contractFile{{Name: "added.mkv", Size: 1000}}}
		reply(hash)
	case "core.get_enabled_plugins":
		if f.labelPlugin {
			reply([]string{"Label"})
		} else {
			reply([]string{})
		}
	case "label.get_labels":
		if f.hideLabels {
			reply([]string{})
			return
		}
		reply(f.labels)
	case "label.add":
		var l string
		param(0, &l)
		if slices.Contains(f.labels, l) {
			fail(4, "Exception: Label already exists")
			return
		}
		f.labels = append(f.labels, l)
		reply(nil)
	case "label.set_torrent":
		var hash, l string
		param(0, &hash)
		param(1, &l)
		tor, ok := s.Torrents[hash]
		if f.labelFails || !ok || !slices.Contains(f.labels, l) {
			fail(4, "Exception: unknown torrent or label")
			return
		}
		tor.Tags = []string{l}
		reply(nil)
	case "core.get_torrents_status":
		if s.Malformed {
			_, _ = w.Write([]byte("not json"))
			return
		}
		var filter struct {
			ID []string `json:"id"`
		}
		param(0, &filter)
		out := map[string]any{}
		for hash, tor := range s.Torrents {
			if len(filter.ID) > 0 && !slices.Contains(filter.ID, hash) {
				continue
			}
			out[hash] = f.status(tor)
		}
		reply(out)
	case "core.remove_torrent":
		var hash string
		var del bool
		param(0, &hash)
		param(1, &del)
		if _, ok := s.Torrents[hash]; !ok {
			fail(4, "InvalidTorrentError: Torrent "+hash+" not in session")
			return
		}
		s.Removals = append(s.Removals, contractRemoval{hash, del})
		delete(s.Torrents, hash)
		reply(true)
	case "core.pause_torrent", "core.resume_torrent":
		if !known(hashList(0)) {
			return
		}
		for _, h := range hashList(0) {
			if tor, ok := s.Torrents[h]; ok {
				tor.Paused = req.Method == "core.pause_torrent"
			}
		}
		reply(nil)
	case "core.force_recheck":
		if !known(hashList(0)) {
			return
		}
		s.Rechecks = append(s.Rechecks, hashList(0)...)
		reply(nil)
	case "core.force_reannounce":
		if !known(hashList(0)) {
			return
		}
		s.Reannounce = append(s.Reannounce, hashList(0)...)
		reply(nil)
	case "core.set_torrent_options":
		var opts struct {
			FilePriorities []int `json:"file_priorities"`
		}
		param(1, &opts)
		for _, h := range hashList(0) {
			f.priorities[h] = opts.FilePriorities
		}
		reply(nil)
	default:
		fail(2, "Unknown method")
	}
}

func (f *delugeFake) status(tor *contractTorrent) map[string]any {
	state := "Downloading"
	switch {
	case tor.Paused:
		state = "Paused"
	case tor.Progress >= 1:
		state = "Seeding"
	}
	if raw, ok := f.states[tor.Hash]; ok {
		state = raw
	}
	label := ""
	if len(tor.Tags) > 0 {
		label = tor.Tags[0]
	}
	prios, ok := f.priorities[tor.Hash]
	if !ok {
		prios = make([]int, len(tor.Files))
		for i := range prios {
			prios[i] = 4
		}
	}
	files := []map[string]any{}
	progress := []float64{}
	for i, file := range tor.Files {
		files = append(files, map[string]any{"index": i, "path": file.Name, "size": file.Size, "offset": 0})
		progress = append(progress, file.Progress)
	}
	return map[string]any{"name": tor.Name, "hash": tor.Hash, "state": state, "message": "OK",
		"progress": tor.Progress * 100, "save_path": tor.SavePath, "label": label,
		"total_seeds": 7, "files": files, "file_progress": progress, "file_priorities": prios,
		"time_added": 1700000000.5}
}

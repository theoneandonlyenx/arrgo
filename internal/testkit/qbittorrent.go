package testkit

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

type Torrent struct {
	Hash          string  `json:"hash"`
	Name          string  `json:"name"`
	Progress      float64 `json:"progress"`
	State         string  `json:"state"`
	Category      string  `json:"category"`
	Tags          string  `json:"tags"`
	SavePath      string  `json:"save_path"`
	Size          int64   `json:"size"`
	Dlspeed       int64   `json:"dlspeed"`
	Upspeed       int64   `json:"upspeed"`
	Eta           int64   `json:"eta"`
	AmountLeft    int64   `json:"amount_left"`
	TotalSize     int64   `json:"total_size"`
	ContentPath   string  `json:"content_path"`
	NumSeeds      int     `json:"num_seeds"`
	NumLeechs     int     `json:"num_leechs"`
	NumComplete   int     `json:"num_complete"`
	NumIncomplete int     `json:"num_incomplete"`
	Availability  float64 `json:"availability"`
	AddedOn       int64   `json:"added_on"`
	LastActivity  int64   `json:"last_activity"`
	CompletionOn  int64   `json:"completion_on"`
	TimeActive    int64   `json:"time_active"`
	SeedingTime   int64   `json:"seeding_time"`
	Tracker       string  `json:"tracker"`
	TrackersCount int     `json:"trackers_count"`
}

// SetTelemetry updates rich list evidence without bypassing the HTTP boundary.
func (q *QBittorrent) SetTelemetry(hash string, torrent Torrent) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if current, ok := q.torrents[strings.ToLower(hash)]; ok {
		torrent.Hash = current.Hash
		*current = torrent
	}
}

// QBittorrent is a controllable, protocol-faithful qBittorrent WebUI API v2
// server for scenario tests. All controls are thread-safe; no sleeps.
type QBittorrent struct {
	t      *testing.T
	Server *httptest.Server
	apiKey string
	// DefaultSavePath stands in for qBittorrent's default download directory
	// when an add request names no save path. Set it before the first add.
	DefaultSavePath string

	mu                  sync.RWMutex
	torrents            map[string]*Torrent
	files               map[string][]downloader.FileInfo
	deletes             []DeleteCall
	adds                []string
	listErr             error
	listRaw             string
	listHold            <-chan struct{}
	deleteLeavesTorrent bool
	deleteHold          <-chan struct{}
	deleteStarted       chan struct{}
	deleteStartedOnce   sync.Once
	info401             int
	infoStatus          int
	addErr              string
	controlErr          string
	pauses              []string
	resumes             []string
	addRequests         []AddRequest
	addStatus           int
	metadataDelay       bool
	awaitingMetadata    map[string]bool
	fileModelled        map[string]bool
	starts              []string
}

type AddRequest struct {
	Hash, SavePath, Category, Tags, StopCondition string
	Stopped, Paused, AddToTop                     bool
}

type DeleteCall struct {
	Hash        string
	DeleteFiles bool
}

// NewQBittorrent starts an API-key-authenticated fake qBittorrent server. It
// is closed via t.Cleanup.
func NewQBittorrent(t *testing.T, apiKey string) *QBittorrent {
	t.Helper()
	q := &QBittorrent{
		t:                t,
		apiKey:           apiKey,
		torrents:         make(map[string]*Torrent),
		files:            make(map[string][]downloader.FileInfo),
		awaitingMetadata: make(map[string]bool),
		fileModelled:     make(map[string]bool),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v2/app/version", q.handleVersion)
	mux.HandleFunc("/api/v2/app/preferences", q.handlePreferences)
	mux.HandleFunc("/api/v2/torrents/add", q.handleAdd)
	mux.HandleFunc("/api/v2/torrents/info", q.handleInfo)
	mux.HandleFunc("/api/v2/torrents/files", q.handleFiles)
	mux.HandleFunc("/api/v2/torrents/delete", q.handleDelete)
	mux.HandleFunc("/api/v2/torrents/pause", q.handleControl)
	mux.HandleFunc("/api/v2/torrents/resume", q.handleControl)
	mux.HandleFunc("/api/v2/torrents/recheck", q.handleControl)
	mux.HandleFunc("/api/v2/torrents/reannounce", q.handleControl)
	mux.HandleFunc("/api/v2/torrents/start", q.handleControl)
	mux.HandleFunc("/api/v2/torrents/stop", q.handleControl)
	mux.HandleFunc("/api/v2/torrents/filePrio", q.handleFilePrio)
	q.Server = httptest.NewServer(mux)
	t.Cleanup(q.Server.Close)
	return q
}

func (q *QBittorrent) URL() string { return q.Server.URL }

func (q *QBittorrent) AddTorrent(hash, name, savePath, category string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.torrents[strings.ToLower(hash)] = &Torrent{
		Hash:     strings.ToLower(hash),
		Name:     name,
		Progress: 0.0,
		State:    "downloading",
		Category: category,
		SavePath: savePath,
		Size:     100 * 1024 * 1024,
		Dlspeed:  1024 * 1024,
		Eta:      100,
	}
}

func (q *QBittorrent) SetProgress(hash string, progress float64, state string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if t, ok := q.torrents[strings.ToLower(hash)]; ok {
		t.Progress = progress
		t.State = state
		if progress >= 1.0 {
			t.Eta = 0
			t.Dlspeed = 0
		}
	}
}

func (q *QBittorrent) SetComplete(hash string) {
	q.SetProgress(hash, 1.0, "uploading")
}

func (q *QBittorrent) Stall(hash string) {
	q.SetProgress(hash, 0.0, "stalledDL")
}

// Lie reports completion while the file list stays empty (lying swarm).
func (q *QBittorrent) Lie(hash string) {
	q.SetComplete(hash)
}

func (q *QBittorrent) RemoveTorrent(hash string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.torrents, strings.ToLower(hash))
}

func (q *QBittorrent) SetFiles(hash string, files []downloader.FileInfo) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.files[strings.ToLower(hash)] = files
}

func (q *QBittorrent) SetContentPath(hash, path string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if t, ok := q.torrents[strings.ToLower(hash)]; ok {
		t.ContentPath = path
	}
}

func (q *QBittorrent) SetTags(hash string, tags []string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if t, ok := q.torrents[strings.ToLower(hash)]; ok {
		t.Tags = strings.Join(tags, ",")
	}
}

// RenameTorrent simulates an operator renaming a torrent outside ArrGo.
func (q *QBittorrent) RenameTorrent(hash, name string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if t, ok := q.torrents[strings.ToLower(hash)]; ok {
		t.Name = name
	}
}

func (q *QBittorrent) SetListErr(err error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.listErr = err
}

func (q *QBittorrent) SetListRaw(body string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.listRaw = body
}

// SetListHold makes /torrents/info block until the channel is closed
// (hanging request). Pass nil to clear.
func (q *QBittorrent) SetListHold(hold <-chan struct{}) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.listHold = hold
}

// SetDeleteHold makes the next delete boundary wait for the supplied channel.
// Request cancellation escapes the wait, so timeout scenarios cannot leak.
func (q *QBittorrent) SetDeleteHold(hold <-chan struct{}) <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.deleteHold = hold
	q.deleteStarted = make(chan struct{})
	q.deleteStartedOnce = sync.Once{}
	return q.deleteStarted
}

// SetDeleteLeavesTorrent makes delete acknowledge success without changing the
// reported torrent set, exercising command-result reconciliation.
func (q *QBittorrent) SetDeleteLeavesTorrent(leaves bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.deleteLeavesTorrent = leaves
}

// SetInfoStatus makes /torrents/info answer the given HTTP status with no body
// until cleared with 0, as a misrouted base URL or restarting proxy would.
func (q *QBittorrent) SetInfoStatus(code int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.infoStatus = code
}

// RejectInfoOnce makes the next /torrents/info request return 401.
func (q *QBittorrent) RejectInfoOnce() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.info401 = 1
}

// SetAddErr makes /torrents/add fail at the HTTP boundary with the supplied
// body until cleared. Pass "" to clear.
func (q *QBittorrent) SetAddErr(body string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.addErr = body
}

// SetControlErr makes pause/resume/recheck/reannounce fail until cleared.
func (q *QBittorrent) SetControlErr(body string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.controlErr = body
}

func (q *QBittorrent) Pauses() []string {
	q.mu.RLock()
	defer q.mu.RUnlock()
	out := make([]string, len(q.pauses))
	copy(out, q.pauses)
	return out
}

func (q *QBittorrent) Resumes() []string {
	q.mu.RLock()
	defer q.mu.RUnlock()
	out := make([]string, len(q.resumes))
	copy(out, q.resumes)
	return out
}

func (q *QBittorrent) Torrents() []Torrent {
	q.mu.RLock()
	defer q.mu.RUnlock()
	out := make([]Torrent, 0, len(q.torrents))
	for _, t := range q.torrents {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Hash < out[j].Hash })
	return out
}

func (q *QBittorrent) handleAdd(w http.ResponseWriter, r *http.Request) {
	if !q.authorized(w, r) {
		return
	}
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	req := AddRequest{
		Hash:          downloader.HashFromMagnet(r.FormValue("urls")),
		SavePath:      r.FormValue("savepath"),
		Category:      r.FormValue("category"),
		Tags:          r.FormValue("tags"),
		StopCondition: r.FormValue("stopCondition"),
		Stopped:       r.FormValue("stopped") == "true",
		Paused:        r.FormValue("paused") == "true",
		AddToTop:      r.FormValue("addToTopOfQueue") == "true",
	}
	q.mu.Lock()
	q.addRequests = append(q.addRequests, req)
	addErr := q.addErr
	q.mu.Unlock()
	if addErr != "" {
		http.Error(w, addErr, http.StatusServiceUnavailable)
		return
	}
	// Use the production parser so the fake never accepts a magnet the real
	// client would not track (parity with downloader.HashFromMagnet).
	hash := downloader.HashFromMagnet(r.FormValue("urls"))
	if hash == "" {
		http.Error(w, "magnet missing xt=urn:btih", http.StatusBadRequest)
		return
	}
	name := r.FormValue("dn")
	if name == "" {
		name = hash
	}
	savePath := r.FormValue("savepath")
	if savePath == "" {
		savePath = q.DefaultSavePath
	}
	q.AddTorrent(hash, name, savePath, r.FormValue("category"))
	q.mu.Lock()
	if torrent := q.torrents[strings.ToLower(hash)]; torrent != nil {
		torrent.Tags = r.FormValue("tags")
		if q.metadataDelay {
			torrent.State = "metaDL"
			torrent.Size = 0
			q.awaitingMetadata[torrent.Hash] = req.StopCondition == stopConditionMetadataReceived || req.Stopped
			delete(q.files, torrent.Hash)
			delete(q.fileModelled, torrent.Hash)
		}
	}
	q.adds = append(q.adds, strings.ToLower(hash))
	status := q.addStatus
	q.mu.Unlock()
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = w.Write([]byte("Ok."))
}

const stopConditionMetadataReceived = "MetadataReceived"

// SetMetadataDelay makes torrents added afterwards wait in metaDL with no
// files until DeliverMetadata.
func (q *QBittorrent) SetMetadataDelay(enabled bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.metadataDelay = enabled
}

// DeliverMetadata gives a torrent its file list. Files are indexed in order
// at normal priority, and the torrent becomes file-modelled: its progress is
// derived from the wanted files.
func (q *QBittorrent) DeliverMetadata(hash string, files []downloader.FileInfo) {
	q.mu.Lock()
	defer q.mu.Unlock()
	hash = strings.ToLower(hash)
	t := q.torrents[hash]
	if t == nil {
		return
	}
	stop := q.awaitingMetadata[hash]
	delete(q.awaitingMetadata, hash)
	out := make([]downloader.FileInfo, len(files))
	for i, f := range files {
		f.Index = i
		f.Priority = downloader.FilePriorityNormal
		out[i] = f
	}
	q.files[hash] = out
	q.fileModelled[hash] = true
	t.State = "downloading"
	if stop {
		t.State = "stoppedDL"
	}
	q.recompute(hash)
}

// SetFileProgress sets one file's progress and recomputes the torrent.
func (q *QBittorrent) SetFileProgress(hash string, index int, progress float64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	hash = strings.ToLower(hash)
	files := q.files[hash]
	if index < 0 || index >= len(files) {
		return
	}
	files[index].Progress = progress
	q.recompute(hash)
}

// SetAddStatus makes successful adds answer code (default 200).
func (q *QBittorrent) SetAddStatus(code int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.addStatus = code
}

func (q *QBittorrent) AddRequests() []AddRequest {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return append([]AddRequest(nil), q.addRequests...)
}

func (q *QBittorrent) Priorities(hash string) map[int]int {
	q.mu.RLock()
	defer q.mu.RUnlock()
	out := make(map[int]int)
	for _, f := range q.files[strings.ToLower(hash)] {
		out[f.Index] = int(f.Priority)
	}
	return out
}

func (q *QBittorrent) Starts() []string {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return append([]string(nil), q.starts...)
}

func isStoppedState(state string) bool {
	switch state {
	case "stoppedDL", "stoppedUP", "pausedDL", "pausedUP":
		return true
	}
	return false
}

func (q *QBittorrent) recompute(hash string) {
	t := q.torrents[hash]
	if t == nil || !q.fileModelled[hash] {
		return
	}
	var wanted, total int64
	var weighted float64
	for _, f := range q.files[hash] {
		total += f.Size
		if f.Priority > 0 {
			wanted += f.Size
			weighted += float64(f.Size) * f.Progress
		}
	}
	t.Progress = 1
	if wanted > 0 {
		t.Progress = weighted / float64(wanted)
	}
	t.Size, t.TotalSize, t.AmountLeft = wanted, total, wanted-int64(weighted)
	complete := t.Progress >= 1
	switch {
	case t.State == "stoppedDL" || t.State == "stoppedUP":
		t.State = "stoppedDL"
		if complete {
			t.State = "stoppedUP"
		}
	case t.State == "metaDL" || isStoppedState(t.State):
	case complete:
		t.State = "stalledUP"
	case t.State == "stalledUP" || t.State == "uploading":
		t.State = "downloading"
	}
}

func (q *QBittorrent) handleFilePrio(w http.ResponseWriter, r *http.Request) {
	if !q.authorized(w, r) {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	priority, err := strconv.Atoi(r.FormValue("priority"))
	switch {
	case err != nil:
		http.Error(w, "bad priority", http.StatusBadRequest)
		return
	case priority != 0 && priority != 1 && priority != 6 && priority != 7:
		http.Error(w, "bad priority", http.StatusBadRequest)
		return
	}
	hash := strings.ToLower(r.FormValue("hash"))
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.torrents[hash] == nil {
		http.Error(w, "torrent not found", http.StatusNotFound)
		return
	}
	if _, waiting := q.awaitingMetadata[hash]; waiting {
		http.Error(w, "metadata not available", http.StatusConflict)
		return
	}
	files := q.files[hash]
	var ids []int
	for _, raw := range strings.Split(r.FormValue("id"), "|") {
		id, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || id < 0 || id >= len(files) {
			http.Error(w, "bad file id", http.StatusBadRequest)
			return
		}
		ids = append(ids, id)
	}
	for _, id := range ids {
		files[id].Priority = downloader.FilePriority(priority)
	}
	q.recompute(hash)
	w.WriteHeader(http.StatusOK)
}

func (q *QBittorrent) handleVersion(w http.ResponseWriter, r *http.Request) {
	if !q.authorized(w, r) {
		return
	}
	_, _ = w.Write([]byte("5.0.0"))
}

func (q *QBittorrent) handlePreferences(w http.ResponseWriter, r *http.Request) {
	if !q.authorized(w, r) {
		return
	}
	q.mu.Lock()
	savePath := q.DefaultSavePath
	q.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]string{"save_path": savePath})
}

func (q *QBittorrent) handleInfo(w http.ResponseWriter, r *http.Request) {
	if !q.authorized(w, r) {
		return
	}
	q.mu.Lock()
	hold := q.listHold
	listErr := q.listErr
	listRaw := q.listRaw
	infoStatus := q.infoStatus
	expire := q.info401 > 0
	if expire {
		q.info401--
	}
	q.mu.Unlock()

	if hold != nil {
		// Escape when the request is cancelled so a failed test cannot hang
		// httptest.Server.Close waiting on a held handler.
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
	}
	if listErr != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("qBittorrent unavailable"))
		return
	}
	if infoStatus != 0 {
		w.WriteHeader(infoStatus)
		return
	}
	if listRaw != "" {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(listRaw))
		return
	}
	if expire {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	hashes := r.URL.Query().Get("hashes")
	q.mu.RLock()
	defer q.mu.RUnlock()
	result := make([]*Torrent, 0)
	if hashes != "" {
		for _, h := range strings.Split(hashes, "|") {
			if t, ok := q.torrents[strings.ToLower(h)]; ok {
				result = append(result, t)
			}
		}
	} else {
		for _, t := range q.torrents {
			result = append(result, t)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Hash < result[j].Hash })
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

func (q *QBittorrent) handleFiles(w http.ResponseWriter, r *http.Request) {
	if !q.authorized(w, r) {
		return
	}
	hash := strings.ToLower(r.URL.Query().Get("hash"))
	q.mu.RLock()
	defer q.mu.RUnlock()
	if _, waiting := q.awaitingMetadata[hash]; waiting {
		http.Error(w, "metadata not available", http.StatusConflict)
		return
	}
	files := q.files[hash]
	result := make([]qbittorrentFile, 0, len(files))
	for _, file := range files {
		result = append(result, qbittorrentFile{Index: file.Index, Name: file.Name, Size: file.Size, Progress: file.Progress, Priority: int(file.Priority), IsSeed: file.IsSeed})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

// qbittorrentFile preserves qBittorrent's snake_case file-list wire contract.
type qbittorrentFile struct {
	Index    int     `json:"index"`
	Name     string  `json:"name"`
	Size     int64   `json:"size"`
	Progress float64 `json:"progress"`
	Priority int     `json:"priority"`
	IsSeed   bool    `json:"is_seed"`
}

func (q *QBittorrent) handleDelete(w http.ResponseWriter, r *http.Request) {
	if !q.authorized(w, r) {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	q.mu.RLock()
	hold, started, leavesTorrent := q.deleteHold, q.deleteStarted, q.deleteLeavesTorrent
	q.mu.RUnlock()
	if started != nil {
		q.deleteStartedOnce.Do(func() { close(started) })
	}
	if hold != nil {
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
	}
	q.mu.Lock()
	for _, h := range strings.Split(r.FormValue("hashes"), "|") {
		if !leavesTorrent {
			delete(q.torrents, strings.ToLower(h))
		}
		q.deletes = append(q.deletes, DeleteCall{Hash: strings.ToLower(h), DeleteFiles: r.FormValue("deleteFiles") == "true"})
	}
	q.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

// handleControl accepts the qBittorrent form contract. Unknown hashes are a
// successful no-op, matching qBittorrent's idempotent control semantics.
func (q *QBittorrent) handleControl(w http.ResponseWriter, r *http.Request) {
	if !q.authorized(w, r) {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	q.mu.Lock()
	controlErr, qbit5 := q.controlErr, q.metadataDelay
	q.mu.Unlock()
	if controlErr != "" {
		http.Error(w, controlErr, http.StatusServiceUnavailable)
		return
	}
	if qbit5 && strings.HasSuffix(r.URL.Path, "/resume") {
		http.NotFound(w, r)
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if strings.HasSuffix(r.URL.Path, "/start") {
		for _, hash := range strings.Split(r.FormValue("hashes"), "|") {
			hash = strings.ToLower(hash)
			q.starts = append(q.starts, hash)
			if torrent := q.torrents[hash]; torrent != nil && isStoppedState(torrent.State) {
				torrent.State = "downloading"
				if torrent.Progress >= 1 {
					torrent.State = "stalledUP"
				}
				q.recompute(hash)
			}
		}
	}
	if strings.HasSuffix(r.URL.Path, "/stop") {
		for _, hash := range strings.Split(r.FormValue("hashes"), "|") {
			if torrent := q.torrents[strings.ToLower(hash)]; torrent != nil {
				torrent.State = "stoppedDL"
				if torrent.Progress >= 1 {
					torrent.State = "stoppedUP"
				}
			}
		}
	}
	if strings.HasSuffix(r.URL.Path, "/pause") {
		for _, hash := range strings.Split(r.FormValue("hashes"), "|") {
			q.pauses = append(q.pauses, strings.ToLower(hash))
			if torrent := q.torrents[strings.ToLower(hash)]; torrent != nil {
				torrent.State = "pausedDL"
			}
		}
	}
	if strings.HasSuffix(r.URL.Path, "/resume") {
		for _, hash := range strings.Split(r.FormValue("hashes"), "|") {
			q.resumes = append(q.resumes, strings.ToLower(hash))
			if torrent := q.torrents[strings.ToLower(hash)]; torrent != nil {
				torrent.State = "downloading"
			}
		}
	}
	w.WriteHeader(http.StatusOK)
}

func (q *QBittorrent) authorized(w http.ResponseWriter, r *http.Request) bool {
	if values := r.Header.Values("Authorization"); len(values) == 1 && values[0] == "Bearer "+q.apiKey {
		return true
	}
	http.Error(w, "Unauthorized", http.StatusUnauthorized)
	return false
}

func (q *QBittorrent) Deletes() []DeleteCall {
	q.mu.RLock()
	defer q.mu.RUnlock()
	out := make([]DeleteCall, len(q.deletes))
	copy(out, q.deletes)
	return out
}

func (q *QBittorrent) Adds() []string {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return append([]string(nil), q.adds...)
}

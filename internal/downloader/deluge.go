package downloader

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DelugeClient speaks the Deluge Web UI JSON-RPC API (/json). Deluge Web
// authenticates with a session cookie and proxies calls to a daemon it must
// be connected to.
type DelugeClient struct {
	url      string
	password string
	client   *http.Client
	caps     Capabilities
	nextID   atomic.Int64

	mu       sync.Mutex
	loggedIn bool

	prioMu sync.Mutex // serializes the file_priorities read-modify-write
}

// NewDelugeClient creates a Deluge Web client. It does not contact the server.
func NewDelugeClient(host, password string) (*DelugeClient, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, errors.New("download client host is empty")
	}
	if strings.TrimSpace(password) == "" {
		return nil, errors.New("download client password is empty")
	}
	u := strings.TrimSuffix(host, "/")
	if !strings.HasSuffix(u, "/json") {
		u += "/json"
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("creating cookie jar: %w", err)
	}
	return &DelugeClient{
		url:      u,
		password: password,
		client:   &http.Client{Timeout: 30 * time.Second, Jar: jar},
		caps: Capabilities{set: map[Capability]struct{}{
			CapabilityAdd: {}, CapabilityInspect: {}, CapabilityList: {}, CapabilityGetFiles: {},
			CapabilityRemove: {}, CapabilityPause: {}, CapabilityResume: {}, CapabilityRecheck: {},
			CapabilityReannounce: {}, CapabilitySetQueuePriority: {}, CapabilitySetFilePriority: {},
		}},
	}, nil
}

func (c *DelugeClient) Name() string { return "Deluge" }

// Capabilities returns a copy of the implemented operations.
func (c *DelugeClient) Capabilities() Capabilities {
	out := Capabilities{set: make(map[Capability]struct{}, len(c.caps.set))}
	for cap := range c.caps.set {
		out.set[cap] = struct{}{}
	}
	return out
}

func (c *DelugeClient) Probe(ctx context.Context) error {
	_, err := c.DefaultSavePath(ctx)
	return err
}

func (c *DelugeClient) DefaultSavePath(ctx context.Context) (string, error) {
	var p string
	if err := c.call(ctx, "save_path", "core.get_config_value", []any{"download_location"}, &p); err != nil {
		return "", err
	}
	return p, nil
}

func (c *DelugeClient) Add(ctx context.Context, magnet string, opts AddOptions) error {
	options := map[string]any{"add_paused": opts.Paused}
	if opts.SavePath != "" {
		options["download_location"] = opts.SavePath
	}
	var id *string
	err := c.call(ctx, "add", "core.add_torrent_magnet", []any{magnet, options}, &id)
	// Deluge 1.x answers a duplicate with null, 2.x with an "already in session" error.
	if (err == nil && (id == nil || *id == "")) ||
		(KindOf(err) == ErrKindRejected && strings.Contains(strings.ToLower(err.Error()), "already")) {
		return &Error{Kind: ErrKindRejected, Op: "add", Msg: "torrent already in the list"}
	}
	if err != nil {
		return err
	}
	label := opts.Category
	if len(opts.Tags) > 0 {
		label = opts.Tags[0]
	}
	if label = strings.ToLower(strings.TrimSpace(label)); label == "" {
		return nil
	}
	// The torrent is already added: a label failure must not fail the add.
	// The torrent stays unlabelled, so ownership is merely unprovable.
	_ = c.setLabel(ctx, *id, label)
	return nil
}

// setLabel labels a torrent through the Label plugin. Without the plugin the
// torrent stays unlabelled: ArrGo then cannot prove ownership, which is safe.
func (c *DelugeClient) setLabel(ctx context.Context, hash, label string) error {
	var plugins []string
	if err := c.call(ctx, "add", "core.get_enabled_plugins", nil, &plugins); err != nil {
		return err
	}
	if !slices.Contains(plugins, "Label") {
		return nil
	}
	var labels []string
	if err := c.call(ctx, "add", "label.get_labels", nil, &labels); err != nil {
		return err
	}
	if !slices.Contains(labels, label) {
		err := c.call(ctx, "add", "label.add", []any{label}, nil)
		if err != nil && !(KindOf(err) == ErrKindRejected && strings.Contains(strings.ToLower(err.Error()), "already")) {
			return err
		}
	}
	return c.call(ctx, "add", "label.set_torrent", []any{hash, label}, nil)
}

func (c *DelugeClient) Inspect(ctx context.Context, hash string) (*Torrent, error) {
	list, err := c.list(ctx, "inspect", []string{hash}, delugeTorrentKeys)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, &Error{Kind: ErrKindNotFound, Op: "inspect", Msg: "torrent not found"}
	}
	t := list[0].torrent()
	return &t, nil
}

func (c *DelugeClient) List(ctx context.Context, filter ListFilter) ([]Torrent, error) {
	list, err := c.list(ctx, "list", filter.Hashes, delugeTorrentKeys)
	if err != nil {
		return nil, err
	}
	out := make([]Torrent, 0, len(list))
	for _, s := range list {
		out = append(out, s.torrent())
	}
	return out, nil
}

var (
	delugeTorrentKeys = []string{
		"name", "hash", "state", "message", "progress", "total_wanted", "total_size", "total_done",
		"download_payload_rate", "upload_payload_rate", "eta", "save_path", "label", "ratio",
		"time_added", "completed_time", "active_time", "seeding_time", "num_seeds", "num_peers",
		"total_seeds", "total_peers", "distributed_copies", "tracker", "trackers",
	}
	delugeFileKeys = []string{"files", "file_progress", "file_priorities"}
)

type delugeStatus struct {
	Name              string            `json:"name"`
	Hash              string            `json:"hash"`
	State             string            `json:"state"`
	Message           string            `json:"message"`
	Progress          float64           `json:"progress"` // 0..100
	TotalWanted       float64           `json:"total_wanted"`
	TotalSize         float64           `json:"total_size"`
	TotalDone         float64           `json:"total_done"`
	DownloadRate      float64           `json:"download_payload_rate"`
	UploadRate        float64           `json:"upload_payload_rate"`
	ETA               float64           `json:"eta"`
	SavePath          string            `json:"save_path"`
	Label             string            `json:"label"`
	Ratio             float64           `json:"ratio"`
	TimeAdded         float64           `json:"time_added"`
	CompletedTime     float64           `json:"completed_time"`
	ActiveTime        float64           `json:"active_time"`
	SeedingTime       float64           `json:"seeding_time"`
	NumSeeds          int               `json:"num_seeds"`
	NumPeers          int               `json:"num_peers"`
	TotalSeeds        int               `json:"total_seeds"`
	TotalPeers        int               `json:"total_peers"`
	DistributedCopies float64           `json:"distributed_copies"`
	Tracker           string            `json:"tracker"`
	Trackers          []json.RawMessage `json:"trackers"`
	Files             []struct {
		Index int    `json:"index"`
		Path  string `json:"path"`
		Size  int64  `json:"size"`
	} `json:"files"`
	FileProgress   []float64 `json:"file_progress"`
	FilePriorities []int     `json:"file_priorities"`
}

// list returns statuses sorted by hash. Deluge keys the result by hash; an
// absent hash is simply missing from the map.
func (c *DelugeClient) list(ctx context.Context, op string, hashes, keys []string) ([]delugeStatus, error) {
	filter := map[string]any{}
	if len(hashes) > 0 {
		filter["id"] = hashes
	}
	var raw map[string]json.RawMessage
	if err := c.call(ctx, op, "core.get_torrents_status", []any{filter, keys}, &raw); err != nil {
		return nil, err
	}
	out := make([]delugeStatus, 0, len(raw))
	for hash, msg := range raw {
		s := delugeStatus{Hash: hash, TotalSeeds: -1, TotalPeers: -1, DistributedCopies: -1}
		if err := json.Unmarshal(msg, &s); err != nil {
			return nil, &Error{Kind: ErrKindMalformed, Op: op, Msg: "malformed torrent status", Err: err}
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Hash < out[j].Hash })
	return out, nil
}

func (s delugeStatus) torrent() Torrent {
	state := normalizeDelugeState(s.State)
	raw := s.State
	if state == StateError && s.Message != "" {
		raw += ": " + s.Message
	}
	var tags []string
	if s.Label != "" {
		tags = []string{s.Label}
	}
	return Torrent{
		Hash: strings.ToLower(s.Hash), Name: s.Name, State: state, RawState: raw,
		Progress: s.Progress / 100, Size: int64(s.TotalWanted), Speed: int64(s.DownloadRate),
		ETA: normalizeETA(int64(s.ETA)), SavePath: s.SavePath,
		AmountLeft: max(int64(s.TotalWanted)-int64(s.TotalDone), 0), TotalSize: int64(s.TotalSize),
		UploadSpeed: int64(s.UploadRate), ConnectedSeeds: s.NumSeeds, ConnectedPeers: s.NumPeers,
		SwarmSeeds: s.TotalSeeds, SwarmPeers: s.TotalPeers, Availability: s.DistributedCopies,
		Ratio: s.Ratio, PrimaryTracker: s.Tracker, TrackerCount: len(s.Trackers),
		ContentPath: path.Join(s.SavePath, s.Name), Tags: tags,
		AddedAt: unixTime(int64(s.TimeAdded)), CompletedAt: unixTime(int64(s.CompletedTime)),
		ActiveTime: int64(s.ActiveTime), SeedingTime: int64(s.SeedingTime),
	}
}

func normalizeDelugeState(raw string) TorrentState {
	switch raw {
	case "Downloading":
		return StateDownloading
	case "Seeding":
		return StateSeeding
	case "Paused":
		return StatePaused
	case "Checking":
		return StateChecking
	case "Queued":
		return StateQueued
	case "Allocating":
		return StateAllocating
	case "Moving":
		return StateMoving
	case "Error":
		return StateError
	default:
		return StateUnknown
	}
}

// GetFiles reports file paths as Deluge does: relative to save_path,
// including the torrent's folder.
func (c *DelugeClient) GetFiles(ctx context.Context, hash string) ([]FileInfo, error) {
	s, err := c.fileStatus(ctx, "get_files", hash)
	if err != nil {
		return nil, err
	}
	out := make([]FileInfo, 0, len(s.Files))
	for i, f := range s.Files {
		fi := FileInfo{Index: f.Index, Name: f.Path, Size: f.Size, Priority: FilePriorityNormal}
		if i < len(s.FileProgress) {
			fi.Progress = s.FileProgress[i]
		}
		if i < len(s.FilePriorities) {
			fi.Priority = delugeFilePriority(s.FilePriorities[i])
		}
		fi.IsSeed = fi.Progress >= 1
		out = append(out, fi)
	}
	return out, nil
}

func (c *DelugeClient) fileStatus(ctx context.Context, op, hash string) (delugeStatus, error) {
	list, err := c.list(ctx, op, []string{hash}, delugeFileKeys)
	if err != nil {
		return delugeStatus{}, err
	}
	if len(list) == 0 {
		return delugeStatus{}, &Error{Kind: ErrKindNotFound, Op: op, Msg: "torrent not found"}
	}
	return list[0], nil
}

// delugeWritePriority maps the contract enum to Deluge 2.x values: 0 skip,
// 1 low, 4 normal, 7 high.
func delugeWritePriority(p FilePriority) int {
	switch p {
	case FilePrioritySkip:
		return 0
	case FilePriorityNormal:
		return 4
	default:
		return 7
	}
}

// delugeFilePriority maps libtorrent's 0..7 file priorities to the contract enum.
func delugeFilePriority(p int) FilePriority {
	switch {
	case p <= 0:
		return FilePrioritySkip
	case p <= 4:
		return FilePriorityNormal
	case p <= 6:
		return FilePriorityHigh
	default:
		return FilePriorityMaximum
	}
}

func (c *DelugeClient) Remove(ctx context.Context, hash string, opts RemoveOptions) error {
	err := c.call(ctx, "remove", "core.remove_torrent", []any{hash, opts.DeleteFiles}, nil)
	// Removing an absent torrent succeeds, as with qBittorrent.
	if KindOf(err) == ErrKindRejected && strings.Contains(strings.ToLower(err.Error()), "not in session") {
		return nil
	}
	return err
}

func (c *DelugeClient) Pause(ctx context.Context, hashes ...string) error {
	return c.control(ctx, "pause", "core.pause_torrent", hashes)
}

func (c *DelugeClient) Resume(ctx context.Context, hashes ...string) error {
	return c.control(ctx, "resume", "core.resume_torrent", hashes)
}

func (c *DelugeClient) Recheck(ctx context.Context, hashes ...string) error {
	return c.control(ctx, "recheck", "core.force_recheck", hashes)
}

func (c *DelugeClient) Reannounce(ctx context.Context, hashes ...string) error {
	return c.control(ctx, "reannounce", "core.force_reannounce", hashes)
}

func (c *DelugeClient) control(ctx context.Context, op, method string, hashes []string) error {
	if len(hashes) == 0 {
		return &Error{Kind: ErrKindRejected, Op: op, Msg: "no hashes provided"}
	}
	// Deluge raises KeyError for the whole call when one hash is unknown.
	known, err := c.list(ctx, op, hashes, []string{"hash"})
	if err != nil {
		return err
	}
	present := make([]string, 0, len(known))
	for _, k := range known {
		for _, h := range hashes {
			if strings.EqualFold(h, k.Hash) {
				present = append(present, k.Hash)
				break
			}
		}
	}
	if len(present) == 0 {
		return nil
	}
	return c.call(ctx, op, method, []any{present}, nil)
}

func (c *DelugeClient) SetQueuePriority(ctx context.Context, hash string, p QueuePriority) error {
	methods := map[QueuePriority]string{
		QueuePriorityTop: "core.queue_top", QueuePriorityBottom: "core.queue_bottom",
		QueuePriorityIncrease: "core.queue_up", QueuePriorityDecrease: "core.queue_down",
	}
	method, ok := methods[p]
	if !ok {
		return &Error{Kind: ErrKindRejected, Op: "set_queue_priority", Msg: "invalid queue priority " + string(p)}
	}
	if hash == "" {
		return &Error{Kind: ErrKindRejected, Op: "set_queue_priority", Msg: "empty hash"}
	}
	return c.control(ctx, "set_queue_priority", method, []string{hash})
}

// SetFilePriority rewrites the whole file_priorities list, the only form
// Deluge accepts.
func (c *DelugeClient) SetFilePriority(ctx context.Context, hash string, indices []int, p FilePriority) error {
	const op = "set_file_priority"
	switch p {
	case FilePrioritySkip, FilePriorityNormal, FilePriorityHigh, FilePriorityMaximum:
	default:
		return &Error{Kind: ErrKindRejected, Op: op, Msg: "invalid file priority"}
	}
	if len(indices) == 0 {
		return &Error{Kind: ErrKindRejected, Op: op, Msg: "no file indices provided"}
	}
	if hash == "" {
		return &Error{Kind: ErrKindRejected, Op: op, Msg: "empty hash"}
	}
	c.prioMu.Lock()
	defer c.prioMu.Unlock()
	s, err := c.fileStatus(ctx, op, hash)
	if err != nil {
		return err
	}
	prios := s.FilePriorities
	for _, i := range indices {
		if i < 0 || i >= len(prios) {
			return &Error{Kind: ErrKindRejected, Op: op, Msg: fmt.Sprintf("file index %d out of range", i)}
		}
		prios[i] = delugeWritePriority(p)
	}
	return c.call(ctx, op, "core.set_torrent_options", []any{[]string{hash}, map[string]any{"file_priorities": prios}}, nil)
}

// Trackers is unsupported: Deluge exposes only the current tracker's host and
// message, not a per-tracker state.
func (c *DelugeClient) Trackers(ctx context.Context, hash string) ([]TrackerStatus, error) {
	return nil, &Error{Kind: ErrKindRejected, Op: "trackers", Msg: "not supported by Deluge"}
}

// call runs method in an authenticated session. Deluge Web answers an expired
// session with "Not authenticated"; the call is retried once after a re-login.
func (c *DelugeClient) call(ctx context.Context, op, method string, params []any, out any) error {
	if err := c.session(ctx, op, false); err != nil {
		return err
	}
	err := c.rpc(ctx, op, method, params, out)
	if KindOf(err) == ErrKindUnauthorized {
		if err := c.session(ctx, op, true); err != nil {
			return err
		}
		err = c.rpc(ctx, op, method, params, out)
	}
	if KindOf(err) != ErrKindRejected || !c.daemonGone(ctx, op) {
		return err
	}
	// deluged restarted while Deluge Web stayed up: reconnect once and retry.
	if err := c.session(ctx, op, true); err != nil {
		return err
	}
	err = c.rpc(ctx, op, method, params, out)
	if KindOf(err) == ErrKindRejected && c.daemonGone(ctx, op) {
		return &Error{Kind: ErrKindUnavailable, Op: op, Msg: "Deluge Web is not connected to a daemon"}
	}
	return err
}

// daemonGone reports whether Deluge Web says it has no daemon connection.
func (c *DelugeClient) daemonGone(ctx context.Context, op string) bool {
	var connected bool
	return c.rpc(ctx, op, "web.connected", nil, &connected) == nil && !connected
}

// session logs in and makes sure Deluge Web is connected to a daemon,
// connecting to the first configured host when it is not.
func (c *DelugeClient) session(ctx context.Context, op string, renew bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loggedIn && !renew {
		return nil
	}
	c.loggedIn = false
	var ok bool
	if err := c.rpc(ctx, op, "auth.login", []any{c.password}, &ok); err != nil {
		return err
	}
	if !ok {
		return &Error{Kind: ErrKindUnauthorized, Op: op, Msg: "Deluge Web password rejected"}
	}
	var connected bool
	if err := c.rpc(ctx, op, "web.connected", nil, &connected); err != nil {
		return err
	}
	if !connected {
		var hosts [][]any
		if err := c.rpc(ctx, op, "web.get_hosts", nil, &hosts); err != nil {
			return err
		}
		if len(hosts) == 0 || len(hosts[0]) == 0 {
			return &Error{Kind: ErrKindUnavailable, Op: op, Msg: "Deluge Web is not connected to a daemon"}
		}
		id, isString := hosts[0][0].(string)
		if !isString {
			return &Error{Kind: ErrKindMalformed, Op: op, Msg: "malformed Deluge host list"}
		}
		if err := c.rpc(ctx, op, "web.connect", []any{id}, nil); err != nil {
			if KindOf(err) == ErrKindRejected {
				return &Error{Kind: ErrKindUnavailable, Op: op, Msg: "connecting to the Deluge daemon failed: " + err.Error()}
			}
			return err
		}
	}
	c.loggedIn = true
	return nil
}

func (c *DelugeClient) rpc(ctx context.Context, op, method string, params []any, out any) error {
	if params == nil {
		params = []any{}
	}
	body, err := json.Marshal(map[string]any{"method": method, "params": params, "id": c.nextID.Add(1)})
	if err != nil {
		return &Error{Kind: ErrKindInternal, Op: op, Msg: "encode request", Err: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return &Error{Kind: ErrKindInternal, Op: op, Msg: err.Error(), Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return classify(op, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &Error{Kind: ErrKindUnavailable, Op: op, Msg: fmt.Sprintf("unexpected status %d", resp.StatusCode)}
	}
	var r struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
			Code    int    `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return &Error{Kind: ErrKindMalformed, Op: op, Msg: "malformed response", Err: err}
	}
	if r.Error != nil {
		if r.Error.Code == 1 {
			return &Error{Kind: ErrKindUnauthorized, Op: op, Msg: "Deluge Web session not authenticated"}
		}
		return &Error{Kind: ErrKindRejected, Op: op, Msg: r.Error.Message}
	}
	if out == nil || len(r.Result) == 0 {
		return nil
	}
	if err := json.Unmarshal(r.Result, out); err != nil {
		return &Error{Kind: ErrKindMalformed, Op: op, Msg: "malformed " + method + " result", Err: err}
	}
	return nil
}

package downloader

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
)

const transmissionSessionHeader = "X-Transmission-Session-Id"

type TransmissionClient struct {
	rpcURL   string
	username string
	password string
	client   *http.Client

	mu        sync.Mutex
	sessionID string
}

// NewTransmissionClient creates a Transmission RPC client. It does not contact
// the server. Username and password may be empty when RPC auth is off.
func NewTransmissionClient(host, username, password string) (*TransmissionClient, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, errors.New("download client host is empty")
	}
	rpcURL := strings.TrimSuffix(host, "/")
	if !strings.HasSuffix(rpcURL, "/rpc") {
		// Users often paste the web UI address instead of the RPC endpoint.
		rpcURL = strings.TrimSuffix(strings.TrimSuffix(rpcURL, "/web"), "/transmission") + "/transmission/rpc"
	}
	return &TransmissionClient{
		rpcURL:   rpcURL,
		username: username,
		password: password,
		client:   &http.Client{Timeout: 30 * time.Second},
	}, nil
}

func transmissionCapabilities() Capabilities {
	return Capabilities{set: map[Capability]struct{}{
		CapabilityAdd: {}, CapabilityInspect: {}, CapabilityList: {}, CapabilityGetFiles: {},
		CapabilityRemove: {}, CapabilityTrackers: {}, CapabilityPause: {}, CapabilityResume: {},
		CapabilityRecheck: {}, CapabilityReannounce: {}, CapabilitySetQueuePriority: {},
		CapabilitySetFilePriority: {},
	}}
}

func (c *TransmissionClient) Name() string { return "Transmission" }

// Capabilities returns a fresh set of the implemented operations.
func (c *TransmissionClient) Capabilities() Capabilities { return transmissionCapabilities() }

func (c *TransmissionClient) Probe(ctx context.Context) error {
	return c.rpc(ctx, "probe", "session-get", nil, nil)
}

// DefaultSavePath returns the client's default download directory.
func (c *TransmissionClient) DefaultSavePath(ctx context.Context) (string, error) {
	var out struct {
		DownloadDir string `json:"download-dir"`
	}
	if err := c.rpc(ctx, "default_save_path", "session-get", nil, &out); err != nil {
		return "", err
	}
	return out.DownloadDir, nil
}

func (c *TransmissionClient) Add(ctx context.Context, magnet string, opts AddOptions) error {
	args := map[string]any{"filename": magnet}
	if opts.SavePath != "" {
		args["download-dir"] = opts.SavePath
	}
	if opts.Paused {
		args["paused"] = true
	}
	var out struct {
		Added *struct {
			HashString string `json:"hashString"`
		} `json:"torrent-added"`
		Duplicate json.RawMessage `json:"torrent-duplicate"`
	}
	if err := c.rpc(ctx, "add", "torrent-add", args, &out); err != nil {
		return err
	}
	if out.Duplicate != nil {
		return &Error{Kind: ErrKindRejected, Op: "add", Msg: "torrent already in the list"}
	}
	labels := append([]string{}, opts.Tags...)
	if opts.Category != "" && !slices.Contains(labels, opts.Category) {
		labels = append(labels, opts.Category)
	}
	if len(labels) == 0 || out.Added == nil || out.Added.HashString == "" {
		return nil
	}
	// torrent-add's labels need RPC 17 (Transmission 4); 3.x ignores them yet
	// reports success, while torrent-set labels works from RPC 16 (3.00).
	// The torrent is already added, so a labelling failure must not fail Add:
	// a retry would only hit "duplicate". The torrent just stays unowned.
	_ = c.control(ctx, "add", "torrent-set", []string{out.Added.HashString}, map[string]any{"labels": labels})
	return nil
}

func (c *TransmissionClient) Inspect(ctx context.Context, hash string) (*Torrent, error) {
	t, err := c.getOne(ctx, "inspect", hash, trTorrentFields...)
	if err != nil {
		return nil, err
	}
	out := normalizeTransmissionTorrent(t)
	return &out, nil
}

func (c *TransmissionClient) List(ctx context.Context, filter ListFilter) ([]Torrent, error) {
	raw, err := c.get(ctx, "list", filter.Hashes, trTorrentFields)
	if err != nil {
		return nil, err
	}
	list := make([]Torrent, 0, len(raw))
	for _, t := range raw {
		list = append(list, normalizeTransmissionTorrent(t))
	}
	return list, nil
}

var trTorrentFields = []string{
	"hashString", "name", "status", "percentDone", "error", "errorString", "sizeWhenDone", "totalSize",
	"leftUntilDone", "rateDownload", "rateUpload", "eta", "downloadDir", "labels", "uploadRatio",
	"addedDate", "doneDate", "activityDate", "secondsDownloading", "secondsSeeding",
	"peersSendingToUs", "peersGettingFromUs", "magnetLink", "trackerStats", "metadataPercentComplete",
}

// get runs torrent-get; no hashes means every torrent.
func (c *TransmissionClient) get(ctx context.Context, op string, hashes, fields []string) ([]trTorrent, error) {
	args := map[string]any{"fields": fields}
	if len(hashes) > 0 {
		if err := checkHashes(op, hashes); err != nil {
			return nil, err
		}
		args["ids"] = hashes
	}
	var out struct {
		Torrents []trTorrent `json:"torrents"`
	}
	if err := c.rpc(ctx, op, "torrent-get", args, &out); err != nil {
		return nil, err
	}
	return out.Torrents, nil
}

// getOne fetches fields of a single torrent; an absent hash is not_found.
func (c *TransmissionClient) getOne(ctx context.Context, op, hash string, fields ...string) (trTorrent, error) {
	list, err := c.get(ctx, op, []string{hash}, fields)
	if err != nil {
		return trTorrent{}, err
	}
	if len(list) == 0 {
		return trTorrent{}, &Error{Kind: ErrKindNotFound, Op: op, Msg: "torrent not found"}
	}
	return list[0], nil
}

// GetFiles reports names as Transmission does: relative to the download
// directory, with the torrent folder included for multi-file torrents.
func (c *TransmissionClient) GetFiles(ctx context.Context, hash string) ([]FileInfo, error) {
	t, err := c.getOne(ctx, "get_files", hash, "files", "fileStats")
	if err != nil {
		return nil, err
	}
	if len(t.FileStats) != len(t.Files) {
		return nil, &Error{Kind: ErrKindMalformed, Op: "get_files", Msg: "file and file stat counts differ"}
	}
	out := make([]FileInfo, 0, len(t.Files))
	for i, f := range t.Files {
		progress := 1.0
		if f.Length > 0 {
			progress = float64(f.BytesCompleted) / float64(f.Length)
		}
		prio := FilePriorityNormal
		switch {
		case !t.FileStats[i].Wanted:
			prio = FilePrioritySkip
		case t.FileStats[i].Priority > 0:
			prio = FilePriorityHigh
		}
		out = append(out, FileInfo{Index: i, Name: f.Name, Size: f.Length, Progress: progress,
			Priority: prio, IsSeed: f.BytesCompleted >= f.Length})
	}
	return out, nil
}

func (c *TransmissionClient) Remove(ctx context.Context, hash string, opts RemoveOptions) error {
	return c.control(ctx, "remove", "torrent-remove", []string{hash}, map[string]any{"delete-local-data": opts.DeleteFiles})
}

func (c *TransmissionClient) Pause(ctx context.Context, hashes ...string) error {
	return c.control(ctx, "pause", "torrent-stop", hashes, nil)
}

func (c *TransmissionClient) Resume(ctx context.Context, hashes ...string) error {
	return c.control(ctx, "resume", "torrent-start", hashes, nil)
}

func (c *TransmissionClient) Recheck(ctx context.Context, hashes ...string) error {
	return c.control(ctx, "recheck", "torrent-verify", hashes, nil)
}

func (c *TransmissionClient) Reannounce(ctx context.Context, hashes ...string) error {
	return c.control(ctx, "reannounce", "torrent-reannounce", hashes, nil)
}

func (c *TransmissionClient) SetQueuePriority(ctx context.Context, hash string, p QueuePriority) error {
	method := map[QueuePriority]string{
		QueuePriorityTop: "queue-move-top", QueuePriorityBottom: "queue-move-bottom",
		QueuePriorityIncrease: "queue-move-up", QueuePriorityDecrease: "queue-move-down",
	}[p]
	if method == "" {
		return &Error{Kind: ErrKindRejected, Op: "set_queue_priority", Msg: "invalid queue priority " + string(p)}
	}
	// Transmission skips unknown ids and still reports success.
	if _, err := c.getOne(ctx, "set_queue_priority", hash, "hashString"); err != nil {
		return err
	}
	return c.control(ctx, "set_queue_priority", method, []string{hash}, nil)
}

func (c *TransmissionClient) SetFilePriority(ctx context.Context, hash string, indices []int, p FilePriority) error {
	const op = "set_file_priority"
	if len(indices) == 0 {
		return &Error{Kind: ErrKindRejected, Op: op, Msg: "no file indices provided"}
	}
	for _, i := range indices {
		if i < 0 {
			return &Error{Kind: ErrKindRejected, Op: op, Msg: "negative file index"}
		}
	}
	args := map[string]any{}
	switch p {
	case FilePrioritySkip:
		args["files-unwanted"] = indices
	case FilePriorityNormal:
		args["files-wanted"] = indices
		args["priority-normal"] = indices
	case FilePriorityHigh, FilePriorityMaximum:
		args["files-wanted"] = indices
		args["priority-high"] = indices
	default:
		return &Error{Kind: ErrKindRejected, Op: op, Msg: "invalid file priority"}
	}
	if _, err := c.getOne(ctx, op, hash, "hashString"); err != nil {
		return err
	}
	return c.control(ctx, op, "torrent-set", []string{hash}, args)
}

func (c *TransmissionClient) Trackers(ctx context.Context, hash string) ([]TrackerStatus, error) {
	t, err := c.getOne(ctx, "trackers", hash, "trackerStats")
	if err != nil {
		return nil, err
	}
	out := make([]TrackerStatus, 0, len(t.TrackerStats))
	for _, tr := range t.TrackerStats {
		out = append(out, TrackerStatus{URL: tr.Announce, State: transmissionTrackerState(tr),
			Seeds: tr.SeederCount, Peers: tr.LeecherCount, Message: tr.LastAnnounceResult, Tier: tr.Tier})
	}
	return out, nil
}

// control runs a mutating method on explicit hashes. Transmission applies a
// request without "ids" to every torrent, so ids are always required.
func (c *TransmissionClient) control(ctx context.Context, op, method string, hashes []string, args map[string]any) error {
	if err := checkHashes(op, hashes); err != nil {
		return err
	}
	if args == nil {
		args = map[string]any{}
	}
	args["ids"] = hashes
	return c.rpc(ctx, op, method, args, nil)
}

func checkHashes(op string, hashes []string) error {
	if len(hashes) == 0 {
		return &Error{Kind: ErrKindRejected, Op: op, Msg: "no hashes provided"}
	}
	for _, h := range hashes {
		if strings.TrimSpace(h) == "" {
			return &Error{Kind: ErrKindRejected, Op: op, Msg: "empty hash"}
		}
	}
	return nil
}

// rpc posts one JSON-RPC call and decodes its arguments into out. A 409
// carries Transmission's CSRF session id; it is stored and the call retried
// once.
func (c *TransmissionClient) rpc(ctx context.Context, op, method string, args map[string]any, out any) error {
	body, err := json.Marshal(map[string]any{"method": method, "arguments": args})
	if err != nil {
		return &Error{Kind: ErrKindInternal, Op: op, Msg: "encode request", Err: err}
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.rpcURL, bytes.NewReader(body))
		if err != nil {
			return &Error{Kind: ErrKindInternal, Op: op, Msg: err.Error(), Err: err}
		}
		req.Header.Set("Content-Type", "application/json")
		c.mu.Lock()
		req.Header.Set(transmissionSessionHeader, c.sessionID)
		c.mu.Unlock()
		if c.username != "" || c.password != "" {
			req.SetBasicAuth(c.username, c.password)
		}
		resp, err := c.client.Do(req)
		if err != nil {
			return classify(op, err)
		}
		if resp.StatusCode == http.StatusConflict && attempt == 0 {
			resp.Body.Close()
			c.mu.Lock()
			c.sessionID = resp.Header.Get(transmissionSessionHeader)
			c.mu.Unlock()
			continue
		}
		defer resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
			return &Error{Kind: ErrKindUnauthorized, Op: op, Msg: fmt.Sprintf("credentials rejected with status %d", resp.StatusCode)}
		case resp.StatusCode != http.StatusOK:
			return &Error{Kind: ErrKindUnavailable, Op: op, Msg: fmt.Sprintf("unexpected status %d", resp.StatusCode)}
		}
		var envelope struct {
			Result    string          `json:"result"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
			return &Error{Kind: ErrKindMalformed, Op: op, Msg: "malformed RPC response", Err: err}
		}
		if envelope.Result != "success" {
			return &Error{Kind: ErrKindRejected, Op: op, Msg: "rejected: " + envelope.Result}
		}
		if out != nil {
			if err := json.Unmarshal(envelope.Arguments, out); err != nil {
				return &Error{Kind: ErrKindMalformed, Op: op, Msg: "malformed RPC arguments", Err: err}
			}
		}
		return nil
	}
}

type trTorrent struct {
	HashString              string          `json:"hashString"`
	Name                    string          `json:"name"`
	Status                  int             `json:"status"`
	PercentDone             float64         `json:"percentDone"`
	Error                   int             `json:"error"`
	ErrorString             string          `json:"errorString"`
	SizeWhenDone            int64           `json:"sizeWhenDone"`
	TotalSize               int64           `json:"totalSize"`
	LeftUntilDone           int64           `json:"leftUntilDone"`
	RateDownload            int64           `json:"rateDownload"`
	RateUpload              int64           `json:"rateUpload"`
	ETA                     int64           `json:"eta"`
	DownloadDir             string          `json:"downloadDir"`
	Labels                  []string        `json:"labels"`
	UploadRatio             float64         `json:"uploadRatio"`
	AddedDate               int64           `json:"addedDate"`
	DoneDate                int64           `json:"doneDate"`
	ActivityDate            int64           `json:"activityDate"`
	SecondsDownloading      int64           `json:"secondsDownloading"`
	SecondsSeeding          int64           `json:"secondsSeeding"`
	PeersSendingToUs        int             `json:"peersSendingToUs"`
	PeersGettingFromUs      int             `json:"peersGettingFromUs"`
	MagnetLink              string          `json:"magnetLink"`
	TrackerStats            []trTrackerStat `json:"trackerStats"`
	MetadataPercentComplete float64         `json:"metadataPercentComplete"`
	Files                   []trFile        `json:"files"`
	FileStats               []trFileStat    `json:"fileStats"`
}

type trFile struct {
	Name           string `json:"name"`
	Length         int64  `json:"length"`
	BytesCompleted int64  `json:"bytesCompleted"`
}

type trFileStat struct {
	Wanted   bool `json:"wanted"`
	Priority int  `json:"priority"`
}

type trTrackerStat struct {
	Announce              string `json:"announce"`
	Tier                  int    `json:"tier"`
	SeederCount           int    `json:"seederCount"`
	LeecherCount          int    `json:"leecherCount"`
	LastAnnounceResult    string `json:"lastAnnounceResult"`
	LastAnnounceSucceeded bool   `json:"lastAnnounceSucceeded"`
	HasAnnounced          bool   `json:"hasAnnounced"`
	AnnounceState         int    `json:"announceState"`
}

func normalizeTransmissionTorrent(t trTorrent) Torrent {
	state, raw := transmissionState(t)
	out := Torrent{
		Hash: strings.ToLower(t.HashString), Name: t.Name, State: state, RawState: raw,
		Progress: t.PercentDone, Size: t.SizeWhenDone, Speed: t.RateDownload, ETA: normalizeETA(t.ETA),
		SavePath: t.DownloadDir, AmountLeft: t.LeftUntilDone, TotalSize: t.TotalSize, UploadSpeed: t.RateUpload,
		ConnectedSeeds: t.PeersSendingToUs, ConnectedPeers: t.PeersGettingFromUs,
		SwarmSeeds: -1, SwarmPeers: -1, Availability: -1, Ratio: t.UploadRatio,
		MagnetURI: t.MagnetLink, TrackerCount: len(t.TrackerStats), Tags: t.Labels,
		AddedAt: unixTime(t.AddedDate), CompletedAt: unixTime(t.DoneDate), LastActivity: unixTime(t.ActivityDate),
		ActiveTime: t.SecondsDownloading + t.SecondsSeeding, SeedingTime: t.SecondsSeeding,
	}
	if out.Tags == nil {
		out.Tags = []string{}
	}
	if t.DownloadDir != "" {
		out.ContentPath = path.Join(t.DownloadDir, t.Name)
	}
	if len(t.TrackerStats) > 0 {
		out.PrimaryTracker = t.TrackerStats[0].Announce
	}
	// Transmission reports -1 for counts a tracker has not scraped.
	for _, tr := range t.TrackerStats {
		out.SwarmSeeds = max(out.SwarmSeeds, tr.SeederCount)
		out.SwarmPeers = max(out.SwarmPeers, tr.LeecherCount)
	}
	return out
}

// transmissionState maps tr_torrent_activity and tr_stat_errtype. Only a
// local error (3) is an error state; tracker warnings (1) and errors (2)
// keep the activity state and are noted in RawState.
func transmissionState(t trTorrent) (TorrentState, string) {
	if t.Error == 3 {
		return StateError, "local error: " + t.ErrorString
	}
	var state TorrentState
	var raw string
	switch t.Status {
	case 0:
		state, raw = StatePaused, "stopped"
	case 1:
		state, raw = StateChecking, "check-wait"
	case 2:
		state, raw = StateChecking, "checking"
	case 3:
		state, raw = StateQueued, "download-wait"
	case 4:
		state, raw = StateDownloading, "downloading"
		if t.MetadataPercentComplete < 1 {
			state = StateMetadata
		} else if t.PeersSendingToUs == 0 && t.RateDownload == 0 {
			state = StateStalled
		}
	case 5:
		state, raw = StateSeeding, "seed-wait"
	case 6:
		state, raw = StateSeeding, "seeding"
	default:
		state, raw = StateUnknown, fmt.Sprintf("status %d", t.Status)
	}
	switch t.Error {
	case 1:
		raw += " (tracker warning: " + t.ErrorString + ")"
	case 2:
		raw += " (tracker error: " + t.ErrorString + ")"
	}
	return state, raw
}

// transmissionTrackerState maps tr_tracker_state (0 inactive, 1 waiting,
// 2 queued, 3 active) plus the last announce outcome.
func transmissionTrackerState(tr trTrackerStat) TrackerState {
	switch {
	case tr.AnnounceState == 3:
		return TrackerUpdating
	case tr.AnnounceState < 0 || tr.AnnounceState > 3:
		return TrackerUnknown
	case !tr.HasAnnounced:
		return TrackerNotContacted
	case tr.LastAnnounceSucceeded:
		return TrackerWorking
	default:
		return TrackerNotWorking
	}
}

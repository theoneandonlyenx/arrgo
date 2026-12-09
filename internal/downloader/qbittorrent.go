package downloader

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type QBittorrentClient struct {
	baseURL string
	apiKey  string
	client  *http.Client
	caps    Capabilities
}

// NewQBittorrentClient creates an API-key-authenticated qBittorrent WebUI
// client. It does not contact the server, so a temporarily unreachable
// qBittorrent never prevents construction.
func NewQBittorrentClient(host, apiKey string) (*QBittorrentClient, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, errors.New("download client host is empty")
	}
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, errors.New("download client API key is empty")
	}
	baseURL := strings.TrimSuffix(host, "/")
	if !strings.Contains(baseURL, "/api/v2") {
		baseURL += "/api/v2"
	}
	return &QBittorrentClient{
		baseURL: baseURL,
		apiKey:  apiKey,
		client:  &http.Client{Timeout: 30 * time.Second},
		caps:    qbittorrentCapabilities(),
	}, nil
}

func qbittorrentCapabilities() Capabilities {
	return Capabilities{set: map[Capability]struct{}{
		CapabilityAdd: {}, CapabilityInspect: {}, CapabilityList: {}, CapabilityGetFiles: {},
		CapabilityRemove: {}, CapabilityTrackers: {}, CapabilitySetTrackers: {}, CapabilityPause: {}, CapabilityResume: {},
		CapabilityRecheck: {}, CapabilityReannounce: {}, CapabilitySetQueuePriority: {},
		CapabilitySetFilePriority: {},
	}}
}

func (c *QBittorrentClient) Name() string { return "qBittorrent" }

// Capabilities returns the operations this adapter implements. The returned
// set is a copy; mutating it never affects the adapter.
func (c *QBittorrentClient) Capabilities() Capabilities {
	out := Capabilities{set: make(map[Capability]struct{}, len(c.caps.set))}
	for cap := range c.caps.set {
		out.set[cap] = struct{}{}
	}
	return out
}

// Probe verifies connectivity and API-key authentication without side effects.
// /app/version can succeed through qBittorrent's local-auth bypass even when a
// supplied Bearer key is wrong; preferences reliably exercises private access.
func (c *QBittorrentClient) Probe(ctx context.Context) error {
	resp, err := c.do(ctx, "probe", http.MethodGet, "/app/preferences", nil, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return statusError("probe", resp.StatusCode)
	}
	return nil
}

// DefaultSavePath returns qBittorrent's default download folder.
func (c *QBittorrentClient) DefaultSavePath(ctx context.Context) (string, error) {
	resp, err := c.do(ctx, "save path", http.MethodGet, "/app/preferences", nil, "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", statusError("save path", resp.StatusCode)
	}
	var prefs struct {
		SavePath string `json:"save_path"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&prefs); err != nil || prefs.SavePath == "" {
		return "", &Error{Kind: ErrKindMalformed, Op: "save path", Msg: "preferences carry no save_path", Err: err}
	}
	return prefs.SavePath, nil
}

func (c *QBittorrentClient) Add(ctx context.Context, magnet string, opts AddOptions) error {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("urls", magnet)
	if opts.SavePath != "" {
		_ = w.WriteField("savepath", opts.SavePath)
	}
	if opts.Category != "" {
		_ = w.WriteField("category", opts.Category)
	}
	if len(opts.Tags) > 0 {
		_ = w.WriteField("tags", strings.Join(opts.Tags, ","))
	}
	if opts.Paused {
		_ = w.WriteField("paused", "true")
		_ = w.WriteField("stopped", "true")
	}
	_ = w.Close()

	resp, err := c.do(ctx, "add", http.MethodPost, "/torrents/add", &buf, w.FormDataContentType())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusConflict:
		return &Error{Kind: ErrKindRejected, Op: "add", Msg: "torrent already in the list"}
	default:
		return statusError("add", resp.StatusCode)
	}
}

func (c *QBittorrentClient) Inspect(ctx context.Context, hash string) (*Torrent, error) {
	list, err := c.list(ctx, []string{hash})
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, &Error{Kind: ErrKindNotFound, Op: "inspect", Msg: "torrent not found"}
	}
	return &list[0], nil
}

func (c *QBittorrentClient) List(ctx context.Context, filter ListFilter) ([]Torrent, error) {
	return c.list(ctx, filter.Hashes)
}

func (c *QBittorrentClient) list(ctx context.Context, hashes []string) ([]Torrent, error) {
	path := "/torrents/info"
	if len(hashes) > 0 {
		path += "?hashes=" + url.QueryEscape(strings.Join(hashes, "|"))
	}
	resp, err := c.do(ctx, "list", http.MethodGet, path, nil, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, statusError("list", resp.StatusCode)
	}
	var raw []qbTorrentInfo
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, &Error{Kind: ErrKindMalformed, Op: "list", Msg: "malformed torrent list", Err: err}
	}
	out := make([]Torrent, 0, len(raw))
	for _, t := range raw {
		out = append(out, normalizeTorrent(t))
	}
	return out, nil
}

func (c *QBittorrentClient) GetFiles(ctx context.Context, hash string) ([]FileInfo, error) {
	resp, err := c.do(ctx, "get_files", http.MethodGet, "/torrents/files?hash="+url.QueryEscape(hash), nil, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, c.hashStatusError(ctx, "get_files", hash, resp.StatusCode)
	}
	var raw []qbTorrentFile
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, &Error{Kind: ErrKindMalformed, Op: "get_files", Msg: "malformed file list", Err: err}
	}
	out := make([]FileInfo, 0, len(raw))
	for _, f := range raw {
		out = append(out, FileInfo{
			Index: f.Index, Name: f.Name, Size: f.Size, Progress: f.Progress,
			Priority: normalizeFilePriority(f.Priority), IsSeed: f.IsSeed,
		})
	}
	return out, nil
}

func (c *QBittorrentClient) Remove(ctx context.Context, hash string, opts RemoveOptions) error {
	data := url.Values{}
	data.Set("hashes", hash)
	data.Set("deleteFiles", strconv.FormatBool(opts.DeleteFiles))
	resp, err := c.do(ctx, "remove", http.MethodPost, "/torrents/delete",
		strings.NewReader(data.Encode()), "application/x-www-form-urlencoded")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return statusError("remove", resp.StatusCode)
	}
	return nil
}

func (c *QBittorrentClient) Pause(ctx context.Context, hashes ...string) error {
	err := c.controlPost(ctx, "pause", "/torrents/pause", hashes)
	if !errors.Is(err, errStatusNotFound) {
		return err
	}
	// qBittorrent 5 renamed pause/resume to stop/start; try the v4 path first and
	// fall back only when it is absent.
	return c.controlPost(ctx, "pause", "/torrents/stop", hashes)
}

func (c *QBittorrentClient) Resume(ctx context.Context, hashes ...string) error {
	err := c.controlPost(ctx, "resume", "/torrents/resume", hashes)
	if !errors.Is(err, errStatusNotFound) {
		return err
	}
	return c.controlPost(ctx, "resume", "/torrents/start", hashes)
}

func (c *QBittorrentClient) Recheck(ctx context.Context, hashes ...string) error {
	return c.controlPost(ctx, "recheck", "/torrents/recheck", hashes)
}

func (c *QBittorrentClient) Reannounce(ctx context.Context, hashes ...string) error {
	return c.controlPost(ctx, "reannounce", "/torrents/reannounce", hashes)
}

// controlPost posts a hashes-only control command. Repeated invocation is
// idempotent at the protocol level (qBittorrent returns 200 for already-
// paused/resumed torrents).
func (c *QBittorrentClient) controlPost(ctx context.Context, op, path string, hashes []string) error {
	if len(hashes) == 0 {
		return &Error{Kind: ErrKindRejected, Op: op, Msg: "no hashes provided"}
	}
	data := url.Values{}
	data.Set("hashes", strings.Join(hashes, "|"))
	resp, err := c.do(ctx, op, http.MethodPost, path, strings.NewReader(data.Encode()), "application/x-www-form-urlencoded")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return statusError(op, resp.StatusCode)
	}
	return nil
}

// SetQueuePriority moves a torrent in the queue. When qBittorrent queueing
// is disabled the endpoints return 200 with no observable effect, and queue
// position is not exposed by /torrents/info; callers trust the 200 and the
// capability for this operation.
func (c *QBittorrentClient) SetQueuePriority(ctx context.Context, hash string, p QueuePriority) error {
	var path string
	switch p {
	case QueuePriorityTop:
		path = "/torrents/topPrio"
	case QueuePriorityBottom:
		path = "/torrents/bottomPrio"
	case QueuePriorityIncrease:
		path = "/torrents/increasePrio"
	case QueuePriorityDecrease:
		path = "/torrents/decreasePrio"
	default:
		return &Error{Kind: ErrKindRejected, Op: "set_queue_priority", Msg: "invalid queue priority " + string(p)}
	}
	if hash == "" {
		return &Error{Kind: ErrKindRejected, Op: "set_queue_priority", Msg: "empty hash"}
	}
	return c.controlPost(ctx, "set_queue_priority", path, []string{hash})
}

func (c *QBittorrentClient) SetFilePriority(ctx context.Context, hash string, indices []int, p FilePriority) error {
	switch p {
	case FilePrioritySkip, FilePriorityNormal, FilePriorityHigh, FilePriorityMaximum:
	default:
		return &Error{Kind: ErrKindRejected, Op: "set_file_priority", Msg: "invalid file priority"}
	}
	if len(indices) == 0 {
		return &Error{Kind: ErrKindRejected, Op: "set_file_priority", Msg: "no file indices provided"}
	}
	if hash == "" {
		return &Error{Kind: ErrKindRejected, Op: "set_file_priority", Msg: "empty hash"}
	}
	ids := make([]string, 0, len(indices))
	for _, i := range indices {
		if i < 0 {
			return &Error{Kind: ErrKindRejected, Op: "set_file_priority", Msg: "negative file index"}
		}
		ids = append(ids, strconv.Itoa(i))
	}
	data := url.Values{}
	data.Set("hash", hash)
	data.Set("id", strings.Join(ids, "|"))
	data.Set("priority", strconv.Itoa(int(p)))
	resp, err := c.do(ctx, "set_file_priority", http.MethodPost, "/torrents/filePrio",
		strings.NewReader(data.Encode()), "application/x-www-form-urlencoded")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return c.hashStatusError(ctx, "set_file_priority", hash, resp.StatusCode)
	}
	return nil
}

func (c *QBittorrentClient) Trackers(ctx context.Context, hash string) ([]TrackerStatus, error) {
	resp, err := c.do(ctx, "trackers", http.MethodGet, "/torrents/trackers?hash="+url.QueryEscape(hash), nil, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, c.hashStatusError(ctx, "trackers", hash, resp.StatusCode)
	}
	var raw []qbTracker
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, &Error{Kind: ErrKindMalformed, Op: "trackers", Msg: "malformed tracker list", Err: err}
	}
	out := make([]TrackerStatus, 0, len(raw))
	for _, tr := range raw {
		out = append(out, TrackerStatus{
			URL: tr.URL, State: NormalizeTrackerState(tr.Status),
			Seeds: tr.NumSeeds, Peers: tr.NumPeers, Message: tr.Msg, Tier: tr.Tier,
		})
	}
	return out, nil
}

// SetTrackerList replaces the qBittorrent-wide auto-add tracker list. The list
// is stored as a single newline-joined preference string, so writing a fresh
// list replaces the previous day's; it applies to new downloads only.
func (c *QBittorrentClient) SetTrackerList(ctx context.Context, urls []string) error {
	prefs := struct {
		AddTrackers string `json:"add_trackers"`
	}{
		AddTrackers: strings.Join(urls, "\n"),
	}
	body, err := json.Marshal(prefs)
	if err != nil {
		return &Error{Kind: ErrKindInternal, Op: "set_trackers", Msg: "encode tracker preferences", Err: err}
	}
	form := url.Values{}
	form.Set("json", string(body))
	resp, err := c.do(ctx, "set_trackers", http.MethodPost, "/app/setPreferences", strings.NewReader(form.Encode()), "application/x-www-form-urlencoded")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return statusError("set_trackers", resp.StatusCode)
	}
	return nil
}

func (c *QBittorrentClient) do(ctx context.Context, op, method, path string, body io.Reader, contentType string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, &Error{Kind: ErrKindInternal, Op: op, Msg: err.Error(), Err: err}
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, classify(op, err)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		resp.Body.Close()
		return nil, &Error{Kind: ErrKindUnauthorized, Op: op, Msg: fmt.Sprintf("API key rejected with status %d", resp.StatusCode)}
	}
	return resp, nil
}

type qbTorrentInfo struct {
	Hash          string  `json:"hash"`
	Name          string  `json:"name"`
	Progress      float64 `json:"progress"`
	State         string  `json:"state"`
	Category      string  `json:"category"`
	SavePath      string  `json:"save_path"`
	Size          int64   `json:"size"`
	Dlspeed       int64   `json:"dlspeed"`
	Eta           int64   `json:"eta"`
	AmountLeft    int64   `json:"amount_left"`
	TotalSize     int64   `json:"total_size"`
	Upspeed       int64   `json:"upspeed"`
	NumSeeds      int     `json:"num_seeds"`
	NumLeechs     int     `json:"num_leechs"`
	NumComplete   int     `json:"num_complete"`
	NumIncomplete int     `json:"num_incomplete"`
	Availability  float64 `json:"availability"`
	Ratio         float64 `json:"ratio"`
	MagnetURI     string  `json:"magnet_uri"`
	Tracker       string  `json:"tracker"`
	TrackersCount int     `json:"trackers_count"`
	ContentPath   string  `json:"content_path"`
	Tags          string  `json:"tags"`
	AddedOn       int64   `json:"added_on"`
	CompletionOn  int64   `json:"completion_on"`
	LastActivity  int64   `json:"last_activity"`
	ActiveTime    int64   `json:"time_active"`
	SeedingTime   int64   `json:"seeding_time"`
}

func normalizeTorrent(t qbTorrentInfo) Torrent {
	return Torrent{
		Hash: t.Hash, Name: t.Name,
		State: NormalizeTorrentState(t.State), RawState: t.State,
		Progress: t.Progress, Size: t.Size, Speed: t.Dlspeed,
		ETA: normalizeETA(t.Eta), Category: t.Category, SavePath: t.SavePath,
		AmountLeft: t.AmountLeft, TotalSize: t.TotalSize,
		UploadSpeed:    t.Upspeed,
		ConnectedSeeds: t.NumSeeds, ConnectedPeers: t.NumLeechs,
		SwarmSeeds: t.NumComplete, SwarmPeers: t.NumIncomplete,
		Availability: t.Availability, Ratio: t.Ratio,
		MagnetURI: t.MagnetURI, PrimaryTracker: t.Tracker, TrackerCount: t.TrackersCount,
		ContentPath: t.ContentPath, Tags: splitTags(t.Tags),
		AddedAt: unixTime(t.AddedOn), CompletedAt: unixTime(t.CompletionOn),
		LastActivity: unixTime(t.LastActivity),
		ActiveTime:   t.ActiveTime, SeedingTime: t.SeedingTime,
	}
}

// normalizeETA maps negative ETA sentinels (-1: unknown in some versions) to
// 0; the 8640000 "unknown" sentinel is retained as evidence.
func normalizeETA(eta int64) int64 {
	if eta < 0 {
		return 0
	}
	return eta
}

// splitTags normalizes qBittorrent's comma-separated tags to a sorted slice.
func splitTags(tags string) []string {
	if tags == "" {
		return []string{}
	}
	parts := strings.Split(tags, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// unixTime maps a client unix timestamp to UTC; values <= 0 (unknown/never)
// map to the zero time.
func unixTime(ts int64) time.Time {
	if ts <= 0 {
		return time.Time{}
	}
	return time.Unix(ts, 0).UTC()
}

type qbTorrentFile struct {
	Index    int     `json:"index"`
	Name     string  `json:"name"`
	Size     int64   `json:"size"`
	Progress float64 `json:"progress"`
	Priority int     `json:"priority"`
	IsSeed   bool    `json:"is_seed"`
}

type qbTracker struct {
	URL      string `json:"url"`
	Status   int    `json:"status"`
	NumSeeds int    `json:"num_seeds"`
	NumPeers int    `json:"num_peers"`
	Msg      string `json:"msg"`
	Tier     int    `json:"tier"`
}

// normalizeFilePriority maps qBittorrent file priorities (0/1/6/7) to the
// contract enum; any other value falls back to Normal.
func normalizeFilePriority(p int) FilePriority {
	switch p {
	case int(FilePrioritySkip):
		return FilePrioritySkip
	case int(FilePriorityHigh):
		return FilePriorityHigh
	case int(FilePriorityMaximum):
		return FilePriorityMaximum
	default:
		return FilePriorityNormal
	}
}

// errStatusNotFound marks an HTTP 404. It is not proof a torrent is absent:
// /torrents/info answers [] for an unknown hash, so a 404 usually means a wrong
// base URL or a restarting proxy.
var errStatusNotFound = errors.New("http status 404")

func statusError(op string, code int) error {
	switch {
	case code == http.StatusNotFound:
		return &Error{Kind: ErrKindUnavailable, Op: op, Msg: "endpoint not found (status 404)", Err: errStatusNotFound}
	case code == http.StatusBadRequest:
		return &Error{Kind: ErrKindRejected, Op: op, Msg: fmt.Sprintf("rejected with status %d", code)}
	case code >= http.StatusInternalServerError:
		return &Error{Kind: ErrKindUnavailable, Op: op, Msg: fmt.Sprintf("server error status %d", code)}
	default:
		return &Error{Kind: ErrKindUnavailable, Op: op, Msg: fmt.Sprintf("unexpected status %d", code)}
	}
}

// hashStatusError types a failed per-hash request. qBittorrent answers 404 for
// an unknown hash on these endpoints, but so does a misrouted request, so a
// 404 is not_found only when /torrents/info confirms the hash is absent.
func (c *QBittorrentClient) hashStatusError(ctx context.Context, op, hash string, code int) error {
	if code != http.StatusNotFound {
		return statusError(op, code)
	}
	list, err := c.list(ctx, []string{hash})
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return &Error{Kind: ErrKindNotFound, Op: op, Msg: "torrent not found"}
	}
	return statusError(op, code)
}

func classify(op string, err error) error {
	if err == nil {
		return nil
	}
	var de *Error
	if errors.As(err, &de) {
		return err
	}
	return &Error{Kind: ErrKindUnavailable, Op: op, Msg: err.Error(), Err: err}
}

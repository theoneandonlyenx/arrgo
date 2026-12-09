// Package downloader defines the capability-based download client contract
// and its qBittorrent adapter. Adapters hold no media policy.
package downloader

import (
	"context"
	"errors"
	"sort"
	"time"
)

type Capability string

const (
	CapabilityAdd              Capability = "add"
	CapabilityInspect          Capability = "inspect"
	CapabilityList             Capability = "list"
	CapabilityGetFiles         Capability = "get_files"
	CapabilityPause            Capability = "pause"
	CapabilityResume           Capability = "resume"
	CapabilityRecheck          Capability = "recheck"
	CapabilityReannounce       Capability = "reannounce"
	CapabilitySetQueuePriority Capability = "set_queue_priority"
	CapabilitySetFilePriority  Capability = "set_file_priority"
	CapabilityRemove           Capability = "remove"
	CapabilityTrackers         Capability = "trackers"
	CapabilitySetTrackers      Capability = "set_trackers"
)

// Capabilities is the set of operations an adapter actually implements. It is
// static per adapter instance; callers use it to disable actions with an
// explanation instead of guessing.
type Capabilities struct {
	set map[Capability]struct{}
}

func (c Capabilities) Has(cap Capability) bool {
	if c.set == nil {
		return false
	}
	_, ok := c.set[cap]
	return ok
}

// All returns the supported capabilities sorted for stable output.
func (c Capabilities) All() []Capability {
	out := make([]Capability, 0, len(c.set))
	for cap := range c.set {
		out = append(out, cap)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (c *Capabilities) Add(caps ...Capability) {
	if c.set == nil {
		c.set = make(map[Capability]struct{})
	}
	for _, cap := range caps {
		c.set[cap] = struct{}{}
	}
}

type ErrorKind string

const (
	ErrKindNotFound     ErrorKind = "not_found"
	ErrKindUnauthorized ErrorKind = "unauthorized"
	ErrKindUnavailable  ErrorKind = "unavailable"
	ErrKindRejected     ErrorKind = "rejected"
	ErrKindMalformed    ErrorKind = "malformed"
	ErrKindInternal     ErrorKind = "internal"
)

// Error is returned by every adapter operation. Msg never contains credentials.
type Error struct {
	Kind ErrorKind
	Op   string
	Msg  string
	Err  error
}

func (e *Error) Error() string {
	if e.Op == "" {
		return e.Msg
	}
	return e.Op + ": " + e.Msg
}

func (e *Error) Unwrap() error { return e.Err }

// KindOf returns the classification of err: "" for nil, the *Error kind when
// err is a downloader error, and internal otherwise.
func KindOf(err error) ErrorKind {
	if err == nil {
		return ""
	}
	var de *Error
	if errors.As(err, &de) {
		return de.Kind
	}
	return ErrKindInternal
}

type TorrentState string

const (
	StateUnknown     TorrentState = "unknown"
	StateQueued      TorrentState = "queued"
	StateChecking    TorrentState = "checking"
	StateMetadata    TorrentState = "metadata_waiting"
	StateDownloading TorrentState = "active"
	StateStalled     TorrentState = "stalled"
	StatePaused      TorrentState = "paused"
	StateSeeding     TorrentState = "seeding"
	StateMoving      TorrentState = "moving"
	StateAllocating  TorrentState = "allocating"
	StateError       TorrentState = "error"
)

// NormalizeTorrentState maps a client-specific raw state string to the
// normalized vocabulary. Error-like raw states map to StateError and unmapped
// states to StateUnknown; neither can ever imply success.
func NormalizeTorrentState(raw string) TorrentState {
	switch raw {
	case "queuedDL", "queuedUP":
		return StateQueued
	case "checkingDL", "checkingUP", "checkingResumeData":
		return StateChecking
	case "metaDL", "forcedMetaDL":
		return StateMetadata
	case "downloading", "forcedDL":
		return StateDownloading
	case "stalledDL":
		return StateStalled
	case "pausedDL", "pausedUP", "stoppedDL", "stoppedUP":
		return StatePaused
	case "uploading", "forcedUP", "stalledUP":
		return StateSeeding
	case "moving":
		return StateMoving
	case "allocating":
		return StateAllocating
	case "error", "missingFiles", "unknown":
		return StateError
	default:
		return StateUnknown
	}
}

type Torrent struct {
	Hash     string
	Name     string
	State    TorrentState
	RawState string  // client-specific raw state, retained for diagnosis
	Progress float64 // 0..1
	Size     int64   // selected-file size, bytes (0 while metadata pending)
	Speed    int64   // current download rate, bytes/s
	ETA      int64   // seconds remaining (0 when unknown/complete; the client's 8640000 "unknown" sentinel is retained)
	Category string
	SavePath string

	// -1 sentinels mean "unknown" and are never collapsed to 0.
	AmountLeft     int64   // bytes remaining
	TotalSize      int64   // full torrent size, bytes (0 while metadata pending)
	UploadSpeed    int64   // current upload rate, bytes/s
	ConnectedSeeds int     // seeders connected to us
	ConnectedPeers int     // leechers connected to us
	SwarmSeeds     int     // total swarm seeders; -1 when unknown
	SwarmPeers     int     // total swarm peers; -1 when unknown
	Availability   float64 // fraction available from connected peers; -1 when unknown
	Ratio          float64
	MagnetURI      string
	PrimaryTracker string // primary tracker URL reported by the client
	TrackerCount   int
	ContentPath    string // path to the torrent's content root
	Tags           []string
	AddedAt        time.Time // zero when unknown
	CompletedAt    time.Time // zero when not completed
	LastActivity   time.Time // zero when never active
	ActiveTime     int64     // seconds
	SeedingTime    int64     // seconds
}

// IsComplete is downloader-level evidence only; verified availability comes
// from the verifier/importer. Error states never report complete, nor do moving
// or checking ones: their files are still being relocated or rehashed.
func (t Torrent) IsComplete() bool {
	if t.State == StateError || t.IsSettling() {
		return false
	}
	if t.State == StateSeeding {
		return true
	}
	return t.Progress >= 1.0
}

func (t Torrent) IsActive() bool { return t.State == StateDownloading }

// IsSettling reports a client-side file operation (move or recheck) in
// progress, so files on disk are not yet safe to read.
func (t Torrent) IsSettling() bool { return t.State == StateMoving || t.State == StateChecking }

// Label is for display only; Torrent.RawState stays the evidence.
func (s TorrentState) Label() string {
	switch s {
	case StateQueued:
		return "Queued"
	case StateChecking:
		return "Checking"
	case StateMetadata:
		return "Metadata pending"
	case StateDownloading:
		return "Downloading"
	case StateStalled:
		return "Stalled"
	case StatePaused:
		return "Paused"
	case StateSeeding:
		return "Seeding"
	case StateMoving:
		return "Moving"
	case StateAllocating:
		return "Allocating"
	case StateError:
		return "Error"
	default:
		return "Unknown"
	}
}

type FileInfo struct {
	Index    int
	Name     string // path relative to the content root
	Size     int64
	Progress float64
	Priority FilePriority
	IsSeed   bool // file fully downloaded
}

type AddOptions struct {
	SavePath string
	Category string
	Tags     []string
	Paused   bool
}

// RemoveOptions configures Remove. DeleteFiles is an explicit, independent
// choice; adapters never delete data implicitly.
type RemoveOptions struct {
	DeleteFiles bool
}

// ListFilter narrows List. Empty Hashes means all torrents.
type ListFilter struct {
	Hashes []string
}

type QueuePriority string

const (
	QueuePriorityTop      QueuePriority = "top"
	QueuePriorityBottom   QueuePriority = "bottom"
	QueuePriorityIncrease QueuePriority = "increase"
	QueuePriorityDecrease QueuePriority = "decrease"
)

type FilePriority int

const (
	FilePrioritySkip    FilePriority = 0
	FilePriorityNormal  FilePriority = 1
	FilePriorityHigh    FilePriority = 6
	FilePriorityMaximum FilePriority = 7
)

type TrackerState string

const (
	TrackerDisabled     TrackerState = "disabled"
	TrackerNotContacted TrackerState = "not_contacted"
	TrackerWorking      TrackerState = "working"
	TrackerUpdating     TrackerState = "updating"
	TrackerNotWorking   TrackerState = "not_working"
	TrackerUnknown      TrackerState = "unknown"
)

func NormalizeTrackerState(raw int) TrackerState {
	switch raw {
	case 0:
		return TrackerDisabled
	case 1:
		return TrackerNotContacted
	case 2:
		return TrackerWorking
	case 3:
		return TrackerUpdating
	case 4:
		return TrackerNotWorking
	default:
		return TrackerUnknown
	}
}

type TrackerStatus struct {
	URL     string
	State   TrackerState
	Seeds   int
	Peers   int
	Message string // raw tracker message (e.g. "unregistered torrent")
	Tier    int
}

// Client is the capability-based downloader contract. Every method takes a
// context for cancellation; failures are typed via *Error. Operations an
// adapter does not implement are not listed in Capabilities().
type Client interface {
	Name() string
	Capabilities() Capabilities
	// Probe verifies connectivity and authentication without side effects.
	Probe(ctx context.Context) error
	Add(ctx context.Context, magnet string, opts AddOptions) error
	// Inspect returns ErrKindNotFound when the torrent is absent.
	Inspect(ctx context.Context, hash string) (*Torrent, error)
	List(ctx context.Context, filter ListFilter) ([]Torrent, error)
	GetFiles(ctx context.Context, hash string) ([]FileInfo, error)
	// Remove deletes a torrent. DeleteFiles is an explicit caller choice.
	Remove(ctx context.Context, hash string, opts RemoveOptions) error

	// Control surface, gated by Capabilities().
	Pause(ctx context.Context, hashes ...string) error
	Resume(ctx context.Context, hashes ...string) error
	Recheck(ctx context.Context, hashes ...string) error
	Reannounce(ctx context.Context, hashes ...string) error
	SetQueuePriority(ctx context.Context, hash string, p QueuePriority) error
	SetFilePriority(ctx context.Context, hash string, indices []int, p FilePriority) error
	Trackers(ctx context.Context, hash string) ([]TrackerStatus, error)
}

// SavePathReporter is implemented by adapters that can report the client's
// default download folder, as the client sees it.
type SavePathReporter interface {
	DefaultSavePath(ctx context.Context) (string, error)
}

package fulfillment

import (
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

type MediaType string

const (
	MediaTypeMovie   MediaType = "movie"
	MediaTypeShow    MediaType = "show"
	MediaTypeEpisode MediaType = "episode"
)

type Actor string

const (
	ActorSystem     Actor = "system"
	ActorUserPrefix Actor = "user:" // user:<id>
)

// Intent is the desired media state, owned from request intake until verified
// fulfillment, cancellation or needs-attention. Desired state is authoritative.
type Intent struct {
	ID               int64       `json:"id"`
	MediaType        MediaType   `json:"mediaType"`
	ExternalKey      string      `json:"externalKey"` // e.g. "tmdb:12345"; uniqueness key for duplicates
	Title            string      `json:"title"`
	Year             int         `json:"year"`
	Monitored        bool        `json:"monitored"`
	QualityProfileID int         `json:"qualityProfileId"`
	RootFolderPath   string      `json:"rootFolderPath"`
	State            IntentState `json:"state"`
	Reason           string      `json:"reason"` // structured reason of the last transition
	PolicyVersion    int         `json:"policyVersion"`
	CreatedAt        time.Time   `json:"createdAt"`
	UpdatedAt        time.Time   `json:"updatedAt"`
	LegacyDownloadID string      `json:"legacyDownloadId"`
	LegacyHasFile    bool        `json:"legacyHasFile"`
}

// ExternalLink coordinates an intent with an external request system
// (Seerr/Radarr).
type ExternalLink struct {
	ID                  int64     `json:"id"`
	IntentID            int64     `json:"intentId"`
	ServerID            int64     `json:"serverId"`
	Source              string    `json:"source"`
	RequestID           string    `json:"requestId"`
	MediaID             string    `json:"mediaId,omitempty"`
	UserID              string    `json:"userId,omitempty"`
	UserDisplayName     string    `json:"userDisplayName,omitempty"`
	URL                 string    `json:"url,omitempty"`
	RemoteStatus        string    `json:"remoteStatus,omitempty"`
	RemoteUpdatedAt     time.Time `json:"remoteUpdatedAt,omitempty"`
	LastSeenAt          time.Time `json:"lastSeenAt,omitempty"`
	LastSyncAt          time.Time `json:"lastSyncAt,omitempty"`
	SnapshotFingerprint string    `json:"-"`
	DeletedAt           time.Time `json:"deletedAt,omitempty"`
}

// ExternalServer identifies one remote installation. Server scoping prevents
// a restored installation from claiming correlations belonging to another one.
type ExternalServer struct {
	ID        int64     `json:"id"`
	Source    string    `json:"source"`
	ServerKey string    `json:"serverKey"`
	BaseURL   string    `json:"baseUrl"`
	CreatedAt time.Time `json:"createdAt"`
}

type ExternalDivergence struct {
	Code       string    `json:"code"`
	Detail     string    `json:"detail,omitempty"`
	DetectedAt time.Time `json:"detectedAt"`
}

// SeerrIntegration is the redacted, SQLite-owned integration config.
// APIKey is intentionally never populated by repository reads.
type SeerrIntegration struct {
	BaseURL             string    `json:"baseUrl"`
	PublicURL           string    `json:"publicUrl,omitempty"`
	APIKey              string    `json:"-"`
	HasAPIKey           bool      `json:"hasApiKey"`
	Enabled             bool      `json:"enabled"`
	TimeoutSeconds      int       `json:"timeoutSeconds"`
	MinimumVersionMajor int       `json:"minimumVersionMajor"`
	RateLimitSeconds    int       `json:"rateLimitSeconds"`
	Revision            int       `json:"revision"`
	UpdatedAt           time.Time `json:"updatedAt"`
}

type SeerrIntegrationInput struct {
	BaseURL             string `json:"baseUrl"`
	PublicURL           string `json:"publicUrl,omitempty"`
	APIKey              string `json:"apiKey"`
	Enabled             bool   `json:"enabled"`
	TimeoutSeconds      int    `json:"timeoutSeconds"`
	MinimumVersionMajor int    `json:"minimumVersionMajor"`
	RateLimitSeconds    int    `json:"rateLimitSeconds"`
}

// SeerrIntegrationRuntimeConfig includes the secret for runtime-only use.
// It must never cross an API or event boundary.
type SeerrIntegrationRuntimeConfig struct {
	SeerrIntegration
	APIKey string
}

type SeerrIntegrationHealth struct {
	State         string    `json:"state"`
	Category      string    `json:"category,omitempty"`
	Message       string    `json:"message,omitempty"`
	Version       string    `json:"version,omitempty"`
	LastContactAt time.Time `json:"lastContactAt,omitempty"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// QbittorrentConnection is the operator-owned download client connection:
// qBittorrent, Transmission or Deluge despite the name. It carries a
// write-only secret flag (never the secret) and, for qBittorrent, the daily
// tracker-list URL plus the last sync evidence.
type QbittorrentConnection struct {
	ID              int64      `json:"id"`
	ClientType      string     `json:"clientType"`
	Host            string     `json:"host"`
	Username        string     `json:"username"`
	HasAPIKey       bool       `json:"hasApiKey"`
	TrackerListURL  string     `json:"trackerListUrl"`
	Enabled         bool       `json:"enabled"`
	Revision        int        `json:"revision"`
	LastSyncAt      *time.Time `json:"lastSyncAt,omitempty"`
	LastSyncStatus  string     `json:"lastSyncStatus,omitempty"`
	LastSyncMessage string     `json:"lastSyncMessage,omitempty"`
	UpdatedAt       time.Time  `json:"updatedAt"`
}

type QbittorrentConnectionInput struct {
	ClientType     string `json:"clientType"`
	Host           string `json:"host"`
	Username       string `json:"username"`
	APIKey         string `json:"apiKey"` // API key (qBittorrent) or password
	TrackerListURL string `json:"trackerListUrl"`
	Enabled        bool   `json:"enabled"`
}

// QbittorrentCredentials is internal-only runtime access to the connection
// secret. It must never cross an API or event boundary.
type QbittorrentCredentials struct {
	ClientType string
	Host       string
	Username   string
	Secret     string
	Enabled    bool
}

// QbittorrentConnectionRuntimeConfig includes the secret for runtime-only
// use. It must never cross an API or event boundary.
type QbittorrentConnectionRuntimeConfig struct {
	QbittorrentConnection
	APIKey string
}

// SeerrIntegrationDiagnostic is safe operator evidence. It never stores
// response bodies, authorization values, or other credentials.
type SeerrIntegrationDiagnostic struct {
	ID        int64     `json:"id"`
	Category  string    `json:"category"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"createdAt"`
}

type SearchTrigger string

const (
	TriggerAuto        SearchTrigger = "auto"
	TriggerManual      SearchTrigger = "manual"
	TriggerRetry       SearchTrigger = "retry"
	TriggerReleaseDate SearchTrigger = "release_date"
	TriggerPush        SearchTrigger = "push" // a release offered by autobrr, not found by a query
	TriggerUpgrade     SearchTrigger = "upgrade"
)

type SearchRun struct {
	ID         int64
	IntentID   int64
	Trigger    SearchTrigger
	Query      string
	Indexers   []string // indexer names contacted
	State      SearchRunState
	Reason     string
	StartedAt  time.Time
	FinishedAt time.Time
	Error      string
}

// SourceReference captures the configured indexer identity at observation time.
// Kind remains adapter identity; ID and name distinguish same-kind instances.
type SourceReference struct {
	ConfigurationID int64  `json:"configurationId"`
	Name            string `json:"name"`
	Kind            string `json:"kind"`
}

// ReleaseCandidate is a normalized release found by a search run. Advertised
// peer counts and sizes are untrusted inputs, never proof.
type ReleaseCandidate struct {
	ID           int64
	SearchRunID  int64
	InfoHash     string
	Indexer      string
	Sources      []SourceReference
	Title        string
	SizeBytes    int64
	Seeds        int
	Peers        int
	Parsed       []byte // JSON release metadata (resolution, codec, ...)
	Raw          string // raw evidence, retained
	Accepted     bool
	RejectReason string
	Score        float64
	Rank         int
}

// SearchQueryAttempt is immutable provenance for one bounded query/page contact.
// Errors are keyed by managed-indexer name and contain only safe classifications.
type SearchQueryAttempt struct {
	ID             int64                         `json:"id"`
	SearchRunID    int64                         `json:"searchRunId"`
	Sequence       int                           `json:"sequence"`
	Query          string                        `json:"query"`
	Category       string                        `json:"category"`
	Page           int                           `json:"page"`
	Indexers       []string                      `json:"indexers"`
	Sources        []SourceReference             `json:"sources"`
	DurationMS     int64                         `json:"durationMs"`
	Errors         map[string]string             `json:"errors"`
	CandidateCount int                           `json:"candidateCount"`
	NextAction     string                        `json:"nextAction"`
	StartedAt      time.Time                     `json:"startedAt"`
	FinishedAt     time.Time                     `json:"finishedAt"`
	Observations   []*SearchCandidateObservation `json:"observations"`
}

// SearchCandidateObservation is append-only policy evidence for one canonical
// BTIH sighting during one query attempt.
type SearchCandidateObservation struct {
	ID             int64             `json:"id"`
	QueryAttemptID int64             `json:"queryAttemptId"`
	InfoHash       string            `json:"infoHash"`
	Indexers       []string          `json:"indexers"`
	Sources        []SourceReference `json:"sources"`
	Parsed         []byte            `json:"parsed"`
	Raw            string            `json:"raw"`
	PolicyEvidence []byte            `json:"policyEvidence"`
	Accepted       bool              `json:"accepted"`
	RejectReason   string            `json:"rejectReason"`
	Score          float64           `json:"score"`
	ObservedAt     time.Time         `json:"observedAt"`
}

// CandidateReservoirEntry is the latest policy-evaluated observation of a
// canonical BTIH for one intent. It is not a download selection or attempt.
type CandidateReservoirEntry struct {
	ID                int64             `json:"id"`
	IntentID          int64             `json:"intentId"`
	InfoHash          string            `json:"infoHash"`
	SourceCandidateID int64             `json:"sourceCandidateId,omitempty"`
	Title             string            `json:"title"`
	Indexers          []string          `json:"indexers"`
	Sources           []SourceReference `json:"sources"`
	Parsed            []byte            `json:"parsed"`
	Raw               string            `json:"raw"`
	PolicyEvidence    []byte            `json:"policyEvidence"`
	Accepted          bool              `json:"accepted"`
	RejectReason      string            `json:"rejectReason"`
	Score             float64           `json:"score"`
	Rank              int               `json:"rank"`
	PolicyVersion     int               `json:"policyVersion"`
	// SelectedProfileID and SelectedProfileVersion are populated only at the
	// movie selection boundary and copied into the immutable attempt snapshot.
	SelectedProfileID      int       `json:"-"`
	SelectedProfileVersion int       `json:"-"`
	FirstSeenAt            time.Time `json:"firstSeenAt"`
	LastSeenAt             time.Time `json:"lastSeenAt"`
}

type DownloadAttempt struct {
	ID                         int64        `json:"id"`
	IntentID                   int64        `json:"intentId"`
	CandidateID                int64        `json:"candidateId"`   // 0 when no candidate (manual magnet intake)
	AttemptNumber              int          `json:"attemptNumber"` // per-intent sequence: 1, 2, ...
	InfoHash                   string       `json:"infoHash"`
	State                      AttemptState `json:"state"`
	Reason                     string       `json:"reason"`
	DownloaderHash             string       `json:"downloaderHash"`
	SavePath                   string       `json:"savePath"`
	Progress                   float64      `json:"progress"`
	PolicyVersion              int          `json:"policyVersion"`
	SelectedProfileID          int          `json:"selectedProfileId"`          // immutable movie quality profile selected for this attempt
	SelectedProfileVersion     int          `json:"selectedProfileVersion"`     // immutable selected profile revision; policy_version remains mutable
	SelectedCandidateRationale []byte       `json:"selectedCandidateRationale"` // JSON: why this candidate won
	SelectedMagnet             string       `json:"selectedMagnet"`             // exact, validated persisted candidate provenance
}

// SourceOutcome is immutable local evidence derived from one terminal attempt.
// Attribution weights within a dimension always sum to one for correlated input.
type SourceOutcome struct {
	AttemptID                    int64
	PolicyVersion                int
	Outcome                      string
	Reason                       string
	Attribution                  []SourceAttribution
	MetadataLatencyMS            int64
	TimeToFirstByteMS            int64
	SustainedSpeedBytesPerSecond int64
	ObservedAt                   time.Time
}

type SourceAttribution struct {
	Dimension string  `json:"dimension"`
	Key       string  `json:"key"`
	Weight    float64 `json:"weight"`
}

// SourceReliabilityAggregate is a decayed-at-read local projection. It keeps
// measurements aggregate-only; raw downloader observations remain elsewhere.
type SourceReliabilityAggregate struct {
	PolicyVersion                        int
	Dimension                            string
	Key                                  string
	SuccessWeight                        float64
	FailureWeight                        float64
	MetadataLatencyWeightedMS            float64
	TimeToFirstByteWeightedMS            float64
	SustainedSpeedWeightedBytesPerSecond float64
	MeasurementWeight                    float64
	FailureReasons                       map[string]float64
	UpdatedAt                            time.Time
}

// ReleaseBlacklist prevents retrying one known-bad canonical hash for an
// intent, regardless of which indexer supplied it. OriginatingAttemptID is 0
// (stored as SQL NULL) when the entry comes from an external migration without
// a local download attempt.
type ReleaseBlacklist struct {
	ID                   int64
	IntentID             int64
	CanonicalHash        string
	OriginatingAttemptID int64
	ClassificationReason string
	ExpiresAt            time.Time
	Actor                Actor
	CreatedAt            time.Time
}

// ReplacementOutcome makes replacement selection and the separately
// reconciled downloader removal recoverable after restart.
type ReplacementOutcome struct {
	OriginatingAttemptID int64
	SuccessorAttemptID   int64
	SelectionState       string
	RemovalState         string
	LastError            string
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// CandidateDisposition is the durable, intent-scoped eligibility state of one
// canonical hash. Only the ranking controller changes it; it is the source of
// truth for replacement selection and reversal.
type CandidateDisposition string

const (
	// CandidateUnobserved means no attempt has produced downloader evidence.
	CandidateUnobserved CandidateDisposition = "unobserved"
	// CandidateCurrent means this hash backs the live attempt for the intent.
	CandidateCurrent CandidateDisposition = "current"
	// CandidateCooling means a health or missing-hash failure demoted this
	// candidate; it becomes re-eligible after CooldownUntil.
	CandidateCooling CandidateDisposition = "cooling"
	// CandidateEligible means the candidate may be selected as a trial.
	CandidateEligible CandidateDisposition = "eligible"
	// CandidateHardExcluded means content/policy/security/manual rejection.
	CandidateHardExcluded CandidateDisposition = "hard_excluded"
)

type SwitchDecisionKind string

const (
	SwitchTrial         SwitchDecisionKind = "trial"
	SwitchReturn        SwitchDecisionKind = "return"
	SwitchKeep          SwitchDecisionKind = "keep"
	SwitchNoAlternative SwitchDecisionKind = "no_alternative"
	SwitchHardExclude   SwitchDecisionKind = "hard_exclude"
)

// CandidateDownloadRanking is one (intent, canonical_hash) row in the
// reversible replacement controller. SearchScore/SearchRank are the static
// pre-download prior; DownloadScore and the observed fields are refreshed from
// health evidence while the candidate is live. Evidence is display-safe JSON.
type CandidateDownloadRanking struct {
	ID                                 int64
	IntentID                           int64
	CanonicalHash                      string
	SearchScore                        float64
	SearchRank                         int
	NormalizedSearchPrior              float64
	DownloadScore                      float64
	ScorePolicyVersion                 int
	Evidence                           []byte
	Disposition                        CandidateDisposition
	ConditionReason                    string
	PoorSince                          time.Time
	CooldownUntil                      time.Time
	LastObservedAt                     time.Time
	LastAttemptID                      int64
	ObservedRollingSpeedBytesPerSecond int64
	PredictedRemainingSeconds          int64
	ConnectedSources                   int
	Availability                       float64
	LastProgressAt                     time.Time
	TrialCount                         int
	ReturnCount                        int
	CreatedAt                          time.Time
	UpdatedAt                          time.Time
}

// CandidateSwitchDecision is the append-only, idempotent record of a ranking
// decision. The unique idempotency key makes scheduler replay harmless.
type CandidateSwitchDecision struct {
	ID             int64
	IntentID       int64
	FromAttemptID  int64
	ToAttemptID    int64
	FromHash       string
	ToHash         string
	DecisionKind   SwitchDecisionKind
	FromScore      float64
	ToScore        float64
	Margin         float64
	Reason         string
	Evidence       []byte
	PolicyVersion  int
	IdempotencyKey string
	// ActivationState tracks the remote effect of a reversible switch (pending,
	// activated, rollback, unconfirmed). Reconciliation resumes an interrupted
	// switch from this persisted decision, never from a duplicate add.
	ActivationState    string
	ActivationEvidence []byte
	CreatedAt          time.Time
}

// RetryFailureClass identifies why the controller must search again or stop.
// It is durable policy input, not a downloader observation.
type RetryFailureClass string

const (
	RetryNoResults          RetryFailureClass = "no_results"
	RetryAllRejected        RetryFailureClass = "all_rejected"
	RetryAllBlacklisted     RetryFailureClass = "all_blacklisted"
	RetryIndexerUnavailable RetryFailureClass = "indexer_unavailable"
	RetryFutureRelease      RetryFailureClass = "future_release"
	RetryConfiguration      RetryFailureClass = "configuration"
	RetryProvenance         RetryFailureClass = "provenance"
)

// RetryState is the durable, intent-scoped controller projection.
type RetryState struct {
	IntentID      int64             `json:"intentId"`
	PolicyVersion int               `json:"policyVersion"`
	FailureClass  RetryFailureClass `json:"failureClass"`
	RetryCount    int               `json:"retryCount"`
	SearchCount   int               `json:"searchCount"`
	NextAction    string            `json:"nextAction"`
	NextActionAt  time.Time         `json:"nextActionAt"`
	EligibilityAt time.Time         `json:"eligibilityAt"`
	Guidance      string            `json:"guidance"`
	LastError     string            `json:"lastError"`
	CreatedAt     time.Time         `json:"createdAt"`
	UpdatedAt     time.Time         `json:"updatedAt"`
}

// ObservationStatus describes whether a downloader still reports an attempt.
type ObservationStatus string

const (
	ObservationPresent ObservationStatus = "present"
	ObservationMissing ObservationStatus = "missing"
)

// AttemptObservation retains the latest normalized downloader evidence for an
// attempt. Torrent excludes credentials and raw HTTP response bodies.
type AttemptObservation struct {
	AttemptID  int64
	Status     ObservationStatus
	Torrent    downloader.Torrent
	ObservedAt time.Time
}

// AttemptObserved is the post-observation event payload: display-safe live
// telemetry for one attempt. It excludes downloader internals (hash, paths,
// raw state, trackers) and is published after every durable observation.
type AttemptObserved struct {
	AttemptID     int64   `json:"attemptId"`
	IntentID      int64   `json:"intentId"`
	State         string  `json:"state"`
	Progress      float64 `json:"progress"`
	DownloadState string  `json:"downloadState,omitempty"`
	Speed         int64   `json:"speed,omitempty"`
	UploadSpeed   int64   `json:"uploadSpeed,omitempty"`
	ETA           int64   `json:"eta,omitempty"`
	SizeBytes     int64   `json:"sizeBytes,omitempty"`
	AmountLeft    int64   `json:"amountLeft,omitempty"`
	Seeds         int     `json:"seeds,omitempty"`
	Peers         int     `json:"peers,omitempty"`
	SwarmSeeds    int     `json:"swarmSeeds,omitempty"`
	SwarmPeers    int     `json:"swarmPeers,omitempty"`
	Ratio         float64 `json:"ratio,omitempty"`
	ObservedAt    string  `json:"observedAt,omitempty"`
}

// AttemptHealth is the latest deterministic health decision for one attempt.
// It records downloader evidence only; it never changes attempt lifecycle state.
type AttemptHealth struct {
	AttemptID        int64
	State            string
	Reason           string
	PolicyVersion    int
	ObservedAt       time.Time
	DecidedAt        time.Time
	NextEvaluationAt time.Time
	GraceOriginAt    time.Time
	Evidence         []byte
}

// DownloaderHealth is the durable health projection for one downloader.
// NextActionAt is joined from durable global work for API use and is not stored
// in fulfillment_downloader_health.
type DownloaderHealth struct {
	Name               string
	State              string
	Reason             string
	LastAttemptAt      time.Time
	LastSuccessAt      time.Time
	NextActionAt       time.Time
	UpdatedAt          time.Time
	AffectedAttemptIDs []int64
	OrphanHashes       []string
}

// VerifiedMediaFile records content verified on disk for an intent: one row
// per physical file, whose Episodes are the full canonical episode set claimed.
// ContentDigest is adopted by import plans and re-persisted on the imported record.
type VerifiedMediaFile struct {
	ID            int64
	IntentID      int64
	AttemptID     int64
	Path          string
	SizeBytes     int64
	Kind          string              // "movie" | "episode" | ...
	ShowTMDbID    int                 // owning show for TV records (0 for movies)
	Episodes      []parser.EpisodeRef // claimed episodes for TV records (empty for movies)
	Confidence    float64
	Warnings      []string
	ContentDigest string
	VerifiedAt    time.Time
}

// VerificationResult is append-only evidence from one verifier execution.
// Pending stability is recorded as a rejection until a second matching sample.
type VerificationResult struct {
	ID        int64
	IntentID  int64
	AttemptID int64
	Status    string
	Reason    string
	Path      string
	SizeBytes int64
	Evidence  []byte
	CreatedAt time.Time
}

// ImportPlan is the durable filesystem saga record for one verified attempt.
// State advances planned, staged, visible, committed; failed retains evidence.
type ImportPlan struct {
	ID              int64
	IntentID        int64
	AttemptID       int64
	SourcePath      string
	DestinationPath string
	StagingPath     string
	RequestedMode   string
	EffectiveMode   string
	SizeBytes       int64
	ContentDigest   string
	State           string
	FailureReason   string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// ImportedMediaFile is committed provenance for library content. It is never
// written before both filesystem visibility and lifecycle transitions succeed.
type ImportedMediaFile struct {
	ID                 int64               `json:"id"`
	IntentID           int64               `json:"intentId"`
	AttemptID          int64               `json:"attemptId"`
	ImportPlanID       int64               `json:"importPlanId"`
	SourcePath         string              `json:"sourcePath"`
	Path               string              `json:"path"`
	SizeBytes          int64               `json:"sizeBytes"`
	Mode               string              `json:"mode"`
	ShowTMDbID         int                 `json:"showTmdId,omitempty"`
	Episodes           []parser.EpisodeRef `json:"episodes,omitempty"`
	ContentDigest      string              `json:"contentDigest,omitempty"`
	ImportedAt         time.Time           `json:"importedAt"`
	RemovedAt          time.Time           `json:"removedAt,omitempty"`
	RemovalOperationID int64               `json:"removalOperationId,omitempty"`
}

type EntityType string

const (
	EntityIntent    EntityType = "intent"
	EntityAttempt   EntityType = "attempt"
	EntitySearchRun EntityType = "search_run"
	EntityCandidate EntityType = "candidate"
)

// Transition is an append-only record of a state change.
type Transition struct {
	ID             int64      `json:"id"`
	EntityType     EntityType `json:"entityType"`
	EntityID       int64      `json:"entityId"`
	FromState      string     `json:"fromState"`
	ToState        string     `json:"toState"`
	Reason         string     `json:"reason"`
	Actor          Actor      `json:"actor"`
	IdempotencyKey string     `json:"idempotencyKey"`
	Metadata       []byte     `json:"metadata"` // JSON
	CreatedAt      time.Time  `json:"createdAt"`
}

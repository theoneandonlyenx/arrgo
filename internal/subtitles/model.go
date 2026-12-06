package subtitles

import "time"

type TrackKind string

const (
	TrackFull   TrackKind = "full"
	TrackForced TrackKind = "forced"
	TrackSDH    TrackKind = "sdh"
)

type EmbeddedPolicy string

const (
	EmbeddedAllowed  EmbeddedPolicy = "allowed"
	EmbeddedRequired EmbeddedPolicy = "required"
	ExternalRequired EmbeddedPolicy = "external_required"
)

type WantedState string

const (
	StateWanted    WantedState = "wanted"
	StateSatisfied WantedState = "satisfied"
	StateIgnored   WantedState = "ignored"
)

type Language struct {
	Code string `json:"code"`
}

type SubtitleProfile struct {
	ID                 int            `json:"id"`
	Name               string         `json:"name"`
	Enabled            bool           `json:"enabled"`
	Languages          []Language     `json:"languages"`
	Kinds              []TrackKind    `json:"kinds"`
	HearingImpaired    bool           `json:"hearingImpaired"`
	OriginalAudioAware bool           `json:"originalAudioAware"`
	AllowFallback      bool           `json:"allowFallback"`
	CutoffLanguage     string         `json:"cutoffLanguage,omitempty"`
	EmbeddedPolicy     EmbeddedPolicy `json:"embeddedPolicy"`
	Monitored          bool           `json:"monitored"`
	IsDefault          bool           `json:"isDefault"`
	Revision           int            `json:"revision"`
	CreatedAt          time.Time      `json:"createdAt"`
	UpdatedAt          time.Time      `json:"updatedAt"`
}

type ProfileAssignment struct {
	ID              int64  `json:"id"`
	OwnerKind       string `json:"ownerKind"`
	OwnerID         int64  `json:"ownerId"`
	ProfileID       int    `json:"profileId"`
	Monitored       bool   `json:"monitored"`
	ProfileRevision int    `json:"profileRevision"`
}

type EmbeddedTrack struct {
	Language        string    `json:"language"`
	Kind            TrackKind `json:"kind"`
	HearingImpaired bool      `json:"hearingImpaired"`
	Codec           string    `json:"codec,omitempty"`
	Title           string    `json:"title,omitempty"`
	StreamIndex     int       `json:"streamIndex,omitempty"`
}

type EpisodeRef struct {
	Season  int `json:"season"`
	Episode int `json:"episode"`
}

type Media struct {
	VerifiedMediaID int64  `json:"verifiedMediaFileId"`
	Path            string `json:"path"`
	// ReleaseName is the name the media was downloaded under. The library
	// copy is renamed to "Title (Year)", so this is the only place its
	// source, group, codec and edition survive for subtitle matching.
	ReleaseName string `json:"releaseName,omitempty"`
	// TMDbID identifies the movie, or the show an episode belongs to.
	TMDbID         int             `json:"tmdbId,omitempty"`
	Digest         string          `json:"digest"`
	Title          string          `json:"title"`
	Year           int             `json:"year"`
	Season         int             `json:"season"`
	Episode        int             `json:"episode"`
	OriginalAudio  string          `json:"originalAudio"`
	AudioKnown     bool            `json:"audioKnown"`
	RuntimeSeconds int             `json:"runtimeSeconds"`
	MovieHash      string          `json:"movieHash,omitempty"`
	EmbeddedTracks []EmbeddedTrack `json:"embeddedTracks"`
	ImportedTracks []EmbeddedTrack `json:"importedTracks"`
	Episodes       []EpisodeRef    `json:"episodes"`
}

type ProviderConfig struct {
	ID             int64      `json:"id"`
	Name           string     `json:"name"`
	Kind           string     `json:"kind"`
	BaseURL        string     `json:"baseUrl"`
	Enabled        bool       `json:"enabled"`
	CredentialRef  string     `json:"-"`
	APIKey         string     `json:"apiKey,omitempty"`
	Username       string     `json:"username,omitempty"`
	Password       string     `json:"password,omitempty"`
	HasCredentials bool       `json:"hasCredentials"`
	Health         string     `json:"health"`
	HealthMessage  string     `json:"healthMessage"`
	QuotaRemaining *int       `json:"quotaRemaining,omitempty"`
	RetryAfter     *time.Time `json:"retryAfter,omitempty"`
}

// ProviderCredentials holds the secrets used to talk to a provider. They are
// stored with the provider row and never serialized to an API response.
type ProviderCredentials struct {
	APIKey   string
	Username string
	Password string
}

type OperationState string

const (
	OperationPending   OperationState = "pending"
	OperationRunning   OperationState = "running"
	OperationSucceeded OperationState = "succeeded"
	OperationFailed    OperationState = "failed"
	OperationCancelled OperationState = "cancelled"
)

type Operation struct {
	ID                  int64          `json:"id"`
	VerifiedMediaFileID int64          `json:"verifiedMediaFileId"`
	SubtitleFileID      int64          `json:"subtitleFileId,omitempty"`
	ProviderID          int64          `json:"providerId,omitempty"`
	CandidateID         int64          `json:"candidateId,omitempty"`
	Action              string         `json:"action"`
	State               OperationState `json:"state"`
	IdempotencyKey      string         `json:"-"`
	AttemptCount        int            `json:"attemptCount"`
	NextActionAt        *time.Time     `json:"nextActionAt,omitempty"`
	ErrorClass          string         `json:"errorClass,omitempty"`
	ErrorMessage        string         `json:"errorMessage,omitempty"`
	Actor               string         `json:"actor"`
	LeaseOwner          string         `json:"-"`
	LeaseUntil          *time.Time     `json:"leaseUntil,omitempty"`
	LeaseToken          string         `json:"-"`
	MaxAttempts         int            `json:"maxAttempts"`
	ProviderHistory     []int64        `json:"providerHistory,omitempty"`
	OverrideEvidence    string         `json:"overrideEvidence,omitempty"`
}

type OverrideEvidence struct {
	Actor     string    `json:"actor"`
	Candidate Candidate `json:"candidate"`
	Reasons   []string  `json:"reasons"`
	Scope     string    `json:"scope"`
}

type MediaStatus struct {
	Media      Media              `json:"media"`
	Wanted     []Wanted           `json:"wanted"`
	Files      []ImportedSubtitle `json:"files"`
	Operations []Operation        `json:"operations"`
}

type ImportedSubtitle struct {
	ID          int64      `json:"id"`
	Language    string     `json:"language"`
	Kind        TrackKind  `json:"kind"`
	Path        string     `json:"path"`
	ProviderID  int64      `json:"providerId"`
	Provenance  string     `json:"provenance"`
	Digest      string     `json:"digest"`
	Format      string     `json:"format"`
	State       string     `json:"state"`
	CandidateID int64      `json:"candidateId"`
	Evidence    string     `json:"evidence,omitempty"`
	CreatedAt   time.Time  `json:"createdAt,omitempty"`
	RemovedAt   *time.Time `json:"removedAt,omitempty"`
	RemovedBy   string     `json:"removedBy,omitempty"`
}

type Variant struct {
	Language        string    `json:"language"`
	Kind            TrackKind `json:"kind"`
	HearingImpaired bool      `json:"hearingImpaired"`
}

type Wanted struct {
	Variant     Variant     `json:"variant"`
	State       WantedState `json:"state"`
	Source      string      `json:"source"`
	ReasonCode  string      `json:"reasonCode"`
	Explanation string      `json:"explanation"`
}

type Evaluation struct {
	MediaID         int64    `json:"mediaId"`
	ProfileID       int      `json:"profileId"`
	ProfileRevision int      `json:"profileRevision"`
	Wanted          []Wanted `json:"wanted"`
}

type SubtitleEvent struct {
	ID             int64  `json:"id"`
	EventType      string `json:"eventType"`
	MediaID        int64  `json:"verifiedMediaFileId"`
	SubtitleFileID int64  `json:"subtitleFileId,omitempty"`
	OperationID    int64  `json:"operationId,omitempty"`
	Payload        string `json:"payload"`
}

// Package importlists adds titles from external lists (Trakt, IMDb, TMDb,
// Plex) through the normal movie and show add paths, on a schedule that
// survives restarts, while respecting a shared exclusion list.
package importlists

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

type MediaType string

const (
	MediaMovie MediaType = "movie"
	MediaShow  MediaType = "show"
)

type Kind string

const (
	KindTraktWatchlist Kind = "trakt_watchlist"
	KindTraktList      Kind = "trakt_list"
	KindTraktPopular   Kind = "trakt_popular"
	KindTraktTrending  Kind = "trakt_trending"
	KindIMDbList       Kind = "imdb_list"
	KindTMDbList       Kind = "tmdb_list"
	KindTMDbCollection Kind = "tmdb_collection"
	KindTMDbKeyword    Kind = "tmdb_keyword"
	KindTMDbCompany    Kind = "tmdb_company"
	KindPlexWatchlist  Kind = "plex_watchlist"
)

// kindSpec says what a list kind needs. An empty source pattern means the kind
// takes no source.
type kindSpec struct {
	source    *regexp.Regexp
	movieOnly bool
}

var kinds = map[Kind]kindSpec{
	KindTraktWatchlist: {},
	KindTraktList:      {source: regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}/[A-Za-z0-9_.-]{1,128}$`)},
	KindTraktPopular:   {},
	KindTraktTrending:  {},
	// ls… is a public list; ur… is a user's public watchlist.
	KindIMDbList:       {source: regexp.MustCompile(`^(ls|ur)[0-9]{1,12}$`)},
	KindTMDbList:       {source: regexp.MustCompile(`^[0-9]{1,10}$`)},
	KindTMDbCollection: {source: regexp.MustCompile(`^[0-9]{1,10}$`), movieOnly: true},
	KindTMDbKeyword:    {source: regexp.MustCompile(`^[0-9]{1,10}$`)},
	KindTMDbCompany:    {source: regexp.MustCompile(`^[0-9]{1,10}$`)},
	KindPlexWatchlist:  {},
}

// Kinds lists every supported list kind.
func Kinds() []Kind {
	return []Kind{KindTraktWatchlist, KindTraktList, KindTraktPopular, KindTraktTrending, KindIMDbList,
		KindTMDbList, KindTMDbCollection, KindTMDbKeyword, KindTMDbCompany, KindPlexWatchlist}
}

// Monitor options. Shows also take shows.MonitoringMode values all, future and missing.
const (
	MonitorAll     = "all"
	MonitorFuture  = "future"
	MonitorMissing = "missing"
	MonitorNone    = "none"
)

const (
	StatusPending = "pending"
	StatusOK      = "ok"
	StatusError   = "error"
)

const (
	DefaultSyncInterval = 360
	MinSyncInterval     = 15
	MaxSyncInterval     = 7 * 24 * 60
)

var (
	ErrNotFound = errors.New("not found")
	ErrInvalid  = errors.New("invalid import list")
)

// List is one configured import list and its last sync outcome.
type List struct {
	ID                  int64     `json:"id"`
	Name                string    `json:"name"`
	Kind                Kind      `json:"kind"`
	Source              string    `json:"source"`
	MediaType           MediaType `json:"mediaType"`
	Enabled             bool      `json:"enabled"`
	QualityProfileID    int       `json:"qualityProfileId"`
	RootFolderPath      string    `json:"rootFolderPath"`
	Monitor             string    `json:"monitor"`
	SearchOnAdd         bool      `json:"searchOnAdd"`
	SyncIntervalMinutes int       `json:"syncIntervalMinutes"`
	NextSyncAt          time.Time `json:"nextSyncAt"`
	LastSyncAt          time.Time `json:"lastSyncAt"`
	LastStatus          string    `json:"lastStatus"`
	LastError           string    `json:"lastError"`
	LastFound           int       `json:"lastFound"`
	LastAdded           int       `json:"lastAdded"`
	LastExisting        int       `json:"lastExisting"`
	LastExcluded        int       `json:"lastExcluded"`
	LastUnresolved      int       `json:"lastUnresolved"`
	CreatedAt           time.Time `json:"createdAt"`
	UpdatedAt           time.Time `json:"updatedAt"`
}

// ListInput is the operator-editable part of a list.
type ListInput struct {
	Name                string    `json:"name"`
	Kind                Kind      `json:"kind"`
	Source              string    `json:"source"`
	MediaType           MediaType `json:"mediaType"`
	Enabled             bool      `json:"enabled"`
	QualityProfileID    int       `json:"qualityProfileId"`
	RootFolderPath      string    `json:"rootFolderPath"`
	Monitor             string    `json:"monitor"`
	SearchOnAdd         bool      `json:"searchOnAdd"`
	SyncIntervalMinutes int       `json:"syncIntervalMinutes"`
}

// Normalize trims the input, fills defaults and validates it.
func (in *ListInput) Normalize() error {
	in.Name = strings.TrimSpace(in.Name)
	in.Source = strings.TrimSpace(in.Source)
	in.RootFolderPath = strings.TrimSpace(in.RootFolderPath)
	in.Monitor = strings.TrimSpace(in.Monitor)
	if in.Monitor == "" {
		in.Monitor = MonitorAll
	}
	if in.SyncIntervalMinutes == 0 {
		in.SyncIntervalMinutes = DefaultSyncInterval
	}
	spec, ok := kinds[in.Kind]
	switch {
	case in.Name == "" || len(in.Name) > 100:
		return fmt.Errorf("%w: name must be 1 to 100 characters", ErrInvalid)
	case !ok:
		return fmt.Errorf("%w: unknown kind %q", ErrInvalid, in.Kind)
	case in.MediaType != MediaMovie && in.MediaType != MediaShow:
		return fmt.Errorf("%w: media type must be movie or show", ErrInvalid)
	case spec.movieOnly && in.MediaType != MediaMovie:
		return fmt.Errorf("%w: %s lists only hold movies", ErrInvalid, in.Kind)
	case spec.source == nil && in.Source != "":
		return fmt.Errorf("%w: %s lists take no source", ErrInvalid, in.Kind)
	case spec.source != nil && !spec.source.MatchString(in.Source):
		return fmt.Errorf("%w: source %q is not valid for %s", ErrInvalid, in.Source, in.Kind)
	case in.QualityProfileID < 0:
		return fmt.Errorf("%w: quality profile must not be negative", ErrInvalid)
	case len(in.RootFolderPath) > 4096 || (in.RootFolderPath != "" && !strings.HasPrefix(in.RootFolderPath, "/")):
		return fmt.Errorf("%w: root folder must be an absolute path", ErrInvalid)
	case in.SyncIntervalMinutes < MinSyncInterval || in.SyncIntervalMinutes > MaxSyncInterval:
		return fmt.Errorf("%w: sync interval must be %d to %d minutes", ErrInvalid, MinSyncInterval, MaxSyncInterval)
	}
	valid := in.Monitor == MonitorAll || in.Monitor == MonitorNone ||
		(in.MediaType == MediaShow && (in.Monitor == MonitorFuture || in.Monitor == MonitorMissing))
	if !valid {
		return fmt.Errorf("%w: monitor %q is not valid for %s lists", ErrInvalid, in.Monitor, in.MediaType)
	}
	return nil
}

// Item is one title a provider found. Providers fill whichever IDs the source
// gives; the sync resolves a TMDb ID from IMDb or TVDB IDs when it is missing.
type Item struct {
	TmdbID int
	TvdbID int
	ImdbID string
	Title  string
	Year   int
}

// Provider fetches the current titles of a list. It must not filter by
// exclusions or library state; the sync does that.
type Provider interface {
	Fetch(ctx context.Context, list List) ([]Item, error)
}

// Resolver maps external IDs to TMDb IDs. A zero ID with a nil error means the
// title is unknown to TMDb.
type Resolver interface {
	TmdbFromIMDb(ctx context.Context, imdbID string, mediaType MediaType) (int, error)
	TmdbFromTVDB(ctx context.Context, tvdbID int) (int, error)
}

// Library is the normal add path. Has reports whether the title is already in
// the library, so a sync never touches existing titles.
type Library interface {
	Has(mediaType MediaType, tmdbID int) (bool, error)
	Add(ctx context.Context, list List, item Item) error
}

// Exclusion keeps a title from ever being added by an import list.
type Exclusion struct {
	ID        int64     `json:"id"`
	MediaType MediaType `json:"mediaType"`
	TmdbID    int       `json:"tmdbId"`
	TvdbID    int       `json:"tvdbId"`
	Title     string    `json:"title"`
	Year      int       `json:"year"`
	CreatedAt time.Time `json:"createdAt"`
}

// ExclusionStore is the exclusion list shared with the Radarr/Sonarr-compatible
// /api/v3/exclusions endpoints.
type ExclusionStore interface {
	// ListExclusions returns every exclusion of mediaType, or all when it is empty.
	ListExclusions(ctx context.Context, mediaType MediaType) ([]Exclusion, error)
	GetExclusion(ctx context.Context, id int64) (*Exclusion, error)
	// AddExclusion needs a TMDb or TVDB ID and is idempotent per (media type, TMDb ID, TVDB ID): it returns the stored row.
	AddExclusion(ctx context.Context, e Exclusion) (*Exclusion, error)
	DeleteExclusion(ctx context.Context, id int64) error
}

// Credentials holds one provider's account secrets and an in-progress OAuth
// device authorization. Plex keeps its token in AccessToken.
type Credentials struct {
	Provider        string
	ClientID        string
	ClientSecret    string
	AccessToken     string
	RefreshToken    string
	ExpiresAt       time.Time
	DeviceCode      string
	UserCode        string
	VerificationURL string
	DeviceExpiresAt time.Time
	PollInterval    int
}

const (
	ProviderTrakt = "trakt"
	ProviderPlex  = "plex"
)

// CredentialStore persists provider credentials.
type CredentialStore interface {
	GetCredentials(ctx context.Context, provider string) (*Credentials, error)
	SaveCredentials(ctx context.Context, c *Credentials) error
}

var (
	ErrTraktClientMissing = errors.New("add a Trakt client ID and secret first")
	ErrDeviceExpired      = errors.New("the Trakt code expired; start again")
	ErrDeviceDenied       = errors.New("the Trakt authorization was denied")
	ErrNoDevicePending    = errors.New("no Trakt authorization is in progress")
)

// TraktStatus is what the UI may see of the Trakt account. It never carries
// the client secret or tokens.
type TraktStatus struct {
	ClientID         string    `json:"clientId"`
	SecretConfigured bool      `json:"secretConfigured"`
	Connected        bool      `json:"connected"`
	ExpiresAt        time.Time `json:"expiresAt"`
	Pending          bool      `json:"pending"`
	UserCode         string    `json:"userCode,omitempty"`
	VerificationURL  string    `json:"verificationUrl,omitempty"`
	DeviceExpiresAt  time.Time `json:"deviceExpiresAt"`
	PollInterval     int       `json:"pollInterval"`
}

// TraktAuth runs the Trakt OAuth device flow. The device code is stored, so
// the browser polls PollDevice and a restart does not lose a pending sign-in.
type TraktAuth interface {
	TraktStatus(ctx context.Context) (TraktStatus, error)
	// SaveClient stores the app's client ID and secret; an empty secret keeps the stored one.
	SaveClient(ctx context.Context, clientID, clientSecret string) (TraktStatus, error)
	StartDevice(ctx context.Context) (TraktStatus, error)
	PollDevice(ctx context.Context) (TraktStatus, error)
	// Disconnect drops the tokens and any pending device code, keeping the client ID and secret.
	Disconnect(ctx context.Context) (TraktStatus, error)
}

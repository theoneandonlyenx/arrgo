package subtitles

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type RetryAfterError struct {
	Cause      error
	RetryAfter time.Time
}

func (e *RetryAfterError) Error() string { return e.Cause.Error() }
func (e *RetryAfterError) Unwrap() error { return e.Cause }

var (
	ErrProviderAuth           = errors.New("the subtitle provider would not accept this server's sign-in; check the provider entry in subtitle settings, then try again")
	ErrProviderQuota          = errors.New("the subtitle download allowance on this provider account is used up; it refills on the provider's own schedule, or a paid account raises it")
	ErrProviderAnonymousQuota = fmt.Errorf("%w: downloading without signing in is capped at a few files a day; add an OpenSubtitles username and password in subtitle settings to raise the cap", ErrProviderQuota)
	ErrProviderRate           = errors.New("the subtitle provider asked for fewer requests; downloads pause and pick up again on their own, so no action is needed")
	ErrNoSafeCandidate        = errors.New("no subtitle matched this file closely enough to install on its own; open the subtitle panel to search and choose one, or add more languages to the profile")
	ErrMediaReplaced          = errors.New("the file on disk is not the one this subtitle was matched to, so nothing was written; rescan the library and search for subtitles again")
	ErrProviderDown           = errors.New("no subtitle provider is available right now; add one, or enable and check the existing one, in subtitle settings")
	ErrProviderCredentials    = errors.New("the subtitle provider has no sign-in details saved; add its API key and account in subtitle settings")
	ErrProfileInUse           = errors.New("this subtitle profile is still in use; move the movies and shows on it to another profile before deleting it")
	ErrAssignmentNotFound     = errors.New("this item has no subtitle profile of its own, so there was nothing to change")
	ErrNoProfile              = errors.New("no subtitle profile applies to this item; create one in subtitle settings, or mark an existing profile as the default")
)

var (
	errProviderAPIKeyMissing = fmt.Errorf("%w: no OpenSubtitles API key is saved, so nothing was requested; add the developer API key in subtitle settings", ErrProviderAuth)
	errProviderNoAccount     = fmt.Errorf("%w: no OpenSubtitles username and password are saved, so signing in was not attempted; add them in subtitle settings", ErrProviderAuth)
)

// providerAuthError carries one classified authentication failure. token marks
// the only class a retry can fix.
type providerAuthError struct {
	detail string
	token  bool
}

func (e *providerAuthError) Error() string { return ErrProviderAuth.Error() + ": " + e.detail }
func (e *providerAuthError) Unwrap() error { return ErrProviderAuth }

type ProviderHealth struct {
	Provider       string     `json:"provider"`
	Healthy        bool       `json:"healthy"`
	Message        string     `json:"message"`
	RetryAfter     *time.Time `json:"retryAfter,omitempty"`
	QuotaRemaining *int       `json:"quotaRemaining,omitempty"`
}

// SearchRequest asks a provider for every subtitle of one movie or episode in
// the given languages. TMDbID is the movie's id, or the show's for an episode.
type SearchRequest struct {
	Languages []string
	TMDbID    int
	Title     string
	Year      int
	Season    int
	Episode   int
	MediaHash string
}

type Candidate struct {
	ID               int64     `json:"id"`
	VerifiedMediaID  int64     `json:"verifiedMediaFileId"`
	ProviderRecordID int64     `json:"providerRecordId"`
	ProviderID       string    `json:"provider"`
	Language         string    `json:"language"`
	Kind             TrackKind `json:"kind"`
	HearingImpaired  bool      `json:"hearingImpaired"`
	DownloadCount    int       `json:"downloadCount"`
	Rating           float64   `json:"rating"`
	ReleaseName      string    `json:"release"`
	ReleaseGroup     string    `json:"releaseGroup"`
	MediaHash        string    `json:"mediaHash"`
	// TMDbID is the id of the movie, or the episode's show, the provider filed
	// this subtitle under; 0 when the provider did not say.
	TMDbID           int      `json:"tmdbId,omitempty"`
	Title            string   `json:"title"`
	Year             int      `json:"year"`
	Season           int      `json:"season"`
	Episode          int      `json:"episode"`
	RuntimeSeconds   int      `json:"runtimeSeconds"`
	Score            int      `json:"score"`
	Confidence       string   `json:"confidence"`
	Rejected         bool     `json:"rejected"`
	RejectionReasons []string `json:"rejectionReason"`
	Evidence         string   `json:"evidence"`
}

type Provider interface {
	Name() string
	Health(context.Context) ProviderHealth
	Search(context.Context, SearchRequest) ([]Candidate, error)
	Download(context.Context, Candidate) ([]byte, error)
}

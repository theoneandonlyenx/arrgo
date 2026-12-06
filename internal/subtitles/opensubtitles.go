package subtitles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type OpenSubtitles struct {
	BaseURL  string
	APIKey   string
	Username string
	Password string
	Token    string
	Client   *http.Client
	mu       sync.Mutex
}

const maxProviderResponseBytes = 4 << 20

const providerUserAgent = "ArrGo v1.0"

func (o *OpenSubtitles) Name() string { return "opensubtitles" }

func (o *OpenSubtitles) request(ctx context.Context, method, path string, body func() io.Reader) (*http.Response, error) {
	key := strings.TrimSpace(o.APIKey)
	if key == "" {
		log.Printf("subtitle provider %s: %s %s not sent (%s)", o.Name(), method, path, classMissingKey)
		return nil, errProviderAPIKeyMissing
	}
	var reader io.Reader
	if body != nil {
		reader = body()
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(o.BaseURL, "/")+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Api-Key", key)
	req.Header.Set("User-Agent", providerUserAgent)
	req.Header.Set("X-User-Agent", providerUserAgent)
	req.Header.Set("Accept", "application/json")
	if reader != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if o.Token != "" {
		req.Header.Set("Authorization", "Bearer "+o.Token)
	}
	client := o.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("subtitle provider %s: %s %s failed in transport (%s)", o.Name(), method, path, classTransport)
		return nil, ErrProviderDown
	}
	return resp, nil
}

func (o *OpenSubtitles) do(ctx context.Context, method, path string, body func() io.Reader) (*http.Response, error) {
	resp, err := o.request(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	err = o.classify(resp)
	if err == nil {
		return resp, nil
	}
	resp.Body.Close()
	var authErr *providerAuthError
	if !errors.As(err, &authErr) || !authErr.token || !o.canLogin() {
		return nil, err
	}
	o.mu.Lock()
	loginErr := o.login(ctx)
	o.mu.Unlock()
	if loginErr != nil {
		return nil, loginErr
	}
	resp, err = o.request(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	if err = o.classify(resp); err != nil {
		resp.Body.Close()
		return nil, err
	}
	return resp, nil
}

func (o *OpenSubtitles) canLogin() bool { return o.Username != "" && o.Password != "" }

func (o *OpenSubtitles) login(ctx context.Context) error {
	if !o.canLogin() {
		return errProviderNoAccount
	}
	body := func() io.Reader {
		return strings.NewReader(fmt.Sprintf(`{"username":%q,"password":%q}`, o.Username, o.Password))
	}
	resp, err := o.request(ctx, http.MethodPost, "/api/v1/login", body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := o.classify(resp); err != nil {
		return err
	}
	var payload struct {
		Token string `json:"token"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil || payload.Token == "" {
		return &providerAuthError{detail: "the provider accepted the login but returned no session token"}
	}
	o.Token = payload.Token
	return nil
}

type providerFault struct {
	status    int
	message   string
	requestID string
}

func (f providerFault) detail(subject string) string {
	if f.message == "" {
		return fmt.Sprintf("%s (HTTP %d%s)", subject, f.status, f.requestSuffix())
	}
	return fmt.Sprintf("%s (HTTP %d: %s%s)", subject, f.status, f.message, f.requestSuffix())
}

func (f providerFault) requestSuffix() string {
	if f.requestID == "" {
		return ""
	}
	return ", request_id " + f.requestID
}

func (o *OpenSubtitles) fault(resp *http.Response) providerFault {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	var payload struct {
		Message   string   `json:"message"`
		Error     string   `json:"error"`
		Errors    []string `json:"errors"`
		RequestID string   `json:"request_id"`
	}
	message := ""
	requestID := ""
	if json.Unmarshal(body, &payload) == nil {
		requestID = payload.RequestID
		for _, candidate := range []string{payload.Message, payload.Error, strings.Join(payload.Errors, "; ")} {
			if candidate != "" {
				message = candidate
				break
			}
		}
	}
	if message == "" {
		message = string(body)
	}
	message = strings.TrimSpace(strings.Join(strings.Fields(message), " "))
	if len(message) > 200 {
		message = message[:200]
	}
	return providerFault{status: resp.StatusCode, message: o.redact(message), requestID: o.redact(requestID)}
}

func (o *OpenSubtitles) redact(text string) string {
	for _, secret := range []string{o.APIKey, o.Username, o.Password, o.Token} {
		if len(secret) >= 8 && strings.Contains(text, secret) {
			text = strings.ReplaceAll(text, secret, "[redacted]")
		}
	}
	return text
}

const (
	classOK         = "ok"
	classAPIKey     = "api key invalid or missing"
	classUserAgent  = "user agent rejected"
	classAccount    = "account rejected"
	classToken      = "session token expired"
	classLoginRate  = "login rate limit"
	classRate       = "rate limited"
	classQuota      = "download quota exhausted"
	classDown       = "provider unavailable"
	classUnknown    = "unrecognised response"
	classMissingKey = "no api key configured"
	classTransport  = "transport failure"
)

// classify is the single place a provider response becomes an error.
func (o *OpenSubtitles) classify(resp *http.Response) error {
	method, path := "", ""
	if resp.Request != nil {
		method, path = resp.Request.Method, resp.Request.URL.Path
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		log.Printf("subtitle provider %s: %s %s -> HTTP %d (%s)", o.Name(), method, path, resp.StatusCode, classOK)
		return nil
	}
	f := o.fault(resp)
	err, class := o.classifyFault(f, resp)
	log.Printf("subtitle provider %s: %s %s -> HTTP %d%s (%s)", o.Name(), method, path, f.status, f.requestSuffix(), class)
	return err
}

func (o *OpenSubtitles) classifyFault(f providerFault, resp *http.Response) (error, string) {
	message := strings.ToLower(f.message)
	switch {
	case f.status == http.StatusForbidden && strings.Contains(message, "user agent"):
		return &providerAuthError{detail: f.detail("the provider rejected the ArrGo User-Agent, which is an ArrGo defect rather than a credential problem")}, classUserAgent
	case f.status == http.StatusForbidden && strings.Contains(message, "consume this service"):
		return &providerAuthError{detail: f.detail("the OpenSubtitles API key is missing or not valid; paste a working developer API key into the provider settings")}, classAPIKey
	case f.status == http.StatusUnauthorized && strings.Contains(message, "username/password"):
		return &providerAuthError{detail: f.detail("the OpenSubtitles account username or password was rejected; the API key itself was accepted")}, classAccount
	case f.status == http.StatusTooManyRequests && strings.Contains(message, "login rate limit"):
		return &RetryAfterError{Cause: fmt.Errorf("%w: %s", ErrProviderRate, f.detail("the provider allows one login per second per IP; the login will be retried")), RetryAfter: retryAfter(resp)}, classLoginRate
	case f.status == http.StatusTooManyRequests:
		return &RetryAfterError{Cause: fmt.Errorf("%w: %s", ErrProviderRate, f.detail("the provider rate limit was reached; requests resume after the retry window")), RetryAfter: retryAfter(resp)}, classRate
	case f.status == http.StatusPaymentRequired, f.status == http.StatusNotAcceptable:
		if !o.canLogin() {
			return fmt.Errorf("%w: %s", ErrProviderAnonymousQuota, f.detail("the anonymous download limit is exhausted")), classQuota
		}
		return fmt.Errorf("%w: %s", ErrProviderQuota, f.detail("the account download quota is exhausted; it resets on the account's daily reset")), classQuota
	case f.status == http.StatusUnauthorized, f.status == http.StatusInternalServerError && strings.Contains(message, "invalid"):
		return &providerAuthError{detail: f.detail("the provider session token is missing or expired; ArrGo logs in again when an account is configured"), token: true}, classToken
	case f.status >= 500:
		return fmt.Errorf("%w: %s", ErrProviderDown, f.detail("the provider reported a server error")), classDown
	}
	return fmt.Errorf("%w: %s", ErrProviderDown, f.detail("the provider returned an unrecognised response")), classUnknown
}

// Health probes with a per-call cache buster: the provider serves a constant
// URL from a cache that ignores the Api-Key header.
func (o *OpenSubtitles) Health(ctx context.Context) ProviderHealth {
	path := "/api/v1/infos/formats?cache=" + strconv.FormatInt(time.Now().UnixNano(), 36)
	resp, err := o.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		health := ProviderHealth{Provider: o.Name(), Message: err.Error()}
		var authErr *providerAuthError
		if errors.As(err, &authErr) {
			health.Message = "authentication failed: " + authErr.detail
		}
		var retry *RetryAfterError
		if errors.As(err, &retry) {
			health.RetryAfter = optionalTime(retry.RetryAfter)
		}
		return health
	}
	defer resp.Body.Close()
	health := ProviderHealth{Provider: o.Name(), Healthy: true, Message: "API key accepted; downloads use the OpenSubtitles account"}
	if !o.canLogin() {
		health.Message = "API key accepted; downloads use the anonymous daily limit until an account username and password are added"
	}
	if remaining, err := strconv.Atoi(rateLimitHeader(resp, "Remaining")); err == nil {
		health.QuotaRemaining = &remaining
	}
	return health
}

// maxSearchPages bounds one search. A page holds up to 60 subtitles, so this
// covers every subtitle of one title in the requested languages in practice.
const maxSearchPages = 5

// providerRegions lists the regional variants OpenSubtitles files a language
// under when it has no plain code of its own.
var providerRegions = map[string][]string{
	"pt": {"pt-br", "pt-pt"},
	"zh": {"zh-cn", "zh-tw"},
}

type osSearchPage struct {
	TotalPages int `json:"total_pages"`
	Data       []struct {
		Attributes osSubtitle `json:"attributes"`
	} `json:"data"`
}

type osSubtitle struct {
	Language         string  `json:"language"`
	Release          string  `json:"release"`
	Downloads        int     `json:"download_count"`
	Rating           float64 `json:"ratings"`
	HearingImpaired  bool    `json:"hearing_impaired"`
	ForeignPartsOnly bool    `json:"foreign_parts_only"`
	MovieHashMatch   bool    `json:"moviehash_match"`
	Files            []struct {
		ID int64 `json:"file_id"`
	} `json:"files"`
	FeatureDetails struct {
		FeatureType  string `json:"feature_type"`
		Title        string `json:"title"`
		Year         int    `json:"year"`
		TMDbID       int    `json:"tmdb_id"`
		ParentTitle  string `json:"parent_title"`
		ParentTMDbID int    `json:"parent_tmdb_id"`
		Season       int    `json:"season_number"`
		Episode      int    `json:"episode_number"`
	} `json:"feature_details"`
}

// Search asks by TMDb id first, which pins the exact movie or show, and falls
// back to a title search only when the id is unknown or returns nothing.
func (o *OpenSubtitles) Search(ctx context.Context, req SearchRequest) ([]Candidate, error) {
	languages := providerLanguages(req.Languages)
	if len(languages) == 0 {
		return nil, fmt.Errorf("a subtitle search needs at least one language")
	}
	episode := req.Season > 0 || req.Episode > 0
	base := url.Values{"languages": {strings.Join(languages, ",")}, "type": {"movie"}}
	if episode {
		base.Set("type", "episode")
		base.Set("season_number", strconv.Itoa(req.Season))
		base.Set("episode_number", strconv.Itoa(req.Episode))
	}
	if req.MediaHash != "" {
		base.Set("moviehash", strings.ToLower(req.MediaHash))
	}
	if req.TMDbID > 0 {
		query := cloneValues(base)
		if episode {
			query.Set("parent_tmdb_id", strconv.Itoa(req.TMDbID))
		} else {
			query.Set("tmdb_id", strconv.Itoa(req.TMDbID))
		}
		found, err := o.searchPages(ctx, query, req)
		if err != nil || len(found) > 0 {
			return found, err
		}
	}
	title := strings.ToLower(strings.TrimSpace(req.Title))
	if title == "" {
		return nil, nil
	}
	query := cloneValues(base)
	query.Set("query", title)
	if req.Year > 0 && !episode {
		query.Set("year", strconv.Itoa(req.Year))
	}
	return o.searchPages(ctx, query, req)
}

func (o *OpenSubtitles) searchPages(ctx context.Context, query url.Values, req SearchRequest) ([]Candidate, error) {
	var out []Candidate
	seen := map[string]bool{}
	for page := 1; page <= maxSearchPages; page++ {
		if page > 1 {
			query.Set("page", strconv.Itoa(page))
		}
		// url.Values.Encode sorts keys, which the provider requires to avoid a redirect.
		resp, err := o.do(ctx, http.MethodGet, "/api/v1/subtitles?"+query.Encode(), nil)
		if err != nil {
			return nil, err
		}
		var payload osSearchPage
		err = json.NewDecoder(io.LimitReader(resp.Body, maxProviderResponseBytes)).Decode(&payload)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("decode subtitle search: %w", err)
		}
		for _, item := range payload.Data {
			candidate, ok := candidateFromSearch(item.Attributes, req)
			if ok && !seen[candidate.ProviderID] {
				seen[candidate.ProviderID] = true
				out = append(out, candidate)
			}
		}
		if page >= payload.TotalPages {
			break
		}
	}
	return out, nil
}

func candidateFromSearch(a osSubtitle, req SearchRequest) (Candidate, bool) {
	// A subtitle split over several files (CD1, CD2) only fits media split
	// the same way, and one file of it is never a whole subtitle.
	if len(a.Files) != 1 || a.Files[0].ID <= 0 {
		return Candidate{}, false
	}
	kind := TrackFull
	if a.ForeignPartsOnly {
		kind = TrackForced
	}
	kind, hearingImpaired := canonicalTrack(kind, a.HearingImpaired)
	feature := a.FeatureDetails
	candidate := Candidate{
		ProviderID:      strconv.FormatInt(a.Files[0].ID, 10),
		Language:        requestedLanguage(a.Language, req.Languages),
		Kind:            kind,
		HearingImpaired: hearingImpaired,
		DownloadCount:   a.Downloads,
		Rating:          a.Rating,
		ReleaseName:     strings.TrimSpace(a.Release),
		Title:           feature.Title,
		Year:            feature.Year,
		TMDbID:          feature.TMDbID,
		Season:          feature.Season,
		Episode:         feature.Episode,
	}
	// An episode's own title and id are the episode's; the show is its parent.
	if strings.EqualFold(feature.FeatureType, "episode") || feature.ParentTMDbID > 0 || feature.ParentTitle != "" {
		candidate.Title, candidate.TMDbID = feature.ParentTitle, feature.ParentTMDbID
	}
	if a.MovieHashMatch && req.MediaHash != "" {
		candidate.MediaHash = strings.ToLower(req.MediaHash)
	}
	return candidate, true
}

// providerLanguages turns profile languages into the codes the provider
// files subtitles under, sorted as the provider requires.
func providerLanguages(languages []string) []string {
	set := map[string]bool{}
	for _, language := range languages {
		language = NormalizeLanguage(language)
		if language == "" {
			continue
		}
		if regions, ok := providerRegions[language]; ok {
			for _, region := range regions {
				set[region] = true
			}
			continue
		}
		set[language] = true
	}
	out := make([]string, 0, len(set))
	for language := range set {
		out = append(out, language)
	}
	slices.Sort(out)
	return out
}

// requestedLanguage labels a result with the language the profile asked for:
// a "pt-br" subtitle answers a request for plain "pt".
func requestedLanguage(language string, requested []string) string {
	language = NormalizeLanguage(language)
	for _, want := range requested {
		want = NormalizeLanguage(want)
		if language == want {
			return language
		}
	}
	for _, want := range requested {
		want = NormalizeLanguage(want)
		if strings.HasPrefix(language, want+"-") {
			return want
		}
	}
	return language
}

func cloneValues(values url.Values) url.Values {
	out := url.Values{}
	for key, list := range values {
		out[key] = slices.Clone(list)
	}
	return out
}

func (o *OpenSubtitles) Download(ctx context.Context, c Candidate) ([]byte, error) {
	path := "/api/v1/download"
	fileID, err := strconv.ParseInt(c.ProviderID, 10, 64)
	if err != nil || fileID <= 0 {
		return nil, fmt.Errorf("%w: the stored subtitle has no provider file id", ErrNoSafeCandidate)
	}
	body := func() io.Reader { return strings.NewReader(fmt.Sprintf(`{"file_id":%d}`, fileID)) }
	resp, err := o.do(ctx, http.MethodPost, path, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var download struct {
		Link string `json:"link"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&download); err != nil || download.Link == "" {
		return nil, ErrProviderDown
	}
	link, err := url.Parse(download.Link)
	if err != nil || !link.IsAbs() || link.Scheme != "https" {
		return nil, ErrProviderDown
	}
	client := o.Client
	if client == nil {
		client = http.DefaultClient
	}
	downloadClient := *client
	downloadClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	downloadRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, download.Link, nil)
	if err != nil {
		return nil, ErrProviderDown
	}
	downloadResp, err := downloadClient.Do(downloadRequest)
	if err != nil {
		return nil, ErrProviderDown
	}
	defer downloadResp.Body.Close()
	if downloadResp.StatusCode < 200 || downloadResp.StatusCode >= 300 {
		return nil, ErrProviderDown
	}
	data, err := io.ReadAll(io.LimitReader(downloadResp.Body, maxArchiveExtractedBytes+1))
	if err != nil || len(data) > maxArchiveExtractedBytes {
		return nil, ErrProviderDown
	}
	return ExtractSubtitle(data)
}

func rateLimitHeader(resp *http.Response, name string) string {
	if value := resp.Header.Get("ratelimit-" + name); value != "" {
		return value
	}
	return resp.Header.Get("X-RateLimit-" + name)
}

func retryAfter(resp *http.Response) time.Time {
	value := resp.Header.Get("Retry-After")
	if value == "" {
		value = rateLimitHeader(resp, "Reset")
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 {
		if seconds > 86400 {
			seconds = 86400
		}
		return time.Now().UTC().Add(time.Duration(seconds) * time.Second)
	}
	if when, err := http.ParseTime(value); err == nil {
		limit := time.Now().UTC().Add(24 * time.Hour)
		if when.After(limit) {
			return limit
		}
		return when.UTC()
	}
	return time.Time{}
}

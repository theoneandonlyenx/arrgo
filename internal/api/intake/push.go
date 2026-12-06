package intake

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

const (
	maxTorrentFileBytes = 10 << 20
	torrentFetchTimeout = 30 * time.Second

	rejectUsenet        = "usenet is not supported"
	rejectPrivate       = "private torrent files are not supported yet"
	rejectNoTorrent     = "release has no usable magnet or torrent file"
	rejectFetchFailed   = "could not download the torrent file"
	rejectInvalidFile   = "invalid torrent file"
	rejectFileTooLarge  = "torrent file is too large"
	pushRequestBodySize = 1 << 20
)

// torrentFetcher stops at a redirect to a non-HTTP scheme, so a download URL
// that redirects to a magnet hands that magnet back instead of failing.
var torrentFetcher = &http.Client{
	Timeout: torrentFetchTimeout,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return http.ErrUseLastResponse
		}
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return nil
	},
}

// pushRequest is Radarr's/Sonarr's ReleaseResource as autobrr fills it.
type pushRequest struct {
	Title            string          `json:"title"`
	InfoURL          string          `json:"infoUrl"`
	DownloadURL      string          `json:"downloadUrl"`
	MagnetURL        string          `json:"magnetUrl"`
	Size             int64           `json:"size"`
	Indexer          string          `json:"indexer"`
	Protocol         protocol        `json:"protocol"`
	DownloadProtocol protocol        `json:"downloadProtocol"`
	PublishDate      string          `json:"publishDate"`
	TmdbID           int             `json:"tmdbId"`
	TvdbID           int             `json:"tvdbId"`
	ImdbID           json.RawMessage `json:"imdbId"` // Radarr: number without "tt"; Sonarr: "tt…" string
}

// protocol accepts Servarr's DownloadProtocol as a name or as its enum number.
type protocol string

func (p *protocol) UnmarshalJSON(data []byte) error {
	var number int
	if json.Unmarshal(data, &number) == nil {
		*p = map[int]protocol{1: "usenet", 2: "torrent"}[number]
		return nil
	}
	var name string
	if err := json.Unmarshal(data, &name); err != nil {
		return err
	}
	*p = protocol(strings.ToLower(strings.TrimSpace(name)))
	return nil
}

// releaseResource is the subset of Radarr's ReleaseResource autobrr and other
// push clients read back; autobrr decodes an array and reads approved,
// rejected, temporarilyRejected and rejections of its first element.
type releaseResource struct {
	GUID                string   `json:"guid"`
	Title               string   `json:"title"`
	Size                int64    `json:"size"`
	IndexerID           int      `json:"indexerId"`
	Indexer             string   `json:"indexer"`
	Protocol            string   `json:"protocol"`
	PublishDate         string   `json:"publishDate,omitempty"`
	InfoHash            string   `json:"infoHash,omitempty"`
	Approved            bool     `json:"approved"`
	Rejected            bool     `json:"rejected"`
	TemporarilyRejected bool     `json:"temporarilyRejected"`
	Rejections          []string `json:"rejections"`
	DownloadAllowed     bool     `json:"downloadAllowed"`
}

// validationFailure is one entry of the 400 body Servarr's FluentValidation returns.
type validationFailure struct {
	PropertyName   string `json:"propertyName"`
	ErrorMessage   string `json:"errorMessage"`
	AttemptedValue string `json:"attemptedValue"`
	Severity       string `json:"severity"`
	ErrorCode      string `json:"errorCode"`
}

func registerPushRoutes(r chi.Router, app App, deps Deps) {
	r.Post("/release/push", func(w http.ResponseWriter, req *http.Request) { pushRelease(w, req, app, deps) })
}

func pushRelease(w http.ResponseWriter, r *http.Request, app App, deps Deps) {
	var body pushRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, pushRequestBodySize)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, []validationFailure{{PropertyName: "Release", ErrorMessage: "Request body is not a valid release", Severity: "error"}})
		return
	}
	if failures := validatePush(body); len(failures) > 0 {
		writeJSON(w, http.StatusBadRequest, failures)
		return
	}
	resource := releaseResource{GUID: "PUSH-" + body.Title, Title: body.Title, Size: body.Size, Indexer: body.Indexer,
		Protocol: "torrent", PublishDate: body.PublishDate, Rejections: []string{}}
	respond := func(outcome *fulfillment.PushOutcome) {
		switch {
		case outcome.AttemptStarted:
			resource.Approved = true
		case outcome.Accepted:
			resource.TemporarilyRejected = true
		default:
			resource.Rejected = true
		}
		if !resource.Approved {
			resource.Rejections = append(resource.Rejections, outcome.Rejections...)
		}
		resource.DownloadAllowed = outcome.Matched
		writeJSON(w, http.StatusOK, []releaseResource{resource})
	}
	if body.Protocol == "usenet" || body.DownloadProtocol == "usenet" {
		resource.Protocol = "usenet"
		respond(&fulfillment.PushOutcome{Rejections: []string{rejectUsenet}})
		return
	}
	if deps.Releases == nil {
		writeServiceUnavailable(w)
		return
	}
	magnet, rejection := resolveMagnet(r.Context(), body)
	if rejection != "" {
		respond(&fulfillment.PushOutcome{Rejections: []string{rejection}})
		return
	}
	resource.InfoHash = magnetInfoHash(magnet)
	resource.GUID = "PUSH-" + resource.InfoHash
	release := fulfillment.PushedRelease{Title: body.Title, Magnet: magnet, Size: body.Size, Indexer: body.Indexer, TmdbID: body.TmdbID, TvdbID: body.TvdbID,
		ImdbID: imdbID(body.ImdbID), MediaType: fulfillment.MediaTypeMovie}
	if app == Sonarr {
		release.MediaType = fulfillment.MediaTypeEpisode
	}
	if published, err := time.Parse(time.RFC3339, body.PublishDate); err == nil {
		release.PublishedAt = published
	}
	outcome, err := deps.Releases.PushRelease(r.Context(), release)
	if errors.Is(err, fulfillment.ErrPushUnavailable) {
		writeServiceUnavailable(w)
		return
	}
	if err != nil {
		slog.Error("release push failed", "app", string(app), "indexer", body.Indexer, "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"message": "release push failed"})
		return
	}
	respond(outcome)
}

func validatePush(body pushRequest) []validationFailure {
	var failures []validationFailure
	empty := func(property string) validationFailure {
		return validationFailure{PropertyName: property, ErrorMessage: fmt.Sprintf("'%s' must not be empty.", property), Severity: "error", ErrorCode: "NotEmptyValidator"}
	}
	if strings.TrimSpace(body.Title) == "" {
		failures = append(failures, empty("Title"))
	}
	if strings.TrimSpace(body.DownloadURL) == "" && strings.TrimSpace(body.MagnetURL) == "" {
		failures = append(failures, empty("DownloadUrl"), empty("MagnetUrl"))
	}
	return failures
}

// resolveMagnet returns a BTIH magnet for the release, or why there is none.
// The download URL carries the user's tracker passkey, so neither it nor an
// error that embeds it is ever logged or returned.
func resolveMagnet(ctx context.Context, body pushRequest) (string, string) {
	for _, candidate := range []string{body.MagnetURL, body.DownloadURL} {
		if magnetInfoHash(candidate) != "" {
			return candidate, ""
		}
	}
	link, err := url.Parse(strings.TrimSpace(body.DownloadURL))
	if err != nil || link.Host == "" || link.Scheme != "http" && link.Scheme != "https" {
		return "", rejectNoTorrent
	}
	ctx, cancel := context.WithTimeout(ctx, torrentFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link.String(), nil)
	if err != nil {
		return "", rejectNoTorrent
	}
	resp, err := torrentFetcher.Do(req)
	if err != nil {
		return "", rejectFetchFailed
	}
	defer resp.Body.Close()
	if location := resp.Header.Get("Location"); resp.StatusCode >= 300 && resp.StatusCode < 400 {
		if magnetInfoHash(location) != "" {
			return location, ""
		}
		return "", rejectFetchFailed
	}
	if resp.StatusCode != http.StatusOK {
		return "", rejectFetchFailed
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxTorrentFileBytes+1))
	if err != nil {
		return "", rejectFetchFailed
	}
	if len(data) > maxTorrentFileBytes {
		return "", rejectFileTooLarge
	}
	if magnet := strings.TrimSpace(string(data)); bytes.HasPrefix(data, []byte("magnet:")) && magnetInfoHash(magnet) != "" {
		return magnet, ""
	}
	file, err := indexer.ParseTorrentFile(data)
	if err != nil {
		return "", rejectInvalidFile
	}
	if file.Private {
		// qBittorrent cannot fetch a private torrent's metadata from a bare
		// magnet: DHT and PEX are off for it.
		return "", rejectPrivate
	}
	return file.Magnet(body.Title), ""
}

func magnetInfoHash(magnet string) string {
	if !indexer.ValidMagnet(magnet) {
		return ""
	}
	candidates := indexer.NormalizeCandidates([]indexer.Torrent{{Magnet: magnet}})
	return candidates[0].InfoHash
}

func imdbID(raw json.RawMessage) string {
	var number int
	if json.Unmarshal(raw, &number) == nil {
		if number <= 0 {
			return ""
		}
		return fmt.Sprintf("tt%07d", number)
	}
	var id string
	if json.Unmarshal(raw, &id) != nil || strings.TrimSpace(id) == "" {
		return ""
	}
	id = strings.TrimSpace(id)
	if _, err := strconv.Atoi(id); err == nil {
		return "tt" + id
	}
	return id
}

func writeServiceUnavailable(w http.ResponseWriter) {
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{"message": "release push is unavailable"})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

package arrcommon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

// QualityResource is the {quality, revision} pair of a release or file.
type QualityResource struct {
	Quality  QualityDefinition `json:"quality"`
	Revision QualityRevision   `json:"revision"`
}

type QualityDefinition struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Source     string `json:"source"`
	Resolution int    `json:"resolution"`
}

type QualityRevision struct {
	Version  int  `json:"version"`
	Real     int  `json:"real"`
	IsRepack bool `json:"isRepack"`
}

// Quality ids differ between Radarr and Sonarr only for Bluray-480p and the remuxes.
var qualityIDs = map[string][2]int{
	"hdtv480": {1, 1}, "dvd0": {2, 2}, "webdl480": {8, 8}, "webrip480": {12, 12}, "bluray480": {20, 13},
	"hdtv720": {4, 4}, "webdl720": {5, 5}, "webrip720": {14, 14}, "bluray720": {6, 6},
	"hdtv1080": {9, 9}, "webdl1080": {3, 3}, "webrip1080": {15, 15}, "bluray1080": {7, 7}, "remux1080": {30, 20},
	"hdtv2160": {16, 16}, "webdl2160": {18, 18}, "webrip2160": {17, 17}, "bluray2160": {19, 19}, "remux2160": {31, 21},
}

// QualityFromParsed maps a parsed release name onto the app's quality ids; anything it cannot
// place is Unknown (0).
func QualityFromParsed(p parser.ParsedRelease, radarr bool) QualityResource {
	res := 0
	switch strings.ToLower(p.Resolution) {
	case "2160p", "4k":
		res = 2160
	case "1080p":
		res = 1080
	case "720p":
		res = 720
	case "480p":
		res = 480
	}
	src := strings.ToLower(p.Source)
	kind, label, source := "", "", "unknown"
	switch {
	case strings.Contains(src, "remux"):
		kind, source = "remux", "bluray"
	case strings.Contains(src, "blu"):
		kind, label, source = "bluray", "Bluray", "bluray"
	case strings.Contains(src, "web-dl"), strings.Contains(src, "webdl"), src == "web":
		kind, label, source = "webdl", "WEBDL", "webdl"
	case strings.Contains(src, "webrip"):
		kind, label, source = "webrip", "WEBRip", "webrip"
	case strings.Contains(src, "hdtv"):
		kind, label, source = "hdtv", "HDTV", "television"
		if res <= 480 {
			res = 480
		}
	case strings.Contains(src, "dvd"):
		kind, res, source = "dvd", 0, "dvd"
	}
	idx := 1
	if radarr {
		idx = 0
	}
	id, ok := qualityIDs[kind+strconv.Itoa(res)]
	q := QualityDefinition{Source: source, Resolution: res}
	if ok {
		q.ID = id[idx]
		switch {
		case kind == "dvd":
			q.Name = "DVD"
		case kind == "hdtv" && res == 480:
			q.Name = "SDTV"
		case kind == "remux" && radarr:
			q.Name = fmt.Sprintf("Remux-%dp", res)
		case kind == "remux":
			q.Name = fmt.Sprintf("Bluray-%dp Remux", res)
		default:
			q.Name = fmt.Sprintf("%s-%dp", label, res)
		}
	} else {
		q.Name, q.Source, q.Resolution = "Unknown", "unknown", 0
	}
	rev := QualityRevision{Version: max(1, p.Revision), IsRepack: p.IsRepack}
	if p.Revision >= 3 {
		rev.Real = 1
	}
	return QualityResource{Quality: q, Revision: rev}
}

// QualityFromFileName grades an imported file by parsing its base name.
func QualityFromFileName(path string, radarr bool) QualityResource {
	return QualityFromParsed(*parser.Parse(filepath.Base(path)), radarr)
}

// ReleaseResource is Radarr's and Sonarr's manual-search result. MovieID is Radarr-only;
// SeriesID, EpisodeIDs and SeasonNumber are Sonarr-only.
type ReleaseResource struct {
	GUID                string          `json:"guid"`
	Quality             QualityResource `json:"quality"`
	QualityWeight       int             `json:"qualityWeight"`
	Age                 int             `json:"age"`
	AgeHours            float64         `json:"ageHours"`
	AgeMinutes          float64         `json:"ageMinutes"`
	Size                int64           `json:"size"`
	IndexerID           int             `json:"indexerId"`
	Indexer             string          `json:"indexer"`
	ReleaseGroup        string          `json:"releaseGroup,omitempty"`
	Title               string          `json:"title"`
	Approved            bool            `json:"approved"`
	TemporarilyRejected bool            `json:"temporarilyRejected"`
	Rejected            bool            `json:"rejected"`
	Rejections          []string        `json:"rejections"`
	PublishDate         time.Time       `json:"publishDate"`
	Protocol            string          `json:"protocol"`
	InfoHash            string          `json:"infoHash"`
	Seeders             int             `json:"seeders"`
	Leechers            int             `json:"leechers"`
	DownloadAllowed     bool            `json:"downloadAllowed"`
	CustomFormatScore   int             `json:"customFormatScore"`
	CustomFormats       []any           `json:"customFormats"`
	Languages           []any           `json:"languages"`
	MovieID             int             `json:"movieId,omitempty"`
	SeriesID            int             `json:"seriesId,omitempty"`
	SeasonNumber        *int            `json:"seasonNumber,omitempty"`
	EpisodeIDs          []int           `json:"episodeIds,omitempty"`
	FullSeason          *bool           `json:"fullSeason,omitempty"`
}

func ReleaseGUID(intentID, entryID int64) string {
	return fmt.Sprintf("arrgo:%d:%d", intentID, entryID)
}

func ParseReleaseGUID(guid string) (intentID, entryID int64, ok bool) {
	parts := strings.Split(guid, ":")
	if len(parts) != 3 || parts[0] != "arrgo" {
		return 0, 0, false
	}
	var err1, err2 error
	intentID, err1 = strconv.ParseInt(parts[1], 10, 64)
	entryID, err2 = strconv.ParseInt(parts[2], 10, 64)
	return intentID, entryID, err1 == nil && err2 == nil && intentID > 0 && entryID > 0
}

// ProjectRelease renders one reservoir entry. Size, seeders and publish date come from the
// retained indexer provenance, which is advertised data and may be missing.
func ProjectRelease(e *fulfillment.CandidateReservoirEntry, radarr bool, now time.Time) ReleaseResource {
	var prov []indexer.Torrent
	_ = json.Unmarshal([]byte(e.Raw), &prov)
	parsed, _ := indexer.DecodeParsedRelease(e.Parsed)
	out := ReleaseResource{
		GUID: ReleaseGUID(e.IntentID, e.ID), Quality: QualityFromParsed(parsed, radarr), Title: e.Title,
		Approved: e.Accepted, Rejected: !e.Accepted, DownloadAllowed: e.Accepted, Rejections: []string{},
		Protocol: "torrent", InfoHash: e.InfoHash, ReleaseGroup: parsed.Group, PublishDate: e.FirstSeenAt,
		CustomFormats: []any{}, Languages: []any{},
	}
	if !e.Accepted {
		for _, reason := range strings.Split(e.RejectReason, ",") {
			if reason = strings.TrimSpace(reason); reason != "" {
				out.Rejections = append(out.Rejections, reason)
			}
		}
		if len(out.Rejections) == 0 {
			out.Rejections = append(out.Rejections, "rejected by policy")
		}
	}
	if len(e.Indexers) > 0 {
		out.Indexer = e.Indexers[0]
	}
	if len(e.Sources) > 0 {
		out.IndexerID = int(e.Sources[0].ConfigurationID)
	}
	if len(prov) > 0 {
		out.Size, out.Seeders, out.Leechers = prov[0].SizeBytes, prov[0].Seeds, prov[0].Leeches
		if prov[0].PublishedAt != nil {
			out.PublishDate = *prov[0].PublishedAt
		}
	}
	age := max(0, now.Sub(out.PublishDate))
	out.Age, out.AgeHours, out.AgeMinutes = int(age.Hours()/24), age.Hours(), age.Minutes()
	return out
}

// ReleaseEntries runs a manual durable search for the intent when asked and Search is wired,
// then reads the reservoir. A failed search still returns what the reservoir already holds.
// The key is bucketed by minute so a client refreshing the list does not queue a search per request.
func (s Services) ReleaseEntries(ctx context.Context, intentID int64, app string, search bool) []*fulfillment.CandidateReservoirEntry {
	if s.Fulfillment == nil || intentID <= 0 {
		return nil
	}
	if search && s.Search != nil {
		key := fmt.Sprintf("%s-release-search:%d:%d", app, intentID, time.Now().Unix()/60)
		_, _ = s.Search.Search(ctx, intentID, fulfillment.TriggerManual, fulfillment.Actor("external:"+app), key)
	}
	entries, err := s.Fulfillment.ListReservoirByIntent(intentID)
	if err != nil {
		return nil
	}
	return entries
}

// ReleaseGrabError carries the HTTP status a failed grab maps to.
type ReleaseGrabError struct {
	Status     int
	Message    string
	Rejections []string
}

func (e *ReleaseGrabError) Error() string { return e.Message }

// GrabRelease selects the reservoir entry named by guid through the same intervention the UI
// uses. The idempotency key derives from the guid, so a repeated POST replays the first result.
func (s Services) GrabRelease(ctx context.Context, app, guid string) (*fulfillment.CandidateReservoirEntry, error) {
	intentID, entryID, ok := ParseReleaseGUID(guid)
	if !ok {
		return nil, &ReleaseGrabError{Status: http.StatusBadRequest, Message: "invalid release guid"}
	}
	if s.Fulfillment == nil || s.Control == nil {
		return nil, &ReleaseGrabError{Status: http.StatusServiceUnavailable, Message: "fulfillment unavailable"}
	}
	entries, err := s.Fulfillment.ListReservoirByIntent(intentID)
	if err != nil {
		return nil, &ReleaseGrabError{Status: http.StatusInternalServerError, Message: "failed to read candidates"}
	}
	var entry *fulfillment.CandidateReservoirEntry
	for _, e := range entries {
		if e.ID == entryID {
			entry = e
		}
	}
	if entry == nil {
		return nil, &ReleaseGrabError{Status: http.StatusNotFound, Message: "release not found, search again"}
	}
	if !entry.Accepted {
		return nil, &ReleaseGrabError{Status: http.StatusBadRequest, Message: "release is rejected", Rejections: ProjectRelease(entry, true, time.Now()).Rejections}
	}
	intent, _, err := s.Control.Status(intentID)
	if err != nil || intent == nil {
		return nil, &ReleaseGrabError{Status: http.StatusNotFound, Message: "release not found, search again"}
	}
	_, err = s.Control.Execute(ctx, fulfillment.Actor("external:"+app), fulfillment.InterventionCommand{
		IntentID: intentID, Version: intent.PolicyVersion, IdempotencyKey: app + "-grab:" + guid,
		Action: fulfillment.InterventionChooseCandidate, CandidateID: entryID,
	})
	if err == nil {
		return entry, nil
	}
	var cmdErr *fulfillment.CommandError
	switch {
	case errors.As(err, &cmdErr) && cmdErr.Kind == fulfillment.ErrKindNotFound:
		return nil, &ReleaseGrabError{Status: http.StatusNotFound, Message: cmdErr.Message}
	case errors.As(err, &cmdErr):
		return nil, &ReleaseGrabError{Status: http.StatusConflict, Message: cmdErr.Message}
	case errors.Is(err, fulfillment.ErrInterventionUnavailable):
		return nil, &ReleaseGrabError{Status: http.StatusServiceUnavailable, Message: "fulfillment unavailable"}
	}
	return nil, &ReleaseGrabError{Status: http.StatusInternalServerError, Message: "failed to grab release"}
}

// WriteGrabError renders err as the JSON error body Radarr and Sonarr clients read.
func WriteGrabError(w http.ResponseWriter, err error) {
	var ge *ReleaseGrabError
	if !errors.As(err, &ge) {
		WriteJSON(w, http.StatusInternalServerError, map[string]any{"message": err.Error()})
		return
	}
	body := map[string]any{"message": ge.Message}
	if len(ge.Rejections) > 0 {
		body["rejections"] = ge.Rejections
	}
	WriteJSON(w, ge.Status, body)
}

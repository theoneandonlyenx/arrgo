package sonarr

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/api/arrcommon"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

var errShowsUnavailable = errors.New("shows service unavailable")

// QueueRecord is a Sonarr queue item. Its id is the fulfillment download attempt id. A season
// pack is one record per episode attempt, because ArrGo tracks fulfillment per episode.
type QueueRecord struct {
	arrcommon.QueueFields
	SeriesID     int            `json:"seriesId"`
	EpisodeID    int            `json:"episodeId"`
	SeasonNumber int            `json:"seasonNumber"`
	Series       *SonarrSeries  `json:"series,omitempty"`
	Episode      *SonarrEpisode `json:"episode,omitempty"`
}

// queueRecords projects ArrGo's live episode attempts. When a downloader is wired it is the truth
// for which attempts still exist (a vanished torrent is not queued, an unreadable downloader
// fails the request); without one the latest durable observation supplies the telemetry.
func (h *Handler) queueRecords(r *http.Request) ([]QueueRecord, int, error) {
	if h.showService == nil {
		return nil, http.StatusServiceUnavailable, errShowsUnavailable
	}
	live := map[string]downloader.Torrent(nil)
	client := ""
	if dl := h.services.Downloader; dl != nil {
		client = dl.Name()
		torrents, err := dl.List(r.Context(), downloader.ListFilter{})
		if err != nil {
			return nil, http.StatusInternalServerError, err
		}
		live = make(map[string]downloader.Torrent, len(torrents))
		for _, t := range torrents {
			live[strings.ToLower(t.Hash)] = t
		}
	}
	attempts, err := h.showService.QueueAttempts()
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	query := r.URL.Query()
	includeSeries, _ := strconv.ParseBool(query.Get("includeSeries"))
	includeEpisode, _ := strconv.ParseBool(query.Get("includeEpisode"))
	now := time.Now()
	records := make([]QueueRecord, 0, len(attempts))
	for _, item := range attempts {
		var torrent *downloader.Torrent
		if live != nil {
			t, ok := live[strings.ToLower(item.Attempt.DownloaderHash)]
			if !ok {
				continue
			}
			torrent = &t
		} else if h.services.Fulfillment != nil {
			if observation, err := h.services.Fulfillment.GetAttemptObservation(item.Attempt.ID); err == nil {
				torrent = &observation.Torrent
			}
		}
		record := QueueRecord{
			QueueFields:  arrcommon.NewQueueFields(arrcommon.QueueInput{Attempt: item.Attempt, Torrent: torrent, Release: item.Release, Indexer: item.Indexer, Fallback: item.Show.Title, Client: client}, now),
			SeriesID:     item.Show.ID,
			EpisodeID:    item.Episode.ID,
			SeasonNumber: item.Episode.SeasonNumber,
		}
		if includeSeries {
			if detail, err := h.showService.Get(item.Show.ID); err == nil && detail != nil {
				series := h.projectSeries(&detail.Show, detail)
				record.Series = &series
			}
		}
		if includeEpisode {
			record.Episode = &SonarrEpisode{
				ID: item.Episode.ID, SeriesID: item.Show.ID, SeasonNumber: item.Episode.SeasonNumber,
				EpisodeNumber: item.Episode.EpisodeNumber, Title: item.Episode.Title, AirDate: item.Episode.AirDate, Monitored: item.Episode.Monitored,
			}
		}
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].ID < records[j].ID })
	return records, http.StatusOK, nil
}

func (h *Handler) handleQueue(w http.ResponseWriter, r *http.Request) {
	records, status, err := h.queueRecords(r)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, arrcommon.Paginate(r, records, "timeleft", "ascending", 0))
}

func (h *Handler) handleQueueStatus(w http.ResponseWriter, r *http.Request) {
	records, status, err := h.queueRecords(r)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	fields := make([]arrcommon.QueueFields, len(records))
	for i, record := range records {
		fields[i] = record.QueueFields
	}
	writeJSON(w, arrcommon.NewQueueStatus(fields))
}

// handleQueueDetails is the unpaged queue, optionally for one series or some episodes.
func (h *Handler) handleQueueDetails(w http.ResponseWriter, r *http.Request) {
	records, status, err := h.queueRecords(r)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	query := r.URL.Query()
	seriesID := 0
	if raw := query.Get("seriesId"); raw != "" {
		if seriesID, err = strconv.Atoi(raw); err != nil {
			http.Error(w, "invalid seriesId", http.StatusBadRequest)
			return
		}
	}
	episodeIDs := map[int]bool{}
	for _, raw := range query["episodeIds"] {
		for _, part := range strings.Split(raw, ",") {
			id, err := strconv.Atoi(strings.TrimSpace(part))
			if err != nil {
				http.Error(w, "invalid episodeIds", http.StatusBadRequest)
				return
			}
			episodeIDs[id] = true
		}
	}
	kept := records[:0]
	for _, record := range records {
		if (query.Get("seriesId") == "" || record.SeriesID == seriesID) && (len(episodeIDs) == 0 || episodeIDs[record.EpisodeID]) {
			kept = append(kept, record)
		}
	}
	writeJSON(w, kept)
}

func (h *Handler) handleDeleteQueueBulk(w http.ResponseWriter, r *http.Request) {
	var body arrcommon.QueueBulkBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil || len(body.IDs) == 0 {
		http.Error(w, "ids are required", http.StatusBadRequest)
		return
	}
	// Resolve every id first so an unknown one rejects the whole request before any intervention runs.
	attempts := make([]*fulfillment.DownloadAttempt, 0, len(body.IDs))
	for _, id := range body.IDs {
		attempt, status, err := h.queueAttempt(id)
		if err != nil {
			http.Error(w, err.Error(), status)
			return
		}
		attempts = append(attempts, attempt)
	}
	h.deleteAttempts(w, r, attempts, body.Flags(arrcommon.ParseQueueDeleteFlags(r)))
}

func (h *Handler) handleDeleteQueue(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id < 1 {
		http.Error(w, "invalid queue id", http.StatusBadRequest)
		return
	}
	attempt, status, err := h.queueAttempt(id)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	h.deleteAttempts(w, r, []*fulfillment.DownloadAttempt{attempt}, arrcommon.ParseQueueDeleteFlags(r))
}

// queueAttempt finds an episode attempt by queue id, including one that already left the queue,
// so repeating a DELETE replays its recorded result instead of failing.
func (h *Handler) queueAttempt(id int64) (*fulfillment.DownloadAttempt, int, error) {
	if h.showService == nil {
		return nil, http.StatusServiceUnavailable, errShowsUnavailable
	}
	item, err := h.showService.AttemptEpisode(id)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	if item == nil {
		return nil, http.StatusNotFound, arrcommon.ErrQueueNotFound
	}
	return item.Attempt, http.StatusOK, nil
}

func (h *Handler) deleteAttempts(w http.ResponseWriter, r *http.Request, attempts []*fulfillment.DownloadAttempt, flags arrcommon.QueueDeleteFlags) {
	for _, attempt := range attempts {
		if status, message := arrcommon.DeleteQueueAttempt(r.Context(), h.services.Control, attempt, flags); status != http.StatusOK {
			http.Error(w, message, status)
			return
		}
	}
	writeJSON(w, map[string]any{})
}

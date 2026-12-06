package radarr

import (
	"encoding/json"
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

// QueueRecord is a Radarr queue item. Its id is the fulfillment download attempt id.
type QueueRecord struct {
	arrcommon.QueueFields
	MovieID int          `json:"movieId"`
	Movie   *RadarrMovie `json:"movie,omitempty"`
}

type QueueResponse = arrcommon.Page[QueueRecord]

// queueRecords projects ArrGo's live download attempts. The downloader is read as the truth for
// which of them still exist: an attempt whose torrent vanished is not queued, and an unreadable
// downloader fails the request instead of fabricating an empty queue.
func (h *Handler) queueRecords(r *http.Request) ([]QueueRecord, int, error) {
	torrents, _, err := h.movieService.GetQueue()
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	live := make(map[string]downloader.Torrent, len(torrents))
	for _, t := range torrents {
		live[strings.ToLower(t.Hash)] = t
	}
	attempts, err := h.movieService.QueueAttempts()
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	client := ""
	if h.services.Downloader != nil {
		client = h.services.Downloader.Name()
	}
	includeMovie, _ := strconv.ParseBool(r.URL.Query().Get("includeMovie"))
	now := time.Now()
	records := make([]QueueRecord, 0, len(attempts))
	for _, item := range attempts {
		t, ok := live[strings.ToLower(item.Attempt.DownloaderHash)]
		if !ok {
			continue
		}
		record := QueueRecord{
			QueueFields: arrcommon.NewQueueFields(arrcommon.QueueInput{Attempt: item.Attempt, Torrent: &t, Release: item.Release, Indexer: item.Indexer, Fallback: item.Movie.Title, Client: client}, now),
			MovieID:     item.Movie.ID,
		}
		if includeMovie {
			if movie, err := h.movieService.Get(item.Movie.ID); err == nil && movie != nil {
				projected := h.toRadarrMovie(movie)
				record.Movie = &projected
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
	arrcommon.WriteJSON(w, http.StatusOK, arrcommon.Paginate(r, records, "timeleft", "ascending", 0))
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
	arrcommon.WriteJSON(w, http.StatusOK, arrcommon.NewQueueStatus(fields))
}

// handleQueueDetails is the unpaged queue, optionally for one movie.
func (h *Handler) handleQueueDetails(w http.ResponseWriter, r *http.Request) {
	records, status, err := h.queueRecords(r)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	if raw := r.URL.Query().Get("movieId"); raw != "" {
		movieID, err := strconv.Atoi(raw)
		if err != nil {
			http.Error(w, "invalid movieId", http.StatusBadRequest)
			return
		}
		kept := records[:0]
		for _, record := range records {
			if record.MovieID == movieID {
				kept = append(kept, record)
			}
		}
		records = kept
	}
	arrcommon.WriteJSON(w, http.StatusOK, records)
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

// queueAttempt finds a movie attempt by queue id, including one that already left the queue, so
// repeating a DELETE replays its recorded result instead of failing.
func (h *Handler) queueAttempt(id int64) (*fulfillment.DownloadAttempt, int, error) {
	attempt, movie, err := h.movieService.AttemptMovie(id)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	if attempt == nil || movie == nil {
		return nil, http.StatusNotFound, arrcommon.ErrQueueNotFound
	}
	return attempt, http.StatusOK, nil
}

func (h *Handler) deleteAttempts(w http.ResponseWriter, r *http.Request, attempts []*fulfillment.DownloadAttempt, flags arrcommon.QueueDeleteFlags) {
	for _, attempt := range attempts {
		if status, message := arrcommon.DeleteQueueAttempt(r.Context(), h.services.Control, attempt, flags); status != http.StatusOK {
			http.Error(w, message, status)
			return
		}
	}
	arrcommon.WriteJSON(w, http.StatusOK, map[string]any{})
}

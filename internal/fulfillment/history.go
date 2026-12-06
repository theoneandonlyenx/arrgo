package fulfillment

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

// History event kinds, derived from durable attempt and import records.
const (
	HistoryGrabbed  = "grabbed"
	HistoryImported = "imported"
	HistoryFailed   = "failed"
	HistoryRemoved  = "removed"
)

// HistoryEvent is one thing that happened to an intent's download, read from durable rows.
// RowID is the source row's id (an attempt, or an imported file) and is stable per Kind.
type HistoryEvent struct {
	Kind        string
	RowID       int64
	IntentID    int64
	MediaType   MediaType
	ExternalKey string
	Title       string
	Hash        string
	Date        time.Time
	Episodes    []parser.EpisodeRef
}

const historyAttemptSelect = `
	SELECT a.id, a.intent_id, i.media_type, i.external_key,
	       COALESCE(NULLIF(c.title, ''), i.title),
	       COALESCE(NULLIF(a.downloader_hash, ''), a.info_hash),
	       COALESCE((SELECT MIN(t.created_at) FROM fulfillment_transitions t WHERE t.entity_type='attempt' AND t.entity_id=a.id), i.created_at),
	       COALESCE((SELECT MAX(t.created_at) FROM fulfillment_transitions t WHERE t.entity_type='attempt' AND t.entity_id=a.id AND t.to_state=a.state), i.updated_at),
	       a.state
	FROM fulfillment_download_attempts a
	JOIN fulfillment_intents i ON i.id = a.intent_id
	LEFT JOIN fulfillment_release_candidates c ON c.id = a.candidate_id`

// HistoryEvents returns every grab, failure, import and imported-file removal, unordered.
// Attempts that never reached the downloader (pending, or the add failed) are not grabs.
func (r *Repository) HistoryEvents() ([]HistoryEvent, error) {
	var out []HistoryEvent
	rows, err := r.exec().Query(historyAttemptSelect+` WHERE a.state != ? AND a.reason != ?`, AttemptPending, ReasonAttemptAddFailed)
	if err != nil {
		return nil, fmt.Errorf("history attempts: %w", err)
	}
	for rows.Next() {
		var e HistoryEvent
		var created, ended, state string
		if err := rows.Scan(&e.RowID, &e.IntentID, &e.MediaType, &e.ExternalKey, &e.Title, &e.Hash, &created, &ended, &state); err != nil {
			rows.Close()
			return nil, fmt.Errorf("history attempts: %w", err)
		}
		e.Hash = strings.ToUpper(e.Hash)
		e.Kind = HistoryGrabbed
		if e.Date, err = parseTime(created); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, e)
		if state == string(AttemptFailed) {
			f := e
			f.Kind = HistoryFailed
			if f.Date, err = parseTime(ended); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, f)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("history attempts: %w", err)
	}
	rows.Close()

	rows, err = r.exec().Query(`
		SELECT f.id, f.intent_id, i.media_type, i.external_key, COALESCE(NULLIF(c.title, ''), i.title),
		       COALESCE(NULLIF(a.downloader_hash, ''), a.info_hash), f.episodes, f.imported_at, f.removed_at
		FROM fulfillment_imported_media_files f
		JOIN fulfillment_intents i ON i.id = f.intent_id
		JOIN fulfillment_download_attempts a ON a.id = f.attempt_id
		LEFT JOIN fulfillment_release_candidates c ON c.id = a.candidate_id`)
	if err != nil {
		return nil, fmt.Errorf("history imports: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var e HistoryEvent
		var episodes, imported string
		var removed *string
		if err := rows.Scan(&e.RowID, &e.IntentID, &e.MediaType, &e.ExternalKey, &e.Title, &e.Hash, &episodes, &imported, &removed); err != nil {
			return nil, fmt.Errorf("history imports: %w", err)
		}
		e.Hash = strings.ToUpper(e.Hash)
		_ = json.Unmarshal([]byte(episodes), &e.Episodes)
		e.Kind = HistoryImported
		if e.Date, err = parseTime(imported); err != nil {
			return nil, err
		}
		out = append(out, e)
		if removed != nil && *removed != "" {
			d := e
			d.Kind = HistoryRemoved
			if d.Date, err = parseTime(*removed); err != nil {
				return nil, err
			}
			out = append(out, d)
		}
	}
	return out, rows.Err()
}

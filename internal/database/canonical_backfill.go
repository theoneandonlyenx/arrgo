package database

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

// backfillCanonicalHashes rewrites valid BTIHs to lowercase hex in one startup
// transaction. Invalid values stay unchanged for auditing.
func backfillCanonicalHashes(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := backfillCandidates(tx); err != nil {
		return err
	}
	for _, tableColumn := range []struct{ table, column string }{
		{"fulfillment_download_attempts", "info_hash"},
		{"fulfillment_download_attempts", "downloader_hash"},
		{"fulfillment_search_candidate_observations", "info_hash"},
		{"fulfillment_candidate_reservoir", "info_hash"},
		{"fulfillment_release_blacklists", "canonical_hash"},
	} {
		if err := backfillColumn(tx, tableColumn.table, tableColumn.column); err != nil {
			return err
		}
	}
	if err := reconcileCanonicalAttemptCollisions(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// reconcileCanonicalAttemptCollisions prevents base32 and hex spellings of one
// torrent from leaving two live attempts after canonicalization.
// A verification-stage attempt wins over earlier stages; ties use attempt
// number then ID. Losers are superseded, never treated as completed.
func reconcileCanonicalAttemptCollisions(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT id, intent_id, attempt_number, info_hash, state
		FROM fulfillment_download_attempts
		WHERE state IN ('attempt.pending', 'attempt.queued', 'attempt.active', 'attempt.awaiting_verification', 'attempt.verifying')
		ORDER BY intent_id,
			CASE state
				WHEN 'attempt.verifying' THEN 0
				WHEN 'attempt.awaiting_verification' THEN 1
				WHEN 'attempt.active' THEN 2
				WHEN 'attempt.queued' THEN 3
				ELSE 4
			END,
			attempt_number, id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type attempt struct {
		id, intentID int64
		number       int
		hash, state  string
	}
	winners := make(map[string]attempt)
	var duplicates []struct {
		attempt
		winner attempt
	}
	for rows.Next() {
		var current attempt
		if err := rows.Scan(&current.id, &current.intentID, &current.number, &current.hash, &current.state); err != nil {
			return err
		}
		key := fmt.Sprintf("%d:%s", current.intentID, current.hash)
		if winner, exists := winners[key]; exists {
			duplicates = append(duplicates, struct {
				attempt
				winner attempt
			}{current, winner})
			continue
		}
		winners[key] = current
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, duplicate := range duplicates {
		if _, err := tx.Exec(`UPDATE fulfillment_download_attempts
			SET state='attempt.superseded', reason='attempt_superseded', policy_version=policy_version+1
			WHERE id=? AND state=?`, duplicate.id, duplicate.state); err != nil {
			return err
		}
		metadata, err := json.Marshal(struct {
			CanonicalHash     string `json:"canonicalHash"`
			RetainedAttemptID int64  `json:"retainedAttemptId"`
		}{duplicate.hash, duplicate.winner.id})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO fulfillment_transitions
			(entity_type, entity_id, from_state, to_state, reason, actor, idempotency_key, metadata, created_at)
			VALUES ('attempt', ?, ?, 'attempt.superseded', 'attempt_superseded', 'system', ?, ?, ?)`,
			duplicate.id, duplicate.state, fmt.Sprintf("canonical-backfill-supersede:%d", duplicate.winner.id), string(metadata), time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return err
		}
	}
	return nil
}

func backfillCandidates(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT id, search_run_id, info_hash FROM fulfillment_release_candidates ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, searchRunID int64
		var hash string
		if err := rows.Scan(&id, &searchRunID, &hash); err != nil {
			return err
		}
		canonical, ok := indexer.CanonicalInfoHash(hash)
		if !ok || canonical == hash {
			continue
		}
		var canonicalID int64
		err := tx.QueryRow(`SELECT id FROM fulfillment_release_candidates WHERE search_run_id=? AND info_hash=?`, searchRunID, canonical).Scan(&canonicalID)
		if err == sql.ErrNoRows {
			if _, err := tx.Exec(`UPDATE fulfillment_release_candidates SET info_hash=? WHERE id=?`, canonical, id); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		// The canonical candidate retains its durable provenance; dependent rows
		// point to it before the alternate spelling is removed.
		if _, err := tx.Exec(`UPDATE fulfillment_download_attempts SET candidate_id=? WHERE candidate_id=?`, canonicalID, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE fulfillment_candidate_reservoir SET source_candidate_id=? WHERE source_candidate_id=?`, canonicalID, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM fulfillment_release_candidates WHERE id=?`, id); err != nil {
			return err
		}
	}
	return rows.Err()
}

func backfillColumn(tx *sql.Tx, table, column string) error {
	rows, err := tx.Query(fmt.Sprintf(`SELECT id, %s FROM %s ORDER BY id`, column, table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var hash string
		if err := rows.Scan(&id, &hash); err != nil {
			return err
		}
		canonical, ok := indexer.CanonicalInfoHash(hash)
		if !ok || canonical == hash {
			continue
		}
		if err := mergeOrUpdateCanonicalHash(tx, table, column, id, hash, canonical); err != nil {
			return err
		}
	}
	return rows.Err()
}

func mergeOrUpdateCanonicalHash(tx *sql.Tx, table, column string, id int64, oldHash, canonical string) error {
	switch table {
	case "fulfillment_candidate_reservoir":
		var canonicalID int64
		err := tx.QueryRow(`SELECT id FROM fulfillment_candidate_reservoir WHERE intent_id=(SELECT intent_id FROM fulfillment_candidate_reservoir WHERE id=?) AND info_hash=?`, id, canonical).Scan(&canonicalID)
		if err == sql.ErrNoRows {
			_, err = tx.Exec(`UPDATE fulfillment_candidate_reservoir SET info_hash=? WHERE id=?`, canonical, id)
			return err
		}
		if err != nil {
			return err
		}
		// Keep canonical identity while retaining earliest discovery and newest
		// evidence from either duplicate.
		_, err = tx.Exec(`UPDATE fulfillment_candidate_reservoir SET
			first_seen_at=MIN(first_seen_at, (SELECT first_seen_at FROM fulfillment_candidate_reservoir WHERE id=?)),
			last_seen_at=MAX(last_seen_at, (SELECT last_seen_at FROM fulfillment_candidate_reservoir WHERE id=?))
			WHERE id=?`, id, id, canonicalID)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM fulfillment_candidate_reservoir WHERE id=?`, id)
		return err
	case "fulfillment_search_candidate_observations":
		var duplicate int64
		err := tx.QueryRow(`SELECT id FROM fulfillment_search_candidate_observations WHERE query_attempt_id=(SELECT query_attempt_id FROM fulfillment_search_candidate_observations WHERE id=?) AND info_hash=?`, id, canonical).Scan(&duplicate)
		if err == sql.ErrNoRows {
			_, err = tx.Exec(`UPDATE fulfillment_search_candidate_observations SET info_hash=? WHERE id=?`, canonical, id)
			return err
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM fulfillment_search_candidate_observations WHERE id=?`, id)
		return err
	case "fulfillment_release_blacklists":
		var duplicate int64
		err := tx.QueryRow(`SELECT id FROM fulfillment_release_blacklists WHERE intent_id=(SELECT intent_id FROM fulfillment_release_blacklists WHERE id=?) AND canonical_hash=?`, id, canonical).Scan(&duplicate)
		if err == sql.ErrNoRows {
			_, err = tx.Exec(`UPDATE fulfillment_release_blacklists SET canonical_hash=? WHERE id=?`, canonical, id)
			return err
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM fulfillment_release_blacklists WHERE id=?`, id)
		return err
	default:
		_, err := tx.Exec(fmt.Sprintf(`UPDATE %s SET %s=? WHERE id=?`, table, column), canonical, id)
		return err
	}
}

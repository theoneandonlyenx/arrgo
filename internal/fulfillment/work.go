package fulfillment

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// SystemWorkIntentID identifies a global work item that is not owned by an
// individual fulfillment intent. Only global scheduler APIs may create it.
const SystemWorkIntentID int64 = 0

// Work kinds handled outside this package. CreateGlobalWorkItem allowlists the
// zero-intent ones so intent serialization cannot be bypassed.
const (
	WorkKindDownloaderReconcile    = "downloader.reconcile"
	WorkKindLibraryScan            = "library.scan"
	WorkKindSeerrReconcile         = "seerr.reconcile"
	WorkKindDownloaderTrackerSync  = "downloader.tracker_sync"
	WorkKindSubtitleProviderHealth = "subtitles.provider_health"
	WorkKindSubtitleEvaluate       = "subtitles.evaluate"
	WorkKindMigrationApply         = "migration.apply"
)

// WorkKindShowsWatchOrderScheduling is the global recurring job that maps the
// shows frontier to downloader queue priorities.
const WorkKindShowsWatchOrderScheduling = "shows.watch_order_scheduling"

// WorkKindUpgradeSearch is the global recurring sweep that searches for better
// versions of fulfilled intents below their profile cutoff.
const WorkKindUpgradeSearch = "fulfillment.upgrade_search"

// WorkKindRetryController owns one durable retry policy loop per intent.
const WorkKindRetryController = "fulfillment.retry_controller"

// WorkKindContentVerification owns one restart-safe verifier execution per intent.
const WorkKindContentVerification = "fulfillment.content_verification"

// WorkKindTransactionalImport owns one restart-safe import saga per intent.
const WorkKindTransactionalImport = "fulfillment.transactional_import"

// WorkKindSeerrCancellation retries an explicit, persisted outbound
// request cancellation. It remains intent-scoped for serialization.
const WorkKindSeerrCancellation = "seerr.cancellation"

// pauseExemptWorkKinds bypass the automation-pause claim gate: pausing an
// intent must never strand verification of already-downloaded content or an
// explicit Seerr cancellation.
var pauseExemptWorkKinds = [2]string{WorkKindSeerrCancellation, WorkKindContentVerification}

// WorkKindShowsImportCommitted is enqueued inside the import commit
// transaction so a crash after commit never loses the post-import
// reconciliation; its handler is idempotent.
const WorkKindShowsImportCommitted = "shows.import_committed"

type WorkItemState string

const (
	WorkPending   WorkItemState = "work.pending"   // due or scheduled
	WorkClaimed   WorkItemState = "work.claimed"   // leased by an executor
	WorkDone      WorkItemState = "work.done"      // terminal success
	WorkFailed    WorkItemState = "work.failed"    // terminal, explainable (budget exhausted)
	WorkCancelled WorkItemState = "work.cancelled" // terminal, explicitly cancelled
)

type WorkItem struct {
	ID          int64
	Kind        string
	IntentID    int64
	Payload     []byte // JSON handler arguments
	State       WorkItemState
	RunAt       time.Time
	Attempts    int
	MaxAttempts int
	LeaseUntil  time.Time
	LastError   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// WorkStatusView is the admin/API projection of a work item (health +
// next-action time).
type WorkStatusView struct {
	ID          int64         `json:"id"`
	Kind        string        `json:"kind"`
	IntentID    int64         `json:"intentId"`
	State       WorkItemState `json:"state"`
	Attempts    int           `json:"attempts"`
	MaxAttempts int           `json:"maxAttempts"`
	RunAt       time.Time     `json:"runAt,omitempty"`
	LastError   string        `json:"lastError,omitempty"`
}

// CreateWorkItem inserts a work item. A second active item for the same
// (kind, intent_id) returns ErrDuplicate (per-intent serialization).
func (r *Repository) CreateWorkItem(w *WorkItem) error {
	if w.IntentID <= SystemWorkIntentID {
		return fmt.Errorf("create work item: intent ID must be positive")
	}
	return r.createWorkItem(w)
}

// CreateGlobalWorkItem creates a zero-intent item for an allowlisted system work kind.
func (r *Repository) CreateGlobalWorkItem(w *WorkItem) error {
	if w.IntentID != SystemWorkIntentID || (w.Kind != WorkKindDownloaderReconcile && w.Kind != WorkKindLibraryScan && w.Kind != WorkKindSeerrReconcile && w.Kind != WorkKindDownloaderTrackerSync && w.Kind != WorkKindShowsWatchOrderScheduling && w.Kind != WorkKindSubtitleProviderHealth && w.Kind != WorkKindUpgradeSearch && w.Kind != WorkKindMigrationApply) {
		return fmt.Errorf("create global work item: unsupported kind %q with intent ID %d", w.Kind, SystemWorkIntentID)
	}
	return r.createWorkItem(w)
}

func (r *Repository) createWorkItem(w *WorkItem) error {
	res, err := r.exec().Exec(`
		INSERT INTO fulfillment_work_items
			(kind, intent_id, payload, state, run_at, attempts, max_attempts,
			 lease_until, last_error, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		w.Kind, w.IntentID, nullBytes(w.Payload), w.State, fmtTime(w.RunAt),
		w.Attempts, w.MaxAttempts, nullTimeString(w.LeaseUntil), w.LastError,
		fmtTime(w.CreatedAt), fmtTime(w.UpdatedAt))
	if err != nil {
		if isDuplicate(err) {
			return ErrDuplicate
		}
		return fmt.Errorf("create work item: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("create work item: last insert id: %w", err)
	}
	w.ID = id
	return nil
}

func (r *Repository) GetWorkItem(id int64) (*WorkItem, error) {
	return scanWorkItem(r.exec().QueryRow(`
		SELECT id, kind, intent_id, payload, state, run_at, attempts, max_attempts,
		       lease_until, last_error, created_at, updated_at
		FROM fulfillment_work_items WHERE id = ?`, id))
}

func (r *Repository) ListWorkItems() ([]*WorkItem, error) {
	rows, err := r.exec().Query(`
		SELECT id, kind, intent_id, payload, state, run_at, attempts, max_attempts,
		       lease_until, last_error, created_at, updated_at
		FROM fulfillment_work_items ORDER BY run_at, id`)
	if err != nil {
		return nil, fmt.Errorf("list work items: %w", err)
	}
	defer rows.Close()
	var out []*WorkItem
	for rows.Next() {
		w, err := scanWorkItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// ClaimDueWork claims due pending items and expired-lease claimed items
// (crash-after-claim recovery) in one transaction, each by compare-and-swap,
// so a concurrent claimer can never double-claim.
func (r *Repository) ClaimDueWork(now time.Time, lease time.Duration, limit int) ([]*WorkItem, error) {
	var claimed []*WorkItem
	err := r.WithTx(func(tx *Repository) error {
		rows, err := tx.exec().Query(`
			SELECT id FROM fulfillment_work_items
			WHERE (kind IN (?, ?) OR NOT EXISTS (SELECT 1 FROM fulfillment_automation_pauses p WHERE p.intent_id=fulfillment_work_items.intent_id))
			  AND ((state = 'work.pending' AND run_at <= ?)
			   OR (state = 'work.claimed' AND lease_until <= ?)
			  ) ORDER BY run_at, id LIMIT ?`,
			pauseExemptWorkKinds[0], pauseExemptWorkKinds[1], fmtTime(now), fmtTime(now), limit)
		if err != nil {
			return fmt.Errorf("claim work: select: %w", err)
		}
		defer rows.Close()
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return fmt.Errorf("claim work: scan: %w", err)
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("claim work: rows: %w", err)
		}
		leaseUntil := fmtTime(now.Add(lease))
		for _, id := range ids {
			res, err := tx.exec().Exec(`
				UPDATE fulfillment_work_items SET state='work.claimed', lease_until=?, updated_at=?
			WHERE id=? AND (kind IN (?, ?) OR NOT EXISTS (SELECT 1 FROM fulfillment_automation_pauses p WHERE p.intent_id=fulfillment_work_items.intent_id)) AND (
					(state = 'work.pending' AND run_at <= ?)
					OR (state = 'work.claimed' AND lease_until <= ?))`,
				leaseUntil, fmtTime(now), id, pauseExemptWorkKinds[0], pauseExemptWorkKinds[1], fmtTime(now), fmtTime(now))
			if err != nil {
				return fmt.Errorf("claim work %d: %w", id, err)
			}
			ok, err := affectedOne(res)
			if err != nil {
				return err
			}
			if !ok {
				continue // another claimer won
			}
			item, err := tx.GetWorkItem(id)
			if err != nil {
				return err
			}
			claimed = append(claimed, item)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

// resolveWork applies a transition guarded by the claimed state and the
// current lease, so an executor whose lease expired cannot resolve the item.
// ErrNotFound means ownership was lost; continue with the next item.
func (r *Repository) resolveWork(id int64, now time.Time, query string, args ...any) error {
	// args already ends with the updated_at value; append the id and the
	// lease-guard timestamp to satisfy the WHERE placeholders.
	full := append([]any{}, args...)
	full = append(full, id, fmtTime(now))
	res, err := r.exec().Exec(query+`
		WHERE id=? AND state='work.claimed' AND lease_until > ?`, full...)
	if err != nil {
		return fmt.Errorf("resolve work %d: %w", id, err)
	}
	return requireAffected(res, "work item", id)
}

func (r *Repository) MarkWorkDone(id int64, now time.Time) error {
	return r.resolveWork(id, now, `
		UPDATE fulfillment_work_items SET state='work.done', lease_until=NULL, last_error='', updated_at=?`,
		fmtTime(now))
}

func (r *Repository) MarkWorkFailed(id int64, errMsg string, attempts int, now time.Time) error {
	return r.resolveWork(id, now, `
		UPDATE fulfillment_work_items SET state='work.failed', lease_until=NULL, last_error=?, attempts=?, updated_at=?`,
		errMsg, attempts, fmtTime(now))
}

func (r *Repository) ScheduleWorkRetry(id int64, runAt time.Time, attempts int, now time.Time) error {
	return r.resolveWork(id, now, `
		UPDATE fulfillment_work_items SET state='work.pending', run_at=?, attempts=?, lease_until=NULL, updated_at=?`,
		fmtTime(runAt), attempts, fmtTime(now))
}

// RescheduleWork returns a claimed recurring item to pending without spending
// its retry budget. The caller must still own the claimed item.
func (r *Repository) RescheduleWork(id int64, runAt, now time.Time) error {
	res, err := r.exec().Exec(`
		UPDATE fulfillment_work_items SET state='work.pending', run_at=?, lease_until=NULL, updated_at=?
		WHERE id=? AND state='work.claimed' AND lease_until > ?`,
		fmtTime(runAt), fmtTime(now), id, fmtTime(now))
	if err != nil {
		return fmt.Errorf("reschedule work %d: %w", id, err)
	}
	return requireAffected(res, "work item", id)
}

// ReschedulePendingWork updates an active pending item without taking its
// lease. A claimed item rechecks policy in its handler instead.
func (r *Repository) ReschedulePendingWork(kind string, intentID int64, runAt, now time.Time) (bool, error) {
	res, err := r.exec().Exec(`
		UPDATE fulfillment_work_items SET run_at=?, updated_at=?
		WHERE kind=? AND intent_id=? AND state='work.pending'`,
		fmtTime(runAt), fmtTime(now), kind, intentID)
	if err != nil {
		return false, fmt.Errorf("reschedule pending work: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("reschedule pending work: rows affected: %w", err)
	}
	return n > 0, nil
}

// ReviveTerminalGlobalWork returns a done or failed global work item to pending
// so a recurring system job resumes at startup. Cancelled items stay cancelled,
// and it is a no-op while a live item already owns the cadence.
func (r *Repository) ReviveTerminalGlobalWork(kind string, runAt, now time.Time) (bool, error) {
	res, err := r.exec().Exec(`
		UPDATE fulfillment_work_items SET state='work.pending', run_at=?, attempts=0, last_error='', lease_until=NULL, updated_at=?
		WHERE kind=? AND intent_id=? AND state IN ('work.failed','work.done')`,
		fmtTime(runAt), fmtTime(now), kind, SystemWorkIntentID)
	if err != nil {
		if isDuplicate(err) {
			return false, nil // another active item already owns the cadence
		}
		return false, fmt.Errorf("revive terminal global work: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("revive terminal global work: rows affected: %w", err)
	}
	return n > 0, nil
}

// ReviveWorkForIntent returns an intent's terminal work item to pending,
// including a cancelled one: unmonitoring a show cancels its recurring
// lifecycle item, and re-monitoring must resume that exact item.
func (r *Repository) ReviveWorkForIntent(kind string, intentID int64, runAt, now time.Time) (bool, error) {
	res, err := r.exec().Exec(`
		UPDATE fulfillment_work_items SET state='work.pending', run_at=?, attempts=0, last_error='', lease_until=NULL, updated_at=?
		WHERE kind=? AND intent_id=? AND state IN ('work.cancelled','work.failed','work.done')`,
		fmtTime(runAt), fmtTime(now), kind, intentID)
	if err != nil {
		return false, fmt.Errorf("revive work for intent: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("revive work for intent: rows affected: %w", err)
	}
	return n > 0, nil
}

// ReleaseWorkClaim returns a claimed item to pending (graceful shutdown so a
// restart re-executes it).
func (r *Repository) ReleaseWorkClaim(id int64, now time.Time) error {
	res, err := r.exec().Exec(`
		UPDATE fulfillment_work_items SET state='work.pending', lease_until=NULL, updated_at=?
		WHERE id=? AND state='work.claimed'`,
		fmtTime(now), id)
	if err != nil {
		return fmt.Errorf("release work claim %d: %w", id, err)
	}
	return requireAffected(res, "work item", id)
}

func (r *Repository) ReleaseAllClaims(now time.Time) (int64, error) {
	res, err := r.exec().Exec(`
		UPDATE fulfillment_work_items SET state='work.pending', lease_until=NULL, updated_at=?
		WHERE state='work.claimed'`,
		fmtTime(now))
	if err != nil {
		return 0, fmt.Errorf("release all claims: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("release all claims: rows affected: %w", err)
	}
	return n, nil
}

// CancelWorkForIntent moves active local automation work to terminal cancelled.
// Explicit Seerr cancellation remains retryable after intent cancellation.
func (r *Repository) CancelWorkForIntent(intentID int64, now time.Time) (int64, error) {
	res, err := r.exec().Exec(`
		UPDATE fulfillment_work_items SET state='work.cancelled', lease_until=NULL, updated_at=?
		WHERE intent_id=? AND kind<>? AND state IN ('work.pending','work.claimed')`,
		fmtTime(now), intentID, WorkKindSeerrCancellation)
	if err != nil {
		return 0, fmt.Errorf("cancel work for intent %d: %w", intentID, err)
	}
	if _, err := r.exec().Exec(`DELETE FROM fulfillment_retry_states WHERE intent_id=?`, intentID); err != nil {
		return 0, fmt.Errorf("cancel retry state for intent %d: %w", intentID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("cancel work for intent: rows affected: %w", err)
	}
	return n, nil
}

func scanWorkItem(row rowScanner) (*WorkItem, error) {
	w := &WorkItem{}
	var payload, runAt, leaseUntil, created, updated sql.NullString
	err := row.Scan(&w.ID, &w.Kind, &w.IntentID, &payload, &w.State, &runAt,
		&w.Attempts, &w.MaxAttempts, &leaseUntil, &w.LastError, &created, &updated)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan work item: %w", err)
	}
	if payload.Valid {
		w.Payload = []byte(payload.String)
	}
	if runAt.Valid {
		t, err := parseTime(runAt.String)
		if err != nil {
			return nil, err
		}
		w.RunAt = t
	}
	if leaseUntil.Valid {
		t, err := parseTime(leaseUntil.String)
		if err != nil {
			return nil, err
		}
		w.LeaseUntil = t
	}
	if created.Valid {
		t, err := parseTime(created.String)
		if err != nil {
			return nil, err
		}
		w.CreatedAt = t
	}
	if updated.Valid {
		t, err := parseTime(updated.String)
		if err != nil {
			return nil, err
		}
		w.UpdatedAt = t
	}
	return w, nil
}

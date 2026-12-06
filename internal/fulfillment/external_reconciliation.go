package fulfillment

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ExternalRequest is the normalized, read-only request observation supplied by
// an integration adapter. It intentionally carries no cancellation command.
type ExternalRequest struct {
	ID              string
	MediaID         string
	MediaType       string
	TMDbID          int
	UserID          string
	UserDisplayName string
	Status          string
	UpdatedAt       time.Time
	URL             string
	Payload         json.RawMessage
}

type ExternalRequestClient interface {
	ListRequests(context.Context, ExternalServer) ([]ExternalRequest, error)
}

// ExternalStatusWriter propagates ArrGo's verified availability to the remote
// portal. Implementations must be idempotent; callers only invoke it when the
// remote status is behind the local status.
type ExternalStatusWriter interface {
	UpdateMediaStatus(context.Context, ExternalServer, string, string, bool) error
}

// ExternalOperationClient optionally groups related remote calls under one
// provider-owned rate-limit lease.
type ExternalOperationClient interface {
	BeginOperation(context.Context) (context.Context, error)
}

// SeerrReconciler persists remote observations and divergence evidence.
// It never mutates an intent because remote availability cannot establish local
// verified availability.
type SeerrReconciler struct {
	repo      *Repository
	clock     Clock
	client    ExternalRequestClient
	interval  time.Duration
	scheduler *Scheduler
}

func NewSeerrReconciler(repo *Repository, clock Clock, client ExternalRequestClient, interval time.Duration) (*SeerrReconciler, error) {
	if repo == nil || clock == nil || client == nil || interval <= 0 {
		return nil, fmt.Errorf("seerr reconciler requires repository, clock, client, and positive interval")
	}
	return &SeerrReconciler{repo: repo, clock: clock, client: client, interval: interval}, nil
}

func (r *SeerrReconciler) Register(s *Scheduler) error {
	if s == nil {
		return fmt.Errorf("seerr reconciler scheduler is required")
	}
	r.scheduler = s
	s.RegisterRecurringHandler(WorkKindSeerrReconcile, func(ctx context.Context, _ *WorkItem) (time.Time, error) {
		return r.clock.Now().Add(r.interval), r.Reconcile(ctx)
	})
	return r.EnsureScheduled()
}

func (r *SeerrReconciler) EnsureScheduled() error {
	if r.scheduler == nil {
		return fmt.Errorf("seerr reconciler is not registered")
	}
	_, err := r.scheduler.EnqueueGlobal(WorkKindSeerrReconcile, nil, r.clock.Now(), 0)
	if err == ErrDuplicate {
		_, err = r.repo.ReschedulePendingWork(WorkKindSeerrReconcile, SystemWorkIntentID, r.clock.Now(), r.clock.Now())
		return err
	}
	return err
}

func (r *SeerrReconciler) Reconcile(ctx context.Context) error {
	servers, err := r.repo.ListExternalServers("seerr")
	if err != nil {
		return err
	}
	for _, server := range servers {
		if server.BaseURL == "" {
			continue
		}
		if err := r.reconcileServer(ctx, *server); err != nil {
			return err
		}
	}
	return nil
}

func (r *SeerrReconciler) reconcileServer(ctx context.Context, server ExternalServer) error {
	if client, ok := r.client.(ExternalOperationClient); ok {
		var err error
		ctx, err = client.BeginOperation(ctx)
		if err != nil {
			return err
		}
	}
	started := r.clock.Now()
	runID, err := r.createSyncRun(server.ID, started)
	if err != nil {
		return err
	}
	requests, err := r.client.ListRequests(ctx, server)
	if err != nil {
		seen := make(map[string]struct{}, len(requests))
		for _, request := range requests {
			seen[request.ID] = struct{}{}
			if observeErr := r.observe(ctx, server, request); observeErr != nil {
				_ = r.finishSyncRun(runID, "partial", len(seen), observeErr.Error())
				return observeErr
			}
		}
		state := "failed"
		if len(seen) > 0 {
			state = "partial"
		}
		// A partial remote history is evidence only. In particular, do not call
		// markMissing: absent later pages cannot prove a remote deletion.
		_ = r.finishSyncRun(runID, state, len(seen), err.Error())
		return err
	}
	seen := make(map[string]struct{}, len(requests))
	for _, request := range requests {
		if err := ctx.Err(); err != nil {
			_ = r.finishSyncRun(runID, "partial", len(seen), err.Error())
			return err
		}
		seen[request.ID] = struct{}{}
		if err := r.observe(ctx, server, request); err != nil {
			_ = r.finishSyncRun(runID, "partial", len(seen), err.Error())
			return err
		}
	}
	if err := r.markMissing(server.ID, seen); err != nil {
		_ = r.finishSyncRun(runID, "failed", len(seen), err.Error())
		return err
	}
	return r.finishSyncRun(runID, "completed", len(seen), "")
}

func (r *SeerrReconciler) observe(ctx context.Context, server ExternalServer, request ExternalRequest) error {
	if request.ID == "" {
		return fmt.Errorf("seerr request missing id")
	}
	now := r.clock.Now()
	payload := request.Payload
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	fingerprintBytes := sha256.Sum256(append(append([]byte(request.ID+"\x00"+request.Status+"\x00"), payload...), []byte(request.UpdatedAt.UTC().Format(time.RFC3339))...))
	fingerprint := hex.EncodeToString(fingerprintBytes[:])
	linked := false
	err := r.repo.WithTx(func(tx *Repository) error {
		if _, err := tx.exec().Exec(`INSERT INTO fulfillment_external_request_snapshots(server_id, request_id, media_id, user_id, status, updated_at, fingerprint, observed_at, payload)
			VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT(server_id, request_id, fingerprint) DO NOTHING`, server.ID, request.ID, request.MediaID, request.UserID, request.Status, nullTimeString(request.UpdatedAt), fingerprint, fmtTime(now), string(payload)); err != nil {
			return err
		}
		var link ExternalLink
		err := tx.exec().QueryRow(`SELECT id, intent_id, media_id FROM fulfillment_external_links WHERE server_id=? AND request_id=?`, server.ID, request.ID).Scan(&link.ID, &link.IntentID, &link.MediaID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		hasLink := err == nil

		var intent *Intent
		if request.MediaType == "movie" && request.TMDbID > 0 {
			intent, err = tx.GetIntentByExternalKey(MediaTypeMovie, fmt.Sprintf("tmdb:%d", request.TMDbID))
			if errors.Is(err, ErrNotFound) {
				intent = nil // Snapshot unknown media; never create an intent from remote history.
			} else if err != nil {
				return err
			}
		}
		mediaMismatch := link.MediaID != "" && request.MediaID != "" && link.MediaID != request.MediaID
		if hasLink && (intent == nil || link.IntentID != intent.ID || mediaMismatch) {
			_, err := tx.exec().Exec(`UPDATE fulfillment_external_links SET last_sync_at=? WHERE id=?`, fmtTime(now), link.ID)
			if err != nil {
				return err
			}
			return tx.recordDivergence(link.ID, "request_id_reused", "Remote request ID identifies different media or intent; original link was retained", now)
		}
		if intent == nil {
			return nil
		}
		linked = true
		linkID := link.ID
		if !hasLink {
			link = ExternalLink{IntentID: intent.ID, ServerID: server.ID, Source: "seerr", RequestID: request.ID, MediaID: request.MediaID, UserID: request.UserID, UserDisplayName: request.UserDisplayName, URL: request.URL, RemoteStatus: request.Status, RemoteUpdatedAt: request.UpdatedAt, LastSeenAt: now, LastSyncAt: now, SnapshotFingerprint: fingerprint}
			if err := tx.CreateExternalLink(&link); err != nil {
				return err
			}
			linkID = link.ID
		} else if _, err := tx.exec().Exec(`UPDATE fulfillment_external_links SET media_id=?, user_id=?, user_display_name=?, url=?, remote_status=?, remote_updated_at=?, last_seen_at=?, last_sync_at=?, snapshot_fingerprint=?, deleted_at=NULL WHERE id=?`, request.MediaID, request.UserID, request.UserDisplayName, request.URL, request.Status, nullTimeString(request.UpdatedAt), fmtTime(now), fmtTime(now), fingerprint, linkID); err != nil {
			return err
		}
		if err := tx.resolveDivergence(linkID, "request_id_reused", now); err != nil {
			return err
		}
		if err := tx.resolveDivergence(linkID, "remote_request_missing", now); err != nil {
			return err
		}
		return tx.reconcileStatusDivergence(linkID, intent, request.Status, now)
	})
	if err != nil {
		return err
	}
	if linked {
		// Keep the remote portal truthful: propagate ArrGo's verified progress
		// without downgrading anything Seerr already reports.
		return r.pushMediaStatusIfBehind(ctx, server, request)
	}
	return nil
}

// pushMediaStatusIfBehind moves the Seerr media status forward only (processing
// while downloading, available once imported) and records a divergence instead
// of failing the sync run when the write fails.
func (r *SeerrReconciler) pushMediaStatusIfBehind(ctx context.Context, server ExternalServer, request ExternalRequest) error {
	writer, ok := r.client.(ExternalStatusWriter)
	if !ok {
		return nil
	}
	link, err := r.repo.ExternalLinkByServerRequest(server.ID, request.ID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	intent, err := r.repo.GetIntent(link.IntentID)
	if err != nil {
		return err
	}
	target, targetRank := mediaStatusTarget(intent.State)
	if target == "" {
		return nil
	}
	currentRank, is4k := mediaStatusRankFromPayload(request.Payload)
	if currentRank >= targetRank {
		return nil
	}
	now := r.clock.Now()
	if err := writer.UpdateMediaStatus(ctx, server, link.MediaID, target, is4k); err != nil {
		_ = r.repo.recordDivergence(link.ID, "seerr_status_push_failed", "could not update Seerr media status: "+err.Error(), now)
		return nil
	}
	return r.repo.resolveDivergence(link.ID, "seerr_status_push_failed", now)
}

// mediaStatusTarget maps local intent progress to a Seerr media status name
// and its rank. Only forward moves are ever pushed.
func mediaStatusTarget(state IntentState) (string, int) {
	switch state {
	case IntentFulfilled:
		return "available", 5
	case IntentAttempting:
		return "processing", 3
	}
	return "", 0
}

// mediaStatusRankFromPayload reads the Seerr request payload's media status
// (respecting the 4K variant) as a rank: 1 unknown, 2 pending, 3 processing,
// 4 partially available, 5 available. Anything later is treated as available.
func mediaStatusRankFromPayload(payload json.RawMessage) (int, bool) {
	var parsed struct {
		Is4k  bool `json:"is4k"`
		Media struct {
			Status   json.RawMessage `json:"status"`
			Status4k json.RawMessage `json:"status4k"`
		} `json:"media"`
	}
	if json.Unmarshal(payload, &parsed) != nil {
		return 1, false
	}
	rank := mediaStatusRank(parsed.Media.Status)
	if parsed.Is4k {
		rank = mediaStatusRank(parsed.Media.Status4k)
	}
	return rank, parsed.Is4k
}

func mediaStatusRank(value json.RawMessage) int {
	var n int
	if json.Unmarshal(value, &n) != nil || n < 1 {
		return 1
	}
	if n > 5 {
		return 5
	}
	return n
}

func (r *Repository) reconcileStatusDivergence(linkID int64, intent *Intent, remoteStatus string, now time.Time) error {
	localAvailable := intent.State == IntentFulfilled
	remoteAvailable := remoteStatus == "available"
	if localAvailable == remoteAvailable {
		if err := r.resolveDivergence(linkID, "remote_available_conflicts_local", now); err != nil {
			return err
		}
		return r.resolveDivergence(linkID, "verified_local_truth_conflicts_remote", now)
	}
	if localAvailable {
		if err := r.resolveDivergence(linkID, "remote_available_conflicts_local", now); err != nil {
			return err
		}
		return r.recordDivergence(linkID, "verified_local_truth_conflicts_remote", "ArrGo has a verified import; remote status was retained as evidence", now)
	}
	if err := r.resolveDivergence(linkID, "verified_local_truth_conflicts_remote", now); err != nil {
		return err
	}
	return r.recordDivergence(linkID, "remote_available_conflicts_local", "Remote status reports available before ArrGo has a verified import", now)
}

func (r *SeerrReconciler) markMissing(serverID int64, seen map[string]struct{}) error {
	rows, err := r.repo.exec().Query(`SELECT id, request_id FROM fulfillment_external_links WHERE server_id=? AND deleted_at IS NULL`, serverID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var requestID string
		if err := rows.Scan(&id, &requestID); err != nil {
			return err
		}
		if _, ok := seen[requestID]; !ok {
			now := r.clock.Now()
			if _, err := r.repo.exec().Exec(`UPDATE fulfillment_external_links SET deleted_at=?, last_sync_at=? WHERE id=?`, fmtTime(now), fmtTime(now), id); err != nil {
				return err
			}
			if err := r.repo.recordDivergence(id, "remote_request_missing", "Request was absent from a completed remote snapshot", now); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

func (r *Repository) recordDivergence(linkID int64, code, detail string, now time.Time) error {
	var existing int
	err := r.exec().QueryRow(`SELECT COUNT(*) FROM fulfillment_external_divergences WHERE link_id=? AND code=? AND resolved_at IS NULL`, linkID, code).Scan(&existing)
	if err != nil {
		return err
	}
	if existing > 0 {
		return nil
	}
	_, err = r.exec().Exec(`INSERT INTO fulfillment_external_divergences(link_id, code, detail, detected_at) VALUES (?,?,?,?)`, linkID, code, detail, fmtTime(now))
	return err
}

func (r *Repository) resolveDivergence(linkID int64, code string, now time.Time) error {
	_, err := r.exec().Exec(`UPDATE fulfillment_external_divergences SET resolved_at=? WHERE link_id=? AND code=? AND resolved_at IS NULL`, fmtTime(now), linkID, code)
	return err
}

func (r *SeerrReconciler) createSyncRun(serverID int64, started time.Time) (int64, error) {
	result, err := r.repo.exec().Exec(`INSERT INTO fulfillment_external_sync_runs(server_id, started_at, state) VALUES (?,?,?)`, serverID, fmtTime(started), "running")
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}
func (r *SeerrReconciler) finishSyncRun(id int64, state string, seen int, message string) error {
	_, err := r.repo.exec().Exec(`UPDATE fulfillment_external_sync_runs SET finished_at=?, state=?, requests_seen=?, error=? WHERE id=?`, fmtTime(r.clock.Now()), state, seen, message, id)
	return err
}

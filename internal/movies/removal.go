package movies

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"
	"github.com/theoneandonlyenx/arrgo/internal/subtitles"
)

// RemovalOptions deliberately keeps independently recoverable effects separate.
// Cancel never implies torrent deletion, and data deletion never implies record
// deletion. Seerr cancellation remains a separate remote effect.
type RemovalOptions struct {
	CancelSeerrRequest bool `json:"cancelSeerrRequest"`
	CancelFulfillment  bool `json:"cancelFulfillment"`
	Unmonitor          bool `json:"unmonitor"`
	StopAttempt        bool `json:"stopAttempt"`
	DeletePartialData  bool `json:"deletePartialData"`
	DeleteLibraryFile  bool `json:"deleteLibraryFile"`
	TombstoneMovie     bool `json:"tombstoneMovie"`
}

type RemovalEffect struct {
	Effect string `json:"effect"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

type RemovalOperation struct {
	ID                int64           `json:"id"`
	MovieID           int             `json:"movieId"`
	MovieRevision     int             `json:"movieRevision"`
	IntentID          int64           `json:"intentId,omitempty"`
	IntentVersion     int             `json:"intentVersion,omitempty"`
	ConfirmationToken string          `json:"confirmationToken,omitempty"`
	Options           RemovalOptions  `json:"options"`
	State             string          `json:"state"`
	Effects           []RemovalEffect `json:"effects"`
	CreatedAt         time.Time       `json:"createdAt"`
	UpdatedAt         time.Time       `json:"updatedAt"`
}

type RemovalService struct {
	repo      *Repository
	fulfill   *fulfillment.Repository
	engine    *fulfillment.Engine
	client    downloader.Client
	clock     fulfillment.Clock
	scheduler *fulfillment.Scheduler
	remote    ExternalRequestCanceller
	subs      SubtitleRemoval
	notifier  Notifier
}

// SubtitleRemoval is optional; removal works without it.
type SubtitleRemoval interface {
	OwnerMedia(ownerKind string, ownerID int64) ([]subtitles.MediaStatus, error)
	QueueRemoval(id int64, actor string) error
}

// ExternalRequestCanceller deliberately exposes no Seerr-specific HTTP or configuration types.
type ExternalRequestCanceller interface {
	ListRequests(context.Context, fulfillment.ExternalServer) ([]fulfillment.ExternalRequest, error)
	CancelRequest(context.Context, fulfillment.ExternalServer, string) error
	DeleteMedia(context.Context, fulfillment.ExternalServer, string) error
}

type externalCancellationAction struct {
	ID        int64
	LinkID    int64
	ServerID  int64
	ServerKey string
	BaseURL   string
	RequestID string
	MediaID   string
	State     string
	Attempts  int
}

func NewRemovalService(repo *Repository, engine *fulfillment.Engine, client downloader.Client, clock fulfillment.Clock) (*RemovalService, error) {
	if repo == nil || engine == nil || clock == nil {
		return nil, fmt.Errorf("new movie removal service: repository, engine, and clock are required")
	}
	return &RemovalService{repo: repo, fulfill: fulfillment.NewRepository(repo.db.DB), engine: engine, client: client, clock: clock}, nil
}

func removalEffects(options RemovalOptions) []string {
	var effects []string
	if options.CancelSeerrRequest {
		effects = append(effects, "cancel_seerr_request")
	}
	if options.CancelFulfillment {
		effects = append(effects, "cancel_fulfillment")
	}
	if options.Unmonitor {
		effects = append(effects, "unmonitor")
	}
	if options.StopAttempt {
		effects = append(effects, "stop_attempt")
	}
	if options.DeletePartialData {
		effects = append(effects, "delete_partial_data")
	}
	if options.DeleteLibraryFile {
		effects = append(effects, "delete_library_file")
	}
	if options.TombstoneMovie {
		effects = append(effects, "tombstone_movie")
	}
	return effects
}

// ConfigureSubtitleRemoval makes deleting a library file also queue removal of its subtitle sidecars.
func (s *RemovalService) ConfigureSubtitleRemoval(subs SubtitleRemoval) { s.subs = subs }

func (s *RemovalService) ConfigureExternalRequestCancellation(scheduler *fulfillment.Scheduler, remote ExternalRequestCanceller) {
	s.scheduler, s.remote = scheduler, remote
	if scheduler != nil {
		scheduler.RegisterHandler(fulfillment.WorkKindSeerrCancellation, func(ctx context.Context, item *fulfillment.WorkItem) error {
			var payload struct {
				OperationID int64 `json:"operationId"`
			}
			if err := json.Unmarshal(item.Payload, &payload); err != nil || payload.OperationID == 0 {
				return fmt.Errorf("invalid Seerr cancellation work payload")
			}
			op, err := s.operation(payload.OperationID)
			if err != nil {
				return err
			}
			result, err := s.Execute(ctx, op.ID, op.ConfirmationToken)
			if err != nil {
				return err
			}
			if result.State == "pending_remote" {
				return fmt.Errorf("removal is still waiting on %s", waitingOn(result))
			}
			return nil
		})
	}
}

func (s *RemovalService) Preview(movieID int, options RemovalOptions) (*RemovalOperation, error) {
	if len(removalEffects(options)) == 0 {
		return nil, fmt.Errorf("select at least one removal effect")
	}
	movie, err := s.repo.Get(movieID)
	if err != nil || movie == nil {
		return nil, fmt.Errorf("movie not found")
	}
	op := &RemovalOperation{MovieID: movie.ID, MovieRevision: movie.RemovalRevision, Options: options, State: "preview", CreatedAt: s.clock.Now(), UpdatedAt: s.clock.Now()}
	if movie.FulfillmentIntentID != 0 {
		intent, err := s.fulfill.GetIntent(movie.FulfillmentIntentID)
		if err != nil {
			return nil, err
		}
		op.IntentID, op.IntentVersion = intent.ID, intent.PolicyVersion
	}
	buf := make([]byte, 20)
	if _, err := rand.Read(buf); err != nil {
		return nil, fmt.Errorf("removal token: %w", err)
	}
	op.ConfirmationToken = hex.EncodeToString(buf)
	b, _ := json.Marshal(options)
	tx, err := s.repo.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO movie_removal_operations(movie_id,intent_id,movie_revision,intent_version,confirmation_token,options,state,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?)`, op.MovieID, nullableInt64(op.IntentID), op.MovieRevision, op.IntentVersion, op.ConfirmationToken, string(b), op.State, nullableTime(op.CreatedAt), nullableTime(op.UpdatedAt))
	if err != nil {
		return nil, err
	}
	op.ID, _ = res.LastInsertId()
	for _, effect := range removalEffects(options) {
		if _, err := tx.Exec(`INSERT INTO movie_removal_effects(operation_id,effect,state,updated_at) VALUES (?,?,?,?)`, op.ID, effect, "pending", nullableTime(op.CreatedAt)); err != nil {
			return nil, err
		}
		op.Effects = append(op.Effects, RemovalEffect{Effect: effect, State: "pending"})
	}
	if options.CancelSeerrRequest && op.IntentID != 0 {
		links, err := tx.Query(`SELECT l.id,l.server_id,l.request_id,l.media_id,s.server_key,s.base_url
			FROM fulfillment_external_links l
			JOIN fulfillment_external_servers s ON s.id=l.server_id
			WHERE l.intent_id=? AND l.source='seerr' AND l.deleted_at IS NULL
			ORDER BY l.id`, op.IntentID)
		if err != nil {
			return nil, err
		}
		for links.Next() {
			var action externalCancellationAction
			if err := links.Scan(&action.LinkID, &action.ServerID, &action.RequestID, &action.MediaID, &action.ServerKey, &action.BaseURL); err != nil {
				links.Close()
				return nil, err
			}
			if _, err := tx.Exec(`INSERT INTO fulfillment_external_cancellation_actions(removal_operation_id,external_link_id,server_id,server_key,base_url,request_id,media_id,state,created_at,updated_at) VALUES (?,?,?,?,?,?,?,'pending',?,?)`, op.ID, action.LinkID, action.ServerID, action.ServerKey, action.BaseURL, action.RequestID, action.MediaID, nullableTime(op.CreatedAt), nullableTime(op.CreatedAt)); err != nil {
				links.Close()
				return nil, err
			}
		}
		if err := links.Close(); err != nil {
			return nil, err
		}
		if err := links.Err(); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return op, nil
}

func (s *RemovalService) Execute(ctx context.Context, id int64, token string) (*RemovalOperation, error) {
	op, err := s.operation(id)
	if err != nil {
		return nil, err
	}
	if token == "" || token != op.ConfirmationToken {
		return nil, fmt.Errorf("removal confirmation is invalid")
	}
	if op.State == "completed" || op.State == "superseded" {
		return op, nil
	}
	movie, err := s.repo.Get(op.MovieID)
	if err != nil {
		return nil, err
	}
	if movie == nil && !s.canRetryAfterTombstone(op) {
		return nil, fmt.Errorf("movie no longer has an active record")
	}
	if op.State == "preview" && (movie == nil || movie.RemovalRevision != op.MovieRevision) {
		return nil, fmt.Errorf("removal preview is stale")
	}
	if op.IntentID != 0 {
		intent, err := s.fulfill.GetIntent(op.IntentID)
		if err != nil {
			return nil, err
		}
		if op.State == "preview" && intent.PolicyVersion != op.IntentVersion {
			return nil, fmt.Errorf("removal preview is stale")
		}
		if superseded, err := s.superseded(op, movie); err != nil {
			return nil, err
		} else if superseded {
			return s.supersede(op)
		}
		if fencesImports(op.Options) {
			if err := s.fulfill.FenceImport(intent.ID, op.ID, s.clock.Now()); err != nil {
				return nil, err
			}
		}
	}
	if op.State == "preview" {
		if _, err := s.repo.db.Exec(`UPDATE movie_removal_operations SET state=?,updated_at=? WHERE id=?`, "executing", nullableTime(s.clock.Now()), op.ID); err != nil {
			return nil, err
		}
		op.State = "executing"
	}
	for _, effect := range op.Effects {
		if effect.State == "complete" {
			continue
		}
		deleted := s.libraryFilesOf(op, effect.Effect)
		state, detail := s.apply(ctx, op, movie, effect.Effect)
		if state == "complete" {
			s.notifyRemoval(op, movie, effect.Effect, deleted)
		}
		if _, err := s.repo.db.Exec(`UPDATE movie_removal_effects SET state=?,detail=?,updated_at=? WHERE operation_id=? AND effect=?`, state, detail, nullableTime(s.clock.Now()), op.ID, effect.Effect); err != nil {
			return nil, err
		}
	}
	result, err := s.operation(id)
	if err != nil {
		return nil, err
	}
	_, err = s.repo.db.Exec(`UPDATE movie_removal_operations SET state=?,updated_at=? WHERE id=?`, result.State, nullableTime(s.clock.Now()), id)
	if err == nil && result.State == "pending_remote" {
		s.scheduleRemoteRetry(op)
	}
	return result, err
}

func (s *RemovalService) apply(ctx context.Context, op *RemovalOperation, movie *Movie, effect string) (string, string) {
	switch effect {
	case "cancel_seerr_request":
		return s.cancelSeerr(ctx, op)
	case "cancel_fulfillment":
		if op.IntentID == 0 {
			return "complete", "no durable fulfillment intent"
		}
		if _, err := s.fulfill.CancelWorkForIntent(op.IntentID, s.clock.Now()); err != nil {
			return "blocked", err.Error()
		}
		attempts, err := s.fulfill.ListAttemptsByIntent(op.IntentID)
		if err != nil {
			return "blocked", err.Error()
		}
		for _, attempt := range attempts {
			if !fulfillment.IsTerminal(attempt.State.State()) && attempt.State != fulfillment.AttemptVerified {
				if _, _, err := s.engine.ApplyAttemptTransition(fulfillment.TransitionCommand{EntityID: attempt.ID, To: fulfillment.AttemptCancelled.State(), Reason: fulfillment.ReasonAttemptCancelledUser, Actor: fulfillment.Actor("user:removal"), IdempotencyKey: fmt.Sprintf("removal:%d:cancel:attempt:%d", op.ID, attempt.ID)}); err != nil {
					return "blocked", err.Error()
				}
			}
		}
		intent, err := s.fulfill.GetIntent(op.IntentID)
		if err != nil {
			return "blocked", err.Error()
		}
		if intent.State != fulfillment.IntentCancelled && intent.State != fulfillment.IntentFulfilled {
			if _, _, err := s.engine.ApplyIntentTransition(fulfillment.TransitionCommand{EntityID: intent.ID, To: fulfillment.IntentCancelled.State(), Reason: fulfillment.ReasonCancelledByUser, Actor: fulfillment.Actor("user:removal"), IdempotencyKey: fmt.Sprintf("removal:%d:cancel", op.ID)}); err != nil {
				return "blocked", err.Error()
			}
		}
		return "complete", "fulfillment cancelled; downloader data unchanged"
	case "unmonitor":
		movie.Monitored = false
		if err := s.repo.Update(movie); err != nil {
			return "blocked", err.Error()
		}
		if op.IntentID != 0 {
			intent, err := s.fulfill.GetIntent(op.IntentID)
			if err != nil {
				return "blocked", err.Error()
			}
			intent.Monitored = false
			if err := s.fulfill.UpdateIntent(intent); err != nil {
				return "blocked", err.Error()
			}
			if err := s.fulfill.PauseAutomation(intent.ID, fulfillment.Actor("user:removal"), "unmonitored_by_user", s.clock.Now()); err != nil {
				return "blocked", err.Error()
			}
		}
		return "complete", "future automation paused"
	case "stop_attempt", "delete_partial_data":
		if s.client == nil {
			return "pending_remote", "downloader is not configured"
		}
		if op.IntentID == 0 {
			return "complete", "no durable download attempt"
		}
		attempts, err := s.fulfill.ListAttemptsByIntent(op.IntentID)
		if err != nil {
			return "blocked", err.Error()
		}
		for _, attempt := range attempts {
			if attempt.DownloaderHash == "" || fulfillment.IsTerminal(attempt.State.State()) {
				continue
			}
			if captured, err := s.captured(op, attempt.ID); err != nil {
				return "blocked", err.Error()
			} else if !captured {
				continue
			}
			if effect == "stop_attempt" {
				err = s.client.Pause(ctx, attempt.DownloaderHash)
			} else {
				err = fulfillment.SafeRemove(ctx, s.fulfill, s.client, attempt.ID, true)
			}
			if err == nil || downloader.KindOf(err) == downloader.ErrKindNotFound {
				continue
			}
			if downloader.KindOf(err) == downloader.ErrKindUnavailable {
				return "pending_remote", err.Error()
			}
			return "blocked", err.Error()
		}
		if effect == "stop_attempt" {
			return "complete", "downloader attempts paused"
		}
		return "complete", "torrent records and partial data removed"
	case "delete_library_file":
		if op.IntentID == 0 {
			return "complete", "no imported library file"
		}
		files, err := s.fulfill.ListImportedMediaFiles()
		if err != nil {
			return "blocked", err.Error()
		}
		var removed, sources []string
		for _, file := range files {
			if file.IntentID != op.IntentID {
				continue
			}
			path := filepath.Clean(file.Path)
			if !filepath.IsAbs(path) {
				return "blocked", "refusing relative imported-media path"
			}
			if err := s.queueSubtitleRemoval(movie.ID, path, filepath.Clean(file.SourcePath)); err != nil {
				return "blocked", err.Error()
			}
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return "blocked", err.Error()
			}
			if err := s.fulfill.MarkImportedMediaRemoved(file.ID, op.ID, s.clock.Now()); err != nil {
				return "blocked", err.Error()
			}
			removed = append(removed, path)
			if source := filepath.Clean(file.SourcePath); filepath.IsAbs(source) && source != path {
				sources = append(sources, source)
			}
		}
		if movie.RootFolderPath != "" {
			for _, path := range removed {
				if err := fulfillment.RemoveTitleFolder(movie.RootFolderPath, path); err != nil {
					return "blocked", err.Error()
				}
			}
		}
		// The finished download is usually a hardlink of the library file, so
		// the space only comes back once the torrent and its data go too.
		if s.client == nil {
			return "complete", "library files deleted; no downloader configured, so its copy stays"
		}
		kept, state, detail := s.removeDownloads(ctx, op)
		if state != "" {
			return state, detail
		}
		if kept > 0 {
			return "complete", "library files deleted; a download shared with another title was kept"
		}
		// A download the downloader no longer tracks is still on disk; with no
		// torrent left to seed it, delete it directly.
		for _, source := range sources {
			if err := os.Remove(source); err != nil && !errors.Is(err, os.ErrNotExist) {
				return "blocked", err.Error()
			}
		}
		return "complete", "library files, torrents and downloaded data deleted"
	case "tombstone_movie":
		if err := s.repo.Tombstone(movie.ID, s.clock.Now()); err != nil {
			return "blocked", err.Error()
		}
		return "complete", "movie record tombstoned; history retained"
	default:
		return "blocked", "unknown removal effect"
	}
}

// removeDownloads deletes every torrent the intent used, with its data. It
// returns how many were kept because another title still uses them, or a
// non-empty state when the effect cannot complete yet.
func (s *RemovalService) removeDownloads(ctx context.Context, op *RemovalOperation) (kept int, state, detail string) {
	attempts, err := s.fulfill.ListAttemptsByIntent(op.IntentID)
	if err != nil {
		return 0, "blocked", err.Error()
	}
	seen := map[string]bool{}
	for _, attempt := range attempts {
		if attempt.DownloaderHash == "" || seen[attempt.DownloaderHash] {
			continue
		}
		if captured, err := s.captured(op, attempt.ID); err != nil {
			return kept, "blocked", err.Error()
		} else if !captured {
			continue
		}
		seen[attempt.DownloaderHash] = true
		err := fulfillment.RemoveReleasedDownload(ctx, s.fulfill, s.client, attempt.ID, map[int64]bool{op.IntentID: true})
		switch {
		case err == nil, downloader.KindOf(err) == downloader.ErrKindNotFound:
		case errors.Is(err, fulfillment.ErrProtectedMedia):
			kept++
		case downloader.KindOf(err) == downloader.ErrKindUnavailable:
			return kept, "pending_remote", err.Error()
		default:
			return kept, "blocked", err.Error()
		}
	}
	return kept, "", ""
}

func (s *RemovalService) queueSubtitleRemoval(movieID int, paths ...string) error {
	if s.subs == nil {
		return nil
	}
	media, err := s.subs.OwnerMedia("movie", int64(movieID))
	if err != nil {
		return err
	}
	for _, status := range media {
		if !slices.Contains(paths, filepath.Clean(status.Media.Path)) {
			continue
		}
		for _, file := range status.Files {
			if file.State != "active" && file.State != "staged" {
				continue
			}
			if err := s.subs.QueueRemoval(file.ID, "user:removal"); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *RemovalService) cancelSeerr(ctx context.Context, op *RemovalOperation) (string, string) {
	actions, err := s.cancellationActions(op.ID)
	if err != nil {
		return "blocked", err.Error()
	}
	if len(actions) == 0 {
		return "complete", "no active Seerr request link"
	}
	if s.remote == nil {
		return "pending_remote", "Seerr cancellation is not configured"
	}
	begun := false
	for _, action := range actions {
		if action.State == "confirmed" {
			continue
		}
		// The read, delete and confirming read are one rate-limited operation;
		// gating each call would always rate-limit the delete.
		if client, ok := s.remote.(fulfillment.ExternalOperationClient); ok && !begun {
			if ctx, err = client.BeginOperation(ctx); err != nil {
				return s.recordCancellationError(action, err)
			}
			begun = true
		}
		server := fulfillment.ExternalServer{ID: action.ServerID, Source: "seerr", ServerKey: action.ServerKey, BaseURL: action.BaseURL}
		requests, err := s.remote.ListRequests(ctx, server)
		if err != nil {
			return s.recordCancellationError(action, err)
		}
		var found *fulfillment.ExternalRequest
		for i := range requests {
			if requests[i].ID == action.RequestID {
				found = &requests[i]
				break
			}
		}
		if found == nil {
			if err := s.updateCancellationAction(action.ID, "confirmed", "", true); err != nil {
				return "blocked", err.Error()
			}
			continue
		}
		if action.MediaID != "" && found.MediaID != "" && found.MediaID != action.MediaID {
			_ = s.updateCancellationAction(action.ID, "failed", "request ID now identifies different media", false)
			return "blocked", "Seerr request ID was reused; remote cancellation was not sent"
		}
		// Clearing the media item also drops its requests and lets the title
		// be requested again; a bare request delete leaves it marked available.
		mediaID := action.MediaID
		if mediaID == "" {
			mediaID = found.MediaID
		}
		if mediaID != "" {
			err = s.remote.DeleteMedia(ctx, server, mediaID)
		} else {
			err = s.remote.CancelRequest(ctx, server, action.RequestID)
		}
		if err != nil && fulfillment.ExternalRequestKindOf(err) != fulfillment.ExternalRequestNotFound {
			return s.recordCancellationError(action, err)
		}
		requests, err = s.remote.ListRequests(ctx, server)
		if err != nil {
			return s.recordCancellationError(action, err)
		}
		for _, request := range requests {
			if request.ID == action.RequestID {
				return s.recordCancellationError(action, &fulfillment.ExternalRequestError{Kind: fulfillment.ExternalRequestUnavailable, Op: "reconcile", Err: fmt.Errorf("remote deletion not yet visible")})
			}
		}
		if err := s.updateCancellationAction(action.ID, "confirmed", "", true); err != nil {
			return "blocked", err.Error()
		}
	}
	return "complete", "Seerr request cancellation confirmed by reconciliation"
}

func (s *RemovalService) recordCancellationError(action externalCancellationAction, err error) (string, string) {
	kind := fulfillment.ExternalRequestKindOf(err)
	if kind == fulfillment.ExternalRequestUnauthorized || kind == fulfillment.ExternalRequestRejected || kind == fulfillment.ExternalRequestMalformed {
		_ = s.updateCancellationAction(action.ID, "failed", err.Error(), false)
		return "blocked", err.Error()
	}
	_ = s.updateCancellationAction(action.ID, "pending", err.Error(), false)
	return "pending_remote", err.Error()
}

func (s *RemovalService) cancellationActions(operationID int64) ([]externalCancellationAction, error) {
	rows, err := s.repo.db.Query(`SELECT id,external_link_id,server_id,server_key,base_url,request_id,media_id,state,attempts FROM fulfillment_external_cancellation_actions WHERE removal_operation_id=? ORDER BY id`, operationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var actions []externalCancellationAction
	for rows.Next() {
		var action externalCancellationAction
		if err := rows.Scan(&action.ID, &action.LinkID, &action.ServerID, &action.ServerKey, &action.BaseURL, &action.RequestID, &action.MediaID, &action.State, &action.Attempts); err != nil {
			return nil, err
		}
		actions = append(actions, action)
	}
	return actions, rows.Err()
}

func (s *RemovalService) updateCancellationAction(id int64, state, detail string, confirmed bool) error {
	var confirmedAt any
	var nextAttemptAt any
	if confirmed {
		confirmedAt = nullableTime(s.clock.Now())
	} else if state == "pending" {
		nextAttemptAt = nullableTime(s.clock.Now())
	}
	_, err := s.repo.db.Exec(`UPDATE fulfillment_external_cancellation_actions SET state=?,attempts=attempts+1,next_attempt_at=CASE WHEN ? IS NULL THEN next_attempt_at ELSE ? END,last_error=?,confirmed_at=COALESCE(?,confirmed_at),updated_at=? WHERE id=?`, state, nextAttemptAt, nextAttemptAt, detail, confirmedAt, nullableTime(s.clock.Now()), id)
	return err
}

func (s *RemovalService) scheduleRemoteRetry(op *RemovalOperation) {
	if s.scheduler == nil || op.IntentID == 0 {
		return
	}
	payload, _ := json.Marshal(struct {
		OperationID int64 `json:"operationId"`
	}{op.ID})
	_, err := s.scheduler.Enqueue(fulfillment.WorkKindSeerrCancellation, op.IntentID, payload, s.clock.Now(), 6)
	if err != nil && !errors.Is(err, fulfillment.ErrDuplicate) {
		return
	}
}

func (s *RemovalService) operation(id int64) (*RemovalOperation, error) {
	var op RemovalOperation
	var options string
	var intent sql.NullInt64
	var created, updated string
	err := s.repo.db.QueryRow(`SELECT id,movie_id,intent_id,movie_revision,intent_version,confirmation_token,options,state,created_at,updated_at FROM movie_removal_operations WHERE id=?`, id).Scan(&op.ID, &op.MovieID, &intent, &op.MovieRevision, &op.IntentVersion, &op.ConfirmationToken, &options, &op.State, &created, &updated)
	if err != nil {
		return nil, err
	}
	op.IntentID = intent.Int64
	if err := json.Unmarshal([]byte(options), &op.Options); err != nil {
		return nil, err
	}
	op.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return nil, err
	}
	op.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated)
	if err != nil {
		return nil, err
	}
	rows, err := s.repo.db.Query(`SELECT effect,state,detail FROM movie_removal_effects WHERE operation_id=? ORDER BY CASE effect WHEN 'unmonitor' THEN 1 WHEN 'stop_attempt' THEN 2 WHEN 'delete_partial_data' THEN 3 WHEN 'delete_library_file' THEN 4 WHEN 'cancel_fulfillment' THEN 5 WHEN 'cancel_seerr_request' THEN 6 WHEN 'tombstone_movie' THEN 7 END`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	allComplete := true
	pendingRemote := false
	for rows.Next() {
		var e RemovalEffect
		if err := rows.Scan(&e.Effect, &e.State, &e.Detail); err != nil {
			return nil, err
		}
		op.Effects = append(op.Effects, e)
		allComplete = allComplete && e.State == "complete"
		pendingRemote = pendingRemote || e.State == "pending_remote"
	}
	if op.State == "preview" || op.State == "superseded" {
		return &op, rows.Err()
	}
	if allComplete {
		op.State = "completed"
	} else if pendingRemote {
		op.State = "pending_remote"
	} else {
		op.State = "executing"
	}
	return &op, rows.Err()
}

func fencesImports(options RemovalOptions) bool {
	return options.CancelFulfillment || options.DeleteLibraryFile || options.TombstoneMovie
}

// superseded reports whether the movie was requested or monitored again after
// this removal started. Re-requesting lifts the removal's import fence and
// re-monitors the movie, so a retry from then on would fence, cancel or delete
// the new request's downloads and files.
func (s *RemovalService) superseded(op *RemovalOperation, movie *Movie) (bool, error) {
	if op.State == "preview" || op.IntentID == 0 {
		return false, nil
	}
	if fencesImports(op.Options) {
		var owner int64
		err := s.repo.db.QueryRow(`SELECT removal_operation_id FROM fulfillment_import_fences WHERE intent_id=?`, op.IntentID).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		if err != nil {
			return false, fmt.Errorf("read import fence: %w", err)
		}
		// An older removal may still hold the fence; a newer one means the fence
		// was lifted and placed again after this removal ran.
		if owner > op.ID {
			return true, nil
		}
	}
	for _, effect := range op.Effects {
		if effect.Effect == "unmonitor" && effect.State == "complete" && movie != nil && movie.Monitored {
			return true, nil
		}
	}
	return false, nil
}

// supersede abandons every effect not yet done; nothing more is removed.
func (s *RemovalService) supersede(op *RemovalOperation) (*RemovalOperation, error) {
	now := nullableTime(s.clock.Now())
	if _, err := s.repo.db.Exec(`UPDATE movie_removal_effects SET state='superseded',detail=?,updated_at=? WHERE operation_id=? AND state!='complete'`, "the movie was requested again, so this removal stopped", now, op.ID); err != nil {
		return nil, fmt.Errorf("supersede removal: %w", err)
	}
	if _, err := s.repo.db.Exec(`UPDATE movie_removal_operations SET state='superseded',updated_at=? WHERE id=?`, now, op.ID); err != nil {
		return nil, fmt.Errorf("supersede removal: %w", err)
	}
	return s.operation(op.ID)
}

// captured reports whether the attempt existed when the removal was previewed.
// Attempts created later belong to a newer request and are never touched.
// Attempts without a creation transition predate transition history.
func (s *RemovalService) captured(op *RemovalOperation, attemptID int64) (bool, error) {
	transitions, err := s.fulfill.ListTransitionsByEntity(fulfillment.EntityAttempt, attemptID)
	if err != nil {
		return false, err
	}
	// Transition times have whole-second precision.
	return len(transitions) == 0 || !transitions[0].CreatedAt.After(op.CreatedAt.Truncate(time.Second)), nil
}

// waitingOn names the service each unfinished remote effect still needs.
func waitingOn(op *RemovalOperation) string {
	var waiting []string
	for _, effect := range op.Effects {
		if effect.State != "pending_remote" {
			continue
		}
		service := "the downloader"
		if effect.Effect == "cancel_seerr_request" {
			service = "Seerr to confirm the cancellation"
		}
		waiting = append(waiting, fmt.Sprintf("%s for %s (%s)", service, effect.Effect, effect.Detail))
	}
	return strings.Join(waiting, "; ")
}

func (s *RemovalService) canRetryAfterTombstone(op *RemovalOperation) bool {
	for _, effect := range op.Effects {
		if effect.State != "complete" && effect.Effect != "cancel_seerr_request" {
			return false
		}
	}
	return true
}

func nullableInt64(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

// libraryFilesOf snapshots the files delete_library_file is about to remove.
func (s *RemovalService) libraryFilesOf(op *RemovalOperation, effect string) []notifications.FileInfo {
	if effect != "delete_library_file" || s.notifier == nil || op.IntentID == 0 {
		return nil
	}
	files, err := s.fulfill.ListImportedMediaFiles()
	if err != nil {
		return nil
	}
	var infos []notifications.FileInfo
	for _, f := range files {
		if f.IntentID == op.IntentID {
			infos = append(infos, notifications.FileInfo{ID: f.ID, Path: f.Path, SizeBytes: f.SizeBytes})
		}
	}
	return infos
}

// notifyRemoval runs after the effect committed; the operation id keeps a
// resumed operation from announcing the same removal twice.
func (s *RemovalService) notifyRemoval(op *RemovalOperation, movie *Movie, effect string, deleted []notifications.FileInfo) {
	if s.notifier == nil || movie == nil {
		return
	}
	payload := notificationPayload(movie)
	switch effect {
	case "delete_library_file":
		if len(deleted) == 0 {
			return
		}
		payload.Files = deleted
		payload.DeletedFiles = true
		payload.DedupKey = fmt.Sprintf("movie-file-delete:%d", op.ID)
		s.notifier.Notify(notifications.EventTypeMovieFileDelete, "Movie File Deleted", fmt.Sprintf("%s (%d) file deleted", movie.Title, movie.Year), payload)
	case "tombstone_movie":
		payload.DeletedFiles = op.Options.DeleteLibraryFile
		payload.DedupKey = fmt.Sprintf("movie-delete:%d", op.ID)
		s.notifier.Notify(notifications.EventTypeMovieDelete, "Movie Removed", fmt.Sprintf("%s (%d) was removed from the library", movie.Title, movie.Year), payload)
	}
}

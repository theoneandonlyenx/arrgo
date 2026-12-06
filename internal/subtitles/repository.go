package subtitles

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Repository struct{ db *sql.DB }

const libraryPathExpr = `COALESCE((SELECT im.path FROM fulfillment_imported_media_files im WHERE im.attempt_id=f.attempt_id AND im.source_path=f.path AND im.removed_at IS NULL ORDER BY im.id DESC LIMIT 1),f.path)`

func NewRepository(db *sql.DB) *Repository { return &Repository{db: db} }

func (r *Repository) CreateProfile(p *SubtitleProfile) error {
	NormalizeProfile(p)
	if err := ValidateProfile(*p); err != nil {
		return err
	}
	langs, _ := json.Marshal(p.Languages)
	kinds, _ := json.Marshal(p.Kinds)
	if p.Revision == 0 {
		p.Revision = 1
	}
	err := r.db.QueryRow(`INSERT INTO subtitle_profiles (name,enabled,languages,kinds,hearing_impaired,original_audio_aware,allow_fallback,cutoff_language,embedded_policy,monitored,revision,is_default) VALUES (?,?,?,?,?,?,?,?,?,?,?,NOT EXISTS(SELECT 1 FROM subtitle_profiles)) RETURNING id,is_default,created_at,updated_at`, p.Name, p.Enabled, langs, kinds, p.HearingImpaired, p.OriginalAudioAware, p.AllowFallback, p.CutoffLanguage, p.EmbeddedPolicy, p.Monitored, p.Revision).Scan(&p.ID, &p.IsDefault, &p.CreatedAt, &p.UpdatedAt)
	return err
}

func (r *Repository) ListProfiles() ([]SubtitleProfile, error) {
	rows, err := r.db.Query(`SELECT id,name,enabled,languages,kinds,hearing_impaired,original_audio_aware,allow_fallback,cutoff_language,embedded_policy,monitored,is_default,revision,created_at,updated_at FROM subtitle_profiles ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SubtitleProfile
	for rows.Next() {
		var p SubtitleProfile
		var langs, kinds string
		if err := rows.Scan(&p.ID, &p.Name, &p.Enabled, &langs, &kinds, &p.HearingImpaired, &p.OriginalAudioAware, &p.AllowFallback, &p.CutoffLanguage, &p.EmbeddedPolicy, &p.Monitored, &p.IsDefault, &p.Revision, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(langs), &p.Languages); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(kinds), &p.Kinds); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *Repository) GetProfile(id int) (*SubtitleProfile, error) {
	profiles, err := r.ListProfiles()
	if err != nil {
		return nil, err
	}
	for i := range profiles {
		if profiles[i].ID == id {
			return &profiles[i], nil
		}
	}
	return nil, sql.ErrNoRows
}

func (r *Repository) DefaultProfile() (*SubtitleProfile, error) {
	profiles, err := r.ListProfiles()
	if err != nil {
		return nil, err
	}
	for i := range profiles {
		if profiles[i].IsDefault {
			return &profiles[i], nil
		}
	}
	return nil, nil
}

func (r *Repository) SetDefaultProfile(id int) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE subtitle_profiles SET is_default=0 WHERE is_default=1 AND id<>?`, id); err != nil {
		return err
	}
	result, err := tx.Exec(`UPDATE subtitle_profiles SET is_default=1 WHERE id=?`, id)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

// promoteDefault keeps the invariant that any surviving profile set has exactly
// one default, so deleting the default never stops automatic subtitles.
func promoteDefault(tx subtitleTx) error {
	_, err := tx.Exec(`UPDATE subtitle_profiles SET is_default=1 WHERE id=(SELECT MIN(id) FROM subtitle_profiles) AND NOT EXISTS(SELECT 1 FROM subtitle_profiles WHERE is_default=1)`)
	return err
}

func (r *Repository) UpdateProfile(p *SubtitleProfile) error {
	NormalizeProfile(p)
	if err := ValidateProfile(*p); err != nil {
		return err
	}
	langs, _ := json.Marshal(p.Languages)
	kinds, _ := json.Marshal(p.Kinds)
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	err = tx.QueryRow(`UPDATE subtitle_profiles SET name=?,enabled=?,languages=?,kinds=?,hearing_impaired=?,original_audio_aware=?,allow_fallback=?,cutoff_language=?,embedded_policy=?,monitored=?,revision=revision+1,updated_at=CURRENT_TIMESTAMP WHERE id=? RETURNING revision,is_default,updated_at`, p.Name, p.Enabled, langs, kinds, p.HearingImpaired, p.OriginalAudioAware, p.AllowFallback, p.CutoffLanguage, p.EmbeddedPolicy, p.Monitored, p.ID).Scan(&p.Revision, &p.IsDefault, &p.UpdatedAt)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE subtitle_profile_assignments SET profile_revision=?,updated_at=CURRENT_TIMESTAMP WHERE profile_id=?`, p.Revision, p.ID); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT owner_kind,owner_id FROM subtitle_profile_assignments WHERE profile_id=? AND monitored=1`, p.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var ownerID int64
		if err := rows.Scan(&kind, &ownerID); err != nil {
			return err
		}
		if err := r.enqueueReconcileOps(tx, kind, ownerID, p.ID, p.Revision); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Repository) DeleteProfile(id int) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var one int
	err = tx.QueryRow(`SELECT 1 FROM subtitle_profile_assignments WHERE profile_id=? LIMIT 1`, id).Scan(&one)
	if err == nil {
		return ErrProfileInUse
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM subtitle_profiles WHERE id=?`, id); err != nil {
		return err
	}
	if err = promoteDefault(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Repository) DeleteProfileReassign(id, reassignTo int) error {
	if reassignTo <= 0 || id == reassignTo {
		return fmt.Errorf("invalid subtitle profile reassignment target")
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var toRevision int
	err = tx.QueryRow(`SELECT revision FROM subtitle_profiles WHERE id=?`, reassignTo).Scan(&toRevision)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE subtitle_profile_assignments SET profile_id=?,profile_revision=?,updated_at=CURRENT_TIMESTAMP WHERE profile_id=?`, reassignTo, toRevision, id); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT owner_kind,owner_id FROM subtitle_profile_assignments WHERE profile_id=? AND monitored=1`, reassignTo)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var ownerID int64
		if err := rows.Scan(&kind, &ownerID); err != nil {
			return err
		}
		if err := r.enqueueReconcileOps(tx, kind, ownerID, reassignTo, toRevision); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM subtitle_profiles WHERE id=?`, id); err != nil {
		return err
	}
	if err = promoteDefault(tx); err != nil {
		return err
	}
	return tx.Commit()
}
func (r *Repository) AssignProfile(a *ProfileAssignment) error {
	if a.OwnerID <= 0 || (a.OwnerKind != "movie" && a.OwnerKind != "show" && a.OwnerKind != "episode") || a.ProfileID <= 0 {
		return fmt.Errorf("invalid subtitle profile assignment")
	}
	p, err := r.GetProfile(a.ProfileID)
	if err != nil {
		return err
	}
	a.ProfileRevision = p.Revision
	return r.db.QueryRow(`INSERT INTO subtitle_profile_assignments (owner_kind,owner_id,profile_id,monitored,profile_revision) VALUES (?,?,?,?,?) ON CONFLICT(owner_kind,owner_id) DO UPDATE SET profile_id=excluded.profile_id,monitored=excluded.monitored,profile_revision=excluded.profile_revision,updated_at=CURRENT_TIMESTAMP RETURNING id`, a.OwnerKind, a.OwnerID, a.ProfileID, a.Monitored, a.ProfileRevision).Scan(&a.ID)
}

func (r *Repository) SetAssignmentMonitored(ownerKind string, ownerID int64, monitored bool) error {
	if ownerID <= 0 || (ownerKind != "movie" && ownerKind != "show" && ownerKind != "episode") {
		return fmt.Errorf("invalid subtitle profile assignment")
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE subtitle_profile_assignments SET monitored=?,updated_at=CURRENT_TIMESTAMP WHERE owner_kind=? AND owner_id=?`, monitored, ownerKind, ownerID)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrAssignmentNotFound
	}
	if !monitored {
		if err := r.cancelOwnerOps(tx, ownerKind, ownerID); err != nil {
			return err
		}
	} else {
		var profileID, revision int
		if err := tx.QueryRow(`SELECT profile_id,profile_revision FROM subtitle_profile_assignments WHERE owner_kind=? AND owner_id=?`, ownerKind, ownerID).Scan(&profileID, &revision); err != nil {
			return err
		}
		if err := r.enqueueReconcileOps(tx, ownerKind, ownerID, profileID, revision); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *Repository) mediaIDsForOwnerTx(conn subtitleTx, ownerKind string, ownerID int64) ([]int64, error) {
	var query string
	switch ownerKind {
	case "movie":
		query = `SELECT f.id FROM fulfillment_verified_media_files f JOIN fulfillment_intents i ON i.id=f.intent_id JOIN movies m ON m.tmdb_id=CAST(SUBSTR(i.external_key,6) AS INTEGER) WHERE m.id=? AND i.external_key NOT LIKE '%:%:%' ORDER BY f.id DESC`
	case "show":
		query = `SELECT f.id FROM fulfillment_verified_media_files f JOIN fulfillment_intents i ON i.id=f.intent_id JOIN shows s ON i.external_key LIKE ('tmdb:' || s.tmdb_id || ':%') WHERE s.id=? ORDER BY f.id DESC`
	case "episode":
		query = `SELECT f.id FROM fulfillment_verified_media_files f JOIN fulfillment_intents i ON i.id=f.intent_id JOIN episodes e ON i.external_key=('tmdb:' || (SELECT tmdb_id FROM shows WHERE id=e.show_id) || ':s' || printf('%02d',e.season_number) || 'e' || printf('%02d',e.episode_number)) WHERE e.id=? ORDER BY f.id DESC`
	default:
		return nil, fmt.Errorf("invalid subtitle owner")
	}
	rows, err := conn.Query(query, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *Repository) enqueueReconcileOps(conn subtitleTx, ownerKind string, ownerID int64, profileID, revision int) error {
	ids, err := r.mediaIDsForOwnerTx(conn, ownerKind, ownerID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := enqueueReconcileOp(conn, id, profileID, revision); err != nil {
			return err
		}
	}
	return nil
}

func enqueueReconcileOp(conn subtitleTx, mediaID int64, profileID, revision int) error {
	_, err := conn.Exec(`INSERT INTO subtitle_operations (verified_media_file_id,action,state,idempotency_key,next_action_at) VALUES (?,?,?,?,?) ON CONFLICT(idempotency_key) DO NOTHING`, mediaID, "search", string(OperationPending), fmt.Sprintf("subtitle-reconcile:%d:%d:%d", mediaID, profileID, revision), time.Now().UTC().Format(time.RFC3339))
	return err
}

// EnqueueReconcile schedules desired-state reconciliation for one media file
// against one profile revision. The idempotency key makes it a no-op once the
// operation for that revision exists.
func (r *Repository) EnqueueReconcile(mediaID int64, profileID, revision int) error {
	return enqueueReconcileOp(r.db, mediaID, profileID, revision)
}

// MediaIDs lists every verified media file, oldest first.
func (r *Repository) MediaIDs() ([]int64, error) {
	rows, err := r.db.Query(`SELECT id FROM fulfillment_verified_media_files ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *Repository) cancelOwnerOps(conn subtitleTx, ownerKind string, ownerID int64) error {
	ids, err := r.mediaIDsForOwnerTx(conn, ownerKind, ownerID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := conn.Exec(`UPDATE subtitle_operations SET state='cancelled',error_class='cancelled',error_message='subtitle monitoring disabled',updated_at=CURRENT_TIMESTAMP WHERE verified_media_file_id=? AND state IN ('pending','running')`, id); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repository) ListAssignments(ownerKind string, ownerID int64) ([]ProfileAssignment, error) {
	rows, err := r.db.Query(`SELECT id,owner_kind,owner_id,profile_id,monitored,profile_revision FROM subtitle_profile_assignments WHERE (?='' OR owner_kind=?) AND (?=0 OR owner_id=?) ORDER BY owner_kind,owner_id`, ownerKind, ownerKind, ownerID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProfileAssignment
	for rows.Next() {
		var a ProfileAssignment
		if err := rows.Scan(&a.ID, &a.OwnerKind, &a.OwnerID, &a.ProfileID, &a.Monitored, &a.ProfileRevision); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *Repository) Assignment(ownerKind string, ownerID int64) (*ProfileAssignment, error) {
	assignments, err := r.ListAssignments(ownerKind, ownerID)
	if err != nil {
		return nil, err
	}
	if len(assignments) == 0 {
		return nil, nil
	}
	return &assignments[0], nil
}

func (r *Repository) ListWanted(mediaID int64) ([]Wanted, error) {
	rows, err := r.db.Query(`SELECT language,kind,hearing_impaired,state,source,reason_code,explanation FROM subtitle_wanted WHERE verified_media_file_id=? ORDER BY id`, mediaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Wanted
	for rows.Next() {
		var w Wanted
		if err := rows.Scan(&w.Variant.Language, &w.Variant.Kind, &w.Variant.HearingImpaired, &w.State, &w.Source, &w.ReasonCode, &w.Explanation); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (r *Repository) ReplaceEvaluation(e Evaluation) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`DELETE FROM subtitle_wanted WHERE verified_media_file_id = ? AND profile_id = ?`, e.MediaID, e.ProfileID); err != nil {
		return err
	}
	for _, w := range e.Wanted {
		if _, err = tx.Exec(`INSERT INTO subtitle_wanted (verified_media_file_id,profile_id,profile_revision,language,kind,hearing_impaired,state,source,reason_code,explanation) VALUES (?,?,?,?,?,?,?,?,?,?)`, e.MediaID, e.ProfileID, e.ProfileRevision, w.Variant.Language, w.Variant.Kind, w.Variant.HearingImpaired, w.State, w.Source, w.ReasonCode, w.Explanation); err != nil {
			return fmt.Errorf("replace subtitle evaluation: %w", err)
		}
	}
	return tx.Commit()
}

func validProvider(p *ProviderConfig) error {
	u, err := url.Parse(p.BaseURL)
	if p.Name == "" || p.Kind != "opensubtitles" || err != nil || u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "api.opensubtitles.com") {
		return fmt.Errorf("invalid subtitle provider")
	}
	return nil
}

func withoutPlaceholder(v string) string {
	if strings.HasPrefix(strings.ToUpper(v), "YOUR_") {
		return ""
	}
	return v
}

// SeedProvider creates the bootstrap provider row and otherwise only fills
// columns an operator has not set, so a restart never overwrites configuration
// made in Settings.
func (r *Repository) SeedProvider(p *ProviderConfig) error {
	if err := validProvider(p); err != nil {
		return err
	}
	p.APIKey = withoutPlaceholder(p.APIKey)
	p.Username = withoutPlaceholder(p.Username)
	p.Password = withoutPlaceholder(p.Password)
	return r.db.QueryRow(`INSERT INTO subtitle_providers (name,kind,base_url,enabled,credential_ref,api_key,username,password) VALUES (?,?,?,?,?,?,?,?)
        ON CONFLICT(name) DO UPDATE SET
            api_key=CASE WHEN subtitle_providers.api_key='' THEN excluded.api_key ELSE subtitle_providers.api_key END,
            username=CASE WHEN subtitle_providers.username='' THEN excluded.username ELSE subtitle_providers.username END,
            password=CASE WHEN subtitle_providers.password='' THEN excluded.password ELSE subtitle_providers.password END,
            credential_ref=CASE WHEN subtitle_providers.credential_ref='' THEN excluded.credential_ref ELSE subtitle_providers.credential_ref END,
            updated_at=CURRENT_TIMESTAMP
        RETURNING id, api_key<>''`, p.Name, p.Kind, p.BaseURL, p.Enabled, p.CredentialRef, p.APIKey, p.Username, p.Password).Scan(&p.ID, &p.HasCredentials)
}

func (r *Repository) UpsertProvider(p *ProviderConfig) error {
	if err := validProvider(p); err != nil {
		return err
	}
	return r.db.QueryRow(`INSERT INTO subtitle_providers (name,kind,base_url,enabled,credential_ref,api_key,username,password) VALUES (?,?,?,?,?,?,?,?)
        ON CONFLICT(name) DO UPDATE SET
            kind=excluded.kind,
            base_url=excluded.base_url,
            enabled=excluded.enabled,
            credential_ref=excluded.credential_ref,
            api_key=CASE WHEN excluded.api_key='' THEN subtitle_providers.api_key ELSE excluded.api_key END,
            username=CASE WHEN excluded.username='' THEN subtitle_providers.username ELSE excluded.username END,
            password=CASE WHEN excluded.password='' THEN subtitle_providers.password ELSE excluded.password END,
            updated_at=CURRENT_TIMESTAMP
        RETURNING id, api_key<>''`, p.Name, p.Kind, p.BaseURL, p.Enabled, p.CredentialRef, p.APIKey, p.Username, p.Password).Scan(&p.ID, &p.HasCredentials)
}

// ProviderCredentials returns the stored secrets for one provider. Callers use
// it to build a live provider client; it is never part of an API response.
func (r *Repository) ProviderCredentials(id int64) (ProviderCredentials, error) {
	var c ProviderCredentials
	err := r.db.QueryRow(`SELECT api_key,username,password FROM subtitle_providers WHERE id=?`, id).Scan(&c.APIKey, &c.Username, &c.Password)
	if err == sql.ErrNoRows {
		return c, fmt.Errorf("subtitle provider not found")
	}
	return c, err
}

func (r *Repository) ListProviders() ([]ProviderConfig, error) {
	rows, err := r.db.Query(`SELECT id,name,kind,base_url,enabled,api_key<>'',health_state,health_message,quota_remaining,retry_after FROM subtitle_providers ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var providers []ProviderConfig
	for rows.Next() {
		var p ProviderConfig
		var retry sql.NullString
		var quota sql.NullInt64
		if err := rows.Scan(&p.ID, &p.Name, &p.Kind, &p.BaseURL, &p.Enabled, &p.HasCredentials, &p.Health, &p.HealthMessage, &quota, &retry); err != nil {
			return nil, err
		}
		if quota.Valid {
			n := int(quota.Int64)
			p.QuotaRemaining = &n
		}
		if retry.Valid {
			when, _ := time.Parse(time.RFC3339, retry.String)
			p.RetryAfter = optionalTime(when)
		}
		providers = append(providers, p)
	}
	return providers, rows.Err()
}

func (r *Repository) UpdateProviderHealth(id int64, health, message string, retryAfter time.Time) error {
	if health == "" {
		health = "unknown"
	}
	_, err := r.db.Exec(`UPDATE subtitle_providers SET health_state=?,health_message=?,retry_after=?,updated_at=CURRENT_TIMESTAMP WHERE id=?`, health, message, nullTime(retryAfter), id)
	return err
}

func (r *Repository) UpdateProviderQuota(id int64, remaining *int, retryAfter time.Time) error {
	_, err := r.db.Exec(`UPDATE subtitle_providers SET quota_remaining=?,retry_after=?,updated_at=CURRENT_TIMESTAMP WHERE id=?`, remaining, nullTime(retryAfter), id)
	return err
}

func (r *Repository) CreateOperation(op *Operation) error {
	if op.VerifiedMediaFileID <= 0 || op.IdempotencyKey == "" || op.Action == "" {
		return fmt.Errorf("invalid subtitle operation")
	}
	if op.State == "" {
		op.State = OperationPending
	}
	if op.Actor == "" {
		op.Actor = "system"
	}
	if op.NextActionAt == nil {
		op.NextActionAt = optionalTime(time.Now().UTC())
	}
	history, _ := json.Marshal(op.ProviderHistory)
	err := r.db.QueryRow(`INSERT INTO subtitle_operations (verified_media_file_id,subtitle_file_id,provider_id,candidate_id,action,state,idempotency_key,attempt_count,next_action_at,error_class,error_message,actor,override_evidence,provider_history,max_attempts) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING id`, op.VerifiedMediaFileID, nullableID(op.SubtitleFileID), nullableID(op.ProviderID), nullableID(op.CandidateID), op.Action, op.State, op.IdempotencyKey, op.AttemptCount, op.NextActionAt.UTC().Format(time.RFC3339), op.ErrorClass, op.ErrorMessage, op.Actor, op.OverrideEvidence, string(history), maxAttempts(op)).Scan(&op.ID)
	if isUnique(err) {
		return fmt.Errorf("subtitle operation duplicate: %w", err)
	}
	return err
}

func (r *Repository) CancelOperations(mediaID int64) error {
	_, err := r.db.Exec(`UPDATE subtitle_operations SET state='cancelled',error_class='cancelled',error_message='subtitle monitoring disabled',updated_at=CURRENT_TIMESTAMP WHERE verified_media_file_id=? AND state IN ('pending','running')`, mediaID)
	return err
}

func (r *Repository) ListOperations(mediaID int64) ([]Operation, error) {
	rows, err := r.db.Query(`SELECT id,verified_media_file_id,COALESCE(subtitle_file_id,0),COALESCE(provider_id,0),COALESCE(candidate_id,0),action,state,idempotency_key,attempt_count,next_action_at,error_class,error_message,actor,override_evidence,provider_history FROM subtitle_operations WHERE verified_media_file_id=? ORDER BY id DESC`, mediaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Operation
	for rows.Next() {
		var op Operation
		var next sql.NullString
		var history string
		if err := rows.Scan(&op.ID, &op.VerifiedMediaFileID, &op.SubtitleFileID, &op.ProviderID, &op.CandidateID, &op.Action, &op.State, &op.IdempotencyKey, &op.AttemptCount, &next, &op.ErrorClass, &op.ErrorMessage, &op.Actor, &op.OverrideEvidence, &history); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(history), &op.ProviderHistory)
		if next.Valid {
			when, _ := time.Parse(time.RFC3339, next.String)
			op.NextActionAt = optionalTime(when)
		}
		out = append(out, op)
	}
	return out, rows.Err()
}

func (r *Repository) ClaimDueOperation(now time.Time) (*Operation, error) {
	tx, err := r.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`UPDATE subtitle_operations SET state='pending',lease_owner='',lease_until=NULL,updated_at=CURRENT_TIMESTAMP WHERE state='running' AND lease_until IS NOT NULL AND lease_until<?`, now.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	var op Operation
	var next sql.NullString
	var providerID, candidateID, subtitleFileID sql.NullInt64
	var history string
	err = tx.QueryRow(`SELECT id,verified_media_file_id,COALESCE(subtitle_file_id,0),COALESCE(provider_id,0),COALESCE(candidate_id,0),action,state,idempotency_key,attempt_count,next_action_at,error_class,error_message,actor,COALESCE(max_attempts,5),provider_history FROM subtitle_operations WHERE state='pending' AND (next_action_at IS NULL OR next_action_at<=?) ORDER BY next_action_at,id LIMIT 1`, now.UTC().Format(time.RFC3339)).Scan(&op.ID, &op.VerifiedMediaFileID, &subtitleFileID, &providerID, &candidateID, &op.Action, &op.State, &op.IdempotencyKey, &op.AttemptCount, &next, &op.ErrorClass, &op.ErrorMessage, &op.Actor, &op.MaxAttempts, &history)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(history), &op.ProviderHistory)
	if next.Valid {
		when, _ := time.Parse(time.RFC3339, next.String)
		op.NextActionAt = optionalTime(when)
	}
	op.ProviderID, op.CandidateID, op.SubtitleFileID = providerID.Int64, candidateID.Int64, subtitleFileID.Int64
	tokenBytes := make([]byte, 16)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, err
	}
	owner := fmt.Sprintf("worker-%d-%x", os.Getpid(), tokenBytes)
	leaseUntil := now.Add(15 * time.Minute).UTC().Format(time.RFC3339)
	result, err := tx.Exec(`UPDATE subtitle_operations SET state='running',attempt_count=attempt_count+1,lease_owner=?,lease_until=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND state='pending'`, owner, leaseUntil, op.ID)
	if err != nil {
		return nil, err
	}
	changed, _ := result.RowsAffected()
	if changed != 1 {
		return nil, nil
	}
	op.State = OperationRunning
	op.LeaseOwner = owner
	op.LeaseToken = owner
	op.LeaseUntil = optionalTime(now.Add(15 * time.Minute))
	op.AttemptCount++
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &op, nil
}

func (r *Repository) FinishOperation(op *Operation, err error, now time.Time) error {
	state := OperationSucceeded
	next := any(nil)
	class, message := "", ""
	if err != nil {
		class = "transient"
		message = err.Error()
		var retry *RetryAfterError
		if errors.As(err, &retry) && !retry.RetryAfter.IsZero() {
			limit := now.Add(24 * time.Hour)
			when := retry.RetryAfter.UTC()
			if when.After(limit) {
				when = limit
			}
			if when.Before(now) {
				when = now.Add(time.Minute)
			}
			next = when.Format(time.RFC3339)
			class = "rate_limited"
		}
		if errors.Is(err, ErrMediaReplaced) {
			state = OperationCancelled
			class = "media_replaced"
		} else if errors.Is(err, ErrProviderAuth) {
			state = OperationFailed
			class = "auth"
		} else if errors.Is(err, ErrNoSafeCandidate) {
			class = "no_safe_candidate"
			if op.AttemptCount >= noCandidateMaxAttempts {
				state = OperationFailed
			} else {
				state = OperationPending
				next = now.Add(noCandidateRetryInterval).UTC().Format(time.RFC3339)
			}
		}
		if state != OperationCancelled && class != "no_safe_candidate" {
			if op.AttemptCount >= maxAttempts(op) {
				state = OperationFailed
			} else if next == nil {
				state = OperationPending
				next = now.Add(time.Duration(1<<min(op.AttemptCount, 6)) * time.Minute).UTC().Format(time.RFC3339)
			}
		}
	}
	if state == OperationPending && class == "no_safe_candidate" {
		op.ProviderHistory = nil
	}
	history, _ := json.Marshal(op.ProviderHistory)
	result, execErr := r.db.Exec(`UPDATE subtitle_operations SET provider_id=?,provider_history=?,state=?,next_action_at=?,error_class=?,error_message=?,attempt_count=?,lease_owner='',lease_until=NULL,updated_at=CURRENT_TIMESTAMP WHERE id=? AND state='running' AND lease_owner=?`, nullableID(op.ProviderID), string(history), state, next, class, message, op.AttemptCount, op.ID, op.LeaseOwner)
	if execErr != nil {
		return execErr
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return fmt.Errorf("subtitle operation lease lost: %d", op.ID)
	}
	return nil
}

func (r *Repository) PersistOperationProvider(op *Operation) error {
	history, err := json.Marshal(op.ProviderHistory)
	if err != nil {
		return err
	}
	result, err := r.db.Exec(`UPDATE subtitle_operations SET provider_id=?,provider_history=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND state='running' AND lease_owner=?`, nullableID(op.ProviderID), string(history), op.ID, op.LeaseOwner)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return fmt.Errorf("subtitle operation lease lost: %d", op.ID)
	}
	return nil
}

const (
	noCandidateRetryInterval = 6 * time.Hour
	noCandidateMaxAttempts   = 12
)

func maxAttempts(op *Operation) int {
	if op.MaxAttempts > 0 {
		return op.MaxAttempts
	}
	return 5
}
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func (r *Repository) SaveCandidate(c *Candidate, result MatchResult) error {
	if c.VerifiedMediaID <= 0 || c.ProviderRecordID <= 0 || c.ProviderID == "" {
		return fmt.Errorf("invalid subtitle candidate")
	}
	evidence, err := json.Marshal(result.Reasons)
	if err != nil {
		return err
	}
	err = r.db.QueryRow(`INSERT INTO subtitle_candidates (verified_media_file_id,provider_id,provider_candidate_id,language,kind,hearing_impaired,title,year,season,episode,media_hash,release_name,release_group,runtime_seconds,download_count,rating,evidence,score,confidence,rejected,rejection_reason,tmdb_id) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(verified_media_file_id,provider_id,provider_candidate_id) DO UPDATE SET language=excluded.language,kind=excluded.kind,hearing_impaired=excluded.hearing_impaired,title=excluded.title,year=excluded.year,season=excluded.season,episode=excluded.episode,media_hash=excluded.media_hash,release_name=excluded.release_name,release_group=excluded.release_group,runtime_seconds=excluded.runtime_seconds,download_count=excluded.download_count,rating=excluded.rating,evidence=excluded.evidence,score=excluded.score,confidence=excluded.confidence,rejected=excluded.rejected,rejection_reason=excluded.rejection_reason,tmdb_id=excluded.tmdb_id RETURNING id`, c.VerifiedMediaID, c.ProviderRecordID, c.ProviderID, NormalizeLanguage(c.Language), c.Kind, c.HearingImpaired, c.Title, c.Year, c.Season, c.Episode, c.MediaHash, c.ReleaseName, c.ReleaseGroup, c.RuntimeSeconds, c.DownloadCount, c.Rating, string(evidence), result.Score, result.Confidence, result.Rejected, strings.Join(result.Reasons, "; "), c.TMDbID).Scan(&c.ID)
	return err
}

func (r *Repository) ListCandidates(mediaID int64) ([]Candidate, error) {
	rows, err := r.db.Query(`SELECT id,verified_media_file_id,provider_id,provider_candidate_id,language,kind,hearing_impaired,title,year,season,episode,media_hash,release_name,release_group,runtime_seconds,download_count,rating,score,confidence,rejected,rejection_reason,evidence,tmdb_id FROM subtitle_candidates WHERE verified_media_file_id=? ORDER BY rejected,score DESC,id`, mediaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		var rejected int
		var rejection string
		if err := rows.Scan(&c.ID, &c.VerifiedMediaID, &c.ProviderRecordID, &c.ProviderID, &c.Language, &c.Kind, &c.HearingImpaired, &c.Title, &c.Year, &c.Season, &c.Episode, &c.MediaHash, &c.ReleaseName, &c.ReleaseGroup, &c.RuntimeSeconds, &c.DownloadCount, &c.Rating, &c.Score, &c.Confidence, &rejected, &rejection, &c.Evidence, &c.TMDbID); err != nil {
			return nil, err
		}
		c.Rejected = rejected != 0
		if rejection != "" {
			c.RejectionReasons = strings.Split(rejection, "; ")
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// MediaCurrent reports whether the snapshot still names the file that is on
// disk now: the same verified row, the same path, and a file of the recorded
// size still there. An unrecorded digest is not a replacement.
func (r *Repository) MediaCurrent(media Media) (bool, error) {
	return mediaCurrent(r.db, media)
}

func mediaCurrent(conn subtitleTx, media Media) (bool, error) {
	var path, digest string
	var size int64
	err := conn.QueryRow(`SELECT `+libraryPathExpr+`,f.content_digest,f.size_bytes FROM fulfillment_verified_media_files f WHERE f.id=?`, media.VerifiedMediaID).Scan(&path, &digest, &size)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if path != media.Path || digest != media.Digest {
		return false, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return false, nil
	}
	return size == 0 || info.Size() == size, nil
}

func (r *Repository) Media(id int64) (Media, error) {
	var media Media
	var key string
	var episodes string
	var sourcePath string
	err := r.db.QueryRow(`SELECT f.id,`+libraryPathExpr+`,f.path,COALESCE((SELECT c.title FROM fulfillment_download_attempts a JOIN fulfillment_release_candidates c ON c.id=a.candidate_id WHERE a.id=f.attempt_id),''),f.content_digest,i.title,i.year,i.external_key,f.episodes FROM fulfillment_verified_media_files f JOIN fulfillment_intents i ON i.id=f.intent_id WHERE f.id=?`, id).Scan(&media.VerifiedMediaID, &media.Path, &sourcePath, &media.ReleaseName, &media.Digest, &media.Title, &media.Year, &key, &episodes)
	if err != nil {
		return Media{}, err
	}
	// The grabbed release title names the whole release; the downloaded file
	// name stands in when the release is unknown (a manual or adopted import).
	if media.ReleaseName == "" {
		media.ReleaseName = strings.TrimSuffix(filepath.Base(sourcePath), filepath.Ext(sourcePath))
	}
	media.TMDbID = tmdbIDFromKey(key)
	_ = json.Unmarshal([]byte(episodes), &media.Episodes)
	r.hydrateEpisodeMetadata(&media, key)
	if err := r.loadTracks(&media); err != nil {
		return Media{}, err
	}
	return media, nil
}

func (r *Repository) loadTracks(media *Media) error {
	rows, err := r.db.Query(`SELECT language,kind,hearing_impaired FROM subtitle_files WHERE verified_media_file_id=?`, media.VerifiedMediaID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var track EmbeddedTrack
		if err := rows.Scan(&track.Language, &track.Kind, &track.HearingImpaired); err != nil {
			return err
		}
		media.ImportedTracks = append(media.ImportedTracks, track)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows, err = r.db.Query(`SELECT language,kind,hearing_impaired,codec,title,stream_index FROM subtitle_embedded_tracks WHERE verified_media_file_id=? ORDER BY stream_index`, media.VerifiedMediaID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var track EmbeddedTrack
		if err := rows.Scan(&track.Language, &track.Kind, &track.HearingImpaired, &track.Codec, &track.Title, &track.StreamIndex); err != nil {
			return err
		}
		media.EmbeddedTracks = append(media.EmbeddedTracks, track)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var known int
	err = r.db.QueryRow(`SELECT original_audio,audio_known,runtime_seconds,movie_hash FROM subtitle_media_metadata WHERE verified_media_file_id=?`, media.VerifiedMediaID).Scan(&media.OriginalAudio, &known, &media.RuntimeSeconds, &media.MovieHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	media.AudioKnown = known != 0 && media.OriginalAudio != ""
	return nil
}

// tmdbIDFromKey reads the movie or show id from an intent key: "tmdb:603"
// for a movie, "tmdb:1399:s1e2" for an episode.
func tmdbIDFromKey(key string) int {
	rest, ok := strings.CutPrefix(strings.ToLower(key), "tmdb:")
	if !ok {
		return 0
	}
	id, err := strconv.Atoi(strings.SplitN(rest, ":", 2)[0])
	if err != nil || id < 0 {
		return 0
	}
	return id
}

func (r *Repository) hydrateEpisodeMetadata(media *Media, key string) {
	parts := strings.Split(strings.ToLower(key), ":")
	if len(parts) >= 3 {
		_, _ = fmt.Sscanf(parts[2], "s%de%d", &media.Season, &media.Episode)
		var title string
		var year int
		if err := r.db.QueryRow(`SELECT title,year FROM shows WHERE tmdb_id=?`, parts[1]).Scan(&title, &year); err == nil {
			media.Title, media.Year = title, year
		}
	}
	if media.Title == "" || media.Year == 0 {
		parsed := ParseMediaPath(media.Path)
		if media.Title == "" {
			media.Title = parsed.Title
		}
		if media.Year == 0 {
			media.Year = parsed.Year
		}
	}
}

func (r *Repository) SaveEmbeddedTracks(mediaID int64, tracks []EmbeddedTrack) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := saveEmbeddedTracks(tx, mediaID, tracks); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Repository) SaveProbeResult(mediaID int64, result ProbeResult) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := saveEmbeddedTracks(tx, mediaID, result.Tracks); err != nil {
		return err
	}
	audio := ""
	if result.AudioKnown {
		audio = NormalizeLanguage(result.OriginalAudio)
	}
	if _, err = tx.Exec(`INSERT INTO subtitle_media_metadata (verified_media_file_id,original_audio,audio_known,runtime_seconds,updated_at) VALUES (?,?,?,?,CURRENT_TIMESTAMP) ON CONFLICT(verified_media_file_id) DO UPDATE SET original_audio=excluded.original_audio,audio_known=excluded.audio_known,runtime_seconds=excluded.runtime_seconds,updated_at=CURRENT_TIMESTAMP`, mediaID, audio, audio != "", result.RuntimeSeconds); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Repository) SaveMovieHash(mediaID int64, hash string) error {
	_, err := r.db.Exec(`INSERT INTO subtitle_media_metadata (verified_media_file_id,movie_hash,updated_at) VALUES (?,?,CURRENT_TIMESTAMP) ON CONFLICT(verified_media_file_id) DO UPDATE SET movie_hash=excluded.movie_hash,updated_at=CURRENT_TIMESTAMP`, mediaID, hash)
	return err
}

func saveEmbeddedTracks(tx *sql.Tx, mediaID int64, tracks []EmbeddedTrack) error {
	if _, err := tx.Exec(`DELETE FROM subtitle_embedded_tracks WHERE verified_media_file_id=?`, mediaID); err != nil {
		return err
	}
	for _, track := range tracks {
		if _, err := tx.Exec(`INSERT INTO subtitle_embedded_tracks (verified_media_file_id,language,kind,hearing_impaired,codec,title,stream_index) VALUES (?,?,?,?,?,?,?)`, mediaID, NormalizeLanguage(track.Language), track.Kind, track.HearingImpaired, track.Codec, track.Title, track.StreamIndex); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repository) MediaByIntent(intentID int64) ([]Media, error) {
	rows, err := r.db.Query(`SELECT f.id,`+libraryPathExpr+`,f.content_digest,i.title,i.year,i.external_key,f.episodes FROM fulfillment_verified_media_files f JOIN fulfillment_intents i ON i.id=f.intent_id WHERE f.intent_id=? ORDER BY f.id`, intentID)
	if err != nil {
		return nil, err
	}
	var entries []struct {
		media    Media
		key      string
		episodes string
	}
	for rows.Next() {
		var m Media
		var key string
		var episodes string
		if err := rows.Scan(&m.VerifiedMediaID, &m.Path, &m.Digest, &m.Title, &m.Year, &key, &episodes); err != nil {
			rows.Close()
			return nil, err
		}
		entries = append(entries, struct {
			media    Media
			key      string
			episodes string
		}{m, key, episodes})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	media := make([]Media, 0, len(entries))
	for _, entry := range entries {
		m := entry.media
		_ = json.Unmarshal([]byte(entry.episodes), &m.Episodes)
		r.hydrateEpisodeMetadata(&m, entry.key)
		if err := r.loadTracks(&m); err != nil {
			return nil, err
		}
		media = append(media, m)
	}
	return media, nil
}

func (r *Repository) ProfileForIntent(intentID int64) (*SubtitleProfile, error) {
	var key string
	if err := r.db.QueryRow(`SELECT external_key FROM fulfillment_intents WHERE id=?`, intentID).Scan(&key); err != nil {
		return nil, err
	}
	parts := strings.Split(key, ":")
	if len(parts) < 2 || parts[0] != "tmdb" {
		return r.DefaultProfile()
	}
	tmdbID, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return r.DefaultProfile()
	}
	ownerKind := "movie"
	var ownerID int64
	if len(parts) == 2 {
		err = r.db.QueryRow(`SELECT id FROM movies WHERE tmdb_id=?`, tmdbID).Scan(&ownerID)
	} else {
		ownerKind = "show"
		err = r.db.QueryRow(`SELECT id FROM shows WHERE tmdb_id=?`, tmdbID).Scan(&ownerID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return r.DefaultProfile()
	}
	if err != nil {
		return nil, err
	}
	if ownerKind == "show" && len(parts) == 3 {
		var season, episode int
		if _, parseErr := fmt.Sscanf(strings.ToLower(parts[2]), "s%de%d", &season, &episode); parseErr == nil {
			var episodeID int64
			if err := r.db.QueryRow(`SELECT e.id FROM episodes e JOIN shows s ON s.id=e.show_id WHERE s.id=? AND e.season_number=? AND e.episode_number=?`, ownerID, season, episode).Scan(&episodeID); err == nil {
				assignments, assignmentErr := r.ListAssignments("episode", episodeID)
				if assignmentErr != nil {
					return nil, assignmentErr
				}
				if len(assignments) > 0 {
					if !assignments[0].Monitored {
						return nil, nil
					}
					return r.GetProfile(assignments[0].ProfileID)
				}
			}
		}
	}
	assignments, err := r.ListAssignments(ownerKind, ownerID)
	if err != nil {
		return nil, err
	}
	if len(assignments) == 0 {
		return r.DefaultProfile()
	}
	if !assignments[0].Monitored {
		return nil, nil
	}
	return r.GetProfile(assignments[0].ProfileID)
}

func (r *Repository) OwnerMedia(ownerKind string, ownerID int64) ([]Media, error) {
	var query string
	switch ownerKind {
	case "movie":
		query = `SELECT f.id FROM fulfillment_verified_media_files f JOIN fulfillment_intents i ON i.id=f.intent_id JOIN movies m ON m.tmdb_id=CAST(SUBSTR(i.external_key,6) AS INTEGER) WHERE m.id=? AND i.external_key NOT LIKE '%:%:%' ORDER BY f.id DESC`
	case "show":
		query = `SELECT f.id FROM fulfillment_verified_media_files f JOIN fulfillment_intents i ON i.id=f.intent_id JOIN shows s ON i.external_key LIKE ('tmdb:' || s.tmdb_id || ':%') WHERE s.id=? ORDER BY f.id DESC`
	case "episode":
		query = `SELECT f.id FROM fulfillment_verified_media_files f JOIN fulfillment_intents i ON i.id=f.intent_id JOIN episodes e ON i.external_key=('tmdb:' || (SELECT tmdb_id FROM shows WHERE id=e.show_id) || ':s' || printf('%02d',e.season_number) || 'e' || printf('%02d',e.episode_number)) WHERE e.id=? ORDER BY f.id DESC`
	default:
		return nil, fmt.Errorf("invalid subtitle owner")
	}
	rows, err := r.db.Query(query, ownerID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	var out []Media
	for _, id := range ids {
		media, err := r.Media(id)
		if err != nil {
			return nil, err
		}
		out = append(out, media)
	}
	return out, nil
}

func (r *Repository) AllMedia() ([]Media, error) {
	rows, err := r.db.Query(`SELECT f.id,` + libraryPathExpr + `,f.content_digest,i.title,i.year,i.external_key,f.episodes FROM fulfillment_verified_media_files f JOIN fulfillment_intents i ON i.id=f.intent_id ORDER BY f.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []struct {
		media    Media
		key      string
		episodes string
	}
	for rows.Next() {
		var m Media
		var key string
		var episodes string
		if err := rows.Scan(&m.VerifiedMediaID, &m.Path, &m.Digest, &m.Title, &m.Year, &key, &episodes); err != nil {
			return nil, err
		}
		entries = append(entries, struct {
			media    Media
			key      string
			episodes string
		}{m, key, episodes})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	media := make([]Media, 0, len(entries))
	for _, entry := range entries {
		m := entry.media
		_ = json.Unmarshal([]byte(entry.episodes), &m.Episodes)
		r.hydrateEpisodeMetadata(&m, entry.key)
		if err := r.loadTracks(&m); err != nil {
			return nil, err
		}
		media = append(media, m)
	}
	return media, nil
}

func (r *Repository) ListImported(mediaID int64) ([]ImportedSubtitle, error) {
	rows, err := r.db.Query(`SELECT id,language,kind,path,COALESCE(provider_id,0),source,digest,format,state,COALESCE(candidate_id,0),candidate_evidence,created_at,removed_at,removed_by FROM subtitle_files WHERE verified_media_file_id=? ORDER BY id`, mediaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ImportedSubtitle
	for rows.Next() {
		var file ImportedSubtitle
		var removed sql.NullString
		var created sql.NullString
		if err := rows.Scan(&file.ID, &file.Language, &file.Kind, &file.Path, &file.ProviderID, &file.Provenance, &file.Digest, &file.Format, &file.State, &file.CandidateID, &file.Evidence, &created, &removed, &file.RemovedBy); err != nil {
			return nil, err
		}
		if created.Valid {
			file.CreatedAt, _ = time.Parse(time.RFC3339, created.String)
		}
		if removed.Valid {
			if t, err := time.Parse(time.RFC3339, removed.String); err == nil {
				file.RemovedAt = &t
			}
		}
		out = append(out, file)
	}
	return out, rows.Err()
}

func (r *Repository) PendingEvents(limit int) ([]SubtitleEvent, error) {
	rows, err := r.db.Query(`SELECT id,event_type,verified_media_file_id,COALESCE(subtitle_file_id,0),COALESCE(operation_id,0),payload FROM subtitle_events WHERE published_at IS NULL ORDER BY id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SubtitleEvent
	for rows.Next() {
		var e SubtitleEvent
		if err := rows.Scan(&e.ID, &e.EventType, &e.MediaID, &e.SubtitleFileID, &e.OperationID, &e.Payload); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (r *Repository) MarkEventPublished(id int64, at time.Time) error {
	_, err := r.db.Exec(`UPDATE subtitle_events SET published_at=? WHERE id=?`, at.UTC().Format(time.RFC3339), id)
	return err
}

func (r *Repository) ListEvents(mediaID int64) ([]SubtitleEvent, error) {
	rows, err := r.db.Query(`SELECT id,event_type,verified_media_file_id,COALESCE(subtitle_file_id,0),COALESCE(operation_id,0),payload FROM subtitle_events WHERE verified_media_file_id=? ORDER BY id DESC LIMIT 100`, mediaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SubtitleEvent
	for rows.Next() {
		var e SubtitleEvent
		if err := rows.Scan(&e.ID, &e.EventType, &e.MediaID, &e.SubtitleFileID, &e.OperationID, &e.Payload); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
func (r *Repository) RemoveImported(id int64, actor string) error {
	if actor == "" {
		actor = "system"
	}
	var path, mediaPath, sourcePath, state string
	var mediaID int64
	if err := r.db.QueryRow(`SELECT s.path,`+libraryPathExpr+`,f.path,s.state,s.verified_media_file_id FROM subtitle_files s JOIN fulfillment_verified_media_files f ON f.id=s.verified_media_file_id WHERE s.id=?`, id).Scan(&path, &mediaPath, &sourcePath, &state, &mediaID); err != nil {
		return err
	}
	if !besideMedia(path, mediaPath) && !besideMedia(path, sourcePath) {
		return fmt.Errorf("unsafe subtitle path")
	}
	if state == "removed" {
		return nil
	}
	removalOp := &Operation{VerifiedMediaFileID: mediaID, SubtitleFileID: id, Action: "remove", State: OperationPending, Actor: actor, IdempotencyKey: fmt.Sprintf("subtitle-removal:%d", id)}
	if err := r.CreateOperation(removalOp); err != nil && !isUnique(err) {
		return err
	}
	if state != "removing" {
		if _, err := r.db.Exec(`UPDATE subtitle_files SET state='removing',removed_by=? WHERE id=? AND state IN ('staged','active')`, actor, id); err != nil {
			return err
		}
	}
	return nil
}

func besideMedia(path, mediaPath string) bool {
	rel, err := filepath.Rel(filepath.Dir(mediaPath), path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (r *Repository) recoverRemoval(id int64, path, mediaPath, actor string) error {
	tombstone := path + ".arrgo-removing"
	if _, err := os.Lstat(path); err == nil {
		if err := os.Rename(path, tombstone); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(tombstone); err != nil && !os.IsNotExist(err) {
		return err
	}
	var mediaID int64
	if err := r.db.QueryRow(`SELECT verified_media_file_id FROM subtitle_files WHERE id=?`, id).Scan(&mediaID); err != nil {
		return err
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE subtitle_files SET state='removed',removed_at=?,removed_by=? WHERE id=? AND state='removing'`, time.Now().UTC().Format(time.RFC3339), actor, id)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 0 {
		return tx.Commit()
	}
	if _, err = tx.Exec(`INSERT INTO subtitle_events(event_type,verified_media_file_id,subtitle_file_id,payload) VALUES('subtitle.removed',?,?,?)`, mediaID, id, fmt.Sprintf(`{"path":%q,"actor":%q}`, path, actor)); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Repository) RecoverRemovals() error {
	rows, err := r.db.Query(`SELECT s.id,s.path,` + libraryPathExpr + `,COALESCE(s.removed_by,'system') FROM subtitle_files s JOIN fulfillment_verified_media_files f ON f.id=s.verified_media_file_id WHERE s.state='removing'`)
	if err != nil {
		return err
	}
	var pending []struct {
		id        int64
		path      string
		mediaPath string
		actor     string
	}
	for rows.Next() {
		var p struct {
			id        int64
			path      string
			mediaPath string
			actor     string
		}
		if err := rows.Scan(&p.id, &p.path, &p.mediaPath, &p.actor); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, p := range pending {
		if err := r.recoverRemoval(p.id, p.path, p.mediaPath, p.actor); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repository) Candidate(mediaID, candidateID int64) (Candidate, error) {
	var c Candidate
	err := r.db.QueryRow(`SELECT id,verified_media_file_id,provider_id,provider_candidate_id,language,kind,hearing_impaired,title,year,season,episode,media_hash,release_name,release_group,runtime_seconds,download_count,rating,tmdb_id FROM subtitle_candidates WHERE id=? AND verified_media_file_id=?`, candidateID, mediaID).Scan(&c.ID, &c.VerifiedMediaID, &c.ProviderRecordID, &c.ProviderID, &c.Language, &c.Kind, &c.HearingImpaired, &c.Title, &c.Year, &c.Season, &c.Episode, &c.MediaHash, &c.ReleaseName, &c.ReleaseGroup, &c.RuntimeSeconds, &c.DownloadCount, &c.Rating, &c.TMDbID)
	return c, err
}

type subtitleTx interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

func (r *Repository) recordImported(conn subtitleTx, media Media, providerID int64, candidate Candidate, variant Variant, path string, data []byte) error {
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	format := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	current, err := mediaCurrent(conn, media)
	if err != nil {
		return err
	}
	if !current {
		return ErrMediaReplaced
	}
	if _, err := conn.Exec(`UPDATE subtitle_files SET state='active' WHERE verified_media_file_id=? AND path=?`, media.VerifiedMediaID, path); err != nil {
		return err
	}
	if _, err := conn.Exec(`INSERT INTO subtitle_files (verified_media_file_id,provider_id,candidate_id,language,kind,hearing_impaired,path,digest,format,source,candidate_evidence) VALUES (?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(verified_media_file_id,language,kind,hearing_impaired,digest) DO NOTHING`, media.VerifiedMediaID, nullableID(providerID), nullableID(candidate.ID), NormalizeLanguage(variant.Language), variant.Kind, variant.HearingImpaired, path, digest, format, "provider", candidateEvidenceJSON(candidate)); err != nil {
		return err
	}
	if _, err := conn.Exec(`UPDATE subtitle_wanted SET state='satisfied',source='external',reason_code='satisfied_external',explanation='validated external subtitle imported',updated_at=CURRENT_TIMESTAMP WHERE verified_media_file_id=? AND language=? AND kind=? AND hearing_impaired=?`, media.VerifiedMediaID, NormalizeLanguage(variant.Language), variant.Kind, variant.HearingImpaired); err != nil {
		return err
	}
	if _, err := conn.Exec(`INSERT INTO subtitle_events(event_type,verified_media_file_id,payload) VALUES('subtitle.imported',?,?)`, media.VerifiedMediaID, fmt.Sprintf(`{"path":%q,"language":%q,"kind":%q,"digest":%q,"provider":%q,"candidateId":%d}`, path, variant.Language, variant.Kind, digest, candidate.ProviderID, candidate.ID)); err != nil {
		return err
	}
	return nil
}

func candidateEvidenceJSON(c Candidate) string {
	if c.Evidence != "" {
		return c.Evidence
	}
	return "{}"
}

type PendingPublication struct {
	VerifiedMediaFileID int64
	StagedPath          string
	ProviderID          int64
	CandidateID         int64
	Language            string
	Kind                TrackKind
	HearingImpaired     bool
	FinalPath           string
	Digest              string
}

func (r *Repository) JournalPublication(p PendingPublication) error {
	_, err := r.db.Exec(`INSERT INTO subtitle_publications (verified_media_file_id,provider_id,candidate_id,language,kind,hearing_impaired,staged_path,final_path,digest,state) VALUES (?,?,?,?,?,?,?,?,?,'staged') ON CONFLICT(final_path) DO NOTHING`, p.VerifiedMediaFileID, nullableID(p.ProviderID), nullableID(p.CandidateID), NormalizeLanguage(p.Language), p.Kind, p.HearingImpaired, p.StagedPath, p.FinalPath, p.Digest)
	return err
}

func (r *Repository) PendingPublications() ([]PendingPublication, error) {
	rows, err := r.db.Query(`SELECT verified_media_file_id,staged_path,COALESCE(provider_id,0),COALESCE(candidate_id,0),language,kind,hearing_impaired,final_path,digest FROM subtitle_publications WHERE state='staged' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PendingPublication
	for rows.Next() {
		var p PendingPublication
		if err := rows.Scan(&p.VerifiedMediaFileID, &p.StagedPath, &p.ProviderID, &p.CandidateID, &p.Language, &p.Kind, &p.HearingImpaired, &p.FinalPath, &p.Digest); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *Repository) ClearPublication(finalPath string) error {
	_, err := r.db.Exec(`DELETE FROM subtitle_publications WHERE final_path=?`, finalPath)
	return err
}

func (r *Repository) RemoveTrackedByPath(path string) error {
	_, err := r.db.Exec(`DELETE FROM subtitle_files WHERE path=?`, path)
	return err
}

func (r *Repository) TrackedByPath(path string) (bool, error) {
	var one int
	err := r.db.QueryRow(`SELECT 1 FROM subtitle_files WHERE path=? LIMIT 1`, path).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (r *Repository) RecordImportedPublished(media Media, providerID int64, candidate Candidate, variant Variant, path string, data []byte) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := r.recordImported(tx, media, providerID, candidate, variant, path, data); err != nil {
		return err
	}
	return tx.Commit()
}

func nullableID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}
func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	utc := t.UTC()
	return &utc
}

func timeValue(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}
func isUnique(err error) bool {
	return err != nil && (errors.Is(err, sql.ErrNoRows) == false) && strings.Contains(err.Error(), "UNIQUE")
}

func (r *Repository) ProfileForMedia(mediaID int64) (*SubtitleProfile, error) {
	var intentID int64
	if err := r.db.QueryRow(`SELECT intent_id FROM fulfillment_verified_media_files WHERE id=?`, mediaID).Scan(&intentID); err != nil {
		return nil, err
	}
	return r.ProfileForIntent(intentID)
}

// AdoptImported records a subtitle file that already existed beside the media
// version. It is never attributed to a provider and a path already tracked is
// left untouched so repeated scans converge.
func (r *Repository) AdoptImported(media Media, variant Variant, path string, data []byte) error {
	tracked, err := r.TrackedByPath(path)
	if err != nil || tracked {
		return err
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := mediaCurrent(tx, media)
	if err != nil {
		return err
	}
	if !current {
		return ErrMediaReplaced
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	format := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	language := NormalizeLanguage(variant.Language)
	result, err := tx.Exec(`INSERT INTO subtitle_files (verified_media_file_id,language,kind,hearing_impaired,path,digest,format,source) VALUES (?,?,?,?,?,?,?,'adopted') ON CONFLICT DO NOTHING`, media.VerifiedMediaID, language, variant.Kind, variant.HearingImpaired, path, digest, format)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil || changed == 0 {
		return err
	}
	if _, err := tx.Exec(`UPDATE subtitle_wanted SET state='satisfied',source='external',reason_code='satisfied_adopted',explanation='existing subtitle file adopted from disk',updated_at=CURRENT_TIMESTAMP WHERE verified_media_file_id=? AND language=? AND kind=? AND hearing_impaired=?`, media.VerifiedMediaID, language, variant.Kind, variant.HearingImpaired); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO subtitle_events(event_type,verified_media_file_id,payload) VALUES('subtitle.adopted',?,?)`, media.VerifiedMediaID, fmt.Sprintf(`{"path":%q,"language":%q,"kind":%q,"digest":%q,"source":"adopted"}`, path, language, variant.Kind, digest)); err != nil {
		return err
	}
	return tx.Commit()
}

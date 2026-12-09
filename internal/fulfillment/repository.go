package fulfillment

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/mattn/go-sqlite3"
	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

// Repository persists fulfillment state in SQLite. Methods are single-statement;
// the engine composes them in transactions. Timestamps are caller-stamped RFC3339 UTC.
type Repository struct {
	db *sql.DB
	tx *sql.Tx
}

// DB exposes the shared connection for composed transactions.
func (r *Repository) DB() *sql.DB { return r.db }

func NewRepository(db *sql.DB) *Repository { return &Repository{db: db} }

func (r *Repository) exec() querier {
	if r.tx != nil {
		return r.tx
	}
	return r.db
}

// WithTx runs fn inside one SQLite transaction. Calling WithTx on the tx-bound
// Repository passed to fn is rejected.
func (r *Repository) WithTx(fn func(tx *Repository) error) error {
	return r.WithTxContext(context.Background(), fn)
}

// WithTxContext rolls back when ctx is cancelled before commit.
func (r *Repository) WithTxContext(ctx context.Context, fn func(tx *Repository) error) error {
	if r.tx != nil {
		return fmt.Errorf("fulfillment: nested transaction")
	}
	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("fulfillment: begin tx: %w", err)
	}
	if err := fn(&Repository{db: r.db, tx: tx}); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := ctx.Err(); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("fulfillment: commit tx: %w", err)
	}
	return nil
}

type querier interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("fulfillment: bad timestamp %q: %w", s, err)
	}
	return t, nil
}

func fmtTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func isDuplicate(err error) bool {
	var sqliteErr sqlite3.Error
	if !errors.As(err, &sqliteErr) {
		return false
	}
	// Only uniqueness violations are duplicates: the engine treats ErrDuplicate
	// as already handled, so CHECK or FK failures must surface as real errors.
	switch sqliteErr.ExtendedCode {
	case sqlite3.ErrConstraintUnique, sqlite3.ErrConstraintPrimaryKey:
		return true
	}
	return false
}

// UpdateSeerrIntegration persists one revisioned configuration. An empty
// API key preserves the existing secret so ordinary edits cannot erase it.
func (r *Repository) UpdateSeerrIntegration(input SeerrIntegrationInput, expectedRevision int, now time.Time) (*SeerrIntegration, error) {
	input = NormalizeSeerrIntegrationInput(input)
	if err := ValidateSeerrIntegrationInput(input); err != nil {
		return nil, err
	}
	if err := r.WithTx(func(tx *Repository) error {
		var revision int
		err := tx.exec().QueryRow(`SELECT revision FROM seerr_integration WHERE id=1`).Scan(&revision)
		if errors.Is(err, sql.ErrNoRows) {
			if expectedRevision != 0 {
				return ErrConflict
			}
			_, err = tx.exec().Exec(`INSERT INTO seerr_integration(id, base_url, public_url, api_key, enabled, timeout_seconds, minimum_version_major, rate_limit_seconds, revision, updated_at) VALUES(1,?,?,?,?,?,?,?,?,?)`, input.BaseURL, input.PublicURL, input.APIKey, input.Enabled, input.TimeoutSeconds, input.MinimumVersionMajor, input.RateLimitSeconds, 1, fmtTime(now))
			return err
		}
		if err != nil {
			return err
		}
		if revision != expectedRevision {
			return ErrConflict
		}
		if input.APIKey == "" {
			_, err = tx.exec().Exec(`UPDATE seerr_integration SET base_url=?, public_url=?, enabled=?, timeout_seconds=?, minimum_version_major=?, rate_limit_seconds=?, revision=revision+1, updated_at=? WHERE id=1`, input.BaseURL, input.PublicURL, input.Enabled, input.TimeoutSeconds, input.MinimumVersionMajor, input.RateLimitSeconds, fmtTime(now))
		} else {
			_, err = tx.exec().Exec(`UPDATE seerr_integration SET base_url=?, public_url=?, api_key=?, enabled=?, timeout_seconds=?, minimum_version_major=?, rate_limit_seconds=?, revision=revision+1, updated_at=? WHERE id=1`, input.BaseURL, input.PublicURL, input.APIKey, input.Enabled, input.TimeoutSeconds, input.MinimumVersionMajor, input.RateLimitSeconds, fmtTime(now))
		}
		return err
	}); err != nil {
		return nil, err
	}
	return r.GetSeerrIntegration()
}

func (r *Repository) GetSeerrIntegration() (*SeerrIntegration, error) {
	var item SeerrIntegration
	var enabled int
	var updated string
	err := r.exec().QueryRow(`SELECT base_url, public_url, api_key <> '', enabled, timeout_seconds, minimum_version_major, rate_limit_seconds, revision, updated_at FROM seerr_integration WHERE id=1`).Scan(&item.BaseURL, &item.PublicURL, &item.HasAPIKey, &enabled, &item.TimeoutSeconds, &item.MinimumVersionMajor, &item.RateLimitSeconds, &item.Revision, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	item.Enabled = enabled != 0
	item.UpdatedAt, err = parseTime(updated)
	return &item, err
}

// SeerrIntegrationCredentials is internal-only runtime access to the
// configured secret. It must never be passed through an API response or log.
func (r *Repository) SeerrIntegrationCredentials() (string, string, bool, error) {
	var baseURL, apiKey string
	var enabled int
	err := r.exec().QueryRow(`SELECT base_url, api_key, enabled FROM seerr_integration WHERE id=1`).Scan(&baseURL, &apiKey, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, ErrNotFound
	}
	return baseURL, apiKey, enabled != 0, err
}

func (r *Repository) SeerrIntegrationRuntimeConfig() (*SeerrIntegrationRuntimeConfig, error) {
	var config SeerrIntegrationRuntimeConfig
	var enabled int
	var updated string
	err := r.exec().QueryRow(`SELECT base_url, public_url, api_key, enabled, timeout_seconds, minimum_version_major, rate_limit_seconds, revision, updated_at FROM seerr_integration WHERE id=1`).Scan(&config.BaseURL, &config.PublicURL, &config.APIKey, &enabled, &config.TimeoutSeconds, &config.MinimumVersionMajor, &config.RateLimitSeconds, &config.Revision, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	config.Enabled = enabled != 0
	return &config, nil
}

// RecordSeerrHealth replaces the current health snapshot and appends a
// redacted diagnostic. Callers provide only safe category/message strings.
func (r *Repository) RecordSeerrHealth(health SeerrIntegrationHealth) error {
	if health.UpdatedAt.IsZero() {
		return fmt.Errorf("seerr health timestamp is required")
	}
	if health.State == "" {
		return fmt.Errorf("seerr health state is required")
	}
	return r.WithTx(func(tx *Repository) error {
		_, err := tx.exec().Exec(`INSERT INTO seerr_integration_health(integration_id,state,category,message,version,last_contact_at,updated_at) VALUES(1,?,?,?,?,?,?) ON CONFLICT(integration_id) DO UPDATE SET state=excluded.state,category=excluded.category,message=excluded.message,version=excluded.version,last_contact_at=excluded.last_contact_at,updated_at=excluded.updated_at`, health.State, health.Category, health.Message, health.Version, nullTimeString(health.LastContactAt), fmtTime(health.UpdatedAt))
		if err != nil {
			return err
		}
		// A healthy heartbeat carries no operator evidence, so it appends no
		// diagnostic row.
		if health.Category == "" && health.Message == "" {
			return nil
		}
		_, err = tx.exec().Exec(`INSERT INTO seerr_integration_diagnostics(integration_id,category,message,created_at) VALUES(1,?,?,?)`, health.Category, health.Message, fmtTime(health.UpdatedAt))
		if err != nil {
			return err
		}
		_, err = tx.exec().Exec(`INSERT INTO seerr_integration_events(integration_id,category,message,created_at) VALUES(1,?,?,?)`, health.Category, health.Message, fmtTime(health.UpdatedAt))
		return err
	})
}

func (r *Repository) GetSeerrIntegrationHealth() (*SeerrIntegrationHealth, error) {
	var health SeerrIntegrationHealth
	var contact sql.NullString
	var updated string
	err := r.exec().QueryRow(`SELECT state,category,message,version,last_contact_at,updated_at FROM seerr_integration_health WHERE integration_id=1`).Scan(&health.State, &health.Category, &health.Message, &health.Version, &contact, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if contact.Valid {
		health.LastContactAt, err = parseTime(contact.String)
		if err != nil {
			return nil, err
		}
	}
	health.UpdatedAt, err = parseTime(updated)
	return &health, err
}

func (r *Repository) ListSeerrIntegrationDiagnostics(limit int) ([]SeerrIntegrationDiagnostic, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	return r.listSeerrIntegrationHistory("seerr_integration_diagnostics", limit)
}

func (r *Repository) ListSeerrIntegrationEvents(limit int) ([]SeerrIntegrationDiagnostic, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	return r.listSeerrIntegrationHistory("seerr_integration_events", limit)
}

func (r *Repository) listSeerrIntegrationHistory(table string, limit int) ([]SeerrIntegrationDiagnostic, error) {
	rows, err := r.exec().Query(`SELECT id, category, message, created_at FROM `+table+` WHERE integration_id=1 ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []SeerrIntegrationDiagnostic{}
	for rows.Next() {
		var item SeerrIntegrationDiagnostic
		var created string
		if err := rows.Scan(&item.ID, &item.Category, &item.Message, &created); err != nil {
			return nil, err
		}
		if item.CreatedAt, err = parseTime(created); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// AcquireSeerrIntegrationGate atomically reserves the next outbound call.
// SQLite serializes the transaction, making the gate survive process restarts.
func (r *Repository) AcquireSeerrIntegrationGate(now time.Time, spacing time.Duration) error {
	if spacing < 0 {
		return fmt.Errorf("seerr gate spacing must not be negative")
	}
	return r.WithTx(func(tx *Repository) error {
		var exists int
		err := tx.exec().QueryRow(`SELECT 1 FROM seerr_integration WHERE id=1`).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			// No integration row means no SQLite-owned gate to enforce.
			return nil
		}
		if err != nil {
			return err
		}
		var next string
		err = tx.exec().QueryRow(`SELECT next_allowed_at FROM seerr_integration_gate WHERE integration_id=1`).Scan(&next)
		if errors.Is(err, sql.ErrNoRows) {
			_, err = tx.exec().Exec(`INSERT INTO seerr_integration_gate(integration_id,next_allowed_at,updated_at) VALUES(1,?,?)`, fmtTime(now.Add(spacing)), fmtTime(now))
			return err
		}
		if err != nil {
			return err
		}
		nextAt, err := parseTime(next)
		if err != nil {
			return err
		}
		if now.Before(nextAt) {
			return ErrRateLimited
		}
		_, err = tx.exec().Exec(`UPDATE seerr_integration_gate SET next_allowed_at=?, updated_at=? WHERE integration_id=1`, fmtTime(now.Add(spacing)), fmtTime(now))
		return err
	})
}

// ApplySeerrRetryAfter advances the persistent rate gate after a remote
// 429 response. It never shortens an existing local or remote limit.
func (r *Repository) ApplySeerrRetryAfter(now time.Time, retryAfter time.Duration) error {
	if retryAfter <= 0 {
		return nil
	}
	return r.WithTx(func(tx *Repository) error {
		until := fmtTime(now.Add(retryAfter))
		_, err := tx.exec().Exec(`INSERT INTO seerr_integration_gate(integration_id,next_allowed_at,updated_at) VALUES(1,?,?) ON CONFLICT(integration_id) DO UPDATE SET next_allowed_at=CASE WHEN next_allowed_at > excluded.next_allowed_at THEN next_allowed_at ELSE excluded.next_allowed_at END, updated_at=excluded.updated_at`, until, fmtTime(now))
		return err
	})
}

// ValidateSeerrIntegrationInput enforces the same contract for persisted
// updates and draft connection tests. An empty BaseURL is allowed only for a
// disabled row ("configured later"); an enabled integration must have a URL
// or every coordination run fails against an empty target.
func ValidateSeerrIntegrationInput(input SeerrIntegrationInput) error {
	if input.TimeoutSeconds <= 0 || input.MinimumVersionMajor < 3 || input.RateLimitSeconds < 0 {
		return fmt.Errorf("invalid Seerr runtime limits")
	}
	if input.Enabled && input.BaseURL == "" {
		return fmt.Errorf("Seerr URL is required when enabled")
	}
	if input.BaseURL == "" {
		return nil
	}
	parsed, err := url.Parse(input.BaseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("invalid Seerr base URL")
	}
	if input.PublicURL != "" {
		public, err := url.Parse(input.PublicURL)
		if err != nil || (public.Scheme != "http" && public.Scheme != "https") || public.Host == "" || public.User != nil || public.RawQuery != "" || public.Fragment != "" {
			return fmt.Errorf("invalid Seerr public URL")
		}
	}
	return nil
}

// NormalizeSeerrIntegrationInput fills operator-friendly defaults so the
// settings form and runtime share identical values.
func NormalizeSeerrIntegrationInput(input SeerrIntegrationInput) SeerrIntegrationInput {
	if input.TimeoutSeconds == 0 {
		input.TimeoutSeconds = 15
	}
	if input.MinimumVersionMajor == 0 {
		input.MinimumVersionMajor = 3
	}
	if input.RateLimitSeconds == 0 {
		input.RateLimitSeconds = 1
	}
	return input
}

// NormalizeQbittorrentConnectionInput fills the default client type and drops
// the tracker list URL for clients that cannot apply one.
func NormalizeQbittorrentConnectionInput(input QbittorrentConnectionInput) QbittorrentConnectionInput {
	if input.ClientType == "" {
		input.ClientType = downloader.ClientQBittorrent
	}
	if input.ClientType != downloader.ClientQBittorrent {
		input.TrackerListURL = ""
	}
	return input
}

// ValidateQbittorrentConnectionInput enforces the same contract for persisted
// updates and draft connection tests. An empty host is allowed only for a
// disabled row; an enabled connection must have a URL. The secret is checked
// where the stored one is known, because a blank secret keeps it.
func ValidateQbittorrentConnectionInput(input QbittorrentConnectionInput) error {
	switch input.ClientType {
	case "", downloader.ClientQBittorrent, downloader.ClientTransmission, downloader.ClientDeluge:
	default:
		return fmt.Errorf("unknown download client type %q", input.ClientType)
	}
	if input.Enabled && input.Host == "" {
		return fmt.Errorf("download client host is required when enabled")
	}
	if input.Host != "" {
		parsed, err := url.Parse(input.Host)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
			return fmt.Errorf("invalid download client host URL")
		}
	}
	if input.TrackerListURL != "" {
		parsed, err := url.Parse(input.TrackerListURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return fmt.Errorf("invalid tracker list URL")
		}
	}
	return nil
}

// ErrSecretRequired reports an enabled qBittorrent or Deluge connection with
// no API key or password, neither given nor stored for that client type.
var ErrSecretRequired = errors.New("an API key or password is required for this download client")

// UpdateQbittorrentConnection persists the singleton downloader connection. An
// empty secret preserves the stored one for the same client type so ordinary
// edits cannot erase it; switching type clears it. The expected revision
// guards against lost updates from a stale form.
func (r *Repository) UpdateQbittorrentConnection(input QbittorrentConnectionInput, expectedRevision int, now time.Time) (*QbittorrentConnection, error) {
	input = NormalizeQbittorrentConnectionInput(input)
	if err := ValidateQbittorrentConnectionInput(input); err != nil {
		return nil, err
	}
	needsSecret := input.Enabled && input.APIKey == "" && downloader.ClientNeedsSecret(input.ClientType)
	if err := r.WithTx(func(tx *Repository) error {
		var revision int
		var storedType string
		var hasSecret bool
		err := tx.exec().QueryRow(`SELECT revision, client_type, api_key <> '' FROM qbittorrent_connection WHERE id=1`).Scan(&revision, &storedType, &hasSecret)
		if errors.Is(err, sql.ErrNoRows) {
			if expectedRevision != 0 {
				return ErrConflict
			}
			if needsSecret {
				return ErrSecretRequired
			}
			_, err = tx.exec().Exec(`INSERT INTO qbittorrent_connection(id, client_type, host, username, api_key, tracker_list_url, enabled, revision, updated_at) VALUES(1,?,?,?,?,?,?,1,?)`, input.ClientType, input.Host, input.Username, input.APIKey, input.TrackerListURL, input.Enabled, fmtTime(now))
			return err
		}
		if err != nil {
			return err
		}
		if revision != expectedRevision {
			return ErrConflict
		}
		if needsSecret && (!hasSecret || storedType != input.ClientType) {
			return ErrSecretRequired
		}
		if input.APIKey == "" {
			_, err = tx.exec().Exec(`UPDATE qbittorrent_connection SET api_key=CASE WHEN client_type=? THEN api_key ELSE '' END, client_type=?, host=?, username=?, tracker_list_url=?, enabled=?, revision=revision+1, updated_at=? WHERE id=1`, input.ClientType, input.ClientType, input.Host, input.Username, input.TrackerListURL, input.Enabled, fmtTime(now))
		} else {
			_, err = tx.exec().Exec(`UPDATE qbittorrent_connection SET client_type=?, host=?, username=?, api_key=?, tracker_list_url=?, enabled=?, revision=revision+1, updated_at=? WHERE id=1`, input.ClientType, input.Host, input.Username, input.APIKey, input.TrackerListURL, input.Enabled, fmtTime(now))
		}
		return err
	}); err != nil {
		return nil, err
	}
	return r.GetQbittorrentConnection()
}

func (r *Repository) GetQbittorrentConnection() (*QbittorrentConnection, error) {
	config, err := r.QbittorrentConnectionRuntimeConfig()
	if err != nil {
		return nil, err
	}
	return &config.QbittorrentConnection, nil
}

// QbittorrentConnectionCredentials is internal-only runtime access to the
// configured secret. It must never be passed through an API response or log.
func (r *Repository) QbittorrentConnectionCredentials() (QbittorrentCredentials, error) {
	var c QbittorrentCredentials
	var enabled int
	err := r.exec().QueryRow(`SELECT client_type, host, username, api_key, enabled FROM qbittorrent_connection WHERE id=1`).Scan(&c.ClientType, &c.Host, &c.Username, &c.Secret, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return QbittorrentCredentials{}, ErrNotFound
	}
	c.Enabled = enabled != 0
	return c, err
}

func (r *Repository) QbittorrentConnectionRuntimeConfig() (*QbittorrentConnectionRuntimeConfig, error) {
	var config QbittorrentConnectionRuntimeConfig
	var enabled int
	var updated string
	var lastSyncAt sql.NullString
	err := r.exec().QueryRow(`SELECT id, client_type, host, username, api_key, tracker_list_url, enabled, revision, last_sync_at, last_sync_status, last_sync_message, updated_at FROM qbittorrent_connection WHERE id=1`).Scan(&config.ID, &config.ClientType, &config.Host, &config.Username, &config.APIKey, &config.TrackerListURL, &enabled, &config.Revision, &lastSyncAt, &config.LastSyncStatus, &config.LastSyncMessage, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	config.Enabled = enabled != 0
	config.HasAPIKey = config.APIKey != ""
	if lastSyncAt.Valid {
		ts, parseErr := parseTime(lastSyncAt.String)
		if parseErr != nil {
			return nil, parseErr
		}
		config.LastSyncAt = &ts
	}
	config.UpdatedAt, err = parseTime(updated)
	return &config, err
}

// ListRemotePathMappings returns the saved download-client path mappings.
func (r *Repository) ListRemotePathMappings() ([]downloader.PathMapping, error) {
	rows, err := r.exec().Query(`SELECT host, remote_path, local_path FROM remote_path_mappings ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list remote path mappings: %w", err)
	}
	defer rows.Close()
	out := []downloader.PathMapping{}
	for rows.Next() {
		var m downloader.PathMapping
		if err := rows.Scan(&m.Host, &m.RemotePath, &m.LocalPath); err != nil {
			return nil, fmt.Errorf("scan remote path mapping: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ReplaceRemotePathMappings validates mappings and replaces the saved list
// with them in one transaction, returning what was stored.
func (r *Repository) ReplaceRemotePathMappings(mappings []downloader.PathMapping) ([]downloader.PathMapping, error) {
	clean, err := downloader.NormalizePathMappings(mappings)
	if err != nil {
		return nil, err
	}
	if err := r.WithTx(func(tx *Repository) error {
		if _, err := tx.exec().Exec(`DELETE FROM remote_path_mappings`); err != nil {
			return err
		}
		for _, m := range clean {
			if _, err := tx.exec().Exec(`INSERT INTO remote_path_mappings(host, remote_path, local_path) VALUES(?,?,?)`, m.Host, m.RemotePath, m.LocalPath); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("replace remote path mappings: %w", err)
	}
	return r.ListRemotePathMappings()
}

// RecordQbittorrentTrackerSync persists the last tracker-list sync evidence on
// the connection row. It deliberately leaves host/credentials and the revision
// untouched so health records never conflict with a concurrent settings edit.
func (r *Repository) RecordQbittorrentTrackerSync(at time.Time, status, message string) error {
	return r.WithTx(func(tx *Repository) error {
		_, err := tx.exec().Exec(`INSERT INTO qbittorrent_connection(id, host, last_sync_at, last_sync_status, last_sync_message, updated_at) VALUES(1, '', ?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET last_sync_at=excluded.last_sync_at, last_sync_status=excluded.last_sync_status, last_sync_message=excluded.last_sync_message, updated_at=excluded.updated_at`, fmtTime(at), status, message, fmtTime(at))
		return err
	})
}

func (r *Repository) CreateIntent(i *Intent) error {
	res, err := r.exec().Exec(`
		INSERT INTO fulfillment_intents
			(media_type, external_key, title, year, monitored, quality_profile_id,
			 root_folder_path, state, reason, policy_version, created_at, updated_at,
			 legacy_download_id, legacy_has_file)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		i.MediaType, i.ExternalKey, i.Title, i.Year, i.Monitored, i.QualityProfileID,
		i.RootFolderPath, i.State, i.Reason, i.PolicyVersion, fmtTime(i.CreatedAt),
		fmtTime(i.UpdatedAt), nullString(i.LegacyDownloadID), i.LegacyHasFile)
	if err != nil {
		if isDuplicate(err) {
			return ErrDuplicate
		}
		return fmt.Errorf("create intent: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("create intent: last insert id: %w", err)
	}
	i.ID = id
	return nil
}

func (r *Repository) GetIntent(id int64) (*Intent, error) {
	return scanIntent(r.exec().QueryRow(`
		SELECT id, media_type, external_key, title, year, monitored, quality_profile_id,
		       root_folder_path, state, reason, policy_version, created_at, updated_at,
		       legacy_download_id, legacy_has_file
		FROM fulfillment_intents WHERE id = ?`, id))
}

func (r *Repository) GetIntentByExternalKey(mediaType MediaType, externalKey string) (*Intent, error) {
	return scanIntent(r.exec().QueryRow(`
		SELECT id, media_type, external_key, title, year, monitored, quality_profile_id,
		       root_folder_path, state, reason, policy_version, created_at, updated_at,
		       legacy_download_id, legacy_has_file
		FROM fulfillment_intents WHERE media_type = ? AND external_key = ?`, mediaType, externalKey))
}

func (r *Repository) ListIntents() ([]*Intent, error) {
	rows, err := r.exec().Query(`
		SELECT id, media_type, external_key, title, year, monitored, quality_profile_id,
		       root_folder_path, state, reason, policy_version, created_at, updated_at,
		       legacy_download_id, legacy_has_file
		FROM fulfillment_intents ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list intents: %w", err)
	}
	defer rows.Close()
	var out []*Intent
	for rows.Next() {
		i, err := scanIntent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (r *Repository) UpdateIntent(i *Intent) error {
	res, err := r.exec().Exec(`
		UPDATE fulfillment_intents SET
			title=?, year=?, monitored=?, quality_profile_id=?, root_folder_path=?,
			state=?, reason=?, policy_version=?, updated_at=?, legacy_download_id=?,
			legacy_has_file=?
		WHERE id=?`,
		i.Title, i.Year, i.Monitored, i.QualityProfileID, i.RootFolderPath,
		i.State, i.Reason, i.PolicyVersion, fmtTime(i.UpdatedAt),
		nullString(i.LegacyDownloadID), i.LegacyHasFile, i.ID)
	if err != nil {
		return fmt.Errorf("update intent %d: %w", i.ID, err)
	}
	return requireAffected(res, "intent", i.ID)
}

// IsAutomationPaused reports whether automatic work for an intent must remain
// pending. Manual intervention commands deliberately bypass this gate.
func (r *Repository) IsAutomationPaused(intentID int64) (bool, error) {
	var n int
	err := r.exec().QueryRow(`SELECT COUNT(*) FROM fulfillment_automation_pauses WHERE intent_id=?`, intentID).Scan(&n)
	return n > 0, err
}

func (r *Repository) PauseAutomation(intentID int64, actor Actor, reason string, now time.Time) error {
	_, err := r.exec().Exec(`INSERT INTO fulfillment_automation_pauses(intent_id, actor, reason, created_at)
		VALUES (?,?,?,?) ON CONFLICT(intent_id) DO NOTHING`, intentID, actor, reason, fmtTime(now))
	return err
}

func (r *Repository) ResumeAutomation(intentID int64) error {
	_, err := r.exec().Exec(`DELETE FROM fulfillment_automation_pauses WHERE intent_id=?`, intentID)
	return err
}

func (r *Repository) BumpIntentVersion(intentID int64, expected int, now time.Time) error {
	res, err := r.exec().Exec(`UPDATE fulfillment_intents SET policy_version=policy_version+1, updated_at=? WHERE id=? AND policy_version=?`, fmtTime(now), intentID, expected)
	if err != nil {
		return err
	}
	ok, err := affectedOne(res)
	if err != nil {
		return err
	}
	if !ok {
		return &CommandError{Kind: ErrKindConflict, EntityType: EntityIntent, EntityID: intentID, Message: "intent version is stale"}
	}
	return nil
}

// DeleteIntent removes an intent and its cascaded rows.
func (r *Repository) DeleteIntent(id int64) error {
	res, err := r.exec().Exec(`DELETE FROM fulfillment_intents WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete intent %d: %w", id, err)
	}
	return requireAffected(res, "intent", id)
}

func (r *Repository) CreateExternalLink(l *ExternalLink) error {
	if l.ServerID == 0 {
		server, err := r.EnsureExternalServer(&ExternalServer{Source: l.Source, ServerKey: "legacy:" + l.Source, CreatedAt: l.LastSyncAt})
		if err != nil {
			return err
		}
		l.ServerID = server.ID
	}
	res, err := r.exec().Exec(`
		INSERT INTO fulfillment_external_links
			(intent_id, server_id, source, request_id, media_id, user_id, user_display_name, url, remote_status,
			 remote_updated_at, last_seen_at, last_sync_at, snapshot_fingerprint, deleted_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		l.IntentID, l.ServerID, l.Source, l.RequestID, l.MediaID, l.UserID, l.UserDisplayName, l.URL, l.RemoteStatus,
		nullTimeString(l.RemoteUpdatedAt), nullTimeString(l.LastSeenAt), nullTimeString(l.LastSyncAt),
		l.SnapshotFingerprint, nullTimeString(l.DeletedAt))
	if err != nil {
		if isDuplicate(err) {
			return ErrDuplicate
		}
		return fmt.Errorf("create external link: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("create external link: last insert id: %w", err)
	}
	l.ID = id
	return nil
}

// EnsureExternalServer creates or returns a stable remote installation identity.
func (r *Repository) EnsureExternalServer(server *ExternalServer) (*ExternalServer, error) {
	if server.Source == "" || server.ServerKey == "" {
		return nil, fmt.Errorf("external server source and key are required")
	}
	created := server.CreatedAt
	if created.IsZero() {
		created = time.Unix(0, 0).UTC()
	}
	_, err := r.exec().Exec(`INSERT INTO fulfillment_external_servers(source, server_key, base_url, created_at)
		VALUES (?,?,?,?) ON CONFLICT(source, server_key) DO UPDATE SET base_url=excluded.base_url`,
		server.Source, server.ServerKey, server.BaseURL, fmtTime(created))
	if err != nil {
		return nil, fmt.Errorf("ensure external server: %w", err)
	}
	return scanExternalServer(r.exec().QueryRow(`SELECT id, source, server_key, base_url, created_at
		FROM fulfillment_external_servers WHERE source=? AND server_key=?`, server.Source, server.ServerKey))
}

func (r *Repository) ListExternalServers(source string) ([]*ExternalServer, error) {
	rows, err := r.exec().Query(`SELECT id, source, server_key, base_url, created_at FROM fulfillment_external_servers WHERE source=? ORDER BY id`, source)
	if err != nil {
		return nil, fmt.Errorf("list external servers: %w", err)
	}
	defer rows.Close()
	var out []*ExternalServer
	for rows.Next() {
		server, err := scanExternalServer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, server)
	}
	return out, rows.Err()
}

// ExternalLinkByServerRequest returns the live link for one remote request,
// or ErrNotFound when absent or deleted.
func (r *Repository) ExternalLinkByServerRequest(serverID int64, requestID string) (*ExternalLink, error) {
	l := &ExternalLink{}
	var remoteUpdated, lastSeen, lastSync, deleted sql.NullString
	err := r.exec().QueryRow(`
		SELECT id, intent_id, server_id, source, request_id, media_id, user_id, user_display_name, url, remote_status,
		       remote_updated_at, last_seen_at, last_sync_at, snapshot_fingerprint, deleted_at
		FROM fulfillment_external_links WHERE server_id = ? AND request_id = ?`, serverID, requestID).
		Scan(&l.ID, &l.IntentID, &l.ServerID, &l.Source, &l.RequestID, &l.MediaID,
			&l.UserID, &l.UserDisplayName, &l.URL, &l.RemoteStatus, &remoteUpdated, &lastSeen, &lastSync, &l.SnapshotFingerprint, &deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get external link: %w", err)
	}
	if err := scanOptionalTime(remoteUpdated, &l.RemoteUpdatedAt); err != nil {
		return nil, err
	}
	if err := scanOptionalTime(lastSeen, &l.LastSeenAt); err != nil {
		return nil, err
	}
	if err := scanOptionalTime(lastSync, &l.LastSyncAt); err != nil {
		return nil, err
	}
	return l, nil
}

func (r *Repository) ListExternalLinksByIntent(intentID int64) ([]*ExternalLink, error) {
	rows, err := r.exec().Query(`
		SELECT id, intent_id, server_id, source, request_id, media_id, user_id, user_display_name, url, remote_status,
		       remote_updated_at, last_seen_at, last_sync_at, snapshot_fingerprint, deleted_at
		FROM fulfillment_external_links WHERE intent_id = ? ORDER BY id`, intentID)
	if err != nil {
		return nil, fmt.Errorf("list external links: %w", err)
	}
	defer rows.Close()
	var out []*ExternalLink
	for rows.Next() {
		l := &ExternalLink{}
		var remoteUpdated, lastSeen, lastSync, deleted sql.NullString
		if err := rows.Scan(&l.ID, &l.IntentID, &l.ServerID, &l.Source, &l.RequestID, &l.MediaID,
			&l.UserID, &l.UserDisplayName, &l.URL, &l.RemoteStatus, &remoteUpdated, &lastSeen, &lastSync, &l.SnapshotFingerprint, &deleted); err != nil {
			return nil, fmt.Errorf("scan external link: %w", err)
		}
		if err := scanOptionalTime(remoteUpdated, &l.RemoteUpdatedAt); err != nil {
			return nil, err
		}
		if err := scanOptionalTime(lastSeen, &l.LastSeenAt); err != nil {
			return nil, err
		}
		if err := scanOptionalTime(lastSync, &l.LastSyncAt); err != nil {
			return nil, err
		}
		if err := scanOptionalTime(deleted, &l.DeletedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (r *Repository) ListExternalDivergences(linkID int64) ([]*ExternalDivergence, error) {
	rows, err := r.exec().Query(`SELECT code, detail, detected_at FROM fulfillment_external_divergences WHERE link_id=? AND resolved_at IS NULL ORDER BY id`, linkID)
	if err != nil {
		return nil, fmt.Errorf("list external divergences: %w", err)
	}
	defer rows.Close()
	var out []*ExternalDivergence
	for rows.Next() {
		item := &ExternalDivergence{}
		var detected string
		if err := rows.Scan(&item.Code, &item.Detail, &detected); err != nil {
			return nil, err
		}
		at, err := parseTime(detected)
		if err != nil {
			return nil, err
		}
		item.DetectedAt = at
		out = append(out, item)
	}
	return out, rows.Err()
}

func scanOptionalTime(value sql.NullString, target *time.Time) error {
	if !value.Valid {
		return nil
	}
	t, err := parseTime(value.String)
	if err != nil {
		return err
	}
	*target = t
	return nil
}

func scanExternalServer(row interface{ Scan(...any) error }) (*ExternalServer, error) {
	server := &ExternalServer{}
	var created string
	if err := row.Scan(&server.ID, &server.Source, &server.ServerKey, &server.BaseURL, &created); err != nil {
		return nil, err
	}
	parsed, err := parseTime(created)
	if err != nil {
		return nil, err
	}
	server.CreatedAt = parsed
	return server, nil
}

func (r *Repository) CreateSearchRun(s *SearchRun) error {
	indexers, err := json.Marshal(s.Indexers)
	if err != nil {
		return fmt.Errorf("create search run: marshal indexers: %w", err)
	}
	res, err := r.exec().Exec(`
		INSERT INTO fulfillment_search_runs
			(intent_id, trigger, query, indexers, state, reason, started_at, finished_at, error)
		VALUES (?,?,?,?,?,?,?,?,?)`,
		s.IntentID, s.Trigger, s.Query, string(indexers), s.State, s.Reason,
		fmtTime(s.StartedAt), nullTimeString(s.FinishedAt), s.Error)
	if err != nil {
		return fmt.Errorf("create search run: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("create search run: last insert id: %w", err)
	}
	s.ID = id
	return nil
}

func (r *Repository) GetSearchRun(id int64) (*SearchRun, error) {
	return scanSearchRun(r.exec().QueryRow(`
		SELECT id, intent_id, trigger, query, indexers, state, reason, started_at, finished_at, error
		FROM fulfillment_search_runs WHERE id = ?`, id))
}

func (r *Repository) ListSearchRunsByIntent(intentID int64) ([]*SearchRun, error) {
	rows, err := r.exec().Query(`
		SELECT id, intent_id, trigger, query, indexers, state, reason, started_at, finished_at, error
		FROM fulfillment_search_runs WHERE intent_id = ? ORDER BY id`, intentID)
	if err != nil {
		return nil, fmt.Errorf("list search runs: %w", err)
	}
	defer rows.Close()
	var out []*SearchRun
	for rows.Next() {
		s, err := scanSearchRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *Repository) UpdateSearchRun(s *SearchRun) error {
	res, err := r.exec().Exec(`
		UPDATE fulfillment_search_runs SET
			state=?, reason=?, finished_at=?, error=?
		WHERE id=?`,
		s.State, s.Reason, nullTimeString(s.FinishedAt), s.Error, s.ID)
	if err != nil {
		return fmt.Errorf("update search run %d: %w", s.ID, err)
	}
	return requireAffected(res, "search run", s.ID)
}

// CreateCandidate inserts a candidate. Duplicate (search_run_id, info_hash)
// returns ErrDuplicate.
func (r *Repository) CreateCandidate(c *ReleaseCandidate) error {
	c.InfoHash = canonicalOrLegacyHash(c.InfoHash)
	sources, err := marshalSourceReferences(c.Sources)
	if err != nil {
		return fmt.Errorf("create candidate: marshal sources: %w", err)
	}
	res, err := r.exec().Exec(`
		INSERT INTO fulfillment_release_candidates
			(search_run_id, info_hash, indexer, sources, title, size_bytes, seeds, peers,
			 parsed, raw, accepted, reject_reason, score, rank)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		c.SearchRunID, c.InfoHash, c.Indexer, sources, c.Title, c.SizeBytes, c.Seeds, c.Peers,
		nullBytes(c.Parsed), c.Raw, c.Accepted, c.RejectReason, c.Score, c.Rank)
	if err != nil {
		if isDuplicate(err) {
			return ErrDuplicate
		}
		return fmt.Errorf("create candidate: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("create candidate: last insert id: %w", err)
	}
	c.ID = id
	return nil
}

func (r *Repository) GetCandidate(id int64) (*ReleaseCandidate, error) {
	return scanCandidate(r.exec().QueryRow(`
		SELECT id, search_run_id, info_hash, indexer, sources, title, size_bytes, seeds, peers,
		       parsed, raw, accepted, reject_reason, score, rank
		FROM fulfillment_release_candidates WHERE id = ?`, id))
}

func (r *Repository) GetCandidateBySearchRunHash(searchRunID int64, infoHash string) (*ReleaseCandidate, error) {
	infoHash = canonicalOrLegacyHash(infoHash)
	return scanCandidate(r.exec().QueryRow(`
		SELECT id, search_run_id, info_hash, indexer, sources, title, size_bytes, seeds, peers,
		       parsed, raw, accepted, reject_reason, score, rank
		FROM fulfillment_release_candidates WHERE search_run_id = ? AND info_hash = ?`, searchRunID, infoHash))
}

func (r *Repository) UpdateCandidate(c *ReleaseCandidate) error {
	c.InfoHash = canonicalOrLegacyHash(c.InfoHash)
	sources, err := marshalSourceReferences(c.Sources)
	if err != nil {
		return fmt.Errorf("update candidate %d: marshal sources: %w", c.ID, err)
	}
	res, err := r.exec().Exec(`UPDATE fulfillment_release_candidates SET
		indexer=?, sources=?, title=?, size_bytes=?, seeds=?, peers=?, parsed=?, raw=?, accepted=?, reject_reason=?, score=?, rank=?
		WHERE id=?`, c.Indexer, sources, c.Title, c.SizeBytes, c.Seeds, c.Peers, nullBytes(c.Parsed), c.Raw,
		c.Accepted, c.RejectReason, c.Score, c.Rank, c.ID)
	if err != nil {
		return fmt.Errorf("update candidate %d: %w", c.ID, err)
	}
	return requireAffected(res, "candidate", c.ID)
}

func (r *Repository) ListCandidatesBySearchRun(searchRunID int64) ([]*ReleaseCandidate, error) {
	rows, err := r.exec().Query(`
		SELECT id, search_run_id, info_hash, indexer, sources, title, size_bytes, seeds, peers,
		       parsed, raw, accepted, reject_reason, score, rank
		FROM fulfillment_release_candidates WHERE search_run_id = ? ORDER BY rank, id`,
		searchRunID)
	if err != nil {
		return nil, fmt.Errorf("list candidates: %w", err)
	}
	defer rows.Close()
	var out []*ReleaseCandidate
	for rows.Next() {
		c, err := scanCandidate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CreateQueryAttempt stores immutable search provenance after an indexer call.
func (r *Repository) CreateQueryAttempt(a *SearchQueryAttempt) error {
	indexers, err := json.Marshal(a.Indexers)
	if err != nil {
		return fmt.Errorf("create query attempt: marshal indexers: %w", err)
	}
	sources, err := marshalSourceReferences(a.Sources)
	if err != nil {
		return fmt.Errorf("create query attempt: marshal sources: %w", err)
	}
	errorsJSON, err := json.Marshal(a.Errors)
	if err != nil {
		return fmt.Errorf("create query attempt: marshal errors: %w", err)
	}
	res, err := r.exec().Exec(`INSERT INTO fulfillment_search_query_attempts
		(search_run_id, sequence, query, category, page, indexers, sources, duration_ms, errors, candidate_count, next_action, started_at, finished_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, a.SearchRunID, a.Sequence, a.Query, a.Category, a.Page,
		string(indexers), sources, a.DurationMS, string(errorsJSON), a.CandidateCount, a.NextAction, fmtTime(a.StartedAt), fmtTime(a.FinishedAt))
	if err != nil {
		if isDuplicate(err) {
			return ErrDuplicate
		}
		return fmt.Errorf("create query attempt: %w", err)
	}
	a.ID, err = res.LastInsertId()
	if err != nil {
		return fmt.Errorf("create query attempt: last insert id: %w", err)
	}
	return nil
}

// UpdateQueryAttemptNextAction finalizes the strategy decision made after
// candidate policy evaluation in the same transaction as the attempt insert.
func (r *Repository) UpdateQueryAttemptNextAction(id int64, nextAction string) error {
	res, err := r.exec().Exec(`UPDATE fulfillment_search_query_attempts SET next_action=? WHERE id=?`, nextAction, id)
	if err != nil {
		return fmt.Errorf("update query attempt next action: %w", err)
	}
	return requireAffected(res, "query attempt", id)
}

func (r *Repository) ListQueryAttemptsByIntent(intentID int64) ([]*SearchQueryAttempt, error) {
	rows, err := r.exec().Query(`SELECT qa.id, qa.search_run_id, qa.sequence, qa.query, qa.category, qa.page,
		qa.indexers, qa.sources, qa.duration_ms, qa.errors, qa.candidate_count, qa.next_action, qa.started_at, qa.finished_at
		FROM fulfillment_search_query_attempts qa JOIN fulfillment_search_runs sr ON sr.id = qa.search_run_id
		WHERE sr.intent_id = ? ORDER BY qa.search_run_id, qa.sequence`, intentID)
	if err != nil {
		return nil, fmt.Errorf("list query attempts: %w", err)
	}
	defer rows.Close()
	var out []*SearchQueryAttempt
	for rows.Next() {
		a, err := scanQueryAttempt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return r.loadQueryAttemptObservations(out)
}

func (r *Repository) ListQueryAttemptsBySearchRun(searchRunID int64) ([]*SearchQueryAttempt, error) {
	rows, err := r.exec().Query(`SELECT id, search_run_id, sequence, query, category, page, indexers, sources,
		duration_ms, errors, candidate_count, next_action, started_at, finished_at
		FROM fulfillment_search_query_attempts WHERE search_run_id=? ORDER BY sequence`, searchRunID)
	if err != nil {
		return nil, fmt.Errorf("list run query attempts: %w", err)
	}
	defer rows.Close()
	var out []*SearchQueryAttempt
	for rows.Next() {
		a, err := scanQueryAttempt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return r.loadQueryAttemptObservations(out)
}

func (r *Repository) loadQueryAttemptObservations(attempts []*SearchQueryAttempt) ([]*SearchQueryAttempt, error) {
	for _, attempt := range attempts {
		observations, err := r.ListSearchCandidateObservations(attempt.ID)
		if err != nil {
			return nil, err
		}
		attempt.Observations = observations
	}
	return attempts, nil
}

func (r *Repository) CreateSearchCandidateObservation(o *SearchCandidateObservation) error {
	indexers, err := json.Marshal(o.Indexers)
	if err != nil {
		return fmt.Errorf("create candidate observation: marshal indexers: %w", err)
	}
	sources, err := marshalSourceReferences(o.Sources)
	if err != nil {
		return fmt.Errorf("create candidate observation: marshal sources: %w", err)
	}
	res, err := r.exec().Exec(`INSERT INTO fulfillment_search_candidate_observations
		(query_attempt_id, info_hash, indexers, sources, parsed, raw, policy_evidence, accepted, reject_reason, score, observed_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`, o.QueryAttemptID, o.InfoHash, string(indexers), sources, nullBytes(o.Parsed), o.Raw,
		string(o.PolicyEvidence), o.Accepted, o.RejectReason, o.Score, fmtTime(o.ObservedAt))
	if err != nil {
		return fmt.Errorf("create candidate observation: %w", err)
	}
	o.ID, err = res.LastInsertId()
	if err != nil {
		return fmt.Errorf("create candidate observation: last insert id: %w", err)
	}
	return nil
}

func (r *Repository) PruneSearchCandidateObservations(cutoff time.Time) (int64, error) {
	res, err := r.exec().Exec(`DELETE FROM fulfillment_search_candidate_observations WHERE observed_at < ?`, fmtTime(cutoff))
	if err != nil {
		return 0, fmt.Errorf("prune candidate observations: %w", err)
	}
	return res.RowsAffected()
}

func (r *Repository) ListSearchCandidateObservations(queryAttemptID int64) ([]*SearchCandidateObservation, error) {
	rows, err := r.exec().Query(`SELECT id, query_attempt_id, info_hash, indexers, sources, parsed, raw, policy_evidence,
		accepted, reject_reason, score, observed_at FROM fulfillment_search_candidate_observations
		WHERE query_attempt_id=? ORDER BY id`, queryAttemptID)
	if err != nil {
		return nil, fmt.Errorf("list candidate observations: %w", err)
	}
	defer rows.Close()
	var out []*SearchCandidateObservation
	for rows.Next() {
		o, err := scanSearchCandidateObservation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// UpsertReservoirEntry refreshes one canonical candidate while preserving its
// original first-seen timestamp. Callers use WithTx to combine this with source evidence.
func (r *Repository) UpsertReservoirEntry(e *CandidateReservoirEntry) error {
	e.InfoHash = canonicalOrLegacyHash(e.InfoHash)
	indexers, err := json.Marshal(e.Indexers)
	if err != nil {
		return fmt.Errorf("upsert reservoir: marshal indexers: %w", err)
	}
	sources, err := marshalSourceReferences(e.Sources)
	if err != nil {
		return fmt.Errorf("upsert reservoir: marshal sources: %w", err)
	}
	policyEvidence := e.PolicyEvidence
	if len(policyEvidence) == 0 {
		policyEvidence = []byte("{}")
	}
	res, err := r.exec().Exec(`INSERT INTO fulfillment_candidate_reservoir
		(intent_id, info_hash, source_candidate_id, title, indexers, sources, parsed, raw, policy_evidence, accepted, reject_reason, score, rank, policy_version, first_seen_at, last_seen_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(intent_id, info_hash) DO UPDATE SET source_candidate_id=excluded.source_candidate_id, title=excluded.title,
		indexers=excluded.indexers, sources=excluded.sources, parsed=excluded.parsed, raw=excluded.raw, policy_evidence=excluded.policy_evidence,
		accepted=excluded.accepted, reject_reason=excluded.reject_reason, score=excluded.score, policy_version=excluded.policy_version,
		last_seen_at=excluded.last_seen_at`, e.IntentID, e.InfoHash, nullInt64(e.SourceCandidateID), e.Title, string(indexers), sources,
		nullBytes(e.Parsed), e.Raw, policyEvidence, e.Accepted, e.RejectReason, e.Score, e.Rank, e.PolicyVersion,
		fmtTime(e.FirstSeenAt), fmtTime(e.LastSeenAt))
	if err != nil {
		return fmt.Errorf("upsert reservoir: %w", err)
	}
	if e.ID == 0 {
		e.ID, err = res.LastInsertId()
		if err != nil {
			return fmt.Errorf("upsert reservoir: last insert id: %w", err)
		}
	}
	return nil
}

// MarkReservoirStaleForShow makes ReRankStale re-evaluate every reservoir entry
// of a show's episode intents: scene mappings change matching without a
// profile version bump.
func (r *Repository) MarkReservoirStaleForShow(tmdbID int) (int64, error) {
	res, err := r.exec().Exec(`UPDATE fulfillment_candidate_reservoir SET policy_version=0
		WHERE intent_id IN (SELECT id FROM fulfillment_intents WHERE media_type=? AND (external_key=? OR external_key LIKE ?))`,
		string(MediaTypeEpisode), fmt.Sprintf("tmdb:%d", tmdbID), fmt.Sprintf("tmdb:%d:%%", tmdbID))
	if err != nil {
		return 0, fmt.Errorf("mark reservoir stale for show: %w", err)
	}
	return res.RowsAffected()
}

// ListReservoirByIntent returns the retained pool in current selection order.
func (r *Repository) ListReservoirByIntent(intentID int64) ([]*CandidateReservoirEntry, error) {
	rows, err := r.exec().Query(`SELECT id, intent_id, info_hash, source_candidate_id, title, indexers, sources, parsed, raw, policy_evidence,
		accepted, reject_reason, score, rank, policy_version, first_seen_at, last_seen_at FROM fulfillment_candidate_reservoir
		WHERE intent_id=? ORDER BY accepted DESC, rank, info_hash`, intentID)
	if err != nil {
		return nil, fmt.Errorf("list reservoir: %w", err)
	}
	defer rows.Close()
	var out []*CandidateReservoirEntry
	for rows.Next() {
		e, err := scanReservoirEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ReRankReservoirContext gives accepted candidates stable ranks before
// rejected rows and stops before each rank write when cancelled.
func (r *Repository) ReRankReservoirContext(ctx context.Context, intentID int64) error {
	rows, err := r.exec().Query(`SELECT id FROM fulfillment_candidate_reservoir WHERE intent_id=?
		ORDER BY accepted DESC, score DESC, info_hash, id`, intentID)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return fmt.Errorf("scan reservoir rank: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close reservoir rank rows: %w", err)
	}
	for i, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := r.exec().Exec(`UPDATE fulfillment_candidate_reservoir SET rank=? WHERE id=?`, i+1, id); err != nil {
			return fmt.Errorf("rerank reservoir: %w", err)
		}
	}
	return nil
}

// CreateSourceOutcome records one terminal attempt and folds its fractional
// attribution into local aggregates atomically. A replay is deliberately a no-op.
func (r *Repository) CreateSourceOutcome(outcome *SourceOutcome) (bool, error) {
	if r.tx == nil {
		var inserted bool
		err := r.WithTx(func(tx *Repository) error {
			var err error
			inserted, err = tx.CreateSourceOutcome(outcome)
			return err
		})
		return inserted, err
	}
	attribution, err := json.Marshal(outcome.Attribution)
	if err != nil {
		return false, fmt.Errorf("create source outcome: marshal attribution: %w", err)
	}
	_, err = r.exec().Exec(`INSERT INTO fulfillment_source_outcomes
		(attempt_id, policy_version, outcome, reason, attribution, metadata_latency_ms, time_to_first_byte_ms, sustained_speed_bytes_per_second, observed_at)
		VALUES (?,?,?,?,?,?,?,?,?)`, outcome.AttemptID, outcome.PolicyVersion, outcome.Outcome, outcome.Reason, string(attribution), outcome.MetadataLatencyMS,
		outcome.TimeToFirstByteMS, outcome.SustainedSpeedBytesPerSecond, fmtTime(outcome.ObservedAt))
	if err != nil {
		if isDuplicate(err) {
			return false, nil
		}
		return false, fmt.Errorf("create source outcome: %w", err)
	}
	for _, item := range outcome.Attribution {
		if item.Weight <= 0 {
			continue
		}
		if err := r.upsertSourceReliability(item, outcome); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (r *Repository) upsertSourceReliability(item SourceAttribution, outcome *SourceOutcome) error {
	var success, failure float64
	if outcome.Outcome == "imported" {
		success = item.Weight
	} else {
		failure = item.Weight
	}
	var reasons map[string]float64
	row := r.exec().QueryRow(`SELECT failure_reasons FROM fulfillment_source_reliability WHERE policy_version=? AND dimension=? AND dimension_key=?`, outcome.PolicyVersion, item.Dimension, item.Key)
	var raw string
	if err := row.Scan(&raw); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("load source reliability reasons: %w", err)
	}
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &reasons)
	}
	if reasons == nil {
		reasons = map[string]float64{}
	}
	if outcome.Outcome == "health_failed" {
		reasons[outcome.Reason] += item.Weight
	}
	reasonJSON, err := json.Marshal(reasons)
	if err != nil {
		return err
	}
	_, err = r.exec().Exec(`INSERT INTO fulfillment_source_reliability
		(policy_version, dimension, dimension_key, success_weight, failure_weight, metadata_latency_weighted_ms, time_to_first_byte_weighted_ms,
		 sustained_speed_weighted_bytes_per_second, measurement_weight, failure_reasons, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(policy_version, dimension, dimension_key) DO UPDATE SET
		 success_weight=success_weight+excluded.success_weight, failure_weight=failure_weight+excluded.failure_weight,
		 metadata_latency_weighted_ms=metadata_latency_weighted_ms+excluded.metadata_latency_weighted_ms,
		 time_to_first_byte_weighted_ms=time_to_first_byte_weighted_ms+excluded.time_to_first_byte_weighted_ms,
		 sustained_speed_weighted_bytes_per_second=sustained_speed_weighted_bytes_per_second+excluded.sustained_speed_weighted_bytes_per_second,
		 measurement_weight=measurement_weight+excluded.measurement_weight, failure_reasons=excluded.failure_reasons, updated_at=excluded.updated_at`,
		outcome.PolicyVersion, item.Dimension, item.Key, success, failure, float64(outcome.MetadataLatencyMS)*item.Weight, float64(outcome.TimeToFirstByteMS)*item.Weight,
		float64(outcome.SustainedSpeedBytesPerSecond)*item.Weight, item.Weight, string(reasonJSON), fmtTime(outcome.ObservedAt))
	if err != nil {
		return fmt.Errorf("upsert source reliability: %w", err)
	}
	return nil
}

func (r *Repository) GetSourceReliability(policyVersion int, dimension, key string) (*SourceReliabilityAggregate, error) {
	a := &SourceReliabilityAggregate{FailureReasons: map[string]float64{}}
	var reasons, updated string
	err := r.exec().QueryRow(`SELECT policy_version, dimension, dimension_key, success_weight, failure_weight, metadata_latency_weighted_ms,
		time_to_first_byte_weighted_ms, sustained_speed_weighted_bytes_per_second, measurement_weight, failure_reasons, updated_at
		FROM fulfillment_source_reliability WHERE policy_version=? AND dimension=? AND dimension_key=?`, policyVersion, dimension, key).Scan(
		&a.PolicyVersion, &a.Dimension, &a.Key, &a.SuccessWeight, &a.FailureWeight, &a.MetadataLatencyWeightedMS, &a.TimeToFirstByteWeightedMS,
		&a.SustainedSpeedWeightedBytesPerSecond, &a.MeasurementWeight, &reasons, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get source reliability: %w", err)
	}
	if err := json.Unmarshal([]byte(reasons), &a.FailureReasons); err != nil {
		return nil, fmt.Errorf("get source reliability reasons: %w", err)
	}
	a.UpdatedAt, err = parseTime(updated)
	return a, err
}

// ListSourceReliabilityOutcomes preserves individual observation timestamps so
// callers can decay each outcome without reviving older evidence on a new write.
func (r *Repository) ListSourceReliabilityOutcomes(policyVersion int, dimension, key string) ([]*SourceOutcome, error) {
	rows, err := r.exec().Query(`SELECT attempt_id, outcome, reason, attribution, metadata_latency_ms, time_to_first_byte_ms, sustained_speed_bytes_per_second, observed_at
		FROM fulfillment_source_outcomes WHERE policy_version=? ORDER BY observed_at, attempt_id`, policyVersion)
	if err != nil {
		return nil, fmt.Errorf("list source reliability outcomes: %w", err)
	}
	defer rows.Close()
	var outcomes []*SourceOutcome
	for rows.Next() {
		outcome := &SourceOutcome{PolicyVersion: policyVersion}
		var attribution, observed string
		if err := rows.Scan(&outcome.AttemptID, &outcome.Outcome, &outcome.Reason, &attribution, &outcome.MetadataLatencyMS, &outcome.TimeToFirstByteMS, &outcome.SustainedSpeedBytesPerSecond, &observed); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(attribution), &outcome.Attribution); err != nil {
			return nil, fmt.Errorf("list source reliability outcome attribution: %w", err)
		}
		if outcome.ObservedAt, err = parseTime(observed); err != nil {
			return nil, err
		}
		for _, item := range outcome.Attribution {
			if item.Dimension == dimension && item.Key == key && item.Weight > 0 {
				outcomes = append(outcomes, outcome)
				break
			}
		}
	}
	return outcomes, rows.Err()
}

// ListUnrecordedSourceOutcomeAttempts finds only terminal outcomes eligible for
// reliability evidence. Cancellation, verification, import, and local adapter
// failures are absent by construction.
func (r *Repository) ListUnrecordedSourceOutcomeAttempts(policyVersion int) ([]int64, error) {
	rows, err := r.exec().Query(`SELECT a.id FROM fulfillment_download_attempts a
		LEFT JOIN fulfillment_source_outcomes o ON o.attempt_id=a.id AND o.policy_version=?
		WHERE o.attempt_id IS NULL AND (a.state='attempt.imported' OR (a.state='attempt.failed' AND a.reason='attempt_failed_health')) ORDER BY a.id`, policyVersion)
	if err != nil {
		return nil, fmt.Errorf("list unrecorded source outcomes: %w", err)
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

// NextEligibleReplacementCandidate returns the highest-ranked accepted
// reservoir candidate not blacklisted and never attempted for this intent.
func (r *Repository) NextEligibleReplacementCandidate(intentID int64, now time.Time) (*CandidateReservoirEntry, error) {
	entries, err := r.ListEligibleReplacementCandidates(intentID, now)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, ErrNotFound
	}
	return entries[0], nil
}

// ListEligibleReplacementCandidates returns every accepted reservoir entry
// eligible for automatic selection (not blacklisted, hard-excluded or cooling),
// in NextEligibleReplacementCandidate's order.
func (r *Repository) ListEligibleReplacementCandidates(intentID int64, now time.Time) ([]*CandidateReservoirEntry, error) {
	entries, err := r.ListReservoirByIntent(intentID)
	if err != nil {
		return nil, err
	}
	blacklists, err := r.listActiveBlacklistHashes(intentID, now)
	if err != nil {
		return nil, err
	}
	rankings, err := r.ListCandidateDownloadRankings(intentID)
	if err != nil {
		return nil, err
	}
	rankByHash := make(map[string]*CandidateDownloadRanking, len(rankings))
	for _, row := range rankings {
		if row != nil {
			rankByHash[canonicalOrLegacyHash(row.CanonicalHash)] = row
		}
	}
	var eligible []*CandidateReservoirEntry
	for _, entry := range entries {
		hash := canonicalOrLegacyHash(entry.InfoHash)
		if !entry.Accepted {
			continue
		}
		if _, blocked := blacklists[hash]; blocked {
			continue
		}
		if row, ok := rankByHash[hash]; ok {
			if row.Disposition == CandidateHardExcluded {
				continue
			}
			if row.Disposition == CandidateCooling && !row.CooldownUntil.IsZero() && now.Before(row.CooldownUntil) {
				continue
			}
		}
		eligible = append(eligible, entry)
	}
	return eligible, nil
}

func (r *Repository) listActiveBlacklistHashes(intentID int64, now time.Time) (map[string]struct{}, error) {
	rows, err := r.exec().Query(`SELECT canonical_hash FROM fulfillment_release_blacklists
		WHERE intent_id=? AND (expires_at IS NULL OR expires_at > ?)`, intentID, fmtTime(now))
	if err != nil {
		return nil, fmt.Errorf("list active blacklist hashes: %w", err)
	}
	defer rows.Close()
	hashes := make(map[string]struct{})
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, err
		}
		hashes[canonicalOrLegacyHash(hash)] = struct{}{}
	}
	return hashes, rows.Err()
}

// CountNonTerminalAttempts guards replacement from creating a second active
// attempt when another command has already advanced this intent.
func (r *Repository) CountNonTerminalAttempts(intentID int64) (int, error) {
	var count int
	err := r.exec().QueryRow(`SELECT COUNT(*) FROM fulfillment_download_attempts
		WHERE intent_id=? AND state NOT IN ('attempt.failed','attempt.cancelled','attempt.superseded','attempt.imported')`, intentID).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count non-terminal attempts: %w", err)
	}
	return count, nil
}

// FindActiveAttemptForHash returns another intent's non-terminal attempt for
// the torrent, or ErrNotFound. Two intents (e.g. episodes in one season pack)
// must never download the same torrent independently. Hashes are compared
// canonically in Go because not every writer normalizes the stored spelling.
// Scans every non-terminal attempt; index canonical hashes if that set grows large.
func (r *Repository) FindActiveAttemptForHash(infoHash string, excludeIntentID int64) (*DownloadAttempt, error) {
	canonical := canonicalOrLegacyHash(infoHash)
	if canonical == "" {
		return nil, ErrNotFound
	}
	rows, err := r.exec().Query(`
		SELECT id, intent_id, candidate_id, attempt_number, info_hash, state, reason,
		       downloader_hash, save_path, progress, policy_version, selected_profile_id, selected_profile_version, selected_candidate_rationale, selected_magnet
		FROM fulfillment_download_attempts
		WHERE intent_id <> ? AND state NOT IN ('attempt.failed','attempt.cancelled','attempt.superseded','attempt.imported')
		ORDER BY id`, excludeIntentID)
	if err != nil {
		return nil, fmt.Errorf("find active attempt for hash: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		a, err := scanAttempt(rows)
		if err != nil {
			return nil, err
		}
		if canonicalOrLegacyHash(a.InfoHash) == canonical {
			return a, nil
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return nil, ErrNotFound
}

func (r *Repository) IsHashBlacklisted(intentID int64, infoHash string, now time.Time) (bool, error) {
	hashes, err := r.listActiveBlacklistHashes(intentID, now)
	if err != nil {
		return false, err
	}
	_, blocked := hashes[canonicalOrLegacyHash(infoHash)]
	return blocked, nil
}

// CountVerificationFailuresWithHash returns how many of an intent's attempts
// terminally failed verification for the torrent, in any hash spelling. It
// bounds re-verification to one retry before search takes over.
func (r *Repository) CountVerificationFailuresWithHash(intentID int64, infoHash string) (int, error) {
	var n int
	err := r.exec().QueryRow(`SELECT COUNT(*) FROM fulfillment_download_attempts
		WHERE intent_id=? AND info_hash IN (?, ?) AND state=? AND reason=?`,
		intentID, infoHash, canonicalOrLegacyHash(infoHash), string(AttemptFailed), string(ReasonAttemptVerificationFailed)).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count verification failures: %w", err)
	}
	return n, nil
}

// CreateReleaseBlacklist persists one intent-scoped failed hash rule.
// OriginatingAttemptID == 0 stores SQL NULL for migrated rules without a local attempt.
func (r *Repository) CreateReleaseBlacklist(rule *ReleaseBlacklist) error {
	rule.CanonicalHash = canonicalOrLegacyHash(rule.CanonicalHash)
	res, err := r.exec().Exec(`INSERT INTO fulfillment_release_blacklists
		(intent_id, canonical_hash, originating_attempt_id, classification_reason, expires_at, actor, created_at)
		VALUES (?,?,?,?,?,?,?)`, rule.IntentID, rule.CanonicalHash, nullInt64(rule.OriginatingAttemptID),
		rule.ClassificationReason, nullTimeString(rule.ExpiresAt), rule.Actor, fmtTime(rule.CreatedAt))
	if err != nil {
		if isDuplicate(err) {
			return ErrDuplicate
		}
		return fmt.Errorf("create release blacklist: %w", err)
	}
	rule.ID, err = res.LastInsertId()
	if err != nil {
		return fmt.Errorf("create release blacklist: last insert id: %w", err)
	}
	return nil
}

// GetReleaseBlacklistByOriginatingAttempt returns the rule created while
// terminalizing an attempt.
func (r *Repository) GetReleaseBlacklistByOriginatingAttempt(attemptID int64) (*ReleaseBlacklist, error) {
	if attemptID <= 0 {
		return nil, ErrNotFound
	}
	return scanReleaseBlacklist(r.exec().QueryRow(`SELECT id, intent_id, canonical_hash, originating_attempt_id, classification_reason, expires_at, actor, created_at
		FROM fulfillment_release_blacklists WHERE originating_attempt_id=?`, attemptID))
}

// ListReleaseBlacklistsByIntent returns all blacklist rules for an intent,
// including migrated entries whose originating_attempt_id is NULL.
func (r *Repository) ListReleaseBlacklistsByIntent(intentID int64) ([]*ReleaseBlacklist, error) {
	rows, err := r.exec().Query(`SELECT id, intent_id, canonical_hash, originating_attempt_id, classification_reason, expires_at, actor, created_at
		FROM fulfillment_release_blacklists WHERE intent_id=? ORDER BY id`, intentID)
	if err != nil {
		return nil, fmt.Errorf("list release blacklists: %w", err)
	}
	defer rows.Close()
	var rules []*ReleaseBlacklist
	for rows.Next() {
		rule, err := scanReleaseBlacklist(rows)
		if err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	return rules, rows.Err()
}

// CreateReplacementOutcome records the local decision before remote removal.
func (r *Repository) CreateReplacementOutcome(outcome *ReplacementOutcome) error {
	_, err := r.exec().Exec(`INSERT INTO fulfillment_replacement_outcomes
		(originating_attempt_id, successor_attempt_id, selection_state, removal_state, last_error, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?)`, outcome.OriginatingAttemptID, nullInt64(outcome.SuccessorAttemptID), outcome.SelectionState,
		outcome.RemovalState, outcome.LastError, fmtTime(outcome.CreatedAt), fmtTime(outcome.UpdatedAt))
	if err != nil {
		if isDuplicate(err) {
			return ErrDuplicate
		}
		return fmt.Errorf("create replacement outcome: %w", err)
	}
	return nil
}

func (r *Repository) GetReplacementOutcome(attemptID int64) (*ReplacementOutcome, error) {
	return scanReplacementOutcome(r.exec().QueryRow(`SELECT originating_attempt_id, successor_attempt_id, selection_state, removal_state, last_error, created_at, updated_at
		FROM fulfillment_replacement_outcomes WHERE originating_attempt_id=?`, attemptID))
}

// ListUnresolvedReplacementOutcomes returns outcomes that still need a remote
// removal or successor activation during normal downloader reconciliation.
func (r *Repository) ListUnresolvedReplacementOutcomes() ([]*ReplacementOutcome, error) {
	rows, err := r.exec().Query(`SELECT originating_attempt_id, successor_attempt_id, selection_state, removal_state, last_error, created_at, updated_at
		FROM fulfillment_replacement_outcomes
		WHERE removal_state IN ('pending','unknown') OR successor_attempt_id IS NOT NULL
		ORDER BY originating_attempt_id`)
	if err != nil {
		return nil, fmt.Errorf("list unresolved replacement outcomes: %w", err)
	}
	defer rows.Close()
	var outcomes []*ReplacementOutcome
	for rows.Next() {
		outcome, err := scanReplacementOutcome(rows)
		if err != nil {
			return nil, err
		}
		outcomes = append(outcomes, outcome)
	}
	return outcomes, rows.Err()
}

// HasUnresolvedReplacement confirms that replacement removal remains a safety
// boundary. A new successor must not start while it is uncertain.
func (r *Repository) HasUnresolvedReplacement(intentID int64) (bool, error) {
	var n int
	err := r.exec().QueryRow(`SELECT COUNT(*) FROM fulfillment_replacement_outcomes o
		JOIN fulfillment_download_attempts a ON a.id=o.originating_attempt_id
		WHERE a.intent_id=? AND o.removal_state!='confirmed'`, intentID).Scan(&n)
	return n > 0, err
}

func (r *Repository) UpsertRetryState(state *RetryState) error {
	_, err := r.exec().Exec(`INSERT INTO fulfillment_retry_states
		(intent_id, policy_version, failure_class, retry_count, search_count, next_action, next_action_at, eligibility_at, guidance, last_error, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(intent_id) DO UPDATE SET
		policy_version=excluded.policy_version, failure_class=excluded.failure_class, retry_count=excluded.retry_count,
		search_count=excluded.search_count, next_action=excluded.next_action, next_action_at=excluded.next_action_at,
		eligibility_at=excluded.eligibility_at, guidance=excluded.guidance, last_error=excluded.last_error, updated_at=excluded.updated_at`,
		state.IntentID, state.PolicyVersion, state.FailureClass, state.RetryCount, state.SearchCount, state.NextAction,
		fmtTime(state.NextActionAt), nullTimeString(state.EligibilityAt), state.Guidance, state.LastError,
		fmtTime(state.CreatedAt), fmtTime(state.UpdatedAt))
	return err
}

// UpsertRetryStateAndScheduleController commits retry policy state and its
// sole active controller work item together. Existing active work keeps its
// identity, but its due time follows the newly committed retry state.
func (r *Repository) UpsertRetryStateAndScheduleController(state *RetryState, work *WorkItem) error {
	return r.WithTx(func(tx *Repository) error {
		if err := tx.UpsertRetryState(state); err != nil {
			return err
		}
		res, err := tx.exec().Exec(`UPDATE fulfillment_work_items SET run_at=?, updated_at=?
			WHERE kind=? AND intent_id=? AND state IN ('work.pending','work.claimed')`,
			fmtTime(work.RunAt), fmtTime(work.UpdatedAt), work.Kind, work.IntentID)
		if err != nil {
			return fmt.Errorf("reschedule retry controller work: %w", err)
		}
		updated, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("reschedule retry controller work: rows affected: %w", err)
		}
		if updated == 0 {
			if err := tx.CreateWorkItem(work); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *Repository) ListRetryStates() ([]*RetryState, error) {
	rows, err := r.exec().Query(`SELECT intent_id, policy_version, failure_class, retry_count, search_count,
		next_action, next_action_at, eligibility_at, guidance, last_error, created_at, updated_at
		FROM fulfillment_retry_states ORDER BY intent_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	states := []*RetryState{}
	for rows.Next() {
		state := &RetryState{}
		var eligibility sql.NullString
		var nextActionAt, createdAt, updatedAt string
		if err := rows.Scan(&state.IntentID, &state.PolicyVersion, &state.FailureClass, &state.RetryCount, &state.SearchCount,
			&state.NextAction, &nextActionAt, &eligibility, &state.Guidance, &state.LastError, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		var err error
		if state.NextActionAt, err = parseTime(nextActionAt); err != nil {
			return nil, err
		}
		if eligibility.Valid {
			if state.EligibilityAt, err = parseTime(eligibility.String); err != nil {
				return nil, err
			}
		}
		if state.CreatedAt, err = parseTime(createdAt); err != nil {
			return nil, err
		}
		if state.UpdatedAt, err = parseTime(updatedAt); err != nil {
			return nil, err
		}
		states = append(states, state)
	}
	return states, rows.Err()
}

func (r *Repository) GetRetryState(intentID int64) (*RetryState, error) {
	s := &RetryState{}
	var eligibility sql.NullString
	var next, created, updated string
	err := r.exec().QueryRow(`SELECT intent_id, policy_version, failure_class, retry_count, search_count, next_action, next_action_at, eligibility_at, guidance, last_error, created_at, updated_at FROM fulfillment_retry_states WHERE intent_id=?`, intentID).
		Scan(&s.IntentID, &s.PolicyVersion, &s.FailureClass, &s.RetryCount, &s.SearchCount, &s.NextAction, &next, &eligibility, &s.Guidance, &s.LastError, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var parseErr error
	if s.NextActionAt, parseErr = parseTime(next); parseErr != nil {
		return nil, parseErr
	}
	if eligibility.Valid {
		if s.EligibilityAt, parseErr = parseTime(eligibility.String); parseErr != nil {
			return nil, parseErr
		}
	}
	if s.CreatedAt, parseErr = parseTime(created); parseErr != nil {
		return nil, parseErr
	}
	if s.UpdatedAt, parseErr = parseTime(updated); parseErr != nil {
		return nil, parseErr
	}
	return s, nil
}

func (r *Repository) DeleteRetryState(intentID int64) error {
	_, err := r.exec().Exec(`DELETE FROM fulfillment_retry_states WHERE intent_id=?`, intentID)
	return err
}

// UpdateReplacementRemoval records only the external command outcome; it never
// changes local selection or interprets remote absence as fulfillment.
func (r *Repository) UpdateReplacementRemoval(attemptID int64, state, lastError string, updatedAt time.Time) error {
	res, err := r.exec().Exec(`UPDATE fulfillment_replacement_outcomes SET removal_state=?, last_error=?, updated_at=? WHERE originating_attempt_id=?`,
		state, lastError, fmtTime(updatedAt), attemptID)
	if err != nil {
		return fmt.Errorf("update replacement removal: %w", err)
	}
	return requireAffected(res, "replacement outcome", attemptID)
}

// CreateAttempt inserts an attempt. Duplicate (intent_id, attempt_number)
// returns ErrDuplicate.
func (r *Repository) CreateAttempt(a *DownloadAttempt) error {
	a.InfoHash = canonicalOrLegacyHash(a.InfoHash)
	res, err := r.exec().Exec(`
		INSERT INTO fulfillment_download_attempts
			(intent_id, candidate_id, attempt_number, info_hash, state, reason,
			 downloader_hash, save_path, progress, policy_version, selected_profile_id, selected_profile_version, selected_candidate_rationale, selected_magnet)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		a.IntentID, nullInt64(a.CandidateID), a.AttemptNumber, a.InfoHash, a.State,
		a.Reason, a.DownloaderHash, a.SavePath, a.Progress, a.PolicyVersion,
		a.SelectedProfileID, a.SelectedProfileVersion, nullBytes(a.SelectedCandidateRationale), a.SelectedMagnet)
	if err != nil {
		if isDuplicate(err) {
			return ErrDuplicate
		}
		return fmt.Errorf("create attempt: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("create attempt: last insert id: %w", err)
	}
	a.ID = id
	return nil
}

func (r *Repository) GetAttempt(id int64) (*DownloadAttempt, error) {
	return scanAttempt(r.exec().QueryRow(`
		SELECT id, intent_id, candidate_id, attempt_number, info_hash, state, reason,
		       downloader_hash, save_path, progress, policy_version, selected_profile_id, selected_profile_version, selected_candidate_rationale, selected_magnet
		FROM fulfillment_download_attempts WHERE id = ?`, id))
}

func (r *Repository) ListAttemptsByIntent(intentID int64) ([]*DownloadAttempt, error) {
	rows, err := r.exec().Query(`
		SELECT id, intent_id, candidate_id, attempt_number, info_hash, state, reason,
		       downloader_hash, save_path, progress, policy_version, selected_profile_id, selected_profile_version, selected_candidate_rationale, selected_magnet
		FROM fulfillment_download_attempts WHERE intent_id = ? ORDER BY attempt_number`,
		intentID)
	if err != nil {
		return nil, fmt.Errorf("list attempts: %w", err)
	}
	defer rows.Close()
	var out []*DownloadAttempt
	for rows.Next() {
		a, err := scanAttempt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *Repository) UpdateAttempt(a *DownloadAttempt) error {
	res, err := r.exec().Exec(`
		UPDATE fulfillment_download_attempts SET
			info_hash=?, state=?, reason=?, downloader_hash=?, save_path=?,
			progress=?, policy_version=?, selected_profile_id=?, selected_profile_version=?, selected_candidate_rationale=?, selected_magnet=?
		WHERE id=?`,
		a.InfoHash, a.State, a.Reason, a.DownloaderHash, a.SavePath, a.Progress,
		a.PolicyVersion, a.SelectedProfileID, a.SelectedProfileVersion, nullBytes(a.SelectedCandidateRationale), a.SelectedMagnet, a.ID)
	if err != nil {
		return fmt.Errorf("update attempt %d: %w", a.ID, err)
	}
	return requireAffected(res, "attempt", a.ID)
}

// UpdateAttemptProgress records the downloader-observed completion fraction
// (0..1) so the dashboard can render real progress instead of a stale zero.
func (r *Repository) UpdateAttemptProgress(attemptID int64, progress float64) error {
	res, err := r.exec().Exec(`UPDATE fulfillment_download_attempts SET progress=? WHERE id=?`, progress, attemptID)
	if err != nil {
		return fmt.Errorf("update attempt %d progress: %w", attemptID, err)
	}
	return requireAffected(res, "attempt", attemptID)
}

// NextAttemptNumber returns the next per-intent attempt sequence number
// (MAX(attempt_number)+1, starting at 1).
func (r *Repository) NextAttemptNumber(intentID int64) (int, error) {
	var n int
	err := r.exec().QueryRow(
		`SELECT COALESCE(MAX(attempt_number), 0) + 1 FROM fulfillment_download_attempts WHERE intent_id = ?`,
		intentID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("next attempt number: %w", err)
	}
	return n, nil
}

// ListReconciliableAttempts returns downloader-backed active attempts, pending
// successors, and missing failures that still need replacement recovery.
// Pending attempts are reconciled only when the downloader proves them present,
// closing the durable-add crash window without calling absence a failure.
func (r *Repository) ListReconciliableAttempts() ([]*DownloadAttempt, error) {
	rows, err := r.exec().Query(`
		SELECT id, intent_id, candidate_id, attempt_number, info_hash, state, reason,
		       downloader_hash, save_path, progress, policy_version, selected_profile_id, selected_profile_version, selected_candidate_rationale, selected_magnet
		FROM fulfillment_download_attempts
		WHERE state = 'attempt.pending'
		   OR (state IN ('attempt.queued', 'attempt.active', 'attempt.awaiting_verification', 'attempt.verifying')
		       AND downloader_hash <> '')
		   OR (state = 'attempt.failed' AND reason = 'attempt_failed_missing' AND downloader_hash <> '')
		ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list reconciliable attempts: %w", err)
	}
	defer rows.Close()
	var out []*DownloadAttempt
	for rows.Next() {
		a, err := scanAttempt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListAttemptsWithDownloaderHash returns all known hashes, including terminal
// attempts retained to suppress false orphan reports.
func (r *Repository) ListAttemptsWithDownloaderHash() ([]*DownloadAttempt, error) {
	rows, err := r.exec().Query(`
		SELECT id, intent_id, candidate_id, attempt_number, info_hash, state, reason,
		       downloader_hash, save_path, progress, policy_version, selected_profile_id, selected_profile_version, selected_candidate_rationale, selected_magnet
		FROM fulfillment_download_attempts
		WHERE downloader_hash <> ''
		ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list attempts with downloader hash: %w", err)
	}
	defer rows.Close()
	var out []*DownloadAttempt
	for rows.Next() {
		a, err := scanAttempt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListTerminalBlacklistedAttempts returns condemned attempts retained only for
// audit history. A matching ArrGo-owned remote torrent is safe to remove unless
// verification for that intent is already in progress.
func (r *Repository) ListTerminalBlacklistedAttempts() ([]*DownloadAttempt, error) {
	rows, err := r.exec().Query(`SELECT a.id, a.intent_id, a.candidate_id, a.attempt_number, a.info_hash, a.state, a.reason,
		a.downloader_hash, a.save_path, a.progress, a.policy_version, a.selected_profile_id, a.selected_profile_version, a.selected_candidate_rationale, a.selected_magnet
		FROM fulfillment_download_attempts a JOIN fulfillment_release_blacklists b ON b.originating_attempt_id=a.id
		WHERE a.state IN ('attempt.failed','attempt.cancelled','attempt.superseded') ORDER BY a.id`)
	if err != nil {
		return nil, fmt.Errorf("list terminal blacklisted attempts: %w", err)
	}
	defer rows.Close()
	var attempts []*DownloadAttempt
	for rows.Next() {
		attempt, err := scanAttempt(rows)
		if err != nil {
			return nil, err
		}
		attempts = append(attempts, attempt)
	}
	return attempts, rows.Err()
}

// UpsertAttemptObservation stores a typed normalized downloader snapshot only
// when it is at least as recent as the evidence already retained.
func (r *Repository) UpsertAttemptObservation(o *AttemptObservation) error {
	snapshot, err := json.Marshal(o.Torrent)
	if err != nil {
		return fmt.Errorf("encode attempt observation %d: %w", o.AttemptID, err)
	}
	_, err = r.exec().Exec(`
		INSERT INTO fulfillment_attempt_observations (attempt_id, status, snapshot, observed_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(attempt_id) DO UPDATE SET
			status=excluded.status, snapshot=excluded.snapshot, observed_at=excluded.observed_at
		WHERE excluded.observed_at >= fulfillment_attempt_observations.observed_at`,
		o.AttemptID, o.Status, string(snapshot), fmtTime(o.ObservedAt))
	if err != nil {
		return fmt.Errorf("upsert attempt observation %d: %w", o.AttemptID, err)
	}
	return nil
}

func (r *Repository) GetAttemptObservation(attemptID int64) (*AttemptObservation, error) {
	return scanAttemptObservation(r.exec().QueryRow(`
		SELECT attempt_id, status, snapshot, observed_at
		FROM fulfillment_attempt_observations WHERE attempt_id = ?`, attemptID))
}

// ListAttemptHealthSamples returns retained samples in chronological order.
func (r *Repository) ListAttemptHealthSamples(attemptID int64) ([]*AttemptObservation, error) {
	rows, err := r.exec().Query(`SELECT attempt_id, 'present', snapshot, observed_at
		FROM fulfillment_attempt_health_samples WHERE attempt_id=? ORDER BY observed_at`, attemptID)
	if err != nil {
		return nil, fmt.Errorf("list attempt health samples %d: %w", attemptID, err)
	}
	defer rows.Close()
	var out []*AttemptObservation
	for rows.Next() {
		o, err := scanAttemptObservation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// RecordAttemptHealth atomically retains a bounded sample and advances the
// projection only when the sample insert wins for its exact timestamp.
func (r *Repository) RecordAttemptHealth(observation *AttemptObservation, health *AttemptHealth, limit int) (bool, error) {
	if limit <= 0 {
		return false, fmt.Errorf("attempt health sample limit must be positive")
	}
	snapshot, err := json.Marshal(observation.Torrent)
	if err != nil {
		return false, fmt.Errorf("encode attempt health sample %d: %w", observation.AttemptID, err)
	}
	if len(health.Evidence) == 0 {
		health.Evidence = []byte(`{}`)
	}
	tx, err := r.db.Begin()
	if err != nil {
		return false, fmt.Errorf("begin record attempt health: %w", err)
	}
	defer tx.Rollback()
	var state string
	if err = tx.QueryRow(`SELECT state FROM fulfillment_download_attempts WHERE id=?`, observation.AttemptID).Scan(&state); err != nil {
		return false, fmt.Errorf("get attempt state for health %d: %w", observation.AttemptID, err)
	}
	if IsTerminal(AttemptState(state).State()) {
		return false, ErrAttemptTerminal
	}
	result, err := tx.Exec(`INSERT INTO fulfillment_attempt_health_samples
		(attempt_id, observed_at, snapshot, state, reason, policy_version, evidence)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(attempt_id, observed_at) DO NOTHING`, observation.AttemptID, fmtTime(observation.ObservedAt), string(snapshot), health.State, health.Reason, health.PolicyVersion, string(health.Evidence))
	if err != nil {
		return false, fmt.Errorf("insert attempt health sample %d: %w", observation.AttemptID, err)
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("inspect attempt health sample insert %d: %w", observation.AttemptID, err)
	}
	if inserted == 0 {
		if err = tx.Commit(); err != nil {
			return false, fmt.Errorf("commit existing attempt health sample %d: %w", observation.AttemptID, err)
		}
		return false, nil
	}
	if _, err = tx.Exec(`DELETE FROM fulfillment_attempt_health_samples WHERE attempt_id=? AND observed_at NOT IN
		(SELECT observed_at FROM fulfillment_attempt_health_samples WHERE attempt_id=? ORDER BY observed_at DESC LIMIT ?)`, observation.AttemptID, observation.AttemptID, limit); err != nil {
		return false, fmt.Errorf("trim attempt health samples %d: %w", observation.AttemptID, err)
	}
	if _, err = tx.Exec(`INSERT INTO fulfillment_attempt_health
		(attempt_id, state, reason, policy_version, observed_at, decided_at, next_evaluation_at, grace_origin_at, evidence)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(attempt_id) DO UPDATE SET state=excluded.state, reason=excluded.reason,
		policy_version=excluded.policy_version, observed_at=excluded.observed_at,
		decided_at=excluded.decided_at, next_evaluation_at=excluded.next_evaluation_at, evidence=excluded.evidence
		WHERE excluded.observed_at >= fulfillment_attempt_health.observed_at`, health.AttemptID, health.State, health.Reason,
		health.PolicyVersion, fmtTime(health.ObservedAt), fmtTime(health.DecidedAt), fmtTime(health.NextEvaluationAt), fmtTime(health.GraceOriginAt), string(health.Evidence)); err != nil {
		return false, fmt.Errorf("upsert attempt health %d: %w", health.AttemptID, err)
	}
	if err = tx.Commit(); err != nil {
		return false, fmt.Errorf("commit attempt health %d: %w", health.AttemptID, err)
	}
	return true, nil
}

func (r *Repository) GetAttemptHealth(attemptID int64) (*AttemptHealth, error) {
	h := &AttemptHealth{AttemptID: attemptID}
	var observed, decided, next, graceOrigin, evidence string
	err := r.exec().QueryRow(`SELECT state, reason, policy_version, observed_at, decided_at, next_evaluation_at, grace_origin_at, evidence
		FROM fulfillment_attempt_health WHERE attempt_id=?`, attemptID).Scan(&h.State, &h.Reason, &h.PolicyVersion, &observed, &decided, &next, &graceOrigin, &evidence)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get attempt health %d: %w", attemptID, err)
	}
	var parseErr error
	if h.ObservedAt, parseErr = parseTime(observed); parseErr != nil {
		return nil, parseErr
	}
	if h.DecidedAt, parseErr = parseTime(decided); parseErr != nil {
		return nil, parseErr
	}
	if h.NextEvaluationAt, parseErr = parseTime(next); parseErr != nil {
		return nil, parseErr
	}
	if h.GraceOriginAt, parseErr = parseTime(graceOrigin); parseErr != nil {
		return nil, parseErr
	}
	h.Evidence = []byte(evidence)
	return h, nil
}

// UpsertDownloaderHealth replaces the durable health projection. NextActionAt
// belongs to the scheduler's work row and is intentionally omitted from SQL.
func (r *Repository) UpsertDownloaderHealth(h *DownloaderHealth) error {
	affected, err := marshalInt64s(h.AffectedAttemptIDs)
	if err != nil {
		return fmt.Errorf("encode affected attempt IDs: %w", err)
	}
	orphans, err := marshalStrings(h.OrphanHashes)
	if err != nil {
		return fmt.Errorf("encode orphan hashes: %w", err)
	}
	_, err = r.exec().Exec(`
		INSERT INTO fulfillment_downloader_health
			(name, state, reason, last_attempt_at, last_success_at,
			 affected_attempt_ids, orphan_hashes, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			state=excluded.state, reason=excluded.reason,
			last_attempt_at=excluded.last_attempt_at, last_success_at=excluded.last_success_at,
			affected_attempt_ids=excluded.affected_attempt_ids,
			orphan_hashes=excluded.orphan_hashes, updated_at=excluded.updated_at`,
		h.Name, h.State, h.Reason, fmtTime(h.LastAttemptAt), nullTimeString(h.LastSuccessAt),
		affected, orphans, fmtTime(h.UpdatedAt))
	if err != nil {
		return fmt.Errorf("upsert downloader health %q: %w", h.Name, err)
	}
	return nil
}

// GetDownloaderHealth loads the durable health projection. NextActionAt is
// zero because callers must derive it from the current global work item.
func (r *Repository) GetDownloaderHealth(name string) (*DownloaderHealth, error) {
	return scanDownloaderHealth(r.exec().QueryRow(`
		SELECT name, state, reason, last_attempt_at, last_success_at,
		       affected_attempt_ids, orphan_hashes, updated_at
		FROM fulfillment_downloader_health WHERE name = ?`, name))
}

// UpsertCandidateDownloadRanking inserts or replaces one (intent, hash) row.
// Callers canonicalize the hash; rejecting malformed dispositions happens in
// the controller before it reaches SQL.
func (r *Repository) UpsertCandidateDownloadRanking(c *CandidateDownloadRanking) error {
	if c == nil {
		return fmt.Errorf("upsert candidate ranking: nil ranking")
	}
	c.CanonicalHash = canonicalOrLegacyHash(c.CanonicalHash)
	if c.Evidence == nil {
		c.Evidence = []byte("{}")
	}
	_, err := r.exec().Exec(`
		INSERT INTO fulfillment_candidate_download_rankings
			(intent_id, canonical_hash, search_score, search_rank, normalized_search_prior,
			 download_score, score_policy_version, evidence, disposition, condition_reason,
			 poor_since, cooldown_until, last_observed_at, last_attempt_id,
			 observed_rolling_speed_bytes_per_second, predicted_remaining_seconds,
			 connected_sources, availability, last_progress_at, trial_count, return_count,
			 created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT (intent_id, canonical_hash) DO UPDATE SET
			search_score=excluded.search_score, search_rank=excluded.search_rank,
			normalized_search_prior=excluded.normalized_search_prior,
			download_score=excluded.download_score,
			score_policy_version=excluded.score_policy_version,
			evidence=excluded.evidence, disposition=excluded.disposition,
			condition_reason=excluded.condition_reason, poor_since=excluded.poor_since,
			cooldown_until=excluded.cooldown_until, last_observed_at=excluded.last_observed_at,
			last_attempt_id=excluded.last_attempt_id,
			observed_rolling_speed_bytes_per_second=excluded.observed_rolling_speed_bytes_per_second,
			predicted_remaining_seconds=excluded.predicted_remaining_seconds,
			connected_sources=excluded.connected_sources, availability=excluded.availability,
			last_progress_at=excluded.last_progress_at, trial_count=excluded.trial_count,
			return_count=excluded.return_count, updated_at=excluded.updated_at`,
		c.IntentID, c.CanonicalHash, c.SearchScore, c.SearchRank, c.NormalizedSearchPrior,
		c.DownloadScore, c.ScorePolicyVersion, string(c.Evidence), string(c.Disposition), c.ConditionReason,
		nullTimeString(c.PoorSince), nullTimeString(c.CooldownUntil), nullTimeString(c.LastObservedAt),
		nullInt64(c.LastAttemptID), c.ObservedRollingSpeedBytesPerSecond, c.PredictedRemainingSeconds,
		c.ConnectedSources, c.Availability, nullTimeString(c.LastProgressAt), c.TrialCount, c.ReturnCount,
		fmtTime(c.CreatedAt), fmtTime(c.UpdatedAt))
	if err != nil {
		return fmt.Errorf("upsert candidate ranking (%d,%s): %w", c.IntentID, c.CanonicalHash, err)
	}
	return nil
}

func (r *Repository) GetCandidateDownloadRanking(intentID int64, canonicalHash string) (*CandidateDownloadRanking, error) {
	return scanCandidateDownloadRanking(r.exec().QueryRow(`
		SELECT id, intent_id, canonical_hash, search_score, search_rank, normalized_search_prior,
		       download_score, score_policy_version, evidence, disposition, condition_reason,
		       poor_since, cooldown_until, last_observed_at, last_attempt_id,
		       observed_rolling_speed_bytes_per_second, predicted_remaining_seconds,
		       connected_sources, availability, last_progress_at, trial_count, return_count,
		       created_at, updated_at
		FROM fulfillment_candidate_download_rankings
		WHERE intent_id=? AND canonical_hash=?`, intentID, canonicalOrLegacyHash(canonicalHash)))
}

func (r *Repository) ListCandidateDownloadRankings(intentID int64) ([]*CandidateDownloadRanking, error) {
	rows, err := r.exec().Query(`
		SELECT id, intent_id, canonical_hash, search_score, search_rank, normalized_search_prior,
		       download_score, score_policy_version, evidence, disposition, condition_reason,
		       poor_since, cooldown_until, last_observed_at, last_attempt_id,
		       observed_rolling_speed_bytes_per_second, predicted_remaining_seconds,
		       connected_sources, availability, last_progress_at, trial_count, return_count,
		       created_at, updated_at
		FROM fulfillment_candidate_download_rankings
		WHERE intent_id=? ORDER BY download_score DESC, search_score DESC, canonical_hash`, intentID)
	if err != nil {
		return nil, fmt.Errorf("list candidate rankings: %w", err)
	}
	defer rows.Close()
	var out []*CandidateDownloadRanking
	for rows.Next() {
		entry, err := scanCandidateDownloadRanking(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}

// RecordCandidateSwitchDecision appends one idempotent decision. A replay of an
// existing key returns ErrDuplicate without writing.
func (r *Repository) RecordCandidateSwitchDecision(d *CandidateSwitchDecision) error {
	if d == nil {
		return fmt.Errorf("record candidate switch decision: nil decision")
	}
	if d.Evidence == nil {
		d.Evidence = []byte("{}")
	}
	_, err := r.exec().Exec(`
		INSERT INTO fulfillment_candidate_switch_decisions
			(intent_id, from_attempt_id, to_attempt_id, from_hash, to_hash, decision_kind,
			 from_score, to_score, margin, reason, evidence, policy_version, idempotency_key, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		d.IntentID, nullInt64(d.FromAttemptID), nullInt64(d.ToAttemptID),
		canonicalOrLegacyHash(d.FromHash), canonicalOrLegacyHash(d.ToHash),
		string(d.DecisionKind), d.FromScore, d.ToScore, d.Margin, d.Reason, string(d.Evidence),
		d.PolicyVersion, d.IdempotencyKey, fmtTime(d.CreatedAt))
	if err != nil {
		if isDuplicate(err) {
			return ErrDuplicate
		}
		return fmt.Errorf("record candidate switch decision: %w", err)
	}
	return nil
}

func (r *Repository) GetCandidateSwitchDecision(idempotencyKey string) (*CandidateSwitchDecision, error) {
	return scanCandidateSwitchDecision(r.exec().QueryRow(`
		SELECT id, intent_id, from_attempt_id, to_attempt_id, from_hash, to_hash, decision_kind,
		       from_score, to_score, margin, reason, evidence, policy_version, idempotency_key, created_at,
		       activation_state, activation_evidence
		FROM fulfillment_candidate_switch_decisions WHERE idempotency_key=?`, idempotencyKey))
}

func (r *Repository) ListCandidateSwitchDecisions(intentID int64) ([]*CandidateSwitchDecision, error) {
	rows, err := r.exec().Query(`
		SELECT id, intent_id, from_attempt_id, to_attempt_id, from_hash, to_hash, decision_kind,
		       from_score, to_score, margin, reason, evidence, policy_version, idempotency_key, created_at,
		       activation_state, activation_evidence
		FROM fulfillment_candidate_switch_decisions WHERE intent_id=? ORDER BY created_at DESC, id DESC`, intentID)
	if err != nil {
		return nil, fmt.Errorf("list candidate switch decisions: %w", err)
	}
	defer rows.Close()
	var out []*CandidateSwitchDecision
	for rows.Next() {
		entry, err := scanCandidateSwitchDecision(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}

// CountCandidateSwitchDecisionsSince counts trial/return decisions for one
// intent at or after the given time: the churn-limit window query.
func (r *Repository) CountCandidateSwitchDecisionsSince(intentID int64, since time.Time) (int, error) {
	var count int
	err := r.exec().QueryRow(`SELECT COUNT(*) FROM fulfillment_candidate_switch_decisions
		WHERE intent_id=? AND created_at>=? AND decision_kind IN ('trial','return')`, intentID, fmtTime(since)).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count candidate switch decisions: %w", err)
	}
	return count, nil
}

// UpdateCandidateSwitchActivation records the durable outcome of a switch's
// remote effect (activated, rollback, or unconfirmed) with its evidence JSON.
// The decision row is append-only except for this reconciliation-owned field.
func (r *Repository) UpdateCandidateSwitchActivation(decisionID int64, state string, evidence []byte) error {
	if decisionID <= 0 {
		return fmt.Errorf("update switch activation: decision id is required")
	}
	if state == "" {
		return fmt.Errorf("update switch activation: state is required")
	}
	if evidence == nil {
		evidence = []byte("{}")
	}
	if _, err := r.exec().Exec(`UPDATE fulfillment_candidate_switch_decisions
		SET activation_state=?, activation_evidence=? WHERE id=?`, state, string(evidence), decisionID); err != nil {
		return fmt.Errorf("update candidate switch activation: %w", err)
	}
	return nil
}

func (r *Repository) CreateVerifiedMediaFile(f *VerifiedMediaFile) error {
	episodes, err := json.Marshal(f.Episodes)
	if err != nil {
		return fmt.Errorf("create verified media file: marshal episodes: %w", err)
	}
	warnings, err := json.Marshal(f.Warnings)
	if err != nil {
		return fmt.Errorf("create verified media file: marshal warnings: %w", err)
	}
	res, err := r.exec().Exec(`
		INSERT INTO fulfillment_verified_media_files
			(intent_id, attempt_id, path, size_bytes, kind, show_tmdb_id, episodes, confidence, warnings, content_digest, verified_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		f.IntentID, nullInt64(f.AttemptID), f.Path, f.SizeBytes, f.Kind,
		f.ShowTMDbID, string(episodes), f.Confidence, string(warnings),
		f.ContentDigest, fmtTime(f.VerifiedAt))
	if err != nil {
		if isDuplicate(err) {
			return ErrDuplicate
		}
		return fmt.Errorf("create verified media file: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("create verified media file: last insert id: %w", err)
	}
	f.ID = id
	return nil
}

// ListVerifiedMediaByIntent returns the verified files of one intent. One row
// exists per physical file.
func (r *Repository) ListVerifiedMediaByIntent(intentID int64) ([]*VerifiedMediaFile, error) {
	rows, err := r.exec().Query(`
		SELECT id, intent_id, attempt_id, path, size_bytes, kind, show_tmdb_id, episodes, confidence, warnings, content_digest, verified_at
		FROM fulfillment_verified_media_files WHERE intent_id = ? ORDER BY id`, intentID)
	if err != nil {
		return nil, fmt.Errorf("list verified media files: %w", err)
	}
	defer rows.Close()
	var out []*VerifiedMediaFile
	for rows.Next() {
		f, err := scanVerifiedMedia(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// ListVerifiedMediaFiles returns every verified media file. The safe-removal
// guard uses it to protect imported media across all intents (a torrent's
// content path may hold media imported by another intent).
func (r *Repository) ListVerifiedMediaFiles() ([]*VerifiedMediaFile, error) {
	rows, err := r.exec().Query(`
		SELECT id, intent_id, attempt_id, path, size_bytes, kind, show_tmdb_id, episodes, confidence, warnings, content_digest, verified_at
		FROM fulfillment_verified_media_files ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list verified media files: %w", err)
	}
	defer rows.Close()
	var out []*VerifiedMediaFile
	for rows.Next() {
		f, err := scanVerifiedMedia(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// CreateVerificationResult appends verifier evidence, including rejected and
// still-stabilizing observations, so operators can explain every decision.
func (r *Repository) CreateVerificationResult(v *VerificationResult) error {
	res, err := r.exec().Exec(`
		INSERT INTO fulfillment_verification_results
			(intent_id, attempt_id, status, reason, path, size_bytes, evidence, created_at)
		VALUES (?,?,?,?,?,?,?,?)`, v.IntentID, v.AttemptID, v.Status, v.Reason,
		v.Path, v.SizeBytes, nullBytes(v.Evidence), fmtTime(v.CreatedAt))
	if err != nil {
		return fmt.Errorf("create verification result: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("create verification result: last insert id: %w", err)
	}
	v.ID = id
	return nil
}

func (r *Repository) LatestVerificationResult(attemptID int64) (*VerificationResult, error) {
	return scanVerificationResult(r.exec().QueryRow(`
		SELECT id, intent_id, attempt_id, status, reason, path, size_bytes, evidence, created_at
		FROM fulfillment_verification_results WHERE attempt_id=? ORDER BY id DESC LIMIT 1`, attemptID))
}

// ListVerificationResults returns append-only verification history for one
// attempt, oldest first.
func (r *Repository) ListVerificationResults(attemptID int64) ([]*VerificationResult, error) {
	rows, err := r.exec().Query(`SELECT id, intent_id, attempt_id, status, reason, path, size_bytes, evidence, created_at
		FROM fulfillment_verification_results WHERE attempt_id=? ORDER BY id`, attemptID)
	if err != nil {
		return nil, fmt.Errorf("list verification results: %w", err)
	}
	defer rows.Close()
	var out []*VerificationResult
	for rows.Next() {
		v, err := scanVerificationResult(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *Repository) CreateImportPlan(p *ImportPlan) error {
	res, err := r.exec().Exec(`INSERT INTO fulfillment_import_plans
		(intent_id, attempt_id, source_path, destination_path, staging_path, requested_mode, effective_mode, size_bytes, content_digest, state, failure_reason, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, p.IntentID, p.AttemptID, p.SourcePath, p.DestinationPath, p.StagingPath, p.RequestedMode, p.EffectiveMode, p.SizeBytes, p.ContentDigest, p.State, p.FailureReason, fmtTime(p.CreatedAt), fmtTime(p.UpdatedAt))
	if err != nil {
		if isDuplicate(err) {
			return ErrDuplicate
		}
		return fmt.Errorf("create import plan: %w", err)
	}
	p.ID, err = res.LastInsertId()
	return err
}

func (r *Repository) GetImportPlanByAttempt(attemptID int64) (*ImportPlan, error) {
	return scanImportPlan(r.exec().QueryRow(`SELECT id, intent_id, attempt_id, source_path, destination_path, staging_path, requested_mode, effective_mode, size_bytes, content_digest, state, failure_reason, created_at, updated_at FROM fulfillment_import_plans WHERE attempt_id=?`, attemptID))
}

// GetImportPlan returns one plan by primary key. TV attempts hold multiple
// plans (one per verified file), so callers must address the plan, not just
// the attempt.
func (r *Repository) GetImportPlan(id int64) (*ImportPlan, error) {
	return scanImportPlan(r.exec().QueryRow(`SELECT id, intent_id, attempt_id, source_path, destination_path, staging_path, requested_mode, effective_mode, size_bytes, content_digest, state, failure_reason, created_at, updated_at FROM fulfillment_import_plans WHERE id=?`, id))
}

// ListImportPlansByAttempt returns every plan for one attempt (a TV pack holds
// one plan per verified file; the movie path has at most one).
func (r *Repository) ListImportPlansByAttempt(attemptID int64) ([]*ImportPlan, error) {
	rows, err := r.exec().Query(`SELECT id, intent_id, attempt_id, source_path, destination_path, staging_path, requested_mode, effective_mode, size_bytes, content_digest, state, failure_reason, created_at, updated_at FROM fulfillment_import_plans WHERE attempt_id=? ORDER BY id`, attemptID)
	if err != nil {
		return nil, fmt.Errorf("list import plans by attempt: %w", err)
	}
	defer rows.Close()
	var plans []*ImportPlan
	for rows.Next() {
		p, err := scanImportPlan(rows)
		if err != nil {
			return nil, err
		}
		plans = append(plans, p)
	}
	return plans, rows.Err()
}

// ImportBatchState derives the durable multi-file import batch projection from
// the attempt's per-file plans. The plan set is the durable work set (planTV
// creates one plan per verified file), so the derivation is restart-safe:
// planning (no plans), importing (in flight, nothing committed), partial (some
// committed), committed (all plans committed), failed (none committed, all
// failed).
func (r *Repository) ImportBatchState(attemptID int64) (string, error) {
	plans, err := r.ListImportPlansByAttempt(attemptID)
	if err != nil {
		return "", err
	}
	if len(plans) == 0 {
		return ImportBatchPlanning, nil
	}
	var committed, failed, inflight bool
	for _, p := range plans {
		switch p.State {
		case "committed":
			committed = true
		case "failed":
			failed = true
		default:
			inflight = true
		}
	}
	switch {
	case inflight && committed:
		return ImportBatchPartial, nil
	case inflight:
		return ImportBatchImporting, nil
	case committed && failed:
		return ImportBatchPartial, nil
	case committed:
		return ImportBatchCommitted, nil
	case failed:
		return ImportBatchFailed, nil
	}
	return ImportBatchPlanning, nil
}

func (r *Repository) ListIncompleteImportPlans() ([]*ImportPlan, error) {
	rows, err := r.exec().Query(`SELECT id, intent_id, attempt_id, source_path, destination_path, staging_path, requested_mode, effective_mode, size_bytes, content_digest, state, failure_reason, created_at, updated_at FROM fulfillment_import_plans WHERE state NOT IN ('committed', 'failed') ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list incomplete import plans: %w", err)
	}
	defer rows.Close()
	var plans []*ImportPlan
	for rows.Next() {
		p, err := scanImportPlan(rows)
		if err != nil {
			return nil, err
		}
		plans = append(plans, p)
	}
	return plans, rows.Err()
}

// InQualityUpgrade reports whether the intent's last exit from fulfilled was a
// quality upgrade, so its verified, imported file is still the current one. Any
// other exit (a missing file) means the file can no longer be trusted.
func (r *Repository) InQualityUpgrade(intentID int64) (bool, error) {
	var reason string
	err := r.exec().QueryRow(`SELECT reason FROM fulfillment_transitions
		WHERE entity_type=? AND entity_id=? AND from_state=? ORDER BY id DESC LIMIT 1`,
		EntityIntent, intentID, string(IntentFulfilled)).Scan(&reason)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check quality upgrade: %w", err)
	}
	return reason == ReasonQualityUpgradeRequested, nil
}

// DeleteFailedImportPlan removes a failed plan that imported no file; the
// imported-file foreign key refuses the delete otherwise.
func (r *Repository) DeleteFailedImportPlan(id int64) error {
	res, err := r.exec().Exec(`DELETE FROM fulfillment_import_plans WHERE id=? AND state='failed'
		AND NOT EXISTS (SELECT 1 FROM fulfillment_imported_media_files WHERE import_plan_id=?)`, id, id)
	if err != nil {
		return fmt.Errorf("delete failed import plan: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("delete failed import plan: %w", err)
	} else if n == 0 {
		return fmt.Errorf("delete failed import plan %d: %w", id, ErrNotFound)
	}
	return nil
}

func (r *Repository) UpdateImportPlan(p *ImportPlan) error {
	res, err := r.exec().Exec(`UPDATE fulfillment_import_plans SET staging_path=?, effective_mode=?, state=?, failure_reason=?, updated_at=? WHERE id=?`, p.StagingPath, p.EffectiveMode, p.State, p.FailureReason, fmtTime(p.UpdatedAt), p.ID)
	if err != nil {
		return fmt.Errorf("update import plan: %w", err)
	}
	return requireAffected(res, "import plan", p.ID)
}

func (r *Repository) CreateImportedMediaFile(f *ImportedMediaFile) error {
	episodes, err := json.Marshal(f.Episodes)
	if err != nil {
		return fmt.Errorf("create imported media file: marshal episodes: %w", err)
	}
	res, err := r.exec().Exec(`INSERT INTO fulfillment_imported_media_files (intent_id, attempt_id, import_plan_id, source_path, path, size_bytes, mode, show_tmdb_id, episodes, content_digest, imported_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)`, f.IntentID, f.AttemptID, f.ImportPlanID, f.SourcePath, f.Path, f.SizeBytes, f.Mode, f.ShowTMDbID, string(episodes), f.ContentDigest, fmtTime(f.ImportedAt))
	if err != nil {
		if isDuplicate(err) {
			return ErrDuplicate
		}
		return fmt.Errorf("create imported media file: %w", err)
	}
	f.ID, err = res.LastInsertId()
	return err
}

func (r *Repository) GetImportedMediaByPlan(planID int64) (*ImportedMediaFile, error) {
	return scanImportedMedia(r.exec().QueryRow(`SELECT id, intent_id, attempt_id, import_plan_id, source_path, path, size_bytes, mode, show_tmdb_id, episodes, content_digest, imported_at, removed_at, removal_operation_id FROM fulfillment_imported_media_files WHERE import_plan_id=?`, planID))
}

// GetImportedMedia returns an imported file by primary key. A TV attempt owns
// multiple files, so the by-plan/by-attempt lookups cannot address pack
// coverage fan-out; coverage sync addresses rows by their primary key.
func (r *Repository) GetImportedMedia(id int64) (*ImportedMediaFile, error) {
	return scanImportedMedia(r.exec().QueryRow(`SELECT id, intent_id, attempt_id, import_plan_id, source_path, path, size_bytes, mode, show_tmdb_id, episodes, content_digest, imported_at, removed_at, removal_operation_id FROM fulfillment_imported_media_files WHERE id=?`, id))
}

// GetImportedMediaByAttempt returns the committed timestamp used for decaying
// outcome evidence when a process first observes an older import after restart.
func (r *Repository) GetImportedMediaByAttempt(attemptID int64) (*ImportedMediaFile, error) {
	return scanImportedMedia(r.exec().QueryRow(`SELECT id, intent_id, attempt_id, import_plan_id, source_path, path, size_bytes, mode, show_tmdb_id, episodes, content_digest, imported_at, removed_at, removal_operation_id FROM fulfillment_imported_media_files WHERE attempt_id=?`, attemptID))
}

// ListImportedMediaByAttempt returns every file one attempt committed. A TV
// season pack commits one single-episode file per episode under a single
// attempt, so an attempt's whole file set is what covers sibling episodes.
func (r *Repository) ListImportedMediaByAttempt(attemptID int64) ([]*ImportedMediaFile, error) {
	rows, err := r.exec().Query(`SELECT id, intent_id, attempt_id, import_plan_id, source_path, path, size_bytes, mode, show_tmdb_id, episodes, content_digest, imported_at, removed_at, removal_operation_id FROM fulfillment_imported_media_files WHERE attempt_id=? AND removed_at IS NULL ORDER BY id`, attemptID)
	if err != nil {
		return nil, fmt.Errorf("list imported media by attempt: %w", err)
	}
	defer rows.Close()
	var files []*ImportedMediaFile
	for rows.Next() {
		file, err := scanImportedMedia(rows)
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	return files, rows.Err()
}

// ListImportedMediaFiles returns durable import commits for post-commit
// projections that may have been interrupted between commit and delivery.
func (r *Repository) ListImportedMediaFiles() ([]*ImportedMediaFile, error) {
	rows, err := r.exec().Query(`SELECT id, intent_id, attempt_id, import_plan_id, source_path, path, size_bytes, mode, show_tmdb_id, episodes, content_digest, imported_at, removed_at, removal_operation_id FROM fulfillment_imported_media_files WHERE removed_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list imported media files: %w", err)
	}
	defer rows.Close()
	var files []*ImportedMediaFile
	for rows.Next() {
		file, err := scanImportedMedia(rows)
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	return files, rows.Err()
}

// MarkImportedMediaRemoved preserves the import record as an audit tombstone
// while removing it from active library reconciliation.
func (r *Repository) MarkImportedMediaRemoved(id, operationID int64, now time.Time) error {
	_, err := r.exec().Exec(`UPDATE fulfillment_imported_media_files SET removed_at=?, removal_operation_id=? WHERE id=? AND removed_at IS NULL`, fmtTime(now), operationID, id)
	return err
}

// FenceImport prevents a removal-confirmed intent from publishing or resuming
// an import after a crash. Inserting the same fence is intentionally a no-op.
func (r *Repository) FenceImport(intentID, operationID int64, now time.Time) error {
	_, err := r.exec().Exec(`INSERT INTO fulfillment_import_fences(intent_id, removal_operation_id, created_at) VALUES (?,?,?) ON CONFLICT(intent_id) DO NOTHING`, intentID, operationID, fmtTime(now))
	return err
}

// ClearImportFence lifts a removal fence so a re-requested intent can import
// again. Removal keeps its audit rows; only the block on future imports goes.
func (r *Repository) ClearImportFence(intentID int64) error {
	_, err := r.exec().Exec(`DELETE FROM fulfillment_import_fences WHERE intent_id=?`, intentID)
	return err
}

func (r *Repository) IsImportFenced(intentID int64) (bool, error) {
	var n int
	err := r.exec().QueryRow(`SELECT COUNT(*) FROM fulfillment_import_fences WHERE intent_id=?`, intentID).Scan(&n)
	return n > 0, err
}

// ListStuckAttemptingIntents returns intents parked at attempting with no live
// attempt. Every attempt is terminal, so nothing in the runtime advances these
// intents; restart recovery reschedules them through the retry controller.
func (r *Repository) ListStuckAttemptingIntents() ([]int64, error) {
	rows, err := r.exec().Query(`SELECT i.id FROM fulfillment_intents i
		WHERE i.state = ?
		AND NOT EXISTS (
			SELECT 1 FROM fulfillment_download_attempts a
			WHERE a.intent_id = i.id
			AND a.state NOT IN ('attempt.failed', 'attempt.cancelled', 'attempt.superseded', 'attempt.imported')
		)`, string(IntentAttempting))
	if err != nil {
		return nil, fmt.Errorf("list stuck attempting intents: %w", err)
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

// ListTerminalVerificationFailures returns the most recent terminal
// verification failures for attempting intents. Reconciliation checks these
// against the downloader before it replaces a missing or failed newer attempt:
// existing completed content must be verified before another release downloads.
func (r *Repository) ListTerminalVerificationFailures() ([]*DownloadAttempt, error) {
	rows, err := r.exec().Query(`
		SELECT a.id, a.intent_id, a.candidate_id, a.attempt_number, a.info_hash, a.state, a.reason,
		       a.downloader_hash, a.save_path, a.progress, a.policy_version, a.selected_profile_id, a.selected_profile_version, a.selected_candidate_rationale, a.selected_magnet
		FROM fulfillment_download_attempts a
		JOIN fulfillment_intents i ON i.id = a.intent_id
		WHERE a.state = ? AND a.reason = ? AND a.downloader_hash <> '' AND i.state = ?
		ORDER BY a.intent_id, a.attempt_number DESC`,
		string(AttemptFailed), string(ReasonAttemptVerificationFailed), string(IntentAttempting))
	if err != nil {
		return nil, fmt.Errorf("list terminal verification failures: %w", err)
	}
	defer rows.Close()
	var out []*DownloadAttempt
	for rows.Next() {
		a, err := scanAttempt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListAttemptsNeedingVerification supports restart recovery of work lost after
// a committed completion transition but before enqueue.
func (r *Repository) ListAttemptsNeedingVerification() ([]*DownloadAttempt, error) {
	rows, err := r.exec().Query(`SELECT id, intent_id, candidate_id, attempt_number, info_hash, state, reason,
		downloader_hash, save_path, progress, policy_version, selected_profile_id, selected_profile_version, selected_candidate_rationale, selected_magnet
		FROM fulfillment_download_attempts WHERE state IN ('attempt.awaiting_verification', 'attempt.verifying') ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list attempts needing verification: %w", err)
	}
	defer rows.Close()
	var out []*DownloadAttempt
	for rows.Next() {
		a, err := scanAttempt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListAttemptsNeedingImport restores import work after a crash between the
// verified transition and enqueue.
func (r *Repository) ListAttemptsNeedingImport() ([]*DownloadAttempt, error) {
	rows, err := r.exec().Query(`SELECT id, intent_id, candidate_id, attempt_number, info_hash, state, reason,
		downloader_hash, save_path, progress, policy_version, selected_profile_id, selected_profile_version, selected_candidate_rationale, selected_magnet
		FROM fulfillment_download_attempts WHERE state='attempt.verified' ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list attempts needing import: %w", err)
	}
	defer rows.Close()
	var attempts []*DownloadAttempt
	for rows.Next() {
		attempt, err := scanAttempt(rows)
		if err != nil {
			return nil, err
		}
		attempts = append(attempts, attempt)
	}
	return attempts, rows.Err()
}

// AppendTransition appends a transition record. A duplicate (entity_type,
// entity_id, idempotency_key) returns ErrDuplicate, which makes commands idempotent.
func (r *Repository) AppendTransition(t *Transition) error {
	res, err := r.exec().Exec(`
		INSERT INTO fulfillment_transitions
			(entity_type, entity_id, from_state, to_state, reason, actor,
			 idempotency_key, metadata, created_at)
		VALUES (?,?,?,?,?,?,?,?,?)`,
		t.EntityType, t.EntityID, t.FromState, t.ToState, t.Reason, t.Actor,
		nullString(t.IdempotencyKey), nullBytes(t.Metadata), fmtTime(t.CreatedAt))
	if err != nil {
		if isDuplicate(err) {
			return ErrDuplicate
		}
		return fmt.Errorf("append transition: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("append transition: last insert id: %w", err)
	}
	t.ID = id
	return nil
}

func (r *Repository) ListTransitionsByEntity(entityType EntityType, entityID int64) ([]*Transition, error) {
	rows, err := r.exec().Query(`
		SELECT id, entity_type, entity_id, from_state, to_state, reason, actor,
		       idempotency_key, metadata, created_at
		FROM fulfillment_transitions
		WHERE entity_type = ? AND entity_id = ? ORDER BY id`,
		entityType, entityID)
	if err != nil {
		return nil, fmt.Errorf("list transitions: %w", err)
	}
	defer rows.Close()
	var out []*Transition
	for rows.Next() {
		t, err := scanTransition(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

type rowScanner interface{ Scan(dest ...any) error }

func scanIntent(row rowScanner) (*Intent, error) {
	i := &Intent{}
	var created, updated string
	var legacyDownloadID sql.NullString
	err := row.Scan(&i.ID, &i.MediaType, &i.ExternalKey, &i.Title, &i.Year,
		&i.Monitored, &i.QualityProfileID, &i.RootFolderPath, &i.State, &i.Reason,
		&i.PolicyVersion, &created, &updated, &legacyDownloadID, &i.LegacyHasFile)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan intent: %w", err)
	}
	if legacyDownloadID.Valid {
		i.LegacyDownloadID = legacyDownloadID.String
	}
	if i.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	if i.UpdatedAt, err = parseTime(updated); err != nil {
		return nil, err
	}
	return i, nil
}

func scanSearchRun(row rowScanner) (*SearchRun, error) {
	s := &SearchRun{}
	var indexers, started, finished sql.NullString
	err := row.Scan(&s.ID, &s.IntentID, &s.Trigger, &s.Query, &indexers, &s.State,
		&s.Reason, &started, &finished, &s.Error)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan search run: %w", err)
	}
	if indexers.Valid {
		if err := json.Unmarshal([]byte(indexers.String), &s.Indexers); err != nil {
			return nil, fmt.Errorf("scan search run: indexers: %w", err)
		}
	}
	if started.Valid {
		t, err := parseTime(started.String)
		if err != nil {
			return nil, err
		}
		s.StartedAt = t
	}
	if finished.Valid {
		t, err := parseTime(finished.String)
		if err != nil {
			return nil, err
		}
		s.FinishedAt = t
	}
	return s, nil
}

func scanCandidate(row rowScanner) (*ReleaseCandidate, error) {
	c := &ReleaseCandidate{}
	var sources string
	var parsed sql.NullString
	err := row.Scan(&c.ID, &c.SearchRunID, &c.InfoHash, &c.Indexer, &sources, &c.Title,
		&c.SizeBytes, &c.Seeds, &c.Peers, &parsed, &c.Raw, &c.Accepted,
		&c.RejectReason, &c.Score, &c.Rank)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan candidate: %w", err)
	}
	if parsed.Valid {
		c.Parsed = []byte(parsed.String)
	}
	if err := json.Unmarshal([]byte(sources), &c.Sources); err != nil {
		return nil, fmt.Errorf("scan candidate sources: %w", err)
	}
	return c, nil
}

func scanQueryAttempt(row rowScanner) (*SearchQueryAttempt, error) {
	a := &SearchQueryAttempt{Errors: map[string]string{}, Observations: []*SearchCandidateObservation{}}
	var indexers, sources, errorsJSON, started, finished string
	if err := row.Scan(&a.ID, &a.SearchRunID, &a.Sequence, &a.Query, &a.Category, &a.Page, &indexers,
		&sources, &a.DurationMS, &errorsJSON, &a.CandidateCount, &a.NextAction, &started, &finished); err != nil {
		return nil, fmt.Errorf("scan query attempt: %w", err)
	}
	if err := json.Unmarshal([]byte(indexers), &a.Indexers); err != nil {
		return nil, fmt.Errorf("scan query attempt: indexers: %w", err)
	}
	if err := json.Unmarshal([]byte(sources), &a.Sources); err != nil {
		return nil, fmt.Errorf("scan query attempt: sources: %w", err)
	}
	if err := json.Unmarshal([]byte(errorsJSON), &a.Errors); err != nil {
		return nil, fmt.Errorf("scan query attempt: errors: %w", err)
	}
	var err error
	if a.StartedAt, err = parseTime(started); err != nil {
		return nil, err
	}
	if a.FinishedAt, err = parseTime(finished); err != nil {
		return nil, err
	}
	return a, nil
}

func scanSearchCandidateObservation(row rowScanner) (*SearchCandidateObservation, error) {
	o := &SearchCandidateObservation{}
	var indexers, sources, observed string
	var parsed sql.NullString
	if err := row.Scan(&o.ID, &o.QueryAttemptID, &o.InfoHash, &indexers, &sources, &parsed, &o.Raw, &o.PolicyEvidence,
		&o.Accepted, &o.RejectReason, &o.Score, &observed); err != nil {
		return nil, fmt.Errorf("scan candidate observation: %w", err)
	}
	if err := json.Unmarshal([]byte(indexers), &o.Indexers); err != nil {
		return nil, fmt.Errorf("scan candidate observation indexers: %w", err)
	}
	if err := json.Unmarshal([]byte(sources), &o.Sources); err != nil {
		return nil, fmt.Errorf("scan candidate observation sources: %w", err)
	}
	if parsed.Valid {
		o.Parsed = []byte(parsed.String)
	}
	var err error
	o.ObservedAt, err = parseTime(observed)
	return o, err
}

func scanReservoirEntry(row rowScanner) (*CandidateReservoirEntry, error) {
	e := &CandidateReservoirEntry{}
	var sourceID sql.NullInt64
	var parsed, evidence sql.NullString
	var indexers, sources, firstSeen, lastSeen string
	if err := row.Scan(&e.ID, &e.IntentID, &e.InfoHash, &sourceID, &e.Title, &indexers, &sources, &parsed, &e.Raw, &evidence,
		&e.Accepted, &e.RejectReason, &e.Score, &e.Rank, &e.PolicyVersion, &firstSeen, &lastSeen); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan reservoir: %w", err)
	}
	if sourceID.Valid {
		e.SourceCandidateID = sourceID.Int64
	}
	if parsed.Valid {
		e.Parsed = []byte(parsed.String)
	}
	if evidence.Valid {
		e.PolicyEvidence = []byte(evidence.String)
	}
	if err := json.Unmarshal([]byte(indexers), &e.Indexers); err != nil {
		return nil, fmt.Errorf("scan reservoir: indexers: %w", err)
	}
	if err := json.Unmarshal([]byte(sources), &e.Sources); err != nil {
		return nil, fmt.Errorf("scan reservoir: sources: %w", err)
	}
	var err error
	if e.FirstSeenAt, err = parseTime(firstSeen); err != nil {
		return nil, err
	}
	if e.LastSeenAt, err = parseTime(lastSeen); err != nil {
		return nil, err
	}
	return e, nil
}

func scanAttempt(row rowScanner) (*DownloadAttempt, error) {
	a := &DownloadAttempt{}
	var candidateID sql.NullInt64
	var rationale sql.NullString
	err := row.Scan(&a.ID, &a.IntentID, &candidateID, &a.AttemptNumber, &a.InfoHash,
		&a.State, &a.Reason, &a.DownloaderHash, &a.SavePath, &a.Progress,
		&a.PolicyVersion, &a.SelectedProfileID, &a.SelectedProfileVersion, &rationale, &a.SelectedMagnet)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan attempt: %w", err)
	}
	if candidateID.Valid {
		a.CandidateID = candidateID.Int64
	}
	if rationale.Valid {
		a.SelectedCandidateRationale = []byte(rationale.String)
	}
	return a, nil
}

// canonicalOrLegacyHash normalizes valid BTIH identities while retaining
// malformed historic values in a readable, case-insensitive form.
func canonicalOrLegacyHash(value string) string {
	if canonical, ok := indexer.CanonicalInfoHash(value); ok {
		return canonical
	}
	return strings.ToLower(strings.TrimSpace(value))
}

func scanReleaseBlacklist(row rowScanner) (*ReleaseBlacklist, error) {
	rule := &ReleaseBlacklist{}
	var originatingAttemptID sql.NullInt64
	var expiresAt sql.NullString
	var createdAt string
	if err := row.Scan(&rule.ID, &rule.IntentID, &rule.CanonicalHash, &originatingAttemptID,
		&rule.ClassificationReason, &expiresAt, &rule.Actor, &createdAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan release blacklist: %w", err)
	}
	if originatingAttemptID.Valid {
		rule.OriginatingAttemptID = originatingAttemptID.Int64
	}
	if expiresAt.Valid {
		var err error
		rule.ExpiresAt, err = parseTime(expiresAt.String)
		if err != nil {
			return nil, err
		}
	}
	var err error
	rule.CreatedAt, err = parseTime(createdAt)
	if err != nil {
		return nil, err
	}
	return rule, nil
}

func scanReplacementOutcome(row rowScanner) (*ReplacementOutcome, error) {
	outcome := &ReplacementOutcome{}
	var successor sql.NullInt64
	var createdAt, updatedAt string
	if err := row.Scan(&outcome.OriginatingAttemptID, &successor, &outcome.SelectionState, &outcome.RemovalState,
		&outcome.LastError, &createdAt, &updatedAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan replacement outcome: %w", err)
	}
	if successor.Valid {
		outcome.SuccessorAttemptID = successor.Int64
	}
	var err error
	if outcome.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, err
	}
	if outcome.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return nil, err
	}
	return outcome, nil
}

func scanAttemptObservation(row rowScanner) (*AttemptObservation, error) {
	o := &AttemptObservation{}
	var snapshot sql.NullString
	var observedAt string
	if err := row.Scan(&o.AttemptID, &o.Status, &snapshot, &observedAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan attempt observation: %w", err)
	}
	if snapshot.Valid {
		if err := json.Unmarshal([]byte(snapshot.String), &o.Torrent); err != nil {
			return nil, fmt.Errorf("scan attempt observation: torrent: %w", err)
		}
	}
	var err error
	if o.ObservedAt, err = parseTime(observedAt); err != nil {
		return nil, err
	}
	return o, nil
}

func scanDownloaderHealth(row rowScanner) (*DownloaderHealth, error) {
	h := &DownloaderHealth{}
	var lastAttemptAt, updatedAt string
	var lastSuccessAt, affected, orphans sql.NullString
	if err := row.Scan(&h.Name, &h.State, &h.Reason, &lastAttemptAt, &lastSuccessAt,
		&affected, &orphans, &updatedAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan downloader health: %w", err)
	}
	var err error
	if h.LastAttemptAt, err = parseTime(lastAttemptAt); err != nil {
		return nil, err
	}
	if lastSuccessAt.Valid {
		if h.LastSuccessAt, err = parseTime(lastSuccessAt.String); err != nil {
			return nil, err
		}
	}
	if h.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return nil, err
	}
	if affected.Valid {
		if err := json.Unmarshal([]byte(affected.String), &h.AffectedAttemptIDs); err != nil {
			return nil, fmt.Errorf("scan downloader health: affected attempt IDs: %w", err)
		}
	}
	if orphans.Valid {
		if err := json.Unmarshal([]byte(orphans.String), &h.OrphanHashes); err != nil {
			return nil, fmt.Errorf("scan downloader health: orphan hashes: %w", err)
		}
	}
	if h.AffectedAttemptIDs == nil {
		h.AffectedAttemptIDs = []int64{}
	}
	if h.OrphanHashes == nil {
		h.OrphanHashes = []string{}
	}
	return h, nil
}

func scanCandidateDownloadRanking(row rowScanner) (*CandidateDownloadRanking, error) {
	c := &CandidateDownloadRanking{}
	var poorSince, cooldownUntil, lastObservedAt, lastProgressAt, createdAt, updatedAt sql.NullString
	var lastAttemptID sql.NullInt64
	var evidence string
	if err := row.Scan(&c.ID, &c.IntentID, &c.CanonicalHash, &c.SearchScore, &c.SearchRank, &c.NormalizedSearchPrior,
		&c.DownloadScore, &c.ScorePolicyVersion, &evidence, &c.Disposition, &c.ConditionReason,
		&poorSince, &cooldownUntil, &lastObservedAt, &lastAttemptID,
		&c.ObservedRollingSpeedBytesPerSecond, &c.PredictedRemainingSeconds,
		&c.ConnectedSources, &c.Availability, &lastProgressAt, &c.TrialCount, &c.ReturnCount,
		&createdAt, &updatedAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan candidate ranking: %w", err)
	}
	c.Evidence = []byte(evidence)
	if lastAttemptID.Valid {
		c.LastAttemptID = lastAttemptID.Int64
	}
	var parseErr error
	if poorSince.Valid {
		if c.PoorSince, parseErr = parseTime(poorSince.String); parseErr != nil {
			return nil, parseErr
		}
	}
	if cooldownUntil.Valid {
		if c.CooldownUntil, parseErr = parseTime(cooldownUntil.String); parseErr != nil {
			return nil, parseErr
		}
	}
	if lastObservedAt.Valid {
		if c.LastObservedAt, parseErr = parseTime(lastObservedAt.String); parseErr != nil {
			return nil, parseErr
		}
	}
	if lastProgressAt.Valid {
		if c.LastProgressAt, parseErr = parseTime(lastProgressAt.String); parseErr != nil {
			return nil, parseErr
		}
	}
	if c.CreatedAt, parseErr = parseTime(createdAt.String); parseErr != nil {
		return nil, parseErr
	}
	if c.UpdatedAt, parseErr = parseTime(updatedAt.String); parseErr != nil {
		return nil, parseErr
	}
	return c, nil
}

func scanCandidateSwitchDecision(row rowScanner) (*CandidateSwitchDecision, error) {
	d := &CandidateSwitchDecision{}
	var fromAttemptID, toAttemptID sql.NullInt64
	var evidence, activationEvidence, createdAt string
	if err := row.Scan(&d.ID, &d.IntentID, &fromAttemptID, &toAttemptID, &d.FromHash, &d.ToHash,
		&d.DecisionKind, &d.FromScore, &d.ToScore, &d.Margin, &d.Reason, &evidence,
		&d.PolicyVersion, &d.IdempotencyKey, &createdAt, &d.ActivationState, &activationEvidence); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan candidate switch decision: %w", err)
	}
	d.Evidence = []byte(evidence)
	d.ActivationEvidence = []byte(activationEvidence)
	if fromAttemptID.Valid {
		d.FromAttemptID = fromAttemptID.Int64
	}
	if toAttemptID.Valid {
		d.ToAttemptID = toAttemptID.Int64
	}
	var err error
	if d.CreatedAt, err = parseTime(createdAt); err != nil {
		return nil, err
	}
	return d, nil
}

func scanVerifiedMedia(row rowScanner) (*VerifiedMediaFile, error) {
	f := &VerifiedMediaFile{}
	var attemptID sql.NullInt64
	var verified string
	var episodes string
	var warnings string
	if err := row.Scan(&f.ID, &f.IntentID, &attemptID, &f.Path, &f.SizeBytes,
		&f.Kind, &f.ShowTMDbID, &episodes, &f.Confidence, &warnings,
		&f.ContentDigest, &verified); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan verified media file: %w", err)
	}
	if attemptID.Valid {
		f.AttemptID = attemptID.Int64
	}
	if err := json.Unmarshal([]byte(episodes), &f.Episodes); err != nil {
		return nil, fmt.Errorf("scan verified media file: episodes: %w", err)
	}
	if err := json.Unmarshal([]byte(warnings), &f.Warnings); err != nil {
		return nil, fmt.Errorf("scan verified media file: warnings: %w", err)
	}
	t, err := parseTime(verified)
	if err != nil {
		return nil, err
	}
	f.VerifiedAt = t
	return f, nil
}

func scanVerificationResult(row rowScanner) (*VerificationResult, error) {
	v := &VerificationResult{}
	var evidence sql.NullString
	var createdAt string
	if err := row.Scan(&v.ID, &v.IntentID, &v.AttemptID, &v.Status, &v.Reason,
		&v.Path, &v.SizeBytes, &evidence, &createdAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan verification result: %w", err)
	}
	if evidence.Valid {
		v.Evidence = []byte(evidence.String)
	}
	var err error
	v.CreatedAt, err = parseTime(createdAt)
	return v, err
}

func scanImportPlan(row rowScanner) (*ImportPlan, error) {
	p := &ImportPlan{}
	var created, updated string
	if err := row.Scan(&p.ID, &p.IntentID, &p.AttemptID, &p.SourcePath, &p.DestinationPath, &p.StagingPath, &p.RequestedMode, &p.EffectiveMode, &p.SizeBytes, &p.ContentDigest, &p.State, &p.FailureReason, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan import plan: %w", err)
	}
	var err error
	if p.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	if p.UpdatedAt, err = parseTime(updated); err != nil {
		return nil, err
	}
	return p, nil
}

func scanImportedMedia(row rowScanner) (*ImportedMediaFile, error) {
	f := &ImportedMediaFile{}
	var imported string
	var removed sql.NullString
	var operation sql.NullInt64
	var episodes string
	if err := row.Scan(&f.ID, &f.IntentID, &f.AttemptID, &f.ImportPlanID, &f.SourcePath, &f.Path, &f.SizeBytes, &f.Mode, &f.ShowTMDbID, &episodes, &f.ContentDigest, &imported, &removed, &operation); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan imported media: %w", err)
	}
	if err := json.Unmarshal([]byte(episodes), &f.Episodes); err != nil {
		return nil, fmt.Errorf("scan imported media: episodes: %w", err)
	}
	var err error
	f.ImportedAt, err = parseTime(imported)
	if removed.Valid {
		f.RemovedAt, err = parseTime(removed.String)
	}
	f.RemovalOperationID = operation.Int64
	return f, err
}

func scanTransition(row rowScanner) (*Transition, error) {
	t := &Transition{}
	var idem, metadata, created sql.NullString
	if err := row.Scan(&t.ID, &t.EntityType, &t.EntityID, &t.FromState,
		&t.ToState, &t.Reason, &t.Actor, &idem, &metadata, &created); err != nil {
		if err == sql.ErrNoRows {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan transition: %w", err)
	}
	if idem.Valid {
		t.IdempotencyKey = idem.String
	}
	if metadata.Valid {
		t.Metadata = []byte(metadata.String)
	}
	if created.Valid {
		ts, err := parseTime(created.String)
		if err != nil {
			return nil, err
		}
		t.CreatedAt = ts
	}
	return t, nil
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullInt64(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}

func nullTimeString(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return fmtTime(t)
}

func nullBytes(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

func marshalInt64s(values []int64) (string, error) {
	if values == nil {
		values = []int64{}
	}
	b, err := json.Marshal(values)
	return string(b), err
}

func marshalStrings(values []string) (string, error) {
	if values == nil {
		values = []string{}
	}
	b, err := json.Marshal(values)
	return string(b), err
}

func marshalSourceReferences(sources []SourceReference) (string, error) {
	if sources == nil {
		sources = []SourceReference{}
	}
	encoded, err := json.Marshal(sources)
	return string(encoded), err
}

func requireAffected(res sql.Result, kind string, id int64) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update %s %d: rows affected: %w", kind, id, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// CompareAndSwapIntentState moves an intent to toState only while it is still
// in expectedState. Returns false on concurrent modification.
func (r *Repository) CompareAndSwapIntentState(id int64, expectedState, toState, reason string, policyVersion int, updatedAt time.Time) (bool, error) {
	res, err := r.exec().Exec(`
		UPDATE fulfillment_intents SET state=?, reason=?, policy_version=?, updated_at=?
		WHERE id=? AND state=?`,
		toState, reason, policyVersion, fmtTime(updatedAt), id, expectedState)
	if err != nil {
		return false, fmt.Errorf("cas intent %d: %w", id, err)
	}
	return affectedOne(res)
}

// CompareAndSwapAttemptState is the attempt analog of CompareAndSwapIntentState.
func (r *Repository) CompareAndSwapAttemptState(id int64, expectedState, toState, reason string, policyVersion int) (bool, error) {
	res, err := r.exec().Exec(`
		UPDATE fulfillment_download_attempts SET state=?, reason=?, policy_version=?
		WHERE id=? AND state=?`,
		toState, reason, policyVersion, id, expectedState)
	if err != nil {
		return false, fmt.Errorf("cas attempt %d: %w", id, err)
	}
	return affectedOne(res)
}

// CompareAndSwapSearchRunState is the search-run analog.
func (r *Repository) CompareAndSwapSearchRunState(id int64, expectedState, toState, reason string, finishedAt, errMsg string) (bool, error) {
	res, err := r.exec().Exec(`
		UPDATE fulfillment_search_runs SET
			state=?, reason=?, finished_at=COALESCE(?, finished_at), error=?
		WHERE id=? AND state=?`,
		toState, reason, nullString(finishedAt), errMsg, id, expectedState)
	if err != nil {
		return false, fmt.Errorf("cas search run %d: %w", id, err)
	}
	return affectedOne(res)
}

// FindTransitionByKey returns the recorded transition for an idempotency key,
// or ErrNotFound.
func (r *Repository) FindTransitionByKey(entityType EntityType, entityID int64, idempotencyKey string) (*Transition, error) {
	return scanTransition(r.exec().QueryRow(`
		SELECT id, entity_type, entity_id, from_state, to_state, reason, actor,
		       idempotency_key, metadata, created_at
		FROM fulfillment_transitions
		WHERE entity_type = ? AND entity_id = ? AND idempotency_key = ?`,
		entityType, entityID, idempotencyKey))
}

func affectedOne(res sql.Result) (bool, error) {
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("rows affected: %w", err)
	}
	return n == 1, nil
}

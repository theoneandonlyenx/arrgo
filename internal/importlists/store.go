package importlists

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Clock interface{ Now() time.Time }

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

// Store persists lists, exclusions and provider credentials in SQLite.
type Store struct {
	db    *sql.DB
	clock Clock
}

func NewStore(db *sql.DB, clock Clock) *Store {
	if clock == nil {
		clock = realClock{}
	}
	return &Store{db: db, clock: clock}
}

var (
	_ ExclusionStore  = (*Store)(nil)
	_ CredentialStore = (*Store)(nil)
)

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

const listColumns = `id, name, kind, source, media_type, enabled, quality_profile_id, root_folder_path, monitor,
	search_on_add, sync_interval_minutes, next_sync_at, last_sync_at, last_status, last_error, last_found,
	last_added, last_existing, last_excluded, last_unresolved, created_at, updated_at`

type rowScanner interface{ Scan(...any) error }

func scanList(row rowScanner) (*List, error) {
	var l List
	var next, last, created, updated string
	if err := row.Scan(&l.ID, &l.Name, &l.Kind, &l.Source, &l.MediaType, &l.Enabled, &l.QualityProfileID,
		&l.RootFolderPath, &l.Monitor, &l.SearchOnAdd, &l.SyncIntervalMinutes, &next, &last, &l.LastStatus,
		&l.LastError, &l.LastFound, &l.LastAdded, &l.LastExisting, &l.LastExcluded, &l.LastUnresolved,
		&created, &updated); err != nil {
		return nil, err
	}
	l.NextSyncAt, l.LastSyncAt, l.CreatedAt, l.UpdatedAt = parseTime(next), parseTime(last), parseTime(created), parseTime(updated)
	return &l, nil
}

func (s *Store) queryLists(ctx context.Context, where string, args ...any) ([]List, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+listColumns+` FROM import_lists `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("query import lists: %w", err)
	}
	defer rows.Close()
	lists := []List{}
	for rows.Next() {
		l, err := scanList(rows)
		if err != nil {
			return nil, fmt.Errorf("scan import list: %w", err)
		}
		lists = append(lists, *l)
	}
	return lists, rows.Err()
}

func (s *Store) ListLists(ctx context.Context) ([]List, error) {
	return s.queryLists(ctx, `ORDER BY name COLLATE NOCASE, id`)
}

// DueLists returns enabled lists whose next sync time has passed.
func (s *Store) DueLists(ctx context.Context, now time.Time) ([]List, error) {
	return s.queryLists(ctx, `WHERE enabled = 1 AND next_sync_at <= ? ORDER BY next_sync_at, id`, formatTime(now))
}

func (s *Store) GetList(ctx context.Context, id int64) (*List, error) {
	l, err := scanList(s.db.QueryRowContext(ctx, `SELECT `+listColumns+` FROM import_lists WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get import list %d: %w", id, err)
	}
	return l, nil
}

// CreateList validates in and schedules the first sync right away.
func (s *Store) CreateList(ctx context.Context, in ListInput) (*List, error) {
	if err := in.Normalize(); err != nil {
		return nil, err
	}
	now := formatTime(s.clock.Now())
	res, err := s.db.ExecContext(ctx, `INSERT INTO import_lists (name, kind, source, media_type, enabled,
		quality_profile_id, root_folder_path, monitor, search_on_add, sync_interval_minutes, next_sync_at,
		created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		in.Name, in.Kind, in.Source, in.MediaType, in.Enabled, in.QualityProfileID, in.RootFolderPath,
		in.Monitor, in.SearchOnAdd, in.SyncIntervalMinutes, now, now, now)
	if err != nil {
		return nil, fmt.Errorf("create import list: %w", err)
	}
	id, _ := res.LastInsertId()
	return s.GetList(ctx, id)
}

// UpdateList replaces the editable fields. A changed list syncs again right
// away; the last outcome stays until then.
func (s *Store) UpdateList(ctx context.Context, id int64, in ListInput) (*List, error) {
	if err := in.Normalize(); err != nil {
		return nil, err
	}
	now := formatTime(s.clock.Now())
	res, err := s.db.ExecContext(ctx, `UPDATE import_lists SET name=?, kind=?, source=?, media_type=?, enabled=?,
		quality_profile_id=?, root_folder_path=?, monitor=?, search_on_add=?, sync_interval_minutes=?,
		next_sync_at=?, updated_at=? WHERE id=?`,
		in.Name, in.Kind, in.Source, in.MediaType, in.Enabled, in.QualityProfileID, in.RootFolderPath,
		in.Monitor, in.SearchOnAdd, in.SyncIntervalMinutes, now, now, id)
	if err != nil {
		return nil, fmt.Errorf("update import list %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return s.GetList(ctx, id)
}

// MarkDue schedules a list's next sync for now.
func (s *Store) MarkDue(ctx context.Context, id int64, now time.Time) (*List, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE import_lists SET next_sync_at = ? WHERE id = ?`, formatTime(now), id)
	if err != nil {
		return nil, fmt.Errorf("schedule import list %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return s.GetList(ctx, id)
}

// DeleteList removes the list only; titles it added stay in the library.
func (s *Store) DeleteList(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM import_lists WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete import list %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SyncResult is the outcome of one sync, stored on the list.
type SyncResult struct {
	Status                                       string
	Error                                        string
	Found, Added, Existing, Excluded, Unresolved int
	SyncedAt, NextSyncAt                         time.Time
}

func (s *Store) RecordSync(ctx context.Context, id int64, r SyncResult) error {
	_, err := s.db.ExecContext(ctx, `UPDATE import_lists SET last_status=?, last_error=?, last_found=?, last_added=?,
		last_existing=?, last_excluded=?, last_unresolved=?, last_sync_at=?, next_sync_at=? WHERE id=?`,
		r.Status, r.Error, r.Found, r.Added, r.Existing, r.Excluded, r.Unresolved,
		formatTime(r.SyncedAt), formatTime(r.NextSyncAt), id)
	if err != nil {
		return fmt.Errorf("record import list %d sync: %w", id, err)
	}
	return nil
}

const exclusionColumns = `id, media_type, tmdb_id, tvdb_id, title, year, created_at`

func scanExclusion(row rowScanner) (*Exclusion, error) {
	var e Exclusion
	var created string
	if err := row.Scan(&e.ID, &e.MediaType, &e.TmdbID, &e.TvdbID, &e.Title, &e.Year, &created); err != nil {
		return nil, err
	}
	e.CreatedAt = parseTime(created)
	return &e, nil
}

func (s *Store) ListExclusions(ctx context.Context, mediaType MediaType) ([]Exclusion, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+exclusionColumns+` FROM import_exclusions
		WHERE ? = '' OR media_type = ? ORDER BY title COLLATE NOCASE, id`, mediaType, mediaType)
	if err != nil {
		return nil, fmt.Errorf("list exclusions: %w", err)
	}
	defer rows.Close()
	out := []Exclusion{}
	for rows.Next() {
		e, err := scanExclusion(rows)
		if err != nil {
			return nil, fmt.Errorf("scan exclusion: %w", err)
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

func (s *Store) GetExclusion(ctx context.Context, id int64) (*Exclusion, error) {
	e, err := scanExclusion(s.db.QueryRowContext(ctx, `SELECT `+exclusionColumns+` FROM import_exclusions WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get exclusion %d: %w", id, err)
	}
	return e, nil
}

func (s *Store) AddExclusion(ctx context.Context, e Exclusion) (*Exclusion, error) {
	e.Title = strings.TrimSpace(e.Title)
	if (e.MediaType != MediaMovie && e.MediaType != MediaShow) || e.TmdbID < 0 || e.TvdbID < 0 || (e.TmdbID == 0 && e.TvdbID == 0) || len(e.Title) > 500 {
		return nil, fmt.Errorf("%w: an exclusion needs a media type and a TMDb or TVDB ID", ErrInvalid)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO import_exclusions (media_type, tmdb_id, tvdb_id, title, year, created_at)
		VALUES (?,?,?,?,?,?) ON CONFLICT (media_type, tmdb_id, tvdb_id) DO NOTHING`,
		e.MediaType, e.TmdbID, e.TvdbID, e.Title, e.Year, formatTime(s.clock.Now()))
	if err != nil {
		return nil, fmt.Errorf("add exclusion: %w", err)
	}
	stored, err := scanExclusion(s.db.QueryRowContext(ctx, `SELECT `+exclusionColumns+` FROM import_exclusions
		WHERE media_type = ? AND tmdb_id = ? AND tvdb_id = ?`, e.MediaType, e.TmdbID, e.TvdbID))
	if err != nil {
		return nil, fmt.Errorf("read exclusion: %w", err)
	}
	return stored, nil
}

func (s *Store) DeleteExclusion(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM import_exclusions WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete exclusion %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// excludedIDs holds the excluded TMDb and TVDB IDs of one media type.
type excludedIDs struct{ tmdb, tvdb map[int]bool }

func (x excludedIDs) has(item Item) bool {
	return (item.TmdbID > 0 && x.tmdb[item.TmdbID]) || (item.TvdbID > 0 && x.tvdb[item.TvdbID])
}

func (s *Store) excludedSet(ctx context.Context, mediaType MediaType) (excludedIDs, error) {
	exclusions, err := s.ListExclusions(ctx, mediaType)
	if err != nil {
		return excludedIDs{}, err
	}
	set := excludedIDs{tmdb: map[int]bool{}, tvdb: map[int]bool{}}
	for _, e := range exclusions {
		if e.TmdbID > 0 {
			set.tmdb[e.TmdbID] = true
		}
		if e.TvdbID > 0 {
			set.tvdb[e.TvdbID] = true
		}
	}
	return set, nil
}

// GetCredentials returns the stored credentials, or empty ones for a provider
// that has none yet.
func (s *Store) GetCredentials(ctx context.Context, provider string) (*Credentials, error) {
	c := Credentials{Provider: provider}
	var expires, deviceExpires string
	err := s.db.QueryRowContext(ctx, `SELECT client_id, client_secret, access_token, refresh_token, expires_at,
		device_code, user_code, verification_url, device_expires_at, poll_interval_seconds
		FROM import_list_credentials WHERE provider = ?`, provider).Scan(&c.ClientID, &c.ClientSecret,
		&c.AccessToken, &c.RefreshToken, &expires, &c.DeviceCode, &c.UserCode, &c.VerificationURL,
		&deviceExpires, &c.PollInterval)
	if errors.Is(err, sql.ErrNoRows) {
		return &c, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get %s credentials: %w", provider, err)
	}
	c.ExpiresAt, c.DeviceExpiresAt = parseTime(expires), parseTime(deviceExpires)
	return &c, nil
}

func (s *Store) SaveCredentials(ctx context.Context, c *Credentials) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO import_list_credentials (provider, client_id, client_secret,
		access_token, refresh_token, expires_at, device_code, user_code, verification_url, device_expires_at,
		poll_interval_seconds, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT (provider) DO UPDATE SET client_id=excluded.client_id, client_secret=excluded.client_secret,
		access_token=excluded.access_token, refresh_token=excluded.refresh_token, expires_at=excluded.expires_at,
		device_code=excluded.device_code, user_code=excluded.user_code, verification_url=excluded.verification_url,
		device_expires_at=excluded.device_expires_at, poll_interval_seconds=excluded.poll_interval_seconds,
		updated_at=excluded.updated_at`,
		c.Provider, c.ClientID, c.ClientSecret, c.AccessToken, c.RefreshToken, formatTime(c.ExpiresAt),
		c.DeviceCode, c.UserCode, c.VerificationURL, formatTime(c.DeviceExpiresAt), c.PollInterval,
		formatTime(s.clock.Now()))
	if err != nil {
		return fmt.Errorf("save %s credentials: %w", c.Provider, err)
	}
	return nil
}

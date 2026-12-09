// Package apikeys stores named, scoped, revocable API keys. Only a SHA-256
// hash of each key is stored; the plaintext exists once, at creation.
package apikeys

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Scope names one route group a key may use.
type Scope string

const (
	// ScopeRadarr allows the Radarr-compatible API.
	ScopeRadarr Scope = "radarr"
	// ScopeSonarr allows the Sonarr-compatible API.
	ScopeSonarr Scope = "sonarr"
	// ScopeRead allows safe (GET/HEAD) methods on the admin API.
	ScopeRead Scope = "read"
	// ScopePush allows only autobrr's release push endpoint.
	ScopePush Scope = "push"
	// ScopeAdmin allows the whole admin API.
	ScopeAdmin Scope = "admin"

	// LegacyName is the name given to the pre-scoped single key.
	LegacyName = "Seerr"

	legacyMigrationMarker = "api_key_legacy_migrated"
	touchInterval         = 60 * time.Second
)

// AllScopes lists every scope in display order.
var AllScopes = []Scope{ScopeRadarr, ScopeSonarr, ScopeRead, ScopePush, ScopeAdmin}

// LegacyScopes are the route groups the old single key could reach: the
// Radarr and Sonarr compatibility APIs, including the autobrr push endpoint.
var LegacyScopes = []Scope{ScopeRadarr, ScopeSonarr, ScopePush}

var (
	// ErrInvalidKey is returned when no key matches the presented plaintext.
	ErrInvalidKey = errors.New("invalid API key")
	// ErrKeyNotFound is returned when a key ID does not exist.
	ErrKeyNotFound = errors.New("API key not found")
	// ErrInvalidScope is returned for an unknown or empty scope list.
	ErrInvalidScope = errors.New("invalid API key scope")
)

// Key is a key's public metadata. It deliberately has no hash or plaintext.
type Key struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Scopes     []Scope    `json:"scopes"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	RevokedAt  *time.Time `json:"revokedAt,omitempty"`
}

// Has reports whether the key carries the given scope.
func (k *Key) Has(scope Scope) bool {
	for _, got := range k.Scopes {
		if got == scope {
			return true
		}
	}
	return false
}

// Store persists keys in SQLite.
type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) *Store { return &Store{db: db} }

// Create generates a key, stores its hash, and returns the plaintext once.
func (s *Store) Create(ctx context.Context, name string, scopes []Scope) (string, *Key, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil, errors.New("API key name is required")
	}
	scopes, err := normalizeScopes(scopes)
	if err != nil {
		return "", nil, err
	}
	token, err := generateToken()
	if err != nil {
		return "", nil, fmt.Errorf("generate API key: %w", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO api_keys (name, key_hash, scopes, created_at) VALUES (?, ?, ?, ?)
	`, name, hashToken(token), encodeScopes(scopes), now.Format(time.RFC3339))
	if err != nil {
		return "", nil, fmt.Errorf("save API key: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return "", nil, fmt.Errorf("read API key id: %w", err)
	}
	return token, &Key{ID: id, Name: name, Scopes: scopes, CreatedAt: now}, nil
}

// Bootstrap creates one key only when no non-revoked key exists. It never
// revokes an existing key, so calling it again is safe.
func (s *Store) Bootstrap(ctx context.Context, name string, scopes []Scope) (string, *Key, bool, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil, false, errors.New("API key name is required")
	}
	scopes, err := normalizeScopes(scopes)
	if err != nil {
		return "", nil, false, err
	}
	token, err := generateToken()
	if err != nil {
		return "", nil, false, fmt.Errorf("generate API key: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, false, fmt.Errorf("bootstrap API key: %w", err)
	}
	defer tx.Rollback()

	var active int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_keys WHERE revoked_at IS NULL`).Scan(&active); err != nil {
		return "", nil, false, fmt.Errorf("bootstrap API key: %w", err)
	}
	if active > 0 {
		if err := tx.Commit(); err != nil {
			return "", nil, false, fmt.Errorf("bootstrap API key: %w", err)
		}
		return "", nil, false, nil
	}

	now := time.Now().UTC().Truncate(time.Second)
	res, err := tx.ExecContext(ctx, `
		INSERT INTO api_keys (name, key_hash, scopes, created_at) VALUES (?, ?, ?, ?)
	`, name, hashToken(token), encodeScopes(scopes), now.Format(time.RFC3339))
	if err != nil {
		return "", nil, false, fmt.Errorf("save API key: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return "", nil, false, fmt.Errorf("read API key id: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", nil, false, fmt.Errorf("bootstrap API key: %w", err)
	}
	return token, &Key{ID: id, Name: name, Scopes: scopes, CreatedAt: now}, true, nil
}

// List returns every key, revoked ones included, without secrets.
func (s *Store) List(ctx context.Context) ([]Key, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, scopes, created_at, last_used_at, revoked_at
		FROM api_keys ORDER BY id
	`)
	if err != nil {
		return nil, fmt.Errorf("list API keys: %w", err)
	}
	defer rows.Close()

	keys := []Key{}
	for rows.Next() {
		key, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list API keys: %w", err)
	}
	return keys, nil
}

// Authenticate finds a non-revoked key matching token. The hash comparison is
// constant time so a wrong key cannot be narrowed down by timing.
func (s *Store) Authenticate(ctx context.Context, token string) (*Key, error) {
	if token == "" {
		return nil, ErrInvalidKey
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, key_hash, scopes, created_at, last_used_at, revoked_at
		FROM api_keys WHERE revoked_at IS NULL
	`)
	if err != nil {
		return nil, fmt.Errorf("authenticate API key: %w", err)
	}
	defer rows.Close()

	want := hashToken(token)
	var found *Key
	for rows.Next() {
		var hash string
		var key Key
		var scopes, created string
		var lastUsed, revoked sql.NullString
		if err := rows.Scan(&key.ID, &key.Name, &hash, &scopes, &created, &lastUsed, &revoked); err != nil {
			return nil, fmt.Errorf("read API key: %w", err)
		}
		if subtle.ConstantTimeCompare([]byte(hash), []byte(want)) != 1 {
			continue
		}
		if key.Scopes, err = decodeScopes(scopes); err != nil {
			return nil, err
		}
		if key.CreatedAt, err = parseTime(created); err != nil {
			return nil, fmt.Errorf("read API key created time: %w", err)
		}
		if key.LastUsedAt, err = parseNullTime(lastUsed); err != nil {
			return nil, fmt.Errorf("read API key last-used time: %w", err)
		}
		if key.RevokedAt, err = parseNullTime(revoked); err != nil {
			return nil, fmt.Errorf("read API key revoked time: %w", err)
		}
		found = &key
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("authenticate API key: %w", err)
	}
	if found == nil {
		return nil, ErrInvalidKey
	}
	return found, nil
}

// Touch records a successful use, at most once per touchInterval.
func (s *Store) Touch(ctx context.Context, id int64) error {
	cutoff := time.Now().UTC().Add(-touchInterval).Format(time.RFC3339)
	if _, err := s.db.ExecContext(ctx, `
		UPDATE api_keys SET last_used_at = ?
		WHERE id = ? AND (last_used_at IS NULL OR last_used_at < ?)
	`, time.Now().UTC().Truncate(time.Second).Format(time.RFC3339), id, cutoff); err != nil {
		return fmt.Errorf("record API key use: %w", err)
	}
	return nil
}

// Revoke stops a key from authenticating on its next request.
func (s *Store) Revoke(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE api_keys SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL
	`, time.Now().UTC().Truncate(time.Second).Format(time.RFC3339), id)
	if err != nil {
		return fmt.Errorf("revoke API key: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("revoke API key: %w", err)
	}
	if n > 0 {
		return nil
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_keys WHERE id = ?`, id).Scan(&exists); err != nil {
		return fmt.Errorf("revoke API key: %w", err)
	}
	if exists == 0 {
		return ErrKeyNotFound
	}
	return nil
}

// ActiveByName returns the newest non-revoked key with name, or ErrKeyNotFound.
func (s *Store) ActiveByName(ctx context.Context, name string) (*Key, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, scopes, created_at, last_used_at, revoked_at
		FROM api_keys WHERE name = ? AND revoked_at IS NULL ORDER BY id DESC LIMIT 1
	`, name)
	key, err := scanKey(row)
	if err == sql.ErrNoRows {
		return nil, ErrKeyNotFound
	}
	if err != nil {
		return nil, err
	}
	return &key, nil
}

// Rotate revokes the newest key named name and creates a replacement with the
// same scopes, or defaultScopes when no such key exists. The plaintext is
// returned once.
func (s *Store) Rotate(ctx context.Context, name string, defaultScopes []Scope) (string, *Key, error) {
	scopes := append([]Scope(nil), defaultScopes...)
	existing, err := s.ActiveByName(ctx, name)
	switch {
	case err == nil:
		scopes = existing.Scopes
		if err := s.Revoke(ctx, existing.ID); err != nil {
			return "", nil, err
		}
	case errors.Is(err, ErrKeyNotFound):
	default:
		return "", nil, err
	}
	return s.Create(ctx, name, scopes)
}

// MigrateLegacy converts the old single setting into a named key. It is
// restart-safe: a marker plus the Seerr name check stop a second key from
// appearing, and a revoked Seerr key is never resurrected.
func (s *Store) MigrateLegacy(ctx context.Context, legacy string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migrate legacy API key: %w", err)
	}
	defer tx.Rollback()

	var marker string
	err = tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, legacyMigrationMarker).Scan(&marker)
	switch {
	case err == nil && marker == "1":
		return tx.Commit()
	case err == nil:
	case errors.Is(err, sql.ErrNoRows):
	default:
		return fmt.Errorf("migrate legacy API key: %w", err)
	}

	now := time.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
	if legacy != "" {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO api_keys (name, key_hash, scopes, created_at)
			SELECT ?, ?, ?, ?
			WHERE NOT EXISTS (SELECT 1 FROM api_keys WHERE name = ?)
		`, LegacyName, hashToken(legacy), encodeScopes(LegacyScopes), now, LegacyName); err != nil {
			return fmt.Errorf("migrate legacy API key: %w", err)
		}
	}
	// The plaintext setting is no longer needed: the hash above replaces it.
	if _, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE key = 'api_key'`); err != nil {
		return fmt.Errorf("remove legacy API key setting: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO settings (key, value) VALUES (?, '1')
	`, legacyMigrationMarker); err != nil {
		return fmt.Errorf("record legacy API key migration: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrate legacy API key: %w", err)
	}
	return nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanKey(row rowScanner) (Key, error) {
	var key Key
	var scopes, created string
	var lastUsed, revoked sql.NullString
	if err := row.Scan(&key.ID, &key.Name, &scopes, &created, &lastUsed, &revoked); err != nil {
		return Key{}, err
	}
	var err error
	if key.Scopes, err = decodeScopes(scopes); err != nil {
		return Key{}, err
	}
	if key.CreatedAt, err = parseTime(created); err != nil {
		return Key{}, fmt.Errorf("read API key created time: %w", err)
	}
	if key.LastUsedAt, err = parseNullTime(lastUsed); err != nil {
		return Key{}, fmt.Errorf("read API key last-used time: %w", err)
	}
	if key.RevokedAt, err = parseNullTime(revoked); err != nil {
		return Key{}, fmt.Errorf("read API key revoked time: %w", err)
	}
	return key, nil
}

func parseNullTime(value sql.NullString) (*time.Time, error) {
	if !value.Valid || value.String == "" {
		return nil, nil
	}
	parsed, err := parseTime(value.String)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}

func parseTime(value string) (time.Time, error) {
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed, nil
	}
	return time.Parse("2006-01-02 15:04:05", value)
}

func normalizeScopes(scopes []Scope) ([]Scope, error) {
	if len(scopes) == 0 {
		return nil, ErrInvalidScope
	}
	seen := map[Scope]bool{}
	out := make([]Scope, 0, len(scopes))
	for _, scope := range scopes {
		if !validScope(scope) {
			return nil, ErrInvalidScope
		}
		if seen[scope] {
			continue
		}
		seen[scope] = true
		out = append(out, scope)
	}
	return out, nil
}

func validScope(scope Scope) bool {
	for _, known := range AllScopes {
		if scope == known {
			return true
		}
	}
	return false
}

func encodeScopes(scopes []Scope) string {
	parts := make([]string, len(scopes))
	for i, scope := range scopes {
		parts[i] = string(scope)
	}
	return strings.Join(parts, ",")
}

func decodeScopes(value string) ([]Scope, error) {
	if strings.TrimSpace(value) == "" {
		return nil, ErrInvalidScope
	}
	scopes := []Scope{}
	for _, part := range strings.Split(value, ",") {
		scope := Scope(strings.TrimSpace(part))
		if !validScope(scope) {
			return nil, ErrInvalidScope
		}
		scopes = append(scopes, scope)
	}
	return scopes, nil
}

func generateToken() (string, error) {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

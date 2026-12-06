package indexer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

var ErrConfigurationNotFound = errors.New("indexer configuration not found")

const maxConfigurationDuration = 5 * time.Minute

type Repository struct {
	db *sql.DB
}

// NewRepository creates a repository over an open, migrated SQLite database.
func NewRepository(db *sql.DB) *Repository { return &Repository{db: db} }

// ListConfigurations returns managed configurations in creation order.
func (r *Repository) ListConfigurations(ctx context.Context) ([]Configuration, error) {
	rows, err := r.db.QueryContext(ctx, configurationSelect+" ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("list indexer configurations: %w", err)
	}
	defer rows.Close()

	configurations := make([]Configuration, 0)
	for rows.Next() {
		configuration, err := scanConfiguration(rows)
		if err != nil {
			return nil, err
		}
		configurations = append(configurations, configuration)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list indexer configurations: %w", err)
	}
	return configurations, nil
}

// SaveConfiguration creates a configuration, or replaces its mutable values.
// Any update invalidates prior contact evidence because it may change the endpoint.
func (r *Repository) SaveConfiguration(ctx context.Context, c Configuration) (Configuration, error) {
	if err := validateConfiguration(c); err != nil {
		return Configuration{}, err
	}
	categories, err := marshalCategories(c.Categories)
	if err != nil {
		return Configuration{}, err
	}
	arrResource := "{}"
	if len(c.ArrResource) > 0 {
		if !json.Valid(c.ArrResource) {
			return Configuration{}, errors.New("indexer Arr resource must be valid JSON")
		}
		arrResource = string(c.ArrResource)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Configuration{}, fmt.Errorf("begin save indexer configuration: %w", err)
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	if c.ID == 0 {
		result, err := tx.ExecContext(ctx, `
			INSERT INTO indexer_configurations
				(kind, name, base_url, api_key, cookie, enabled, categories, rate_limit_ms, timeout_ms, health, reason, updated_at,
				source, arr_app, arr_resource)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			c.Kind, c.Name, c.BaseURL, c.APIKey, c.Cookie, c.Enabled, categories,
			milliseconds(c.RateLimit), milliseconds(c.Timeout), HealthUnknown, "", formatConfigurationTime(now),
			c.Source, c.ArrApp, arrResource)
		if err != nil {
			return Configuration{}, fmt.Errorf("create indexer configuration: %w", err)
		}
		c.ID, err = result.LastInsertId()
		if err != nil {
			return Configuration{}, fmt.Errorf("create indexer configuration: last insert ID: %w", err)
		}
	} else {
		result, err := tx.ExecContext(ctx, `
			UPDATE indexer_configurations SET
				kind=?, name=?, base_url=?, api_key=?, cookie=?, enabled=?, categories=?, rate_limit_ms=?, timeout_ms=?,
				health=?, reason='', last_success_at=NULL, last_failure_at=NULL, revision=revision+1, updated_at=?,
				source=?, arr_app=?, arr_resource=?
			WHERE id=?`,
			c.Kind, c.Name, c.BaseURL, c.APIKey, c.Cookie, c.Enabled, categories,
			milliseconds(c.RateLimit), milliseconds(c.Timeout), HealthUnknown, formatConfigurationTime(now),
			c.Source, c.ArrApp, arrResource, c.ID)
		if err != nil {
			return Configuration{}, fmt.Errorf("update indexer configuration %d: %w", c.ID, err)
		}
		if err := requireConfigurationAffected(result, c.ID); err != nil {
			return Configuration{}, err
		}
	}
	saved, err := scanConfiguration(tx.QueryRowContext(ctx, configurationSelect+" WHERE id = ?", c.ID))
	if err != nil {
		return Configuration{}, err
	}
	if err := tx.Commit(); err != nil {
		return Configuration{}, fmt.Errorf("commit save indexer configuration: %w", err)
	}
	return saved, nil
}

func (r *Repository) DeleteConfiguration(ctx context.Context, id int64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete indexer configuration: %w", err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "DELETE FROM indexer_configurations WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete indexer configuration %d: %w", id, err)
	}
	if err := requireConfigurationAffected(result, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delete indexer configuration: %w", err)
	}
	return nil
}

// RecordHealth persists an observed contact result only when the configuration
// still has the revision captured by the contacting runtime snapshot.
func (r *Repository) RecordHealth(ctx context.Context, id, revision int64, health Health, reason HealthReason, at time.Time) (bool, error) {
	if health != HealthHealthy && health != HealthDegraded {
		return false, fmt.Errorf("invalid recorded indexer health %q", health)
	}
	if !isValidHealthReason(reason) {
		return false, fmt.Errorf("invalid indexer health reason %q", reason)
	}
	if at.IsZero() {
		return false, errors.New("indexer health timestamp is required")
	}
	var query string
	if health == HealthHealthy {
		query = `UPDATE indexer_configurations SET
			health=?, reason=?, last_success_at=?, updated_at=? WHERE id=? AND revision=?`
	} else {
		query = `UPDATE indexer_configurations SET
			health=?, reason=?, last_failure_at=?, updated_at=? WHERE id=? AND revision=?`
	}
	formatted := formatConfigurationTime(at)
	result, err := r.db.ExecContext(ctx, query, health, reason, formatted, formatted, id, revision)
	if err != nil {
		return false, fmt.Errorf("record indexer health %d: %w", id, err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("indexer configuration %d health rows affected: %w", id, err)
	}
	return count != 0, nil
}

// Bootstrap inserts each default only when no managed record has that kind.
// One transaction prevents a partially applied set of defaults.
func (r *Repository) Bootstrap(ctx context.Context, defaults []Configuration) error {
	return r.insertMissing(ctx, defaults, "kind = ?", func(c Configuration) []any { return []any{c.Kind} })
}

func (r *Repository) insertMissing(ctx context.Context, defaults []Configuration, existing string, keys func(Configuration) []any) error {
	for _, configuration := range defaults {
		if err := validateConfiguration(configuration); err != nil {
			return err
		}
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin indexer bootstrap: %w", err)
	}
	defer tx.Rollback()
	now := formatConfigurationTime(time.Now().UTC())
	for _, configuration := range defaults {
		categories, err := marshalCategories(configuration.Categories)
		if err != nil {
			return err
		}
		args := append([]any{configuration.Kind, configuration.Name, configuration.BaseURL, configuration.APIKey,
			configuration.Cookie, configuration.Enabled, categories, milliseconds(configuration.RateLimit),
			milliseconds(configuration.Timeout), HealthUnknown, "", now}, keys(configuration)...)
		_, err = tx.ExecContext(ctx, `
			INSERT INTO indexer_configurations
				(kind, name, base_url, api_key, cookie, enabled, categories, rate_limit_ms, timeout_ms, health, reason, updated_at)
			SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
			WHERE NOT EXISTS (SELECT 1 FROM indexer_configurations WHERE `+existing+`)`, args...)
		if err != nil {
			return fmt.Errorf("bootstrap indexer configuration %q: %w", configuration.Kind, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit indexer bootstrap: %w", err)
	}
	return nil
}

const configurationSelect = `SELECT id, kind, name, base_url, api_key, cookie, enabled, categories,
	revision, rate_limit_ms, timeout_ms, health, reason, last_success_at, last_failure_at, updated_at,
	source, arr_app, arr_resource
	FROM indexer_configurations`

type configurationRow interface{ Scan(...any) error }

func (r *Repository) getConfiguration(ctx context.Context, id int64) (Configuration, error) {
	configuration, err := scanConfiguration(r.db.QueryRowContext(ctx, configurationSelect+" WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return Configuration{}, ErrConfigurationNotFound
	}
	return configuration, err
}

// GetConfiguration returns one managed configuration, including its current
// persisted health, for service-side redacted projection.
func (r *Repository) GetConfiguration(ctx context.Context, id int64) (Configuration, error) {
	return r.getConfiguration(ctx, id)
}

func scanConfiguration(row configurationRow) (Configuration, error) {
	var configuration Configuration
	var categories string
	var rateLimitMS, timeoutMS int64
	var lastSuccessAt, lastFailureAt sql.NullString
	var updatedAt, arrResource string
	if err := row.Scan(&configuration.ID, &configuration.Kind, &configuration.Name, &configuration.BaseURL,
		&configuration.APIKey, &configuration.Cookie, &configuration.Enabled, &categories, &configuration.Revision,
		&rateLimitMS, &timeoutMS, &configuration.Health, &configuration.Reason, &lastSuccessAt, &lastFailureAt, &updatedAt,
		&configuration.Source, &configuration.ArrApp, &arrResource); err != nil {
		return Configuration{}, err
	}
	configuration.ArrResource = json.RawMessage(arrResource)
	if err := json.Unmarshal([]byte(categories), &configuration.Categories); err != nil {
		return Configuration{}, fmt.Errorf("decode indexer configuration %d categories: %w", configuration.ID, err)
	}
	if configuration.Categories == nil {
		configuration.Categories = []string{}
	}
	var err error
	if configuration.UpdatedAt, err = parseConfigurationTime(updatedAt); err != nil {
		return Configuration{}, err
	}
	if lastSuccessAt.Valid {
		if configuration.LastSuccessAt, err = parseConfigurationTime(lastSuccessAt.String); err != nil {
			return Configuration{}, err
		}
	}
	if lastFailureAt.Valid {
		if configuration.LastFailureAt, err = parseConfigurationTime(lastFailureAt.String); err != nil {
			return Configuration{}, err
		}
	}
	configuration.RateLimit = time.Duration(rateLimitMS) * time.Millisecond
	configuration.Timeout = time.Duration(timeoutMS) * time.Millisecond
	return configuration, nil
}

func validateConfiguration(c Configuration) error {
	if strings.TrimSpace(c.Kind) == "" {
		return errors.New("indexer kind is required")
	}
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("indexer name is required")
	}
	if !isSafeBaseURL(c.BaseURL) {
		return fmt.Errorf("indexer base URL must be an HTTP(S) URL without credentials, query, or fragment")
	}
	for _, field := range []struct {
		name  string
		value time.Duration
	}{
		{"rate limit", c.RateLimit},
		{"timeout", c.Timeout},
	} {
		if field.value <= 0 || field.value > maxConfigurationDuration || field.value%time.Millisecond != 0 {
			return fmt.Errorf("indexer %s must be between 1ms and %s in whole milliseconds", field.name, maxConfigurationDuration)
		}
	}
	return nil
}

func isSafeBaseURL(value string) bool {
	if strings.TrimSpace(value) == "" {
		return false
	}
	endpoint, err := url.Parse(value)
	return err == nil && endpoint.Host != "" && endpoint.User == nil && endpoint.RawQuery == "" &&
		!endpoint.ForceQuery && endpoint.Fragment == "" && (endpoint.Scheme == "http" || endpoint.Scheme == "https")
}

func projectBaseURL(value string) string {
	if !isSafeBaseURL(value) {
		return ""
	}
	return value
}

func isValidHealthReason(reason HealthReason) bool {
	switch reason {
	case "", HealthReasonTimeout, HealthReasonUnauthorized, HealthReasonRateLimited,
		HealthReasonUnavailable, HealthReasonMalformed, HealthReasonCancelled, HealthReasonInvalidConfiguration:
		return true
	default:
		return false
	}
}

func projectHealthReason(reason HealthReason) HealthReason {
	if !isValidHealthReason(reason) {
		return ""
	}
	return reason
}

func marshalCategories(categories []string) (string, error) {
	if categories == nil {
		categories = []string{}
	}
	encoded, err := json.Marshal(categories)
	if err != nil {
		return "", fmt.Errorf("encode indexer categories: %w", err)
	}
	return string(encoded), nil
}

func milliseconds(duration time.Duration) int64 { return duration.Milliseconds() }

func formatConfigurationTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func parseConfigurationTime(value string) (time.Time, error) {
	timestamp, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse indexer configuration timestamp %q: %w", value, err)
	}
	return timestamp, nil
}

func requireConfigurationAffected(result sql.Result, id int64) error {
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("indexer configuration %d rows affected: %w", id, err)
	}
	if count == 0 {
		return ErrConfigurationNotFound
	}
	return nil
}

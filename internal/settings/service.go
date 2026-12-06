// Package settings manages application settings stored in the database.
package settings

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
)

const (
	KeyAPIKey     = "api_key"
	KeyTMDBAPIKey = "tmdb_api_key"
	KeyMoviesPath = "movies_path"
	KeyShowsPath  = "shows_path"
	// KeySetupCompleted is set when the person finishes the setup screen, so
	// optional steps (qBittorrent, the Seerr hint) are not skipped by a reload.
	KeySetupCompleted = "setup_completed"
	// KeyMovieAvailabilityDelayDays holds whole days added to a movie's
	// availability date before automatic searching starts.
	KeyMovieAvailabilityDelayDays = "movie_availability_delay_days"
)

type Service struct {
	db        *sql.DB
	listeners []func(key, value string)
}

// OnChange runs fn after every successful Set so running services pick up the
// new value. Register listeners before the server starts handling requests.
func (s *Service) OnChange(fn func(key, value string)) {
	s.listeners = append(s.listeners, fn)
}

// Seed stores value only when nothing is stored under key yet, and returns the
// value now in effect: config and env seed a fresh install, the database wins afterwards.
func (s *Service) Seed(key, value string) (string, error) {
	current, err := s.Get(key)
	if err != nil || current != "" || value == "" {
		return current, err
	}
	if err := s.Set(key, value); err != nil {
		return "", err
	}
	return value, nil
}

func NewService(db *sql.DB) *Service {
	return &Service{db: db}
}

// Get returns "" and no error for a missing key.
func (s *Service) Get(key string) (string, error) {
	var value string
	err := s.db.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&value)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("failed to get setting: %w", err)
	}
	return value, nil
}

func (s *Service) Set(key, value string) error {
	_, err := s.db.Exec(`
		INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = ?, updated_at = CURRENT_TIMESTAMP
	`, key, value, value)
	if err != nil {
		return fmt.Errorf("failed to set setting: %w", err)
	}
	for _, fn := range s.listeners {
		fn(key, value)
	}
	return nil
}

// GetAPIKey retrieves the ArrGo API key, generating one if it doesn't exist.
func (s *Service) GetAPIKey() (string, error) {
	apiKey, err := s.Get(KeyAPIKey)
	if err != nil {
		return "", err
	}

	if apiKey == "" {
		apiKey, err = generateAPIKey()
		if err != nil {
			return "", fmt.Errorf("failed to generate API key: %w", err)
		}

		if err := s.Set(KeyAPIKey, apiKey); err != nil {
			return "", fmt.Errorf("failed to save API key: %w", err)
		}
	}

	return apiKey, nil
}

func (s *Service) RegenerateAPIKey() (string, error) {
	apiKey, err := generateAPIKey()
	if err != nil {
		return "", fmt.Errorf("failed to generate API key: %w", err)
	}

	if err := s.Set(KeyAPIKey, apiKey); err != nil {
		return "", fmt.Errorf("failed to save API key: %w", err)
	}

	return apiKey, nil
}

func generateAPIKey() (string, error) {
	bytes := make([]byte, 32) // 32 bytes = 64 hex characters
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes), nil
}

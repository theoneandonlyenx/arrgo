package auth

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	SessionDuration   = 24 * time.Hour
	SessionCookieName = "arrgo_session"
)

var (
	// ErrSessionNotFound also covers expired sessions.
	ErrSessionNotFound = errors.New("session not found")
)

type SessionData struct {
	UserID    int       `json:"user_id"`
	Username  string    `json:"username"`
	CreatedAt time.Time `json:"created_at"`
}

type SessionService struct {
	db *sql.DB
}

func NewSessionService(db *sql.DB) *SessionService {
	return &SessionService{db: db}
}

func (s *SessionService) CreateSession(user *User) (string, error) {
	sessionID, err := generateSessionID()
	if err != nil {
		return "", fmt.Errorf("failed to generate session ID: %w", err)
	}

	data := SessionData{
		UserID:    user.ID,
		Username:  user.Username,
		CreatedAt: time.Now(),
	}

	dataJSON, err := json.Marshal(data)
	if err != nil {
		return "", fmt.Errorf("failed to marshal session data: %w", err)
	}

	expiresAt := time.Now().Add(SessionDuration)
	_, err = s.db.Exec(
		"INSERT INTO sessions (id, user_id, data, expires_at) VALUES (?, ?, ?, ?)",
		sessionID, user.ID, string(dataJSON), expiresAt,
	)
	if err != nil {
		return "", fmt.Errorf("failed to insert session: %w", err)
	}

	return sessionID, nil
}

// GetSession deletes an expired session and returns ErrSessionNotFound for it.
func (s *SessionService) GetSession(sessionID string) (*SessionData, error) {
	var dataJSON string
	var expiresAt time.Time

	err := s.db.QueryRow(
		"SELECT data, expires_at FROM sessions WHERE id = ?",
		sessionID,
	).Scan(&dataJSON, &expiresAt)

	if err == sql.ErrNoRows {
		return nil, ErrSessionNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to query session: %w", err)
	}

	if time.Now().After(expiresAt) {
		_ = s.DeleteSession(sessionID)
		return nil, ErrSessionNotFound
	}

	var data SessionData
	if err := json.Unmarshal([]byte(dataJSON), &data); err != nil {
		return nil, fmt.Errorf("failed to unmarshal session data: %w", err)
	}

	return &data, nil
}

func (s *SessionService) DeleteSession(sessionID string) error {
	_, err := s.db.Exec("DELETE FROM sessions WHERE id = ?", sessionID)
	if err != nil {
		return fmt.Errorf("failed to delete session: %w", err)
	}
	return nil
}

func generateSessionID() (string, error) {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes), nil
}

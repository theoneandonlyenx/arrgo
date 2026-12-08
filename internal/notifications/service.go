package notifications

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/logger"
)

type Service struct {
	db     *sql.DB
	logger *logger.Service
	push   Pusher
}

// Pusher is satisfied by push.Service; the interface keeps this package independent of it.
type Pusher interface {
	PushImported(title, body, url, tag string)
}

func NewService(db *sql.DB) *Service {
	return &Service{db: db}
}

func (s *Service) SetLogger(loggerSvc *logger.Service) { s.logger = loggerSvc }

func (s *Service) SetPusher(p Pusher) { s.push = p }

// pushImport skips imports without a title: bare file notices carry only a path.
func (s *Service) pushImport(payload *NotificationPayload) {
	if s.push == nil || payload == nil {
		return
	}
	switch {
	case payload.MovieTitle != "":
		url := "#activity"
		if payload.MovieID > 0 {
			url = fmt.Sprintf("#movie/%d", payload.MovieID)
		}
		s.push.PushImported(payload.MovieTitle+" is ready", "Imported and ready to watch.", url, fmt.Sprintf("ready-movie-%d", payload.MovieID))
	case payload.SeriesTitle != "":
		url := "#activity"
		if payload.SeriesID > 0 {
			url = fmt.Sprintf("#show/%d", payload.SeriesID)
		}
		s.push.PushImported(payload.SeriesTitle+" is ready", "A new episode is imported.", url, fmt.Sprintf("ready-show-%d", payload.SeriesID))
	}
}

func (s *Service) GetAll() ([]*Notification, error) {
	query := `
		SELECT id, name, implementation, config, tags, enabled,
		       on_grab, on_import, on_upgrade, on_rename, 
		       on_movie_added, on_movie_delete, on_movie_file_delete, 
		       on_movie_file_delete_upgrade, on_download_failure,
		       on_manual_interaction_required, on_health_issue,
		       include_health_warnings, on_application_update
		FROM notifications
	`
	rows, err := s.db.Query(query)
	if err != nil {
		return nil, fmt.Errorf("failed to query notifications: %w", err)
	}
	defer rows.Close()

	notifications := make([]*Notification, 0)
	for rows.Next() {
		var n Notification
		var configStr string
		if err := rows.Scan(
			&n.ID, &n.Name, &n.Implementation, &configStr, &n.Tags, &n.Enabled,
			&n.OnGrab, &n.OnImport, &n.OnUpgrade, &n.OnRename,
			&n.OnMovieAdded, &n.OnMovieDelete, &n.OnMovieFileDelete,
			&n.OnMovieFileDeleteUpgrade, &n.OnDownloadFailure,
			&n.OnManualInteractionRequired, &n.OnHealthIssue,
			&n.IncludeHealthWarnings, &n.OnApplicationUpdate,
		); err != nil {
			return nil, fmt.Errorf("failed to scan notification: %w", err)
		}
		n.Config = json.RawMessage(configStr)
		notifications = append(notifications, &n)
	}
	return notifications, nil
}

// Get returns nil, nil when no notification has the id.
func (s *Service) Get(id int) (*Notification, error) {
	query := `
		SELECT id, name, implementation, config, tags, enabled,
		       on_grab, on_import, on_upgrade, on_rename, 
		       on_movie_added, on_movie_delete, on_movie_file_delete, 
		       on_movie_file_delete_upgrade, on_download_failure,
		       on_manual_interaction_required, on_health_issue,
		       include_health_warnings, on_application_update
		FROM notifications WHERE id = ?
	`
	var n Notification
	var configStr string
	err := s.db.QueryRow(query, id).Scan(
		&n.ID, &n.Name, &n.Implementation, &configStr, &n.Tags, &n.Enabled,
		&n.OnGrab, &n.OnImport, &n.OnUpgrade, &n.OnRename,
		&n.OnMovieAdded, &n.OnMovieDelete, &n.OnMovieFileDelete,
		&n.OnMovieFileDeleteUpgrade, &n.OnDownloadFailure,
		&n.OnManualInteractionRequired, &n.OnHealthIssue,
		&n.IncludeHealthWarnings, &n.OnApplicationUpdate,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get notification: %w", err)
	}
	n.Config = json.RawMessage(configStr)
	return &n, nil
}

func (s *Service) Create(n *Notification) error {
	query := `
		INSERT INTO notifications (
			name, implementation, config, tags, enabled,
			on_grab, on_import, on_upgrade, on_rename, 
			on_movie_added, on_movie_delete, on_movie_file_delete, 
			on_movie_file_delete_upgrade, on_download_failure,
			on_manual_interaction_required, on_health_issue,
			include_health_warnings, on_application_update
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`
	result, err := s.db.Exec(query,
		n.Name, n.Implementation, string(n.Config), n.Tags, n.Enabled,
		n.OnGrab, n.OnImport, n.OnUpgrade, n.OnRename,
		n.OnMovieAdded, n.OnMovieDelete, n.OnMovieFileDelete,
		n.OnMovieFileDeleteUpgrade, n.OnDownloadFailure,
		n.OnManualInteractionRequired, n.OnHealthIssue,
		n.IncludeHealthWarnings, n.OnApplicationUpdate,
	)
	if err != nil {
		return fmt.Errorf("failed to create notification: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return fmt.Errorf("failed to get last insert id: %w", err)
	}
	n.ID = int(id)
	return nil
}

func (s *Service) Update(n *Notification) error {
	if err := s.retainBlankSecrets(n); err != nil {
		return err
	}
	query := `
		UPDATE notifications SET
			name=?, implementation=?, config=?, tags=?, enabled=?,
			on_grab=?, on_import=?, on_upgrade=?, on_rename=?, 
			on_movie_added=?, on_movie_delete=?, on_movie_file_delete=?, 
			on_movie_file_delete_upgrade=?, on_download_failure=?,
			on_manual_interaction_required=?, on_health_issue=?,
			include_health_warnings=?, on_application_update=?
		WHERE id=?
	`
	_, err := s.db.Exec(query,
		n.Name, n.Implementation, string(n.Config), n.Tags, n.Enabled,
		n.OnGrab, n.OnImport, n.OnUpgrade, n.OnRename,
		n.OnMovieAdded, n.OnMovieDelete, n.OnMovieFileDelete,
		n.OnMovieFileDeleteUpgrade, n.OnDownloadFailure,
		n.OnManualInteractionRequired, n.OnHealthIssue,
		n.IncludeHealthWarnings, n.OnApplicationUpdate,
		n.ID,
	)
	if err != nil {
		return fmt.Errorf("failed to update notification: %w", err)
	}
	return nil
}

// retainBlankSecrets: the UI never echoes secrets back, so a blank secret on
// update means "keep the stored value", never "clear it".
func (s *Service) retainBlankSecrets(n *Notification) error {
	secrets := SecretKeys(n.Implementation)
	if len(secrets) == 0 {
		return nil
	}
	var cfg map[string]any
	if err := json.Unmarshal(n.Config, &cfg); err != nil || cfg == nil {
		return nil
	}
	var prev map[string]any
	changed := false
	for _, key := range secrets {
		if v, _ := cfg[key].(string); v != "" {
			continue
		}
		if prev == nil {
			stored, err := s.storedConfig(n.ID)
			if err != nil {
				return err
			}
			if json.Unmarshal(stored, &prev) != nil || prev == nil {
				return nil
			}
		}
		if v, ok := prev[key].(string); ok && v != "" {
			cfg[key] = v
			changed = true
		}
	}
	if changed {
		b, err := json.Marshal(cfg)
		if err != nil {
			return fmt.Errorf("encode config: %w", err)
		}
		n.Config = b
	}
	return nil
}

func (s *Service) storedConfig(id int) (json.RawMessage, error) {
	var configStr string
	err := s.db.QueryRow("SELECT config FROM notifications WHERE id=?", id).Scan(&configStr)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(configStr), nil
}

func (s *Service) Delete(id int) error {
	query := "DELETE FROM notifications WHERE id = ?"
	_, err := s.db.Exec(query, id)
	if err != nil {
		return fmt.Errorf("failed to delete notification: %w", err)
	}
	return nil
}

// Notify delivers asynchronously; delivery failures are only logged. A payload
// with a DedupKey is delivered at most once, even across restarts.
func (s *Service) Notify(eventType EventType, subject, message string, payload *NotificationPayload) {
	if payload != nil && payload.DedupKey != "" {
		first, err := s.claim(payload.DedupKey)
		if err != nil {
			s.log(logger.LevelError, "Failed to record notification", err.Error())
			return
		}
		if !first {
			return
		}
	}
	if eventType == EventTypeImport {
		s.pushImport(payload)
	}
	notifications, err := s.GetAll()
	if err != nil {
		s.log(logger.LevelError, "Failed to get notifications for dispatch", err.Error())
		return
	}
	ev := Event{Type: eventType, Subject: subject, Message: message, Payload: payload}
	for _, n := range notifications {
		if !n.Wants(ev) {
			continue
		}
		go func(n *Notification) {
			ctx, cancel := context.WithTimeout(context.Background(), deliveryTimeout)
			defer cancel()
			s.log(logger.LevelInfo, fmt.Sprintf("Dispatching %s to %s", eventType, n.Name), "")
			provider, err := GetProvider(n.Implementation)
			if err != nil {
				s.log(logger.LevelError, fmt.Sprintf("Notification provider unavailable: %s", n.Name), err.Error())
				return
			}
			if err := provider.Send(ctx, n, ev); err != nil {
				s.log(logger.LevelError, fmt.Sprintf("Delivery failed: %s", n.Name), err.Error())
				return
			}
			s.log(logger.LevelInfo, fmt.Sprintf("Delivered %s to %s", eventType, n.Name), "")
		}(n)
	}
}

// deliveryTimeout bounds one channel's delivery, including multi-request
// providers such as Plex (section lookup, then refresh).
const deliveryTimeout = 30 * time.Second

// claim records key as delivered and reports whether this call was the first.
func (s *Service) claim(key string) (bool, error) {
	res, err := s.db.Exec("INSERT OR IGNORE INTO notification_deliveries (dedup_key, created_at) VALUES (?, ?)", key, time.Now().UTC())
	if err != nil {
		return false, fmt.Errorf("record notification %s: %w", key, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("record notification %s: %w", key, err)
	}
	return n == 1, nil
}

func (s *Service) log(level logger.Level, message, details string) {
	if s.logger != nil {
		s.logger.Log(level, "Notifications", message, details, "")
		return
	}
	if level == logger.LevelError {
		log.Printf("%s: %s: %s", level, message, details)
	}
}

// Test sends a test event with n's values; for a saved channel, blank secrets
// fall back to the stored ones. Nothing is saved.
func (s *Service) Test(ctx context.Context, n *Notification) error {
	provider, err := GetProvider(n.Implementation)
	if err != nil {
		return err
	}
	if n.ID != 0 {
		if err := s.retainBlankSecrets(n); err != nil {
			return err
		}
	}
	return provider.Send(ctx, n, Event{Type: EventTypeTest, Subject: "Test Notification", Message: "This is a test notification from ArrGo."})
}

// Dispatch sends one event to one saved channel now, bypassing its toggles.
func (s *Service) Dispatch(ctx context.Context, id int, eventType EventType, payload *NotificationPayload) error {
	n, err := s.Get(id)
	if err != nil {
		return err
	}
	if n == nil {
		return fmt.Errorf("notification not found")
	}

	provider, err := GetProvider(n.Implementation)
	if err != nil {
		return err
	}

	message := fmt.Sprintf("Test dispatch: %s", eventType)
	if payload != nil && payload.MovieTitle != "" {
		message = fmt.Sprintf("Test dispatch: %s for %s (%d)", eventType, payload.MovieTitle, payload.MovieYear)
	}
	return provider.Send(ctx, n, Event{Type: eventType, Subject: string(eventType), Message: message, Payload: payload})
}

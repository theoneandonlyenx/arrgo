package logger

import (
	"database/sql"
	"fmt"
	"log"
	"time"
)

type Level string

const (
	LevelInfo  Level = "INFO"
	LevelWarn  Level = "WARN"
	LevelError Level = "ERROR"
)

type LogEntry struct {
	ID        int64     `json:"id"`
	Level     Level     `json:"level"`
	Component string    `json:"component"`
	Message   string    `json:"message"`
	Source    string    `json:"source"`
	Details   string    `json:"details"`
	CreatedAt time.Time `json:"created_at"`
}

type Service struct {
	db *sql.DB
}

func NewService(db *sql.DB) *Service {
	return &Service{db: db}
}

func (s *Service) Log(level Level, component, message, details, source string) {
	if source != "" {
		log.Printf("[%s] [%s] [%s] %s", level, component, source, message)
	} else {
		log.Printf("[%s] [%s] %s", level, component, message)
	}

	if details != "" {
		log.Printf("Details: %s", details)
	}

	_, err := s.db.Exec(
		"INSERT INTO system_logs (level, component, message, details, source) VALUES (?, ?, ?, ?, ?)",
		level, component, message, details, source,
	)
	if err != nil {
		log.Printf("CRITICAL: Failed to write log to database: %v", err)
	}
}

func (s *Service) Info(component, message string) {
	s.Log(LevelInfo, component, message, "", "")
}

func (s *Service) Warn(component, message string) {
	s.Log(LevelWarn, component, message, "", "")
}

func (s *Service) Error(component, message string, err error) {
	details := ""
	if err != nil {
		details = fmt.Sprintf("%+v", err)
	}
	s.Log(LevelError, component, message, details, "")
}

func (s *Service) Cleanup(retention time.Duration) error {
	cutoff := time.Now().Add(-retention)
	result, err := s.db.Exec("DELETE FROM system_logs WHERE created_at < ?", cutoff)
	if err != nil {
		return fmt.Errorf("failed to cleanup logs: %w", err)
	}
	rows, _ := result.RowsAffected()
	if rows > 0 {
		log.Printf("Cleaned up %d old system logs", rows)
	}
	return nil
}

func (s *Service) GetLogs(level string, limit, offset int) ([]LogEntry, error) {
	query := "SELECT id, level, component, message, details, COALESCE(source, ''), created_at FROM system_logs"
	var args []interface{}

	if level != "" {
		query += " WHERE level = ?"
		args = append(args, level)
	}

	query += " ORDER BY created_at DESC LIMIT ? OFFSET ?"
	args = append(args, limit, offset)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var logs []LogEntry
	for rows.Next() {
		var l LogEntry
		if err := rows.Scan(&l.ID, &l.Level, &l.Component, &l.Message, &l.Details, &l.Source, &l.CreatedAt); err != nil {
			return nil, err
		}
		logs = append(logs, l)
	}
	return logs, nil
}

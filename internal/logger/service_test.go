package logger

import (
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"path/filepath"
	"testing"
	"time"
)

func TestLoggerService(t *testing.T) {
	cfg := config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "logger.db")}
	db, err := database.New(cfg)
	if err != nil {
		t.Fatalf("Failed to create database: %v", err)
	}
	defer db.Close()

	svc := NewService(db.DB)

	t.Run("Log and Get", func(t *testing.T) {
		svc.Info("test-comp", "test message")
		svc.Error("test-comp", "error message", nil)

		logs, err := svc.GetLogs("", 10, 0)
		if err != nil {
			t.Fatalf("Failed to get logs: %v", err)
		}

		if len(logs) != 2 {
			t.Errorf("Expected 2 logs, got %d", len(logs))
		}
	})

	t.Run("Filtering", func(t *testing.T) {
		logs, err := svc.GetLogs("ERROR", 10, 0)
		if err != nil {
			t.Fatalf("Failed to get logs: %v", err)
		}

		if len(logs) != 1 {
			t.Errorf("Expected 1 error log, got %d", len(logs))
		}

		if logs[0].Level != LevelError {
			t.Errorf("Expected ERROR level, got %s", logs[0].Level)
		}
	})

	t.Run("Cleanup", func(t *testing.T) {
		err := svc.Cleanup(24 * time.Hour)
		if err != nil {
			t.Fatalf("Cleanup failed: %v", err)
		}
	})
}

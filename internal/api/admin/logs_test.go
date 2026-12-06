package admin

import (
	"encoding/json"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/logger"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestGetLogs(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatalf("Failed to create database: %v", err)
	}
	defer db.Close()

	loggerSvc := logger.NewService(db.DB)
	loggerSvc.Info("test", "msg 1")
	loggerSvc.Error("test", "msg 2", nil)

	h := &Handler{
		loggerService: loggerSvc,
	}

	req, _ := http.NewRequest("GET", "/system/logs", nil)
	rr := httptest.NewRecorder()

	router := chi.NewRouter()
	router.Get("/system/logs", h.GetLogs)
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected status 200, got %d", rr.Code)
	}

	var response LogsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	if len(response.Logs) != 2 {
		t.Errorf("Expected 2 logs, got %d", len(response.Logs))
	}
}

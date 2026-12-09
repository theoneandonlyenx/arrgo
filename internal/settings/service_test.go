package settings

import (
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

func setupTestDB(t *testing.T) *database.DB {
	t.Helper()
	cfg := config.DatabaseConfig{Path: ":memory:"}
	db, err := database.New(cfg)
	if err != nil {
		t.Fatalf("Failed to create database: %v", err)
	}
	return db
}

func TestService_GetSet(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()

	svc := NewService(db.DB)

	err := svc.Set("test_key", "test_value")
	if err != nil {
		t.Fatalf("Failed to set value: %v", err)
	}

	value, err := svc.Get("test_key")
	if err != nil {
		t.Fatalf("Failed to get value: %v", err)
	}

	if value != "test_value" {
		t.Errorf("Expected 'test_value', got '%s'", value)
	}

	value, err = svc.Get("non_existent")
	if err != nil {
		t.Fatalf("Failed to get non-existent key: %v", err)
	}

	if value != "" {
		t.Errorf("Expected empty string for non-existent key, got '%s'", value)
	}
}

func TestService_UpdateExisting(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()

	svc := NewService(db.DB)

	svc.Set("key", "value1")

	err := svc.Set("key", "value2")
	if err != nil {
		t.Fatalf("Failed to update value: %v", err)
	}

	value, _ := svc.Get("key")
	if value != "value2" {
		t.Errorf("Expected 'value2', got '%s'", value)
	}
}

func TestService_SeedKeepsStoredValue(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	svc := NewService(db.DB)

	if got, err := svc.Seed(KeyTMDBAPIKey, ""); err != nil || got != "" {
		t.Fatalf("empty seed = %q, %v", got, err)
	}
	if got, err := svc.Seed(KeyTMDBAPIKey, "from-config"); err != nil || got != "from-config" {
		t.Fatalf("first seed = %q, %v", got, err)
	}
	if err := svc.Set(KeyTMDBAPIKey, "from-settings"); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.Seed(KeyTMDBAPIKey, "from-config"); err != nil || got != "from-settings" {
		t.Fatalf("seed after a Settings edit = %q, %v; the database must win", got, err)
	}
}

func TestService_OnChangeRunsAfterSet(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	svc := NewService(db.DB)
	var seen []string
	svc.OnChange(func(key, value string) { seen = append(seen, key+"="+value) })

	if err := svc.Set(KeyMoviesPath, "/media/films"); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0] != "movies_path=/media/films" {
		t.Fatalf("listener saw %v", seen)
	}
}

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

func TestService_GetAPIKey_GeneratesOnFirstCall(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()

	svc := NewService(db.DB)

	apiKey, err := svc.GetAPIKey()
	if err != nil {
		t.Fatalf("Failed to get API key: %v", err)
	}

	if apiKey == "" {
		t.Error("Expected non-empty API key")
	}

	if len(apiKey) != 64 {
		t.Errorf("Expected API key length 64, got %d", len(apiKey))
	}

	apiKey2, err := svc.GetAPIKey()
	if err != nil {
		t.Fatalf("Failed to get API key on second call: %v", err)
	}

	if apiKey != apiKey2 {
		t.Error("Expected same API key on second call")
	}
}

func TestService_RegenerateAPIKey(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()

	svc := NewService(db.DB)

	apiKey1, err := svc.GetAPIKey()
	if err != nil {
		t.Fatalf("Failed to get initial API key: %v", err)
	}

	apiKey2, err := svc.RegenerateAPIKey()
	if err != nil {
		t.Fatalf("Failed to regenerate API key: %v", err)
	}

	if apiKey1 == apiKey2 {
		t.Error("Expected different API key after regeneration")
	}

	apiKey3, _ := svc.GetAPIKey()
	if apiKey3 != apiKey2 {
		t.Error("Expected regenerated key to be persisted")
	}
}

func TestGenerateAPIKey_UniqueKeys(t *testing.T) {
	keys := make(map[string]bool)
	for i := 0; i < 100; i++ {
		key, err := generateAPIKey()
		if err != nil {
			t.Fatalf("Failed to generate API key: %v", err)
		}

		if keys[key] {
			t.Errorf("Duplicate API key generated: %s", key)
		}
		keys[key] = true

		if len(key) != 64 {
			t.Errorf("Expected key length 64, got %d", len(key))
		}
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

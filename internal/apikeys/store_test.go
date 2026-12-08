package apikeys

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/settings"
)

func newTestStore(t *testing.T) (*Store, *database.DB) {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return NewStore(db.DB), db
}

func TestCreateListAuthenticateRevoke(t *testing.T) {
	store, _ := newTestStore(t)
	ctx := context.Background()

	token, key, err := store.Create(ctx, "Seerr", []Scope{ScopeRadarr, ScopeSonarr, ScopeRadarr})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if token == "" || key.ID == 0 {
		t.Fatalf("create returned token=%q key=%+v", token, key)
	}
	if got := key.Scopes; len(got) != 2 || got[0] != ScopeRadarr || got[1] != ScopeSonarr {
		t.Fatalf("scopes = %v, want deduplicated radarr, sonarr", got)
	}

	keys, err := store.List(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(keys) != 1 || keys[0].Name != "Seerr" || keys[0].RevokedAt != nil {
		t.Fatalf("list = %+v", keys)
	}

	got, err := store.Authenticate(ctx, token)
	if err != nil || got.ID != key.ID {
		t.Fatalf("authenticate = %+v, %v", got, err)
	}
	if !got.Has(ScopeRadarr) || got.Has(ScopeAdmin) {
		t.Fatalf("scopes = %v", got.Scopes)
	}
	if _, err := store.Authenticate(ctx, "wrong"); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("wrong key error = %v, want ErrInvalidKey", err)
	}

	if err := store.Revoke(ctx, key.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := store.Authenticate(ctx, token); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("revoked key error = %v, want ErrInvalidKey", err)
	}
	keys, err = store.List(ctx)
	if err != nil || keys[0].RevokedAt == nil {
		t.Fatalf("revoked list = %+v, %v", keys, err)
	}
}

func TestCreateRejectsInvalidScopes(t *testing.T) {
	store, _ := newTestStore(t)
	if _, _, err := store.Create(context.Background(), "Bad", []Scope{"everything"}); !errors.Is(err, ErrInvalidScope) {
		t.Fatalf("error = %v, want ErrInvalidScope", err)
	}
	if _, _, err := store.Create(context.Background(), "Empty", nil); !errors.Is(err, ErrInvalidScope) {
		t.Fatalf("error = %v, want ErrInvalidScope", err)
	}
}

func TestTouchIsThrottled(t *testing.T) {
	store, db := newTestStore(t)
	ctx := context.Background()
	_, key, err := store.Create(ctx, "Homepage", []Scope{ScopeRead})
	if err != nil {
		t.Fatal(err)
	}

	keys, _ := store.List(ctx)
	if keys[0].LastUsedAt != nil {
		t.Fatalf("new key last used = %v", keys[0].LastUsedAt)
	}
	if err := store.Touch(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	keys, _ = store.List(ctx)
	first := keys[0].LastUsedAt
	if first == nil {
		t.Fatal("touch did not record last use")
	}

	if err := store.Touch(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	keys, _ = store.List(ctx)
	if !keys[0].LastUsedAt.Equal(*first) {
		t.Fatalf("last used changed inside throttle window: %v -> %v", first, keys[0].LastUsedAt)
	}

	old := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Second)
	if _, err := db.Exec(`UPDATE api_keys SET last_used_at = ? WHERE id = ?`, old.Format(time.RFC3339), key.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.Touch(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	keys, _ = store.List(ctx)
	if keys[0].LastUsedAt == nil || !keys[0].LastUsedAt.After(old) {
		t.Fatalf("last used did not refresh after the window: %v", keys[0].LastUsedAt)
	}
}

func TestRotateKeepsScopesAndRevokesOldKey(t *testing.T) {
	store, _ := newTestStore(t)
	ctx := context.Background()
	oldToken, oldKey, err := store.Create(ctx, LegacyName, []Scope{ScopeRead, ScopeAdmin})
	if err != nil {
		t.Fatal(err)
	}
	newToken, newKey, err := store.Rotate(ctx, LegacyName, LegacyScopes)
	if err != nil {
		t.Fatal(err)
	}
	if newToken == oldToken || newKey.ID == oldKey.ID {
		t.Fatal("rotate did not create a fresh key")
	}
	if got := newKey.Scopes; len(got) != 2 || got[0] != ScopeRead || got[1] != ScopeAdmin {
		t.Fatalf("rotated scopes = %v, want the old key's scopes", got)
	}
	if _, err := store.Authenticate(ctx, oldToken); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("old key error = %v, want ErrInvalidKey", err)
	}
	if _, err := store.Authenticate(ctx, newToken); err != nil {
		t.Fatalf("new key: %v", err)
	}
}

func TestMigrateLegacyKeepsOldKeyAndIsIdempotent(t *testing.T) {
	store, db := newTestStore(t)
	settingsSvc := settings.NewService(db.DB)
	const legacy = "legacy-key-123"
	if err := settingsSvc.Set(settings.KeyAPIKey, legacy); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := store.MigrateLegacy(ctx, legacy); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	count := func() int {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM api_keys`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 1 {
		t.Fatalf("keys = %d, want 1", n)
	}
	key, err := store.Authenticate(ctx, legacy)
	if err != nil {
		t.Fatalf("old key no longer authenticates: %v", err)
	}
	if key.Name != LegacyName || !key.Has(ScopeRadarr) || !key.Has(ScopeSonarr) || !key.Has(ScopePush) {
		t.Fatalf("migrated key = %+v", key)
	}
	if got, err := settingsSvc.Get(settings.KeyAPIKey); err != nil || got != "" {
		t.Fatalf("plaintext setting = %q, %v; want cleared", got, err)
	}

	if err := store.MigrateLegacy(ctx, legacy); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if n := count(); n != 1 {
		t.Fatalf("second migrate created another key: %d", n)
	}

	if err := store.Revoke(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.MigrateLegacy(ctx, legacy); err != nil {
		t.Fatalf("migrate after revoke: %v", err)
	}
	if n := count(); n != 1 {
		t.Fatalf("revoked Seerr key came back: %d keys", n)
	}
	if _, err := store.Authenticate(ctx, legacy); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("revoked migrated key error = %v, want ErrInvalidKey", err)
	}
}

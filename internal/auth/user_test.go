package auth

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

func TestEnsureDefaultAdminCreatesOnlyOnFirstRun(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "auth.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	svc := NewUserService(db.DB)

	created, err := svc.EnsureDefaultAdmin("admin", "first")
	if err != nil || !created {
		t.Fatalf("first run: created=%v err=%v, want created", created, err)
	}
	created, err = svc.EnsureDefaultAdmin("admin", "second")
	if err != nil || created {
		t.Fatalf("second run: created=%v err=%v, want no-op", created, err)
	}
	if _, err := svc.Authenticate("admin", "first"); err != nil {
		t.Fatalf("original password must still work: %v", err)
	}
}

func TestSetPasswordReplacesPasswordAndSignsOut(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "auth.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	users := NewUserService(db.DB)
	sessions := NewSessionService(db.DB)
	user, err := users.CreateUser("admin", "old")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := sessions.CreateSession(user)
	if err != nil {
		t.Fatal(err)
	}

	if err := users.SetPassword("admin", "new"); err != nil {
		t.Fatal(err)
	}
	if _, err := users.Authenticate("admin", "old"); err == nil {
		t.Fatal("old password must stop working")
	}
	if _, err := users.Authenticate("admin", "new"); err != nil {
		t.Fatalf("new password must work: %v", err)
	}
	if _, err := sessions.GetSession(sessionID); err == nil {
		t.Fatal("existing sessions must be signed out")
	}
	if err := users.SetPassword("nobody", "x"); err == nil {
		t.Fatal("unknown user must fail")
	}
}

func TestCreateFirstUserOnlyOnceUnderRace(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "auth.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	users := NewUserService(db.DB)
	if has, err := users.HasUsers(); err != nil || has {
		t.Fatalf("fresh db HasUsers = %v, %v", has, err)
	}

	const racers = 8
	results := make(chan error, racers)
	for i := 0; i < racers; i++ {
		go func(i int) {
			_, err := users.CreateFirstUser(fmt.Sprintf("admin%d", i), "password-1")
			results <- err
		}(i)
	}
	created := 0
	for i := 0; i < racers; i++ {
		switch err := <-results; {
		case err == nil:
			created++
		case !errors.Is(err, ErrUserExists):
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if created != 1 {
		t.Fatalf("created %d first users, want exactly 1", created)
	}
	if has, _ := users.HasUsers(); !has {
		t.Fatal("HasUsers must report the created admin")
	}
}

func TestFirstUserIsTheOldestAccount(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "auth.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	users := NewUserService(db.DB)
	if _, err := users.FirstUser(); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("empty db FirstUser err = %v", err)
	}
	if _, err := users.CreateFirstUser("chosen-name", "password-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := users.CreateUser("later", "password-2"); err != nil {
		t.Fatal(err)
	}
	if first, err := users.FirstUser(); err != nil || first.Username != "chosen-name" {
		t.Fatalf("FirstUser = %+v, %v", first, err)
	}
}

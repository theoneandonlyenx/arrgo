package movies

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureRootFoldersCreatesMissingRoots(t *testing.T) {
	root := t.TempDir()
	moviesPath := filepath.Join(root, "movies")
	showsPath := filepath.Join(root, "shows")

	if errs := EnsureRootFolders(moviesPath, showsPath); len(errs) != 0 {
		t.Fatalf("expected no errors, got %v", errs)
	}
	for _, p := range []string{moviesPath, showsPath} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("expected %s to exist after EnsureRootFolders: %v", p, err)
		}
		if !info.IsDir() {
			t.Fatalf("expected %s to be a directory", p)
		}
	}
}

func TestEnsureRootFoldersIsIdempotent(t *testing.T) {
	root := t.TempDir()
	moviesPath := filepath.Join(root, "movies")

	if errs := EnsureRootFolders(moviesPath, ""); len(errs) != 0 {
		t.Fatalf("first call returned errors: %v", errs)
	}
	if errs := EnsureRootFolders(moviesPath, ""); len(errs) != 0 {
		t.Fatalf("second call returned errors: %v", errs)
	}
}

func TestEnsureRootFoldersSkipsEmptyPaths(t *testing.T) {
	if errs := EnsureRootFolders("", ""); len(errs) != 0 {
		t.Fatalf("expected no errors for empty paths, got %v", errs)
	}
}

func TestEnsureRootFoldersReportsUncreatablePath(t *testing.T) {
	// A path under a regular file cannot be created.
	root := t.TempDir()
	blocker := filepath.Join(root, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(blocker, "movies")
	good := filepath.Join(root, "shows")

	errs := EnsureRootFolders(bad, good)
	if len(errs) != 1 {
		t.Fatalf("expected exactly 1 error, got %v", errs)
	}
	if _, err := os.Stat(good); err != nil {
		t.Fatalf("good path should have been created despite other failure: %v", err)
	}
}

package fulfillment

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveTitleFolderStaysInsideTheRoot(t *testing.T) {
	root := t.TempDir()
	title := filepath.Join(root, "Film (2026)")
	if err := os.MkdirAll(filepath.Join(title, "extras"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := RemoveTitleFolder(root, filepath.Join(title, "Film (2026).mkv")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(title); !os.IsNotExist(err) {
		t.Fatalf("title folder still present: %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("root removed: %v", err)
	}
	for _, bad := range [][2]string{{root, "/etc/passwd"}, {root, filepath.Join(root, "..", "x", "y.mkv")}, {"/", "/media/x.mkv"}, {"relative", "relative/a/b.mkv"}} {
		if err := RemoveTitleFolder(bad[0], bad[1]); err == nil {
			t.Errorf("RemoveTitleFolder(%q, %q) = nil, want refusal", bad[0], bad[1])
		}
	}
}

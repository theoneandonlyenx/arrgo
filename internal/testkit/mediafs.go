package testkit

import (
	"os"
	"path/filepath"
	"testing"
)

type MediaFS struct {
	root string
}

func NewMediaFS(t *testing.T) *MediaFS {
	t.Helper()
	return &MediaFS{root: t.TempDir()}
}

func (m *MediaFS) Root() string { return m.root }

func (m *MediaFS) MoviesPath() string { return filepath.Join(m.root, "movies") }

func (m *MediaFS) WriteFile(relPath, content string) string {
	m.mkdirAll(filepath.Dir(relPath))
	full := filepath.Join(m.Root(), relPath)
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		panic(err)
	}
	return full
}

func (m *MediaFS) WriteEmptyFile(relPath string) string {
	m.mkdirAll(filepath.Dir(relPath))
	full := filepath.Join(m.Root(), relPath)
	if err := os.WriteFile(full, nil, 0o644); err != nil {
		panic(err)
	}
	return full
}

func (m *MediaFS) mkdirAll(dir string) {
	if err := os.MkdirAll(filepath.Join(m.Root(), dir), 0o755); err != nil {
		panic(err)
	}
}

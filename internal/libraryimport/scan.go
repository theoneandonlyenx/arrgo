package libraryimport

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var sampleWord = regexp.MustCompile(`(?i)(^|[^a-z0-9])sample([^a-z0-9]|$)`)

var movieExtrasDirs = map[string]bool{
	"extras": true, "featurettes": true, "behind the scenes": true, "deleted scenes": true, "trailers": true, "other": true,
}

// Scan finds title folders (and loose movie files) under every root and
// records them by path, keeping review decisions made on earlier scans.
func (s *Service) Scan(ctx context.Context) (*Overview, error) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()

	imported, err := s.repo.ActiveImportedPaths()
	if err != nil {
		return nil, err
	}
	existing, err := s.repo.List("")
	if err != nil {
		return nil, err
	}
	roots := s.roots()
	var rootErrors []RootError
	for _, typed := range []struct {
		media MediaType
		paths []string
	}{{MediaMovie, roots.Movies}, {MediaShow, roots.Shows}} {
		for _, root := range typed.paths {
			root = filepath.Clean(root)
			seen, err := s.scanRoot(ctx, typed.media, root, imported)
			if ctx.Err() != nil {
				return nil, fmt.Errorf("scan %s: %w", root, ctx.Err())
			}
			if err != nil {
				rootErrors = append(rootErrors, RootError{Path: root, Message: err.Error()})
				continue
			}
			for _, item := range existing {
				if item.RootPath != root || seen[item.Path] || item.State == StateQueued || item.State == StateImported {
					continue
				}
				if err := s.repo.Delete(item.ID); err != nil {
					return nil, err
				}
			}
		}
	}
	overview, err := s.Overview()
	if err != nil {
		return nil, err
	}
	overview.RootErrors = rootErrors
	return overview, nil
}

// scanRoot upserts every item of one root and returns the paths it saw. An
// error means the root itself could not be read; its rows stay untouched.
func (s *Service) scanRoot(ctx context.Context, media MediaType, root string, imported map[string]bool) (map[string]bool, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("read root: %w", err)
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// "Sample" only marks junk files; a title folder may legitimately contain the word.
		if hiddenName(entry.Name()) || (!entry.IsDir() && sampleWord.MatchString(entry.Name())) {
			continue
		}
		path := filepath.Join(root, entry.Name())
		var files []ScannedFile
		switch {
		case entry.Type()&fs.ModeSymlink != 0:
			continue
		case entry.IsDir():
			if files, err = s.collectFiles(ctx, media, path); err != nil {
				if ctx.Err() != nil {
					return nil, err
				}
				// An unreadable title folder still exists: keep its row, skip refreshing it.
				seen[path] = true
				continue
			}
		case media == MediaMovie && entry.Type().IsRegular() && s.extensions[strings.ToLower(filepath.Ext(path))]:
			info, err := entry.Info()
			if err != nil {
				continue
			}
			files = []ScannedFile{{Path: path, SizeBytes: info.Size()}}
		}
		if len(files) == 0 {
			continue
		}
		if err := s.saveScanned(media, root, path, files, imported); err != nil {
			return nil, err
		}
		seen[path] = true
	}
	return seen, nil
}

// collectFiles walks an item folder without following symlinks.
func (s *Service) collectFiles(ctx context.Context, media MediaType, dir string) ([]ScannedFile, error) {
	var files []ScannedFile
	// A title that is itself called "Sample ..." must not lose its own files.
	titleHasSample := sampleWord.MatchString(filepath.Base(dir))
	skipped := func(name string) bool { return hiddenName(name) || (!titleHasSample && sampleWord.MatchString(name)) }
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == dir {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if skipped(name) || (media == MediaMovie && movieExtrasDirs[strings.ToLower(name)]) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || skipped(name) || !s.extensions[strings.ToLower(filepath.Ext(name))] {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		files = append(files, ScannedFile{Path: path, SizeBytes: info.Size()})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", dir, err)
	}
	return files, nil
}

func hiddenName(name string) bool { return strings.HasPrefix(name, ".") || name == "@eaDir" }

func (s *Service) saveScanned(media MediaType, root, path string, files []ScannedFile, imported map[string]bool) error {
	allImported := true
	for _, f := range files {
		if !imported[filepath.Clean(f.Path)] {
			allImported = false
			break
		}
	}
	now := s.deps.Clock.Now()
	item, err := s.repo.GetByPath(path)
	if err != nil {
		return fmt.Errorf("load library import item %s: %w", path, err)
	}
	if item == nil {
		item = &Item{Path: path, State: StateUnmatched, Monitored: true, CreatedAt: now}
	}
	item.MediaType, item.RootPath, item.Files, item.UpdatedAt = media, root, files, now
	switch {
	case allImported && item.State != StateQueued:
		item.State, item.ImportedFiles = StateImported, len(files)
	case item.State == StateImported && item.Match != nil:
		item.State = StateMatched
	case item.State == StateImported:
		// Adopted without ever being matched (ArrGo's own library), so it still needs a match.
		item.State = StateUnmatched
	}
	return s.repo.Upsert(item)
}

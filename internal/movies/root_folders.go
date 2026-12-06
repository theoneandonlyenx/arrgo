package movies

import (
	"fmt"
	"os"
)

// EnsureRootFolders creates missing media roots. It never touches existing directories and skips empty paths.
// Errors are returned per path rather than fatally, so a read-only mount degrades to Accessible=false
// instead of crashing startup; callers log them as warnings.
func EnsureRootFolders(moviesPath, showsPath string) []error {
	var errs []error
	for _, path := range []string{moviesPath, showsPath} {
		if path == "" {
			continue
		}
		if err := os.MkdirAll(path, 0o755); err != nil {
			errs = append(errs, fmt.Errorf("media root %q: %w", path, err))
		}
	}
	return errs
}

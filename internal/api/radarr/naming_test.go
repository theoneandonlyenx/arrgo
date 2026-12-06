package radarr

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/naming"
)

func TestNamingConfig(t *testing.T) {
	get := func(h *Handler) map[string]any {
		rec := httptest.NewRecorder()
		h.handleNamingConfig(rec, httptest.NewRequest("GET", "/config/naming", nil))
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := get(&Handler{})
	if out["standardMovieFormat"] != naming.Default().MovieFile || out["renameMovies"] != true || out["replaceIllegalCharacters"] != true {
		t.Fatalf("defaults: %v", out)
	}
	cfg := naming.Default()
	cfg.MovieFolder, cfg.MovieFile = "{Movie Title}", "{Movie Title} {Release Year}"
	out = get(&Handler{config: &Config{LiveNaming: func() (naming.Config, error) { return cfg, nil }}})
	if out["movieFolderFormat"] != "{Movie Title}" || out["standardMovieFormat"] != "{Movie Title} {Release Year}" {
		t.Fatalf("stored: %v", out)
	}
}

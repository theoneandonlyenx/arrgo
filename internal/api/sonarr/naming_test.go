package sonarr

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
	if out["standardEpisodeFormat"] != naming.Default().StandardEpisode || out["renameEpisodes"] != true {
		t.Fatalf("defaults: %v", out)
	}
	cfg := naming.Default()
	cfg.AnimeEpisode, cfg.SeasonFolder = "{Series Title} - {absolute:000}", "S{season:00}"
	h := &Handler{}
	h.SetNaming(func() (naming.Config, error) { return cfg, nil })
	out = get(h)
	if out["animeEpisodeFormat"] != cfg.AnimeEpisode || out["seasonFolderFormat"] != "S{season:00}" || out["seriesFolderFormat"] != cfg.SeriesFolder || out["dailyEpisodeFormat"] != cfg.DailyEpisode {
		t.Fatalf("stored: %v", out)
	}
}

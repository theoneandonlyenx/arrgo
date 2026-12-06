package sonarr

import (
	"encoding/json"
	"net/http"
	"testing"
)

// Replays Ombi's season pass and single-episode PUT.
func TestOmbiSeasonPassAndEpisodePut(t *testing.T) {
	s := newSeerrTV(t)
	rr := s.do(t, "POST", "/series", map[string]any{"tvdbId": 7777, "title": "Trio", "qualityProfileId": 1, "rootFolderPath": "/data/shows", "monitored": true})
	var created SonarrSeries
	_ = json.Unmarshal(rr.Body.Bytes(), &created)
	if rr.Code != http.StatusCreated || created.ID == 0 {
		t.Fatalf("add = %d %s", rr.Code, rr.Body.String())
	}

	pass := map[string]any{"series": []map[string]any{{"id": created.ID, "seasons": []map[string]any{
		{"seasonNumber": 1, "monitored": true}, {"seasonNumber": 2, "monitored": false}, {"seasonNumber": 3, "monitored": false}}}},
		"monitoringOptions": map[string]any{"ignoreEpisodesWithFiles": false, "ignoreEpisodesWithoutFiles": false}}
	rr = s.do(t, "POST", "/seasonpass", pass)
	if rr.Code != http.StatusAccepted || rr.Body.String() != "ok" {
		t.Fatalf("seasonpass = %d %q, want 202 ok", rr.Code, rr.Body.String())
	}
	if got := s.intentState(t, "tmdb:5000:s2e1"); got != "cancelled" {
		t.Fatalf("season 2 intent = %q, want cancelled", got)
	}
	if got := s.intentState(t, "tmdb:5000:s1e1"); got != "wanted" {
		t.Fatalf("season 1 intent = %q, want wanted", got)
	}
	if rr := s.do(t, "POST", "/seasonpass", map[string]any{"series": []map[string]any{{"id": 99999}}}); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown series = %d", rr.Code)
	}

	episodes, _ := s.svc.Repo().Episodes(created.ID)
	var target int
	for _, ep := range episodes {
		if ep.SeasonNumber == 1 && ep.EpisodeNumber == 1 {
			target = ep.ID
		}
	}
	if rr := s.do(t, "PUT", "/episode", map[string]any{"id": target, "monitored": false, "seasonNumber": 1}); rr.Code != http.StatusAccepted {
		t.Fatalf("PUT /episode = %d %s", rr.Code, rr.Body.String())
	}
	if got := s.intentState(t, "tmdb:5000:s1e1"); got != "cancelled" {
		t.Fatalf("episode intent = %q, want cancelled", got)
	}
	if rr := s.do(t, "PUT", "/episode", map[string]any{"monitored": true}); rr.Code != http.StatusBadRequest {
		t.Fatalf("missing id = %d", rr.Code)
	}
}

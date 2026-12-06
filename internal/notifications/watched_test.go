package notifications

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLastWatchedTakesTheFurthestPlayedEpisodeAcrossUsers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		ep := func(season, episode int, played bool) map[string]any {
			return map[string]any{"ParentIndexNumber": season, "IndexNumber": episode, "UserData": map[string]any{"Played": played}}
		}
		var body any
		switch r.URL.Path {
		case "/Users":
			body = []map[string]string{{"Id": "a"}, {"Id": "b"}}
		case "/Items":
			body = map[string]any{"Items": []map[string]any{
				{"Id": "other", "ProviderIds": map[string]string{"Tmdb": "1"}},
				{"Id": "rm", "ProviderIds": map[string]string{"Tmdb": "33238"}},
			}}
		case "/Shows/rm/Episodes":
			if r.URL.Query().Get("userId") == "a" {
				body = map[string]any{"Items": []any{ep(0, 9, true), ep(1, 3, true), ep(1, 4, false)}}
			} else {
				body = map[string]any{"Items": []any{ep(1, 7, true), ep(1, 8, false)}}
			}
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer server.Close()

	season, episode, ok := lastWatched(context.Background(), JellyfinConfig{Host: server.URL, APIKey: "key"}, 33238, "Running Man")
	if !ok || season != 1 || episode != 7 {
		t.Fatalf("got S%dE%d ok=%v, want S1E7", season, episode, ok)
	}
	if _, _, ok := lastWatched(context.Background(), JellyfinConfig{Host: server.URL, APIKey: "key"}, 999, "Missing"); ok {
		t.Fatal("a show Jellyfin doesn't have should report nothing watched")
	}
}

package notifications

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// plexLibraries has a movie and a show section with overlapping roots, so the
// longest matching Location must win.
const plexLibraries = `{"MediaContainer":{"size":4,"Directory":[
 {"key":"1","type":"movie","title":"Movies","Location":[{"id":1,"path":"/media"},{"id":2,"path":"/data/movies"}]},
 {"key":"2","type":"movie","title":"4K","Location":[{"id":3,"path":"/media/movies-4k"}]},
 {"key":"3","type":"show","title":"TV","Location":[{"id":4,"path":"/media/tv"}]},
 {"key":"4","type":"artist","title":"Music","Location":[{"id":5,"path":"/media/music"}]}]}}`

func newPlexServer(t *testing.T) *mediaServer {
	t.Helper()
	return newMediaServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("X-Plex-Token") != "plex-token" {
			http.Error(w, "<html><title>Unauthorized</title></html>", http.StatusUnauthorized)
			return true
		}
		if r.URL.Path == "/library/sections" {
			if r.Header.Get("Accept") != "application/json" {
				t.Errorf("Accept = %q", r.Header.Get("Accept"))
			}
			_, _ = io.WriteString(w, plexLibraries)
			return true
		}
		w.WriteHeader(http.StatusOK)
		return true
	})
}

func sendPlex(t *testing.T, server *mediaServer, cfg PlexConfig, ev Event) error {
	t.Helper()
	cfg.ServerURL = server.URL
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return (&PlexProvider{}).Send(context.Background(), &Notification{Implementation: "Plex", Config: b}, ev)
}

// refreshes returns the refresh requests after the section listing.
func refreshes(t *testing.T, server *mediaServer) []string {
	t.Helper()
	var uris []string
	for i, r := range server.recorded() {
		if strings.Contains(r.URI, "plex-token") {
			t.Errorf("token leaked into the URL: %s", r.URI)
		}
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if i == 0 {
			if r.URI != "/library/sections" {
				t.Fatalf("first request = %s, want the section listing", r.URI)
			}
			continue
		}
		uris = append(uris, r.URI)
	}
	return uris
}

func TestPlexRefreshesMatchingSection(t *testing.T) {
	tests := []struct {
		name string
		ev   Event
		want []string
	}{
		{"movie import picks the longest movie root",
			Event{Type: EventTypeImport, Payload: &NotificationPayload{MovieID: 1, MoviePath: "/media/movies-4k/Heat (1995)",
				Files: []FileInfo{{ID: 1, Path: "/media/movies-4k/Heat (1995)/Heat (1995).mkv"}}}},
			[]string{"/library/sections/2/refresh?path=%2Fmedia%2Fmovies-4k%2FHeat+%281995%29"}},
		{"movie under the shorter root",
			Event{Type: EventTypeUpgrade, Payload: &NotificationPayload{MovieID: 1, Files: []FileInfo{{ID: 1, Path: "/media/movies/Alien & Co/Alien.mkv"}}}},
			[]string{"/library/sections/1/refresh?path=%2Fmedia%2Fmovies%2FAlien+%26+Co"}},
		{"episode goes to the show section, not the movie root above it",
			Event{Type: EventTypeImport, Payload: &NotificationPayload{SeriesID: 1, SeriesPath: "/media/tv/Show",
				Files: []FileInfo{{ID: 1, Path: "/media/tv/Show/Season 01/Show - S01E01.mkv"}}}},
			[]string{"/library/sections/3/refresh?path=%2Fmedia%2Ftv%2FShow%2FSeason+01"}},
		{"season pack is one season scan",
			Event{Type: EventTypeImport, Payload: &NotificationPayload{SeriesID: 1, SeriesPath: "/media/tv/Show", Files: []FileInfo{
				{ID: 1, Path: "/media/tv/Show/Season 02/E01.mkv"}, {ID: 2, Path: "/media/tv/Show/Season 02/E02.mkv"}}}},
			[]string{"/library/sections/3/refresh?path=%2Fmedia%2Ftv%2FShow%2FSeason+02"}},
		{"rename without files scans the title folder",
			Event{Type: EventTypeRename, Payload: &NotificationPayload{MovieID: 1, MoviePath: "/data/movies/Heat (1995)"}},
			[]string{"/library/sections/1/refresh?path=%2Fdata%2Fmovies%2FHeat+%281995%29"}},
		{"removed title scans its parent",
			Event{Type: EventTypeMovieDelete, Payload: &NotificationPayload{SeriesID: 1, SeriesPath: "/media/tv/Show"}},
			[]string{"/library/sections/3/refresh?path=%2Fmedia%2Ftv"}},
		{"deleted file scans its folder",
			Event{Type: EventTypeMovieFileDelete, Payload: &NotificationPayload{MovieID: 1, Files: []FileInfo{{ID: 1, Path: "/data/movies/Heat/Heat.mkv"}}}},
			[]string{"/library/sections/1/refresh?path=%2Fdata%2Fmovies%2FHeat"}},
		{"a root that is only a name prefix does not match",
			Event{Type: EventTypeImport, Payload: &NotificationPayload{SeriesID: 1, Files: []FileInfo{{ID: 1, Path: "/media/tvshows/Show/E01.mkv"}}}},
			[]string{"/library/sections/3/refresh"}},
		{"no matching section refreshes every section of the kind",
			Event{Type: EventTypeImport, Payload: &NotificationPayload{MovieID: 1, Files: []FileInfo{{ID: 1, Path: "/elsewhere/Heat/Heat.mkv"}}}},
			[]string{"/library/sections/1/refresh", "/library/sections/2/refresh"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newPlexServer(t)
			if err := sendPlex(t, server, PlexConfig{Token: "plex-token", UpdateLibrary: true}, tt.ev); err != nil {
				t.Fatal(err)
			}
			if got := refreshes(t, server); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("refreshes = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPlexSkipsWhenNotUpdatingOrNotALibraryEvent(t *testing.T) {
	server := newPlexServer(t)
	payload := &NotificationPayload{MovieID: 1, MoviePath: "/data/movies/X"}
	if err := sendPlex(t, server, PlexConfig{Token: "plex-token"}, Event{Type: EventTypeImport, Payload: payload}); err != nil {
		t.Fatal(err)
	}
	if err := sendPlex(t, server, PlexConfig{Token: "plex-token", UpdateLibrary: true}, Event{Type: EventTypeGrab, Payload: payload}); err != nil {
		t.Fatal(err)
	}
	if reqs := server.recorded(); len(reqs) != 0 {
		t.Fatalf("requests = %+v, want none", reqs)
	}
}

func TestPlexTestEventChecksToken(t *testing.T) {
	server := newPlexServer(t)
	if err := sendPlex(t, server, PlexConfig{Token: "plex-token"}, Event{Type: EventTypeTest}); err != nil {
		t.Fatal(err)
	}
	if got := refreshes(t, server); len(got) != 0 {
		t.Fatalf("test event refreshed %q", got)
	}
}

func TestPlexUnauthorizedErrorOmitsToken(t *testing.T) {
	server := newMediaServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		http.Error(w, "invalid token "+r.Header.Get("X-Plex-Token"), http.StatusUnauthorized)
		return true
	})
	for _, ev := range []Event{
		{Type: EventTypeTest},
		{Type: EventTypeImport, Payload: &NotificationPayload{MovieID: 1, MoviePath: "/data/movies/X"}},
	} {
		err := sendPlex(t, server, PlexConfig{Token: "wrong-token", UpdateLibrary: true}, ev)
		if err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "wrong-token") {
			t.Fatalf("%s: err = %v, want 401 without the token", ev.Type, err)
		}
	}
}

func TestPlexRefreshFailureIsAnError(t *testing.T) {
	server := newMediaServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/library/sections" {
			_, _ = io.WriteString(w, plexLibraries)
		} else {
			http.Error(w, "scan failed for "+r.Header.Get("X-Plex-Token"), http.StatusInternalServerError)
		}
		return true
	})
	err := sendPlex(t, server, PlexConfig{Token: "plex-token", UpdateLibrary: true},
		Event{Type: EventTypeImport, Payload: &NotificationPayload{MovieID: 1, MoviePath: "/data/movies/X"}})
	if err == nil || !strings.Contains(err.Error(), "500") || strings.Contains(err.Error(), "plex-token") {
		t.Fatalf("err = %v, want 500 without the token", err)
	}
}

func TestPlexRequiresServerURL(t *testing.T) {
	b, _ := json.Marshal(PlexConfig{Token: "plex-token"})
	if err := (&PlexProvider{}).Send(context.Background(), &Notification{Implementation: "Plex", Config: b}, Event{Type: EventTypeTest}); err == nil {
		t.Fatal("want an error without a server URL")
	}
}

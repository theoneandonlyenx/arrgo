package notifications

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type mediaRequest struct {
	Method string
	URI    string
	Header http.Header
	Body   string
}

// mediaServer records every request and answers with respond, or 204.
type mediaServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []mediaRequest
}

func newMediaServer(t *testing.T, respond func(w http.ResponseWriter, r *http.Request) bool) *mediaServer {
	t.Helper()
	m := &mediaServer{}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		m.requests = append(m.requests, mediaRequest{r.Method, r.URL.RequestURI(), r.Header.Clone(), string(body)})
		m.mu.Unlock()
		if respond == nil || !respond(w, r) {
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(m.Close)
	return m
}

func (m *mediaServer) recorded() []mediaRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]mediaRequest(nil), m.requests...)
}

func jellyfinChannel(t *testing.T, cfg JellyfinConfig) *Notification {
	t.Helper()
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &Notification{Implementation: "Jellyfin", Config: b}
}

func sendJellyfin(t *testing.T, server *mediaServer, cfg JellyfinConfig, ev Event) error {
	t.Helper()
	cfg.Host = server.URL
	return (&JellyfinProvider{}).Send(context.Background(), jellyfinChannel(t, cfg), ev)
}

// onlyMediaUpdate asserts the server saw exactly one /Library/Media/Updated
// call and returns its decoded updates.
func onlyMediaUpdate(t *testing.T, server *mediaServer) []mediaChange {
	t.Helper()
	reqs := server.recorded()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v, want one", reqs)
	}
	r := reqs[0]
	if r.Method != http.MethodPost || r.URI != "/Library/Media/Updated" {
		t.Fatalf("request = %s %s, want POST /Library/Media/Updated", r.Method, r.URI)
	}
	if ct := r.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	var body struct{ Updates []mediaChange }
	if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
		t.Fatalf("body %q: %v", r.Body, err)
	}
	return body.Updates
}

func TestJellyfinMovieImportReportsFile(t *testing.T) {
	server := newMediaServer(t, nil)
	err := sendJellyfin(t, server, JellyfinConfig{APIKey: "k", UpdateLibrary: true}, Event{Type: EventTypeImport, Payload: &NotificationPayload{
		MovieID: 1, TmdbID: 603, MoviePath: "/movies/The Matrix (1999)",
		Files: []FileInfo{{ID: 9, Path: "/movies/The Matrix (1999)/The Matrix (1999).mkv"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	got := onlyMediaUpdate(t, server)
	if len(got) != 1 || got[0].Path != "/movies/The Matrix (1999)/The Matrix (1999).mkv" || got[0].UpdateType != "Created" {
		t.Fatalf("updates = %+v", got)
	}
}

func TestJellyfinEpisodeImportUsesPathNotMovieEndpoint(t *testing.T) {
	server := newMediaServer(t, nil)
	err := sendJellyfin(t, server, JellyfinConfig{APIKey: "k", UpdateLibrary: true}, Event{Type: EventTypeImport, Payload: &NotificationPayload{
		SeriesID: 4, TmdbID: 1396, SeriesPath: "/tv/Breaking Bad",
		Episodes: []EpisodeInfo{{SeasonNumber: 1, EpisodeNumber: 1}},
		Files:    []FileInfo{{ID: 3, Path: "/tv/Breaking Bad/Season 01/Breaking Bad - S01E01.mkv"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range server.recorded() {
		if strings.Contains(r.URI, "/Library/Movies") {
			t.Fatalf("episode import hit the movie endpoint: %s", r.URI)
		}
	}
	got := onlyMediaUpdate(t, server)
	if len(got) != 1 || got[0].Path != "/tv/Breaking Bad/Season 01/Breaking Bad - S01E01.mkv" {
		t.Fatalf("updates = %+v, want the episode file", got)
	}
}

func TestJellyfinSeasonPackIsOneRequest(t *testing.T) {
	server := newMediaServer(t, nil)
	files := []FileInfo{
		{ID: 1, Path: "/tv/Show/Season 02/Show - S02E01.mkv"},
		{ID: 2, Path: "/tv/Show/Season 02/Show - S02E02.mkv"},
		{ID: 3, Path: "/tv/Show/Season 02/Show - S02E03.mkv"},
	}
	err := sendJellyfin(t, server, JellyfinConfig{APIKey: "k", UpdateLibrary: true}, Event{Type: EventTypeUpgrade, Payload: &NotificationPayload{
		SeriesID: 2, SeriesPath: "/tv/Show", SeasonNumber: 2, Files: files,
	}})
	if err != nil {
		t.Fatal(err)
	}
	got := onlyMediaUpdate(t, server)
	if len(got) != len(files) {
		t.Fatalf("updates = %+v, want all %d files", got, len(files))
	}
	for i, f := range files {
		if got[i].Path != f.Path || got[i].UpdateType != "Modified" {
			t.Errorf("update %d = %+v, want Modified %s", i, got[i], f.Path)
		}
	}
}

func TestJellyfinDeletes(t *testing.T) {
	tests := []struct {
		name     string
		ev       Event
		wantPath string
		wantType string
	}{
		{"title removed", Event{Type: EventTypeMovieDelete, Payload: &NotificationPayload{MovieID: 1, MoviePath: "/movies/Heat (1995)"}}, "/movies/Heat (1995)", "Deleted"},
		{"file deleted", Event{Type: EventTypeMovieFileDelete, Payload: &NotificationPayload{MovieID: 1, MoviePath: "/movies/Heat (1995)", Files: []FileInfo{{ID: 2, Path: "/movies/Heat (1995)/Heat.mkv"}}}}, "/movies/Heat (1995)/Heat.mkv", "Deleted"},
		{"file deleted for upgrade", Event{Type: EventTypeMovieFileDeleteUpgrade, Payload: &NotificationPayload{SeriesID: 1, SeriesPath: "/tv/Show", Files: []FileInfo{{ID: 2, Path: "/tv/Show/Season 01/Show - S01E01.avi"}}}}, "/tv/Show/Season 01/Show - S01E01.avi", "Deleted"},
		{"file deleted, path unknown", Event{Type: EventTypeMovieFileDelete, Payload: &NotificationPayload{MovieID: 1, MoviePath: "/movies/Heat (1995)"}}, "/movies/Heat (1995)", "Modified"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newMediaServer(t, nil)
			if err := sendJellyfin(t, server, JellyfinConfig{APIKey: "k", UpdateLibrary: true}, tt.ev); err != nil {
				t.Fatal(err)
			}
			got := onlyMediaUpdate(t, server)
			if len(got) != 1 || got[0].Path != tt.wantPath || got[0].UpdateType != tt.wantType {
				t.Fatalf("updates = %+v, want %s %s", got, tt.wantType, tt.wantPath)
			}
		})
	}
}

func TestJellyfinFullRefreshOnlyWithoutPath(t *testing.T) {
	server := newMediaServer(t, nil)
	if err := sendJellyfin(t, server, JellyfinConfig{APIKey: "k", UpdateLibrary: true}, Event{Type: EventTypeRename, Payload: &NotificationPayload{MovieID: 1}}); err != nil {
		t.Fatal(err)
	}
	reqs := server.recorded()
	if len(reqs) != 1 || reqs[0].Method != http.MethodPost || reqs[0].URI != "/Library/Refresh" {
		t.Fatalf("requests = %+v, want one POST /Library/Refresh", reqs)
	}
}

func TestJellyfinSkipsWhenNotUpdatingOrNotALibraryEvent(t *testing.T) {
	server := newMediaServer(t, nil)
	payload := &NotificationPayload{MovieID: 1, MoviePath: "/movies/X"}
	for _, c := range []struct {
		update bool
		ev     Event
	}{
		{false, Event{Type: EventTypeImport, Payload: payload}},
		{true, Event{Type: EventTypeGrab, Payload: payload}},
		{true, Event{Type: EventTypeHealthIssue}},
	} {
		if err := sendJellyfin(t, server, JellyfinConfig{APIKey: "k", UpdateLibrary: c.update}, c.ev); err != nil {
			t.Fatal(err)
		}
	}
	if reqs := server.recorded(); len(reqs) != 0 {
		t.Fatalf("requests = %+v, want none", reqs)
	}
}

func TestJellyfinAuthHeaders(t *testing.T) {
	for _, serverType := range []string{"", "jellyfin", "emby"} {
		t.Run(serverType, func(t *testing.T) {
			server := newMediaServer(t, nil)
			ev := Event{Type: EventTypeImport, Payload: &NotificationPayload{MovieID: 1, MoviePath: "/movies/X"}}
			if err := sendJellyfin(t, server, JellyfinConfig{APIKey: "the-key", UpdateLibrary: true, ServerType: serverType}, ev); err != nil {
				t.Fatal(err)
			}
			h := server.recorded()[0].Header
			if got := h.Get("X-Emby-Token"); got != "the-key" {
				t.Errorf("X-Emby-Token = %q", got)
			}
			auth := h.Get("Authorization")
			if serverType == "emby" {
				if auth != "" {
					t.Errorf("Emby got Authorization %q", auth)
				}
			} else if !strings.HasPrefix(auth, "MediaBrowser ") || !strings.Contains(auth, `Token="the-key"`) {
				t.Errorf("Authorization = %q, want a MediaBrowser token", auth)
			}
			if strings.Contains(server.recorded()[0].URI, "the-key") {
				t.Error("API key leaked into the URL")
			}
		})
	}
}

func TestJellyfinTestChecksServerType(t *testing.T) {
	infos := map[string]string{
		"jellyfin":     `{"ProductName":"Jellyfin Server","Version":"12.4.0"}`,
		"emby":         `{"ServerName":"emby","Version":"4.8.0.0"}`,
		"emby product": `{"ProductName":"Emby Server","Version":"4.9.0.0"}`,
	}
	tests := []struct {
		serverType, answer, wantErr string
	}{
		{"jellyfin", "jellyfin", ""},
		{"", "jellyfin", ""},
		{"", "emby", ""},
		{"emby", "emby", ""},
		{"emby", "emby product", ""},
		{"jellyfin", "emby", "looks like Emby, not Jellyfin"},
		{"jellyfin", "emby product", "looks like Emby, not Jellyfin"},
		{"emby", "jellyfin", "looks like Jellyfin, not Emby"},
	}
	for _, tt := range tests {
		t.Run(tt.serverType+"/"+tt.answer, func(t *testing.T) {
			server := newMediaServer(t, func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method != http.MethodGet || r.URL.Path != "/System/Info" {
					t.Errorf("request = %s %s, want GET /System/Info", r.Method, r.URL.Path)
				}
				_, _ = io.WriteString(w, infos[tt.answer])
				return true
			})
			err := sendJellyfin(t, server, JellyfinConfig{APIKey: "k", ServerType: tt.serverType}, Event{Type: EventTypeTest})
			if tt.wantErr == "" && err != nil {
				t.Fatalf("err = %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestJellyfinRejectsUnknownServerType(t *testing.T) {
	server := newMediaServer(t, nil)
	if err := sendJellyfin(t, server, JellyfinConfig{ServerType: "plex"}, Event{Type: EventTypeTest}); err == nil {
		t.Fatal("want an error for an unknown server type")
	}
}

func TestJellyfinNon2xxIsAnErrorWithoutTheKey(t *testing.T) {
	server := newMediaServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		http.Error(w, "bad token "+r.Header.Get("X-Emby-Token"), http.StatusUnauthorized)
		return true
	})
	for _, ev := range []Event{
		{Type: EventTypeTest},
		{Type: EventTypeImport, Payload: &NotificationPayload{MovieID: 1, MoviePath: "/movies/X"}},
	} {
		err := sendJellyfin(t, server, JellyfinConfig{APIKey: "top-secret", UpdateLibrary: true}, ev)
		if err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "top-secret") {
			t.Fatalf("%s: err = %v, want 401 without the key", ev.Type, err)
		}
	}
}

func TestJellyfinInvalidHostReturnsError(t *testing.T) {
	n := jellyfinChannel(t, JellyfinConfig{Host: "http://bad host"})
	if err := (&JellyfinProvider{}).Send(context.Background(), n, Event{Type: EventTypeTest}); err == nil {
		t.Fatal("expected an error for an unparseable host")
	}
}

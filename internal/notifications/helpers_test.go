package notifications

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

type recordedRequest struct {
	method, path string
	header       http.Header
	body         string
}

// newRequestRecorder serves status for every request and returns what each
// request carried, in order.
func newRequestRecorder(t *testing.T, status int, reply string) (*httptest.Server, func() recordedRequest) {
	t.Helper()
	got := make(chan recordedRequest, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- recordedRequest{r.Method, r.URL.EscapedPath(), r.Header.Clone(), string(b)}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv, func() recordedRequest {
		select {
		case r := <-got:
			return r
		default:
			t.Fatal("no request reached the server")
			return recordedRequest{}
		}
	}
}

func channelNotification(t *testing.T, implementation string, config any) *Notification {
	t.Helper()
	b, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	return &Notification{Implementation: implementation, Config: b}
}

func assertJSONBody(t *testing.T, got, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("body is not JSON: %v: %s", err, got)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("bad want: %v", err)
	}
	gb, _ := json.Marshal(g)
	wb, _ := json.Marshal(w)
	if string(gb) != string(wb) {
		t.Errorf("body\n got %s\nwant %s", gb, wb)
	}
}

func movieImportFixture() Event {
	return Event{Type: EventTypeImport, Subject: "Movie Imported", Message: "Heat (1995) imported successfully", Payload: &NotificationPayload{
		MovieID: 7, MovieTitle: "Heat", MovieYear: 1995, TmdbID: 949, Quality: "Bluray-1080p",
		Files: []FileInfo{{ID: 11, Path: "/movies/Heat (1995)/Heat.mkv", SizeBytes: 1000}},
	}}
}

func seasonPackFixture() Event {
	return Event{Type: EventTypeImport, Subject: "Episodes Imported", Message: "Show - S01 - 3 episodes", Payload: &NotificationPayload{
		SeriesID: 3, SeriesTitle: "Show", TvdbID: 81189, SeasonNumber: 1,
		Episodes: []EpisodeInfo{{ID: 21, SeasonNumber: 1, EpisodeNumber: 1, Title: "Pilot"}, {ID: 22, SeasonNumber: 1, EpisodeNumber: 2}, {ID: 23, SeasonNumber: 1, EpisodeNumber: 3}},
		Files:    []FileInfo{{ID: 31, Path: "/tv/Show/S01E01.mkv"}, {ID: 32, Path: "/tv/Show/S01E02.mkv"}, {ID: 33, Path: "/tv/Show/S01E03.mkv"}},
	}}
}

func testEventFixture() Event {
	return Event{Type: EventTypeTest, Subject: "Test Notification", Message: "This is a test notification from ArrGo."}
}

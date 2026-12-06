package intake

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// The bodies replay what autobrr sends: pkg/arr/radarr/types.go and
// pkg/arr/sonarr/types.go (ReleasePushRequest) filled by
// internal/action/run_radarr.go and run_sonarr.go, POSTed to /api/v3/release/push.
// Radarr's imdbId is a number without "tt", Sonarr's a string; both carry
// downloadClient fields and indexerFlags that ArrGo ignores. The response
// shape follows autobrr's pkg/arr/radarr/testdata/release_push_response.json.
const (
	autobrrRadarrBody = `{"title":"Some.Old.Movie.1996.Remastered.1080p.BluRay.REMUX.AVC.MULTI.TrueHD.Atmos.7.1-NOGROUP",` +
		`"infoUrl":"https://www.test.org/details/1","downloadUrl":"%s","size":53687091200,"indexer":"test",` +
		`"downloadProtocol":"torrent","protocol":"torrent","publishDate":"2021-08-21T15:36:00Z","downloadClientId":1,"downloadClient":"qbit","indexerFlags":1,"tmdbId":1234,"imdbId":112462}`
	autobrrSonarrBody = `{"title":"That.Show.S01E01.1080p.WEB-DL.DDP5.1.H.264-GROUP","downloadUrl":"%s","size":1073741824,"indexer":"test",` +
		`"downloadProtocol":"torrent","protocol":"torrent","publishDate":"2021-08-21T15:36:00Z","downloadClientId":1,"downloadClient":"qbit","imdbId":"tt0112462","tvdbId":4321}`
)

type fakePusher struct {
	release fulfillment.PushedRelease
	outcome *fulfillment.PushOutcome
	err     error
	calls   int
}

func (f *fakePusher) PushRelease(_ context.Context, release fulfillment.PushedRelease) (*fulfillment.PushOutcome, error) {
	f.calls++
	f.release = release
	return f.outcome, f.err
}

func pushServer(app App, pusher ReleasePusher) http.Handler {
	r := chi.NewRouter()
	r.Route("/api/v3", func(r chi.Router) { Register(r, app, Deps{Releases: pusher}) })
	return r
}

func doPush(t *testing.T, h http.Handler, body string) (int, []map[string]any, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v3/release/push", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var parsed []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	return rec.Code, parsed, rec.Body.String()
}

func bencStr(s string) string { return strconv.Itoa(len(s)) + ":" + s }

func torrentServer(t *testing.T, private bool) (*httptest.Server, string) {
	t.Helper()
	info := "d" + bencStr("length") + "i1024e" + bencStr("name") + bencStr("Some.Movie") + bencStr("piece length") + "i16384e" + bencStr("pieces") + bencStr(strings.Repeat("a", 20))
	if private {
		info += bencStr("private") + "i1e"
	}
	info += "e"
	file := "d" + bencStr("announce") + bencStr("http://tracker.one/announce") + bencStr("info") + info + "e"
	sum := sha1.Sum([]byte(info))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(file)) }))
	t.Cleanup(server.Close)
	return server, hex.EncodeToString(sum[:])
}

func TestReleasePushContract(t *testing.T) {
	for _, tc := range []struct {
		name  string
		app   App
		body  string
		media fulfillment.MediaType
	}{
		{"radarr", Radarr, autobrrRadarrBody, fulfillment.MediaTypeMovie},
		{"sonarr", Sonarr, autobrrSonarrBody, fulfillment.MediaTypeEpisode},
	} {
		t.Run(tc.name+" accepted", func(t *testing.T) {
			server, hash := torrentServer(t, false)
			pusher := &fakePusher{outcome: &fulfillment.PushOutcome{Matched: true, Accepted: true, AttemptStarted: true, IntentIDs: []int64{1}}}
			code, resources, raw := doPush(t, pushServer(tc.app, pusher), strings.Replace(tc.body, "%s", server.URL+"/dl?passkey=secret", 1))
			if code != http.StatusOK || len(resources) != 1 {
				t.Fatalf("code=%d body=%s", code, raw)
			}
			got := resources[0]
			if got["approved"] != true || got["rejected"] != false || got["temporarilyRejected"] != false || got["downloadAllowed"] != true || len(got["rejections"].([]any)) != 0 {
				t.Fatalf("resource = %v", got)
			}
			if strings.Contains(raw, "passkey") {
				t.Fatalf("response leaks the download URL: %s", raw)
			}
			release := pusher.release
			if release.MediaType != tc.media || !strings.Contains(release.Magnet, "urn:btih:"+hash) || release.Indexer != "test" || release.Size == 0 || release.PublishedAt.IsZero() {
				t.Fatalf("pushed release = %#v", release)
			}
			if tc.app == Radarr && (release.TmdbID != 1234 || release.ImdbID != "tt0112462") || tc.app == Sonarr && (release.TvdbID != 4321 || release.ImdbID != "tt0112462") {
				t.Fatalf("identity not parsed: %#v", release)
			}
		})

		t.Run(tc.name+" magnet needs no download", func(t *testing.T) {
			pusher := &fakePusher{outcome: &fulfillment.PushOutcome{Matched: true, Accepted: true, AttemptStarted: true}}
			magnet := "magnet:?xt=urn:btih:0123456789012345678901234567890123456789&dn=x"
			body := strings.Replace(tc.body, `"downloadUrl":"%s"`, `"magnetUrl":"`+magnet+`"`, 1)
			if code, _, raw := doPush(t, pushServer(tc.app, pusher), body); code != http.StatusOK || pusher.release.Magnet != magnet {
				t.Fatalf("code=%d magnet=%q body=%s", code, pusher.release.Magnet, raw)
			}
		})

		t.Run(tc.name+" rejected with reasons", func(t *testing.T) {
			pusher := &fakePusher{outcome: &fulfillment.PushOutcome{Matched: true, Rejections: []string{"size_below_minimum"}}}
			body := strings.Replace(tc.body, `"downloadUrl":"%s"`, `"magnetUrl":"magnet:?xt=urn:btih:0123456789012345678901234567890123456789"`, 1)
			_, resources, raw := doPush(t, pushServer(tc.app, pusher), body)
			got := resources[0]
			if got["rejected"] != true || got["approved"] != false || got["rejections"].([]any)[0] != "size_below_minimum" {
				t.Fatalf("resource = %v (%s)", got, raw)
			}
		})

		t.Run(tc.name+" not wanted", func(t *testing.T) {
			pusher := &fakePusher{outcome: &fulfillment.PushOutcome{Rejections: []string{fulfillment.PushRejectNotWanted}}}
			body := strings.Replace(tc.body, `"downloadUrl":"%s"`, `"magnetUrl":"magnet:?xt=urn:btih:0123456789012345678901234567890123456789"`, 1)
			_, resources, _ := doPush(t, pushServer(tc.app, pusher), body)
			got := resources[0]
			if got["rejected"] != true || got["downloadAllowed"] != false || got["rejections"].([]any)[0] != "not wanted" {
				t.Fatalf("resource = %v", got)
			}
		})

		t.Run(tc.name+" usenet", func(t *testing.T) {
			pusher := &fakePusher{}
			body := strings.NewReplacer("%s", "https://nzb.example/get", `"protocol":"torrent"`, `"protocol":"usenet"`, `"downloadProtocol":"torrent"`, `"downloadProtocol":"usenet"`).Replace(tc.body)
			_, resources, _ := doPush(t, pushServer(tc.app, pusher), body)
			if resources[0]["rejected"] != true || resources[0]["rejections"].([]any)[0] != "usenet is not supported" || pusher.calls != 0 {
				t.Fatalf("resource = %v calls=%d", resources[0], pusher.calls)
			}
		})

		t.Run(tc.name+" private torrent file", func(t *testing.T) {
			server, _ := torrentServer(t, true)
			pusher := &fakePusher{}
			_, resources, _ := doPush(t, pushServer(tc.app, pusher), strings.Replace(tc.body, "%s", server.URL, 1))
			if resources[0]["rejected"] != true || resources[0]["rejections"].([]any)[0] != "private torrent files are not supported yet" || pusher.calls != 0 {
				t.Fatalf("resource = %v calls=%d", resources[0], pusher.calls)
			}
		})

		t.Run(tc.name+" validation", func(t *testing.T) {
			pusher := &fakePusher{}
			code, failures, _ := doPush(t, pushServer(tc.app, pusher), `{"title":"","indexer":"test"}`)
			if code != http.StatusBadRequest || len(failures) == 0 || failures[0]["propertyName"] != "Title" || pusher.calls != 0 {
				t.Fatalf("code=%d failures=%v", code, failures)
			}
			if code, _, _ := doPush(t, pushServer(tc.app, pusher), `not json`); code != http.StatusBadRequest {
				t.Fatalf("garbage body code=%d", code)
			}
		})

		t.Run(tc.name+" unavailable", func(t *testing.T) {
			body := strings.Replace(tc.body, `"downloadUrl":"%s"`, `"magnetUrl":"magnet:?xt=urn:btih:0123456789012345678901234567890123456789"`, 1)
			if code, _, _ := doPush(t, pushServer(tc.app, nil), body); code != http.StatusServiceUnavailable {
				t.Fatalf("nil pusher code=%d", code)
			}
			if code, _, _ := doPush(t, pushServer(tc.app, &fakePusher{err: fulfillment.ErrPushUnavailable}), body); code != http.StatusServiceUnavailable {
				t.Fatalf("unavailable code=%d", code)
			}
		})
	}
}

func TestReleasePushRejectsUnfetchableDownloads(t *testing.T) {
	status := http.StatusNotFound
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
	defer server.Close()
	pusher := &fakePusher{}
	for _, url := range []string{server.URL, "ftp://tracker.example/x.torrent", "file:///etc/passwd"} {
		_, resources, _ := doPush(t, pushServer(Radarr, pusher), strings.Replace(autobrrRadarrBody, "%s", url, 1))
		if resources[0]["rejected"] != true || pusher.calls != 0 {
			t.Fatalf("%s: resource = %v calls=%d", url, resources[0], pusher.calls)
		}
	}
}

func TestReleasePushFollowsRedirectToMagnet(t *testing.T) {
	magnet := "magnet:?xt=urn:btih:0123456789012345678901234567890123456789&dn=x"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, magnet, http.StatusFound) }))
	defer server.Close()
	pusher := &fakePusher{outcome: &fulfillment.PushOutcome{Matched: true, Accepted: true, AttemptStarted: true}}
	if code, _, raw := doPush(t, pushServer(Radarr, pusher), strings.Replace(autobrrRadarrBody, "%s", server.URL, 1)); code != http.StatusOK || pusher.release.Magnet != magnet {
		t.Fatalf("code=%d magnet=%q body=%s", code, pusher.release.Magnet, raw)
	}
}

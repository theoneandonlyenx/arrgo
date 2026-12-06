package testkit

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

func TestQBittorrent_RoundTrip(t *testing.T) {
	q := NewQBittorrent(t, "test-api-key")

	client, err := downloader.NewQBittorrentClient(q.URL(), "test-api-key")
	if err != nil {
		t.Fatalf("login failed: %v", err)
	}

	q.AddTorrent("abc123", "Movie A", "/media/movies", "movies")
	q.AddTorrent("def456", "Movie B", "/media/movies", "movies")
	q.SetProgress("abc123", 0.5, "downloading")

	list, err := client.List(context.Background(), downloader.ListFilter{})
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 torrents, got %d", len(list))
	}
	hashes := []string{list[0].Hash, list[1].Hash}
	if !sort.StringsAreSorted(hashes) {
		t.Errorf("torrent list is not sorted by hash: %v", hashes)
	}
	byHash := map[string]downloader.Torrent{}
	for _, s := range list {
		byHash[s.Hash] = s
	}
	if byHash["abc123"].Progress != 0.5 {
		t.Errorf("expected progress 0.5, got %v", byHash["abc123"].Progress)
	}
	if byHash["abc123"].SavePath != "/media/movies" {
		t.Errorf("unexpected save path %q", byHash["abc123"].SavePath)
	}

	q.SetFiles("abc123", []downloader.FileInfo{{Name: "movie.mkv", Size: 100}})
	files, err := client.GetFiles(context.Background(), "abc123")
	if err != nil {
		t.Fatalf("GetFiles failed: %v", err)
	}
	if len(files) != 1 || files[0].Name != "movie.mkv" {
		t.Errorf("unexpected files: %+v", files)
	}

	if err := client.Remove(context.Background(), "abc123", downloader.RemoveOptions{DeleteFiles: true}); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	list, _ = client.List(context.Background(), downloader.ListFilter{})
	if len(list) != 1 {
		t.Errorf("expected 1 torrent after delete, got %d", len(list))
	}
}

func TestQBittorrent_InvalidAPIKey(t *testing.T) {
	q := NewQBittorrent(t, "test-api-key")
	client, err := downloader.NewQBittorrentClient(q.URL(), "wrong-api-key")
	if err != nil {
		t.Fatalf("construction must be lazy: %v", err)
	}
	// An invalid key surfaces on the first request.
	if err := client.Probe(context.Background()); downloader.KindOf(err) != downloader.ErrKindUnauthorized {
		t.Fatalf("expected unauthorized on Probe, got %v", err)
	}
}

func TestQBittorrent_ListErr(t *testing.T) {
	q := NewQBittorrent(t, "test-api-key")
	client, err := downloader.NewQBittorrentClient(q.URL(), "test-api-key")
	if err != nil {
		t.Fatal(err)
	}

	q.SetListErr(errors.New("outage"))
	if _, err := client.List(context.Background(), downloader.ListFilter{}); err == nil {
		t.Fatal("List must error during an injected outage")
	}

	q.SetListErr(nil)
	if _, err := client.List(context.Background(), downloader.ListFilter{}); err != nil {
		t.Fatalf("List must recover after clearing the outage: %v", err)
	}
}

func TestQBittorrent_ListMalformed(t *testing.T) {
	q := NewQBittorrent(t, "test-api-key")
	client, err := downloader.NewQBittorrentClient(q.URL(), "test-api-key")
	if err != nil {
		t.Fatal(err)
	}

	q.SetListRaw(`{invalid json`)
	if _, err := client.List(context.Background(), downloader.ListFilter{}); err == nil {
		t.Fatal("List must error on a malformed response")
	}

	q.SetListRaw("[]")
	list, err := client.List(context.Background(), downloader.ListFilter{})
	if err != nil {
		t.Fatalf("empty list must not error: %v", err)
	}
	if len(list) != 0 {
		t.Errorf("expected empty list, got %d", len(list))
	}
}

func TestQBittorrent_ListHold(t *testing.T) {
	q := NewQBittorrent(t, "test-api-key")
	client, err := downloader.NewQBittorrentClient(q.URL(), "test-api-key")
	if err != nil {
		t.Fatal(err)
	}

	release := make(chan struct{})
	q.SetListHold(release)

	done := make(chan error, 1)
	go func() {
		_, err := client.List(context.Background(), downloader.ListFilter{})
		done <- err
	}()

	select {
	case <-done:
		t.Fatal("List returned while the request is held")
	default:
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("List failed after release: %v", err)
	}
	q.SetListHold(nil)
}

const torrentHash = "0123456789abcdef0123456789abcdef01234567"

func rawAdd(t *testing.T, q *QBittorrent, fields map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("urls", "magnet:?xt=urn:btih:"+torrentHash)
	for k, v := range fields {
		_ = w.WriteField(k, v)
	}
	_ = w.Close()
	if code := rawDo(t, q, http.MethodPost, "/api/v2/torrents/add", &buf, w.FormDataContentType()); code != http.StatusOK {
		t.Fatalf("add status %d", code)
	}
}

func rawDo(t *testing.T, q *QBittorrent, method, path string, body io.Reader, contentType string) int {
	t.Helper()
	req, err := http.NewRequest(method, q.URL()+path, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer k")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func rawFilePrio(t *testing.T, q *QBittorrent, ids, priority string) int {
	t.Helper()
	form := url.Values{"hash": {torrentHash}, "id": {ids}, "priority": {priority}}
	return rawDo(t, q, http.MethodPost, "/api/v2/torrents/filePrio", strings.NewReader(form.Encode()), "application/x-www-form-urlencoded")
}

func threeFiles() []downloader.FileInfo {
	return []downloader.FileInfo{{Name: "a.mkv", Size: 100}, {Name: "b.mkv", Size: 100}, {Name: "c.mkv", Size: 100}}
}

func TestQBittorrent_MetadataDelayAndStopCondition(t *testing.T) {
	q := NewQBittorrent(t, "k")
	client, _ := downloader.NewQBittorrentClient(q.URL(), "k")
	ctx := context.Background()
	q.SetMetadataDelay(true)
	rawAdd(t, q, map[string]string{"stopCondition": "MetadataReceived", "addToTopOfQueue": "true", "category": "arrgo-test", "tags": "arrgo-test"})

	if tor, err := client.Inspect(ctx, torrentHash); err != nil || tor.RawState != "metaDL" {
		t.Fatalf("before metadata: %+v %v", tor, err)
	}
	if code := rawDo(t, q, http.MethodGet, "/api/v2/torrents/files?hash="+torrentHash, nil, ""); code != http.StatusConflict {
		t.Fatalf("files before metadata: %d", code)
	}
	if code := rawFilePrio(t, q, "0", "1"); code != http.StatusConflict {
		t.Fatalf("filePrio before metadata: %d", code)
	}

	q.DeliverMetadata(torrentHash, threeFiles())
	tor, err := client.Inspect(ctx, torrentHash)
	if err != nil || tor.RawState != "stoppedDL" {
		t.Fatalf("after metadata: %+v %v", tor, err)
	}
	files, err := client.GetFiles(ctx, torrentHash)
	if err != nil || len(files) != 3 {
		t.Fatalf("files: %+v %v", files, err)
	}
	reqs := q.AddRequests()
	if len(reqs) != 1 || reqs[0].StopCondition != "MetadataReceived" || !reqs[0].AddToTop || reqs[0].Hash != torrentHash || reqs[0].Category != "arrgo-test" || reqs[0].Stopped {
		t.Fatalf("add requests: %+v", reqs)
	}
}

func TestQBittorrent_MetadataDelayRunningAdd(t *testing.T) {
	q := NewQBittorrent(t, "k")
	client, _ := downloader.NewQBittorrentClient(q.URL(), "k")
	q.SetMetadataDelay(true)
	rawAdd(t, q, nil)
	q.DeliverMetadata(torrentHash, threeFiles())
	if tor, err := client.Inspect(context.Background(), torrentHash); err != nil || tor.RawState != "downloading" {
		t.Fatalf("after metadata: %+v %v", tor, err)
	}
}

func TestQBittorrent_FilePriorityProgress(t *testing.T) {
	q := NewQBittorrent(t, "k")
	client, _ := downloader.NewQBittorrentClient(q.URL(), "k")
	ctx := context.Background()
	q.SetMetadataDelay(true)
	rawAdd(t, q, map[string]string{"stopCondition": "MetadataReceived"})
	q.DeliverMetadata(torrentHash, threeFiles())

	inspect := func() *downloader.Torrent {
		t.Helper()
		tor, err := client.Inspect(ctx, torrentHash)
		if err != nil {
			t.Fatal(err)
		}
		return tor
	}
	if err := client.SetFilePriority(ctx, torrentHash, []int{0, 1, 2}, downloader.FilePrioritySkip); err != nil {
		t.Fatal(err)
	}
	if err := client.SetFilePriority(ctx, torrentHash, []int{1}, downloader.FilePriorityMaximum); err != nil {
		t.Fatal(err)
	}
	if tor := inspect(); tor.RawState != "stoppedDL" || tor.Progress != 0 {
		t.Fatalf("stopped with wanted file: %+v", tor)
	}
	if err := client.Resume(ctx, torrentHash); err != nil {
		t.Fatal(err)
	}
	if starts := q.Starts(); len(starts) != 1 || starts[0] != torrentHash {
		t.Fatalf("starts %v", starts)
	}
	if tor := inspect(); tor.RawState != "downloading" {
		t.Fatalf("after start: %+v", tor)
	}

	q.SetFileProgress(torrentHash, 1, 1.0)
	if tor := inspect(); tor.Progress != 1 || tor.RawState != "stalledUP" {
		t.Fatalf("wanted file complete: %+v", tor)
	}
	if err := client.SetFilePriority(ctx, torrentHash, []int{2}, downloader.FilePriorityNormal); err != nil {
		t.Fatal(err)
	}
	if tor := inspect(); tor.Progress != 0.5 || tor.RawState != "downloading" {
		t.Fatalf("raised skipped file: %+v", tor)
	}
	if got, want := q.Priorities(torrentHash), map[int]int{0: 0, 1: 7, 2: 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("priorities %v want %v", got, want)
	}

	if err := client.SetFilePriority(ctx, torrentHash, []int{0}, downloader.FilePriority(5)); err == nil {
		t.Fatal("priority 5 accepted")
	}
	if code := rawFilePrio(t, q, "0", "5"); code != http.StatusBadRequest {
		t.Fatalf("raw priority 5: %d", code)
	}
	if code := rawFilePrio(t, q, "9", "1"); code != http.StatusBadRequest {
		t.Fatalf("bad id: %d", code)
	}

	if code := rawDo(t, q, http.MethodPost, "/api/v2/torrents/stop", strings.NewReader("hashes="+torrentHash), "application/x-www-form-urlencoded"); code != http.StatusOK {
		t.Fatalf("stop: %d", code)
	}
	if tor := inspect(); tor.RawState != "stoppedDL" {
		t.Fatalf("after stop: %+v", tor)
	}
	if err := client.SetFilePriority(ctx, torrentHash, []int{0}, downloader.FilePriorityNormal); err != nil {
		t.Fatal(err)
	}
	if tor := inspect(); tor.RawState != "stoppedDL" {
		t.Fatalf("raise on stopped torrent must stay stopped: %+v", tor)
	}

	form := url.Values{"hash": {"ffffffffffffffffffffffffffffffffffffffff"}, "id": {"0"}, "priority": {"1"}}
	if code := rawDo(t, q, http.MethodPost, "/api/v2/torrents/filePrio", strings.NewReader(form.Encode()), "application/x-www-form-urlencoded"); code != http.StatusNotFound {
		t.Fatalf("unknown hash: %d", code)
	}
}

func TestQBittorrent_AddStatus202(t *testing.T) {
	q := NewQBittorrent(t, "k")
	client, _ := downloader.NewQBittorrentClient(q.URL(), "k")
	q.SetAddStatus(http.StatusAccepted)
	if err := client.Add(context.Background(), "magnet:?xt=urn:btih:"+torrentHash, downloader.AddOptions{}); err != nil {
		t.Fatalf("202 add: %v", err)
	}
	if len(q.AddRequests()) != 1 || len(q.Adds()) != 1 {
		t.Fatalf("add not recorded")
	}
}

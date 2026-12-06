package subtitles

import (
	"context"
	"encoding/binary"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

// writeHashableMedia writes a file large enough to carry an OSDb moviehash and
// returns the hash the algorithm must produce for it.
func writeHashableMedia(t *testing.T, path string) string {
	t.Helper()
	body := make([]byte, 3*movieHashChunkBytes)
	for i := range body {
		body[i] = byte(i * 7)
	}
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	sum := uint64(len(body))
	for i := 0; i < movieHashChunkBytes; i += 8 {
		sum += binary.LittleEndian.Uint64(body[i:])
		sum += binary.LittleEndian.Uint64(body[len(body)-movieHashChunkBytes+i:])
	}
	return hexHash(sum)
}

func hexHash(sum uint64) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 16)
	for i := 15; i >= 0; i-- {
		out[i] = digits[sum&0xf]
		sum >>= 4
	}
	return string(out)
}

// The published OpenSubtitles test vector: breakdance.avi, 12909756 bytes,
// hash 8e245d9679d31e12. The 12.9 MB file is too large to keep in testdata, so
// it is reconstructed here: a file of exactly its size whose first and last
// 64 KiB windows sum to the remainder must produce the published hash.
func TestMovieHashMatchesPublishedVector(t *testing.T) {
	const size = 12909756
	const want = "8e245d9679d31e12"
	var target uint64 = 0x8e245d9679d31e12
	var tail uint64 = 0xfedcba9876543210
	path := filepath.Join(t.TempDir(), "breakdance.avi")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(size); err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 8)
	binary.LittleEndian.PutUint64(head, target-size-tail)
	if _, err := file.WriteAt(head, 0); err != nil {
		t.Fatal(err)
	}
	last := make([]byte, 8)
	binary.LittleEndian.PutUint64(last, tail)
	if _, err := file.WriteAt(last, size-8); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if got := MovieHash(path); got != want {
		t.Fatalf("moviehash=%q want %q", got, want)
	}
}

func TestMovieHashSynthetic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synthetic.mkv")
	want := writeHashableMedia(t, path)
	if got := MovieHash(path); got != want {
		t.Fatalf("moviehash=%q want %q", got, want)
	}
}

func TestMovieHashTooSmallOrMissing(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "small.mkv")
	if err := os.WriteFile(small, make([]byte, 2*movieHashChunkBytes-1), 0600); err != nil {
		t.Fatal(err)
	}
	if got := MovieHash(small); got != "" {
		t.Fatalf("a file under 128 KiB has no moviehash, got %q", got)
	}
	if got := MovieHash(filepath.Join(dir, "absent.mkv")); got != "" {
		t.Fatalf("a missing file has no moviehash, got %q", got)
	}
}

func TestSearchOmitsMovieHashWhenUnknown(t *testing.T) {
	var query url.Values
	provider := fixtureProvider(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query()
		_, _ = w.Write(fixture(t, "opensubtitles_search_harbor.json"))
	})
	if _, err := provider.Search(context.Background(), SearchRequest{Languages: []string{"en"}, Title: "Harbor Light"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := query["moviehash"]; ok {
		t.Fatalf("moviehash must be omitted when unknown: %v", query)
	}
	if _, err := provider.Search(context.Background(), SearchRequest{Languages: []string{"en"}, Title: "Harbor Light", MediaHash: "8e245d9679d31e12"}); err != nil {
		t.Fatal(err)
	}
	if query.Get("moviehash") != "8e245d9679d31e12" {
		t.Fatalf("moviehash must be sent when known: %v", query)
	}
}

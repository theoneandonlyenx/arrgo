package movies

import (
	"testing"
)

func TestDecodeMovieRelease(t *testing.T) {
	for _, encoded := range [][]byte{
		[]byte(`{"release":{"Source":"BluRay","Resolution":"1080p"},"confidence":1}`),
		[]byte(`{"Source":"BluRay","Resolution":"1080p"}`),
	} {
		parsed, err := decodeMovieRelease(encoded)
		if err != nil {
			t.Fatal(err)
		}
		if parsed.Source != "BluRay" || parsed.Resolution != "1080p" {
			t.Fatalf("parsed release = %#v", parsed)
		}
	}
	parsed, err := decodeMovieRelease([]byte(`{"release":{"Title":"Your Name","Resolution":"1080p"},"confidence":1}`))
	if err != nil || parsed.Title != "Your Name" || parsed.Resolution != "1080p" {
		t.Fatalf("sourceless wrapped release = %#v, %v", parsed, err)
	}
}

package subtitles

import (
	"archive/zip"
	"bytes"
	"testing"
)

func TestExtractSubtitleRejectsTraversalAndMultipleFiles(t *testing.T) {
	archive := func(files map[string]string) []byte {
		var b bytes.Buffer
		w := zip.NewWriter(&b)
		for name, content := range files {
			f, _ := w.Create(name)
			_, _ = f.Write([]byte(content))
		}
		_ = w.Close()
		return b.Bytes()
	}
	if _, err := ExtractSubtitle(archive(map[string]string{"../escape.srt": "1\n00:00:00,000 --> 00:00:01,000\nx"})); err == nil {
		t.Fatal("expected traversal rejection")
	}
	if _, err := ExtractSubtitle(archive(map[string]string{"one.srt": "1\n00:00:00,000 --> 00:00:01,000\nx", "two.srt": "1\n00:00:00,000 --> 00:00:01,000\ny"})); err == nil {
		t.Fatal("expected ambiguous archive rejection")
	}
}

package indexer

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func bstr(s string) string { return strconv.Itoa(len(s)) + ":" + s }

var testInfoDict = "d" + bstr("length") + "i1024e" + bstr("name") + bstr("Some.Movie.2021.1080p") +
	bstr("piece length") + "i16384e" + bstr("pieces") + bstr(strings.Repeat("a", 20)) + "e"

func testTorrent(info string) []byte {
	one, two := bstr("http://tracker.one/announce"), bstr("udp://tracker.two:1337/a")
	return []byte("d" + bstr("announce") + one + bstr("announce-list") + "ll" + one + "el" + two + "ee" +
		bstr("comment") + bstr("test") + bstr("info") + info + "e")
}

func TestParseTorrentFileHashesRawInfoDictionary(t *testing.T) {
	sum := sha1.Sum([]byte(testInfoDict))
	file, err := ParseTorrentFile(testTorrent(testInfoDict))
	if err != nil {
		t.Fatal(err)
	}
	if want := hex.EncodeToString(sum[:]); file.InfoHash != want {
		t.Fatalf("info hash = %s, want %s", file.InfoHash, want)
	}
	if file.Name != "Some.Movie.2021.1080p" || file.Private {
		t.Fatalf("file = %+v", file)
	}
	if want := []string{"http://tracker.one/announce", "udp://tracker.two:1337/a"}; !reflect.DeepEqual(file.Trackers, want) {
		t.Fatalf("trackers = %v, want %v", file.Trackers, want)
	}

	magnet := file.Magnet("fallback")
	parsed, err := url.Parse(magnet)
	if err != nil || !ValidMagnet(magnet) {
		t.Fatalf("magnet %q is not valid: %v", magnet, err)
	}
	query := parsed.Query()
	if query.Get("xt") != "urn:btih:"+file.InfoHash || query.Get("dn") != file.Name || !reflect.DeepEqual(query["tr"], file.Trackers) {
		t.Fatalf("magnet query = %v", query)
	}
}

func TestParseTorrentFileReadsPrivateFlag(t *testing.T) {
	private := strings.TrimSuffix(testInfoDict, "e") + bstr("private") + "i1ee"
	file, err := ParseTorrentFile(testTorrent(private))
	if err != nil {
		t.Fatal(err)
	}
	if !file.Private {
		t.Fatal("private flag not read")
	}
}

func TestTorrentFileMagnetFallsBackToReleaseName(t *testing.T) {
	file := &TorrentFile{InfoHash: strings.Repeat("ab", 20)}
	if got := file.Magnet("Release.Name"); !strings.Contains(got, "dn=Release.Name") || strings.Contains(got, "tr=") {
		t.Fatalf("magnet = %s", got)
	}
}

func TestParseTorrentFileRejectsMalformedInput(t *testing.T) {
	for name, data := range map[string]string{
		"empty":           "",
		"html":            "<html>login</html>",
		"not a dict":      "l4:spame",
		"no info":         "d8:announce3:urle",
		"info not dict":   "d4:info4:spame",
		"truncated":       string(testTorrent(testInfoDict))[:40],
		"string overruns": "d4:info99:xe",
		"bad integer":     "d4:infod6:lengthi1x2eee",
		"non-string key":  "di1e4:spame",
		"deep nesting":    "d4:info" + strings.Repeat("l", 100) + strings.Repeat("e", 100) + "e",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseTorrentFile([]byte(data)); !errors.Is(err, ErrInvalidTorrentFile) {
				t.Fatalf("err = %v, want ErrInvalidTorrentFile", err)
			}
		})
	}
}

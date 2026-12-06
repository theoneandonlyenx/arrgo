package indexer

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
)

// TorrentFile is what a magnet needs from a .torrent file.
type TorrentFile struct {
	InfoHash string // lowercase hex BTIH (SHA-1 of the bencoded info dictionary)
	Name     string
	Private  bool
	Trackers []string
}

var ErrInvalidTorrentFile = errors.New("invalid torrent file")

// maxBencodeDepth bounds recursion so a hostile file cannot exhaust the stack.
const maxBencodeDepth = 64

// ParseTorrentFile reads the BTIH, name, private flag and trackers of a
// .torrent file.
func ParseTorrentFile(data []byte) (*TorrentFile, error) {
	d := bdecoder{data: data}
	top, _, err := d.value(0, 0)
	if err != nil {
		return nil, err
	}
	root, ok := top.(map[string]any)
	if !ok || d.info == nil {
		return nil, fmt.Errorf("%w: no info dictionary", ErrInvalidTorrentFile)
	}
	info, ok := root["info"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: info is not a dictionary", ErrInvalidTorrentFile)
	}
	sum := sha1.Sum(d.info)
	file := &TorrentFile{InfoHash: hex.EncodeToString(sum[:])}
	file.Name, _ = info["name"].(string)
	private, _ := info["private"].(int64)
	file.Private = private == 1
	add := func(tracker any) {
		if s, ok := tracker.(string); ok && s != "" && !containsString(file.Trackers, s) {
			file.Trackers = append(file.Trackers, s)
		}
	}
	add(root["announce"])
	tiers, _ := root["announce-list"].([]any)
	for _, tier := range tiers {
		list, _ := tier.([]any)
		for _, tracker := range list {
			add(tracker)
		}
	}
	return file, nil
}

// Magnet builds a magnet that carries the file's name and trackers.
func (f *TorrentFile) Magnet(fallbackName string) string {
	name := f.Name
	if name == "" {
		name = fallbackName
	}
	magnet := MagnetForInfoHash(f.InfoHash, name)
	for _, tracker := range f.Trackers {
		magnet += "&tr=" + url.QueryEscape(tracker)
	}
	return magnet
}

type bdecoder struct {
	data []byte
	info []byte // raw bytes of the top-level "info" value
}

// value decodes the bencoded value at pos and returns it with the position
// after it. Integers are int64, strings string, lists []any, dicts map[string]any.
func (d *bdecoder) value(pos, depth int) (any, int, error) {
	if depth > maxBencodeDepth {
		return nil, 0, fmt.Errorf("%w: nested too deeply", ErrInvalidTorrentFile)
	}
	if pos >= len(d.data) {
		return nil, 0, fmt.Errorf("%w: truncated", ErrInvalidTorrentFile)
	}
	switch c := d.data[pos]; {
	case c == 'i':
		end := bytes.IndexByte(d.data[pos:], 'e')
		if end < 0 {
			return nil, 0, fmt.Errorf("%w: unterminated integer", ErrInvalidTorrentFile)
		}
		n, err := strconv.ParseInt(string(d.data[pos+1:pos+end]), 10, 64)
		if err != nil {
			return nil, 0, fmt.Errorf("%w: bad integer", ErrInvalidTorrentFile)
		}
		return n, pos + end + 1, nil
	case c >= '0' && c <= '9':
		colon := bytes.IndexByte(d.data[pos:], ':')
		if colon < 0 {
			return nil, 0, fmt.Errorf("%w: unterminated string length", ErrInvalidTorrentFile)
		}
		n, err := strconv.Atoi(string(d.data[pos : pos+colon]))
		start := pos + colon + 1
		if err != nil || n < 0 || n > len(d.data)-start {
			return nil, 0, fmt.Errorf("%w: bad string length", ErrInvalidTorrentFile)
		}
		return string(d.data[start : start+n]), start + n, nil
	case c == 'l':
		list := []any{}
		pos++
		for pos < len(d.data) && d.data[pos] != 'e' {
			item, next, err := d.value(pos, depth+1)
			if err != nil {
				return nil, 0, err
			}
			list, pos = append(list, item), next
		}
		if pos >= len(d.data) {
			return nil, 0, fmt.Errorf("%w: unterminated list", ErrInvalidTorrentFile)
		}
		return list, pos + 1, nil
	case c == 'd':
		dict := map[string]any{}
		pos++
		for pos < len(d.data) && d.data[pos] != 'e' {
			key, next, err := d.value(pos, depth+1)
			if err != nil {
				return nil, 0, err
			}
			name, ok := key.(string)
			if !ok {
				return nil, 0, fmt.Errorf("%w: dictionary key is not a string", ErrInvalidTorrentFile)
			}
			item, end, err := d.value(next, depth+1)
			if err != nil {
				return nil, 0, err
			}
			if depth == 0 && name == "info" {
				d.info = d.data[next:end]
			}
			dict[name], pos = item, end
		}
		if pos >= len(d.data) {
			return nil, 0, fmt.Errorf("%w: unterminated dictionary", ErrInvalidTorrentFile)
		}
		return dict, pos + 1, nil
	}
	return nil, 0, fmt.Errorf("%w: unexpected byte %q", ErrInvalidTorrentFile, d.data[pos])
}

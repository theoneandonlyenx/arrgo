package downloader

import (
	"encoding/base32"
	"encoding/hex"
	"regexp"
	"strings"
)

var magnetHashRe = regexp.MustCompile(`xt=urn:btih:([a-zA-Z0-9]+)`)

// HashFromMagnet returns the magnet's BTIH in lowercase, converting a 32-char
// base32 hash to the 40-char hex form qBittorrent reports.
func HashFromMagnet(magnetLink string) string {
	matches := magnetHashRe.FindStringSubmatch(magnetLink)
	if len(matches) < 2 {
		return ""
	}
	hash := matches[1]
	if len(hash) == 32 {
		if decoded, err := base32.StdEncoding.DecodeString(strings.ToUpper(hash)); err == nil && len(decoded) == 20 {
			return hex.EncodeToString(decoded)
		}
	}
	return strings.ToLower(hash)
}

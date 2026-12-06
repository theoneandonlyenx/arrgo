package indexer

import (
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

const (
	queryCacheTTL     = 10 * time.Minute
	queryCacheEntries = 512
)

// CleanQuery turns a title into indexer search text: diacritics folded, `&`
// spelled out, quotes removed and other punctuation replaced by spaces.
func CleanQuery(title string) string {
	var cleaned strings.Builder
	for _, r := range parser.Fold(title) {
		switch {
		case r == '&':
			cleaned.WriteString(" and ")
		case strings.ContainsRune("'\"`´‘’‚‛“”„‟′″«»", r):
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			cleaned.WriteRune(r)
		default:
			cleaned.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(cleaned.String()), " ")
}

type queryCacheKey struct {
	configurationID int64
	revision        int64
	query           string
	options         SearchOptions
}

type queryCacheEntry struct {
	torrents []Torrent
	storedAt time.Time
	sequence uint64
}

type queryCache struct {
	mu       sync.Mutex
	entries  map[queryCacheKey]queryCacheEntry
	sequence uint64
}

func (c *queryCache) get(key queryCacheKey, now time.Time) ([]Torrent, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if now.Sub(entry.storedAt) >= queryCacheTTL {
		delete(c.entries, key)
		return nil, false
	}
	return append([]Torrent(nil), entry.torrents...), true
}

func (c *queryCache) put(key queryCacheKey, torrents []Torrent, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[queryCacheKey]queryCacheEntry)
	}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= queryCacheEntries {
		var oldestKey queryCacheKey
		oldest := c.sequence + 1
		for candidate, entry := range c.entries {
			if entry.sequence < oldest {
				oldestKey, oldest = candidate, entry.sequence
			}
		}
		delete(c.entries, oldestKey)
	}
	c.sequence++
	c.entries[key] = queryCacheEntry{torrents: append([]Torrent(nil), torrents...), storedAt: now, sequence: c.sequence}
}

func (c *queryCache) clear() {
	c.mu.Lock()
	c.entries = nil
	c.mu.Unlock()
}

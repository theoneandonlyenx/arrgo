package indexer

import (
	"strconv"
	"testing"
	"time"
)

func TestCleanQuery(t *testing.T) {
	for input, want := range map[string]string{
		"Mission: Impossible - Dead Reckoning Part One": "Mission Impossible Dead Reckoning Part One",
		"Marlow's Eleven":                 "Marlows Eleven",
		"Aurélie":                         "Aurelie",
		"Law & Order":                     "Law and Order",
		"千と千尋の神隠し":                        "千と千尋の神隠し",
		"The Cubicle":                     "The Cubicle",
		"  WALL·E  ":                      "WALL E",
		"Schindler’s List":                "Schindlers List",
		"Æon Flux":                        "AEon Flux",
		"Marvel's Agents of S.H.I.E.L.D.": "Marvels Agents of S H I E L D",
		"Se7en (1995)":                    "Se7en 1995",
	} {
		if got := CleanQuery(input); got != want {
			t.Errorf("CleanQuery(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestQueryCacheExpiresAndEvictsOldest(t *testing.T) {
	now := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	key := func(i int) queryCacheKey {
		return queryCacheKey{configurationID: 1, revision: 1, query: strconv.Itoa(i)}
	}
	var cache queryCache
	for i := 0; i <= queryCacheEntries; i++ {
		cache.put(key(i), []Torrent{{Name: strconv.Itoa(i)}}, now)
	}
	if _, ok := cache.get(key(0), now); ok {
		t.Fatal("oldest entry survived eviction")
	}
	for _, i := range []int{1, queryCacheEntries} {
		if torrents, ok := cache.get(key(i), now); !ok || len(torrents) != 1 || torrents[0].Name != strconv.Itoa(i) {
			t.Fatalf("entry %d = %#v, %v", i, torrents, ok)
		}
	}
	if _, ok := cache.get(key(1), now.Add(queryCacheTTL-time.Second)); !ok {
		t.Fatal("entry expired before its TTL")
	}
	if _, ok := cache.get(key(1), now.Add(queryCacheTTL)); ok {
		t.Fatal("entry served after its TTL")
	}
	revised := key(2)
	revised.revision = 2
	if _, ok := cache.get(revised, now); ok {
		t.Fatal("entry served for a different configuration revision")
	}
	cache.clear()
	if _, ok := cache.get(key(2), now); ok {
		t.Fatal("entry survived clear")
	}
}

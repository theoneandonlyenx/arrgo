package migration

import (
	"slices"
	"strings"
	"testing"
)

func TestCanonicalBaseURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"HTTP://PROWLARR:80/1/api/?apikey=SECRET#frag", "http://prowlarr/1/api"},
		{"https://user:pass@Prowlarr.Local:443/2/api/", "https://prowlarr.local/2/api"},
		{"http://prowlarr:9696/1/api/", "http://prowlarr:9696/1/api"},
		{"prowlarr:9696/1/api", "http://prowlarr:9696/1/api"},
		{"https://nyaa.si/", "https://nyaa.si"},
	}
	for _, tc := range cases {
		if got := CanonicalBaseURL(tc.in); got != tc.want {
			t.Errorf("CanonicalBaseURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDeduplicateIndexersAcrossProwlarrRadarrSonarr(t *testing.T) {
	in := []IndexerRecord{
		{
			SourceApp:    SourceProwlarr,
			Name:         "1337x",
			Kind:         "torznab",
			Protocol:     "torrent",
			BaseURL:      "http://prowlarr:9696/1/api/",
			Categories:   []string{"2000", "5000"},
			Enabled:      true,
			NeedsSecrets: []string{"apiKey"},
		},
		{
			SourceApp:    SourceRadarr,
			Name:         "1337x (Prowlarr)",
			Kind:         "torznab",
			Protocol:     "torrent",
			BaseURL:      "http://PROWLARR:9696/1/api?apikey=SECRET",
			Categories:   []string{"2000", "2040"},
			Enabled:      true,
			NeedsSecrets: []string{"apiKey"},
		},
		{
			SourceApp:    SourceSonarr,
			Name:         "1337x (Prowlarr)",
			Kind:         "torznab",
			Protocol:     "torrent",
			BaseURL:      "http://prowlarr:9696/1/api",
			Categories:   []string{"5000", "5040"},
			Enabled:      false,
			NeedsSecrets: []string{"cookie"},
		},
		// Archive Prowlarr without external URL matches Radarr "(Prowlarr)" by normalized name.
		{
			SourceApp:    SourceProwlarr,
			Name:         "TorrentLeech",
			Kind:         "torznab",
			Protocol:     "torrent",
			BaseURL:      "",
			Categories:   []string{"2000"},
			Enabled:      true,
			NeedsSecrets: []string{"apiKey"},
		},
		{
			SourceApp:    SourceRadarr,
			Name:         "TorrentLeech (Prowlarr)",
			Kind:         "torznab",
			Protocol:     "torrent",
			BaseURL:      "http://prowlarr:9696/7/api",
			Categories:   []string{"2045"},
			Enabled:      true,
			NeedsSecrets: []string{"apiKey"},
		},
		// Usenet/Newznab must be skipped.
		{
			SourceApp: SourceProwlarr,
			Name:      "NZBgeek",
			Kind:      "newznab",
			Protocol:  "usenet",
			BaseURL:   "https://api.nzbgeek.info",
			Enabled:   true,
		},
	}

	deduped, skipped := DeduplicateIndexers(in)
	if len(skipped) != 1 || skipped[0].Name != "NZBgeek" || !skipped[0].Skipped {
		t.Fatalf("skipped = %+v, want 1 skipped NZBgeek", skipped)
	}
	if len(deduped) != 2 {
		t.Fatalf("len(deduped) = %d, want 2: %+v", len(deduped), deduped)
	}

	first := deduped[0]
	if first.Name != "1337x" || first.Key != "torznab|http://prowlarr:9696/1/api" {
		t.Fatalf("first indexer = %+v", first)
	}
	wantCats := []string{"2000", "2040", "5000", "5040"}
	if !slices.Equal(first.Categories, wantCats) {
		t.Errorf("categories = %v, want %v", first.Categories, wantCats)
	}
	wantMerged := []string{"prowlarr:1337x", "radarr:1337x (Prowlarr)", "sonarr:1337x (Prowlarr)"}
	if !slices.Equal(first.MergedFrom, wantMerged) {
		t.Errorf("mergedFrom = %v, want %v", first.MergedFrom, wantMerged)
	}
	wantSecrets := []string{"apiKey", "cookie"}
	if !slices.Equal(first.NeedsSecrets, wantSecrets) {
		t.Errorf("needsSecrets = %v, want %v", first.NeedsSecrets, wantSecrets)
	}
	if strings.Contains(first.BaseURL, "SECRET") {
		t.Fatalf("secret query param leaked into BaseURL: %q", first.BaseURL)
	}

	second := deduped[1]
	if second.Name != "TorrentLeech" || second.BaseURL != "http://prowlarr:9696/7/api" || second.Key != "torznab|http://prowlarr:9696/7/api" {
		t.Fatalf("second indexer (name fallback merge) = %+v", second)
	}
	if !slices.Equal(second.Categories, []string{"2000", "2045"}) {
		t.Errorf("second categories = %v, want [2000 2045]", second.Categories)
	}
}

func TestDeduplicateDownloadClientsAcrossAppsAndSkipsUnsupported(t *testing.T) {
	in := []DownloadClientRecord{
		{
			SourceApp:    SourceRadarr,
			Name:         "qBit Movies",
			ClientType:   "QBittorrent",
			Protocol:     "torrent",
			Host:         "http://qbittorrent:8080/",
			Username:     "admin",
			Category:     "movies",
			Enabled:      true,
			NeedsSecrets: []string{"password"},
		},
		{
			SourceApp:    SourceSonarr,
			Name:         "qBit TV",
			ClientType:   "qbittorrent",
			Protocol:     "torrent",
			Host:         "QBITTORRENT:8080",
			Username:     "admin",
			Category:     "tv",
			Enabled:      true,
			NeedsSecrets: []string{"password"},
		},
		{
			SourceApp:  SourceQBittorrent,
			Name:       "qBittorrent",
			ClientType: "qbittorrent",
			Protocol:   "torrent",
			Host:       "http://qbittorrent:8080",
			Username:   "admin",
			SavePath:   "/downloads",
			Enabled:    true,
		},
		{
			SourceApp:  SourceRadarr,
			Name:       "Transmission",
			ClientType: "Transmission",
			Protocol:   "torrent",
			Host:       "http://transmission:9091",
			Enabled:    true,
		},
		{
			SourceApp:  SourceRadarr,
			Name:       "SABnzbd",
			ClientType: "Sabnzbd",
			Protocol:   "usenet",
			Host:       "http://sabnzbd:8080",
			Enabled:    true,
		},
		{
			SourceApp:  SourceSonarr,
			Name:       "rTorrent",
			ClientType: "RTorrent",
			Protocol:   "torrent",
			Host:       "http://rtorrent:8000",
			Enabled:    true,
		},
	}

	deduped, skipped := DeduplicateDownloadClients(in)
	if len(deduped) != 2 {
		t.Fatalf("len(deduped) = %d, want 2: %+v", len(deduped), deduped)
	}
	if len(skipped) != 2 {
		t.Fatalf("len(skipped) = %d, want 2: %+v", len(skipped), skipped)
	}

	qbit := deduped[0]
	if qbit.ClientType != "qbittorrent" || qbit.Host != "http://qbittorrent:8080" || qbit.Key != "qbittorrent|http://qbittorrent:8080" {
		t.Fatalf("qbit = %+v", qbit)
	}
	if qbit.SavePath != "/downloads" {
		t.Errorf("qbit.SavePath = %q, want /downloads", qbit.SavePath)
	}
	wantMerged := []string{"qbittorrent:qBittorrent", "radarr:qBit Movies", "sonarr:qBit TV"}
	if !slices.Equal(qbit.MergedFrom, wantMerged) {
		t.Errorf("qbit.MergedFrom = %v, want %v", qbit.MergedFrom, wantMerged)
	}
	if !slices.Equal(qbit.NeedsSecrets, []string{"password"}) {
		t.Errorf("qbit.NeedsSecrets = %v, want [password]", qbit.NeedsSecrets)
	}

	// Transmission password is optional (ClientNeedsSecret == false).
	tr := deduped[1]
	if tr.ClientType != "transmission" || len(tr.NeedsSecrets) != 0 {
		t.Fatalf("transmission = %+v", tr)
	}

	for _, s := range skipped {
		if !s.Skipped || s.SkipReason == "" {
			t.Errorf("skipped client missing reason: %+v", s)
		}
	}
}

func TestApplyRootMappings(t *testing.T) {
	mappings := []RootPathMapping{
		{OldRoot: "/data", NewRoot: "/mnt/storage"},
		{OldRoot: "/data/movies", NewRoot: "/media/movies"},
	}

	got, ok := ApplyRootMappings("/data/movies/The Matrix (1999)/The Matrix (1999).mkv", mappings)
	if !ok || got != "/media/movies/The Matrix (1999)/The Matrix (1999).mkv" {
		t.Fatalf("longest match failed: (%q, %v)", got, ok)
	}

	// Must not match partial path component (/data/movies2 should match /data, not /data/movies).
	got, ok = ApplyRootMappings("/data/movies2/Film.mkv", mappings)
	if !ok || got != "/mnt/storage/movies2/Film.mkv" {
		t.Fatalf("component boundary failed: (%q, %v)", got, ok)
	}

	got, ok = ApplyRootMappings("/other/path", mappings)
	if ok || got != "/other/path" {
		t.Fatalf("unmatched path failed: (%q, %v)", got, ok)
	}
}

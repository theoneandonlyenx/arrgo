package migration

import (
	"fmt"
	"net"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
)

var supportedIndexerKinds = map[string]bool{
	"torznab":         true,
	"bitsearch":       true,
	"torrentdownload": true,
	"eztv":            true,
	"nyaa":            true,
}

var knownUsenetClientTypes = map[string]bool{
	"sabnzbd":         true,
	"nzbget":          true,
	"nzbvortex":       true,
	"pneumatic":       true,
	"usenetblackhole": true,
}

// CanonicalBaseURL normalizes an indexer or client URL for deduplication:
// lowercases scheme and host, removes default ports (:80/:443), strips
// userinfo, query parameters, fragments, and trailing slashes.
func CanonicalBaseURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" {
		return strings.TrimRight(strings.ToLower(strings.TrimSpace(raw)), "/")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "" {
		scheme = "http"
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	hostPort := host
	if port != "" {
		hostPort = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		hostPort = "[" + host + "]"
	}

	cleanedPath := ""
	if u.Path != "" && u.Path != "/" {
		cleanedPath = strings.TrimRight(path.Clean("/"+u.Path), "/")
		if cleanedPath == "/" {
			cleanedPath = ""
		}
	}
	return scheme + "://" + hostPort + cleanedPath
}

// NormalizeIndexerName trims whitespace, strips a trailing " (Prowlarr)" suffix
// (case-insensitive), collapses spaces, and lowercases the result.
func NormalizeIndexerName(name string) string {
	return strings.ToLower(cleanIndexerDisplayName(name))
}

func cleanIndexerDisplayName(name string) string {
	s := strings.Join(strings.Fields(strings.TrimSpace(name)), " ")
	for {
		lower := strings.ToLower(s)
		if strings.HasSuffix(lower, " (prowlarr)") {
			s = strings.TrimSpace(s[:len(s)-len(" (prowlarr)")])
			continue
		}
		break
	}
	return s
}

func hasProwlarrSuffix(name string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(name)), " (prowlarr)")
}

// DeduplicateIndexers merges duplicate torrent indexers across Prowlarr,
// Sonarr, and Radarr snapshots by (kind, canonicalBaseURL) with fallback to
// (kind, normalizedName) (stripping " (Prowlarr)"), unioning categories,
// mergedFrom provenance, and needsSecrets. Usenet and unsupported indexers are
// returned in skipped with explicit reasons.
func DeduplicateIndexers(in []IndexerRecord) (deduped []IndexerRecord, skipped []IndexerRecord) {
	deduped = make([]IndexerRecord, 0, len(in))
	byURLKey := make(map[string]int)
	byNameKey := make(map[string]int)

	for _, rec := range in {
		rec.Kind = strings.ToLower(strings.TrimSpace(rec.Kind))
		rec.Protocol = strings.ToLower(strings.TrimSpace(rec.Protocol))
		rec.Name = strings.TrimSpace(rec.Name)

		if rec.Skipped {
			if rec.SkipReason == "" {
				rec.SkipReason = "skipped by source extractor"
			}
			skipped = append(skipped, rec)
			continue
		}
		if rec.Protocol == "usenet" || rec.Kind == "newznab" {
			rec.Skipped = true
			if rec.SkipReason == "" {
				rec.SkipReason = "usenet indexers are not supported"
			}
			skipped = append(skipped, rec)
			continue
		}
		if !supportedIndexerKinds[rec.Kind] {
			rec.Skipped = true
			if rec.SkipReason == "" {
				label := rec.Kind
				if label == "" {
					label = rec.Implementation
				}
				rec.SkipReason = fmt.Sprintf("unsupported indexer kind %q", label)
			}
			skipped = append(skipped, rec)
			continue
		}

		canonURL := CanonicalBaseURL(rec.BaseURL)
		normName := NormalizeIndexerName(rec.Name)
		urlKey := ""
		if canonURL != "" {
			urlKey = rec.Kind + "|" + canonURL
		}
		nameKey := ""
		if normName != "" {
			nameKey = rec.Kind + "|name:" + normName
		}

		// Match by canonical URL first; if either side lacks a BaseURL (for example
		// a Prowlarr backup archive without an external URL), fall back to normalized name.
		matchIdx := -1
		if urlKey != "" {
			if idx, ok := byURLKey[urlKey]; ok {
				matchIdx = idx
			}
		}
		if matchIdx < 0 && nameKey != "" {
			if idx, ok := byNameKey[nameKey]; ok {
				existingURL := CanonicalBaseURL(deduped[idx].BaseURL)
				if canonURL == "" || existingURL == "" || canonURL == existingURL {
					matchIdx = idx
				}
			}
		}

		sources := indexerProvenance(rec)
		if matchIdx < 0 {
			entry := rec
			entry.BaseURL = canonURL
			entry.Name = chooseIndexerDisplayName("", rec.Name)
			if urlKey != "" {
				entry.Key = urlKey
			} else {
				entry.Key = nameKey
			}
			entry.Categories = unionSortedCategories(nil, rec.Categories)
			entry.MergedFrom = unionSortedStrings(nil, sources)
			entry.NeedsSecrets = unionSortedStrings(nil, rec.NeedsSecrets)

			idx := len(deduped)
			deduped = append(deduped, entry)
			if urlKey != "" {
				byURLKey[urlKey] = idx
			}
			if nameKey != "" {
				if _, exists := byNameKey[nameKey]; !exists {
					byNameKey[nameKey] = idx
				}
			}
			continue
		}

		existing := &deduped[matchIdx]
		existing.Name = chooseIndexerDisplayName(existing.Name, rec.Name)
		if existing.BaseURL == "" && canonURL != "" {
			existing.BaseURL = canonURL
			existing.Key = urlKey
			byURLKey[urlKey] = matchIdx
		}
		if existing.SourceApp == "" || (rec.SourceApp == SourceProwlarr && existing.SourceApp != SourceProwlarr) {
			existing.SourceApp = rec.SourceApp
		}
		existing.Enabled = existing.Enabled || rec.Enabled
		existing.Categories = unionSortedCategories(existing.Categories, rec.Categories)
		existing.MergedFrom = unionSortedStrings(existing.MergedFrom, sources)
		existing.NeedsSecrets = unionSortedStrings(existing.NeedsSecrets, rec.NeedsSecrets)
	}

	sort.Slice(deduped, func(i, j int) bool {
		ni, nj := strings.ToLower(deduped[i].Name), strings.ToLower(deduped[j].Name)
		if ni != nj {
			return ni < nj
		}
		return deduped[i].Key < deduped[j].Key
	})
	return deduped, skipped
}

func chooseIndexerDisplayName(current, candidate string) string {
	current = strings.TrimSpace(current)
	candidate = strings.TrimSpace(candidate)
	if current == "" {
		return cleanIndexerDisplayName(candidate)
	}
	if candidate == "" {
		return current
	}
	// Prefer a name that did not originally carry a " (Prowlarr)" suffix.
	if hasProwlarrSuffix(current) && !hasProwlarrSuffix(candidate) {
		return candidate
	}
	return current
}

func indexerProvenance(rec IndexerRecord) []string {
	if len(rec.MergedFrom) > 0 {
		return rec.MergedFrom
	}
	label := rec.Name
	if label == "" {
		label = rec.BaseURL
	}
	if rec.SourceApp != "" {
		return []string{fmt.Sprintf("%s:%s", rec.SourceApp, label)}
	}
	if label != "" {
		return []string{label}
	}
	return nil
}

// NormalizeDownloadClientType maps *arr implementation or client type names to
// ArrGo's canonical download client type ("qbittorrent", "transmission", "deluge"),
// returning the lowercased raw string when unsupported.
func NormalizeDownloadClientType(raw string) string {
	norm := strings.ToLower(strings.TrimSpace(raw))
	norm = strings.TrimSuffix(norm, "client")
	switch norm {
	case "qbittorrent", "qbit":
		return downloader.ClientQBittorrent
	case "transmission":
		return downloader.ClientTransmission
	case "deluge":
		return downloader.ClientDeluge
	default:
		return norm
	}
}

// IsSupportedDownloadClientType reports whether clientType is supported by ArrGo.
func IsSupportedDownloadClientType(clientType string) bool {
	switch NormalizeDownloadClientType(clientType) {
	case downloader.ClientQBittorrent, downloader.ClientTransmission, downloader.ClientDeluge:
		return true
	}
	return false
}

// DeduplicateDownloadClients merges duplicate torrent download clients across
// Radarr, Sonarr, Prowlarr, and qBittorrent by (clientType, canonicalHost).
// Usenet and unsupported torrent clients are returned in skipped with reasons.
func DeduplicateDownloadClients(in []DownloadClientRecord) (deduped []DownloadClientRecord, skipped []DownloadClientRecord) {
	deduped = make([]DownloadClientRecord, 0, len(in))
	byKey := make(map[string]int)

	for _, rec := range in {
		rawType := strings.TrimSpace(rec.ClientType)
		if rawType == "" {
			rawType = strings.TrimSpace(rec.Implementation)
		}
		clientType := NormalizeDownloadClientType(rawType)
		rec.Protocol = strings.ToLower(strings.TrimSpace(rec.Protocol))
		rec.Name = strings.TrimSpace(rec.Name)

		if rec.Skipped {
			if rec.SkipReason == "" {
				rec.SkipReason = "skipped by source extractor"
			}
			skipped = append(skipped, rec)
			continue
		}
		if rec.Protocol == "usenet" || knownUsenetClientTypes[clientType] {
			rec.ClientType = clientType
			rec.Skipped = true
			if rec.SkipReason == "" {
				rec.SkipReason = "usenet download clients are not supported"
			}
			skipped = append(skipped, rec)
			continue
		}
		if !IsSupportedDownloadClientType(clientType) {
			rec.ClientType = clientType
			rec.Skipped = true
			if rec.SkipReason == "" {
				rec.SkipReason = fmt.Sprintf("unsupported download client %q (ArrGo supports qBittorrent, Transmission, and Deluge)", rawType)
			}
			skipped = append(skipped, rec)
			continue
		}

		canonHost := CanonicalBaseURL(rec.Host)
		key := clientType + "|" + canonHost
		if canonHost == "" {
			key = clientType + "|name:" + strings.ToLower(rec.Name)
		}
		sources := clientProvenance(rec)
		needs := unionSortedStrings(nil, rec.NeedsSecrets)
		if len(needs) == 0 && downloader.ClientNeedsSecret(clientType) {
			needs = []string{"password"}
		}

		idx, exists := byKey[key]
		if !exists {
			entry := rec
			entry.ClientType = clientType
			entry.Protocol = "torrent"
			entry.Host = canonHost
			entry.Key = key
			if entry.Name == "" {
				entry.Name = clientType
			}
			entry.MergedFrom = unionSortedStrings(nil, sources)
			entry.NeedsSecrets = needs
			byKey[key] = len(deduped)
			deduped = append(deduped, entry)
			continue
		}

		existing := &deduped[idx]
		if existing.Name == "" || (rec.Name != "" && existing.Name == existing.ClientType) {
			existing.Name = rec.Name
		}
		if existing.Username == "" && rec.Username != "" {
			existing.Username = rec.Username
		}
		if existing.Category == "" && rec.Category != "" {
			existing.Category = rec.Category
		}
		if existing.SavePath == "" && rec.SavePath != "" {
			existing.SavePath = rec.SavePath
		}
		if rec.SourceApp == SourceQBittorrent && rec.SavePath != "" {
			existing.SavePath = rec.SavePath
		}
		existing.Enabled = existing.Enabled || rec.Enabled
		existing.MergedFrom = unionSortedStrings(existing.MergedFrom, sources)
		existing.NeedsSecrets = unionSortedStrings(existing.NeedsSecrets, needs)
	}

	sort.Slice(deduped, func(i, j int) bool {
		if deduped[i].ClientType != deduped[j].ClientType {
			return deduped[i].ClientType < deduped[j].ClientType
		}
		return deduped[i].Key < deduped[j].Key
	})
	return deduped, skipped
}

func clientProvenance(rec DownloadClientRecord) []string {
	if len(rec.MergedFrom) > 0 {
		return rec.MergedFrom
	}
	label := rec.Name
	if label == "" {
		label = rec.Host
	}
	if rec.SourceApp != "" {
		return []string{fmt.Sprintf("%s:%s", rec.SourceApp, label)}
	}
	if label != "" {
		return []string{label}
	}
	return nil
}

func unionSortedStrings(a, b []string) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, item := range list {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			if _, ok := seen[item]; ok {
				continue
			}
			seen[item] = struct{}{}
			out = append(out, item)
		}
	}
	sort.Strings(out)
	return out
}

func unionSortedCategories(a, b []string) []string {
	out := unionSortedStrings(a, b)
	sort.Slice(out, func(i, j int) bool {
		ni, erri := strconv.Atoi(out[i])
		nj, errj := strconv.Atoi(out[j])
		if erri == nil && errj == nil {
			return ni < nj
		}
		return out[i] < out[j]
	})
	return out
}

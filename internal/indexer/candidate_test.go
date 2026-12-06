package indexer

import (
	"encoding/base32"
	"encoding/hex"
	"reflect"
	"slices"
	"testing"
	"time"
)

const testInfoHash = "0123456789abcdef0123456789abcdef01234567"

func TestCanonicalInfoHashAcceptsHexAndBase32(t *testing.T) {
	decoded, err := hex.DecodeString(testInfoHash)
	if err != nil {
		t.Fatal(err)
	}
	base32Hash := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(decoded)
	for _, value := range []string{testInfoHash, "0123456789ABCDEF0123456789ABCDEF01234567", base32Hash} {
		got, ok := CanonicalInfoHash(value)
		if !ok || got != testInfoHash {
			t.Errorf("CanonicalInfoHash(%q) = %q, %v; want %q, true", value, got, ok, testInfoHash)
		}
	}
}

func TestNormalizeCandidatesGroupsCanonicalHashAndRetainsRawEvidence(t *testing.T) {
	decoded, err := hex.DecodeString(testInfoHash)
	if err != nil {
		t.Fatal(err)
	}
	base32Hash := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(decoded)
	candidates := NormalizeCandidates([]Torrent{
		{Name: "Ardent.2021.1080p.WEB-DL.x264-ONE", Size: "4 GB", Source: "one", Uploader: "first", Magnet: "magnet:?xt=urn:btih:" + testInfoHash},
		{Name: "Ardent.2021.2160p.WEB-DL.x265-TWO", Size: "12 GB", Source: "two", Uploader: "second", Magnet: "magnet:?xt=urn:btih:" + base32Hash},
	})
	if len(candidates) != 1 {
		t.Fatalf("candidate count = %d, want 1", len(candidates))
	}
	candidate := candidates[0]
	if candidate.InfoHash != testInfoHash || len(candidate.Provenance) != 2 {
		t.Fatalf("candidate = %+v, want canonical hash and both raw records", candidate)
	}
	for _, warning := range []string{"conflicting_name", "conflicting_size", "conflicting_source", "conflicting_uploader"} {
		if !slices.Contains(candidate.Warnings, warning) {
			t.Errorf("warnings = %v, missing %q", candidate.Warnings, warning)
		}
	}
}

func TestNormalizeCandidatesDoesNotMergeMissingOrInvalidHashes(t *testing.T) {
	candidates := NormalizeCandidates([]Torrent{
		{Name: "Same Name", Size: "1 GB"},
		{Name: "Same Name", Size: "1 GB", Magnet: "magnet:?xt=urn:btih:not-a-hash"},
	})
	if len(candidates) != 2 {
		t.Fatalf("candidate count = %d, want 2", len(candidates))
	}
	if !slices.Contains(candidates[0].Warnings, "missing_info_hash") || !slices.Contains(candidates[1].Warnings, "invalid_info_hash") {
		t.Fatalf("warnings = %v, %v; want missing and invalid hash warnings", candidates[0].Warnings, candidates[1].Warnings)
	}
}

func TestNormalizeCandidatesIgnoresMissingByteSizeWhenDetectingConflicts(t *testing.T) {
	candidate := NormalizeCandidates([]Torrent{
		{Name: "Same", Size: "1 GB", SizeBytes: 1 << 30, Magnet: "magnet:?xt=urn:btih:" + testInfoHash},
		{Name: "Same", Size: "1 GB", Magnet: "magnet:?xt=urn:btih:" + testInfoHash},
	})[0]
	if slices.Contains(candidate.Warnings, "conflicting_size_bytes") {
		t.Fatalf("warnings = %v, want missing byte size ignored", candidate.Warnings)
	}
}

func TestNormalizeCandidatesOrdersProvenanceByAllEvidence(t *testing.T) {
	published := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	verifiedFalse, verifiedTrue := false, true
	reportedSeedsOne, reportedSeedsTwo := 1, 2
	reportedLeechesOne, reportedLeechesTwo := 3, 4
	first := Torrent{
		Name: "Same", Size: "1 GB", SizeBytes: 1, Seeds: 1, Leeches: 1, Magnet: "magnet:?xt=urn:btih:" + testInfoHash,
		Source: "source", Category: "movies", SourceURL: "https://indexer.example/release", PublishedAt: &published,
		Verified: &verifiedFalse, Tracker: "tracker", Uploader: "uploader", ReportedSeeds: &reportedSeedsOne, ReportedLeeches: &reportedLeechesOne,
	}
	second := first
	second.Verified = &verifiedTrue
	second.ReportedSeeds = &reportedSeedsTwo
	second.ReportedLeeches = &reportedLeechesTwo

	forward := NormalizeCandidates([]Torrent{first, second})
	reversed := NormalizeCandidates([]Torrent{second, first})
	if !reflect.DeepEqual(forward, reversed) {
		t.Fatalf("normalization depends on input order:\nforward: %#v\nreversed: %#v", forward, reversed)
	}
	if len(forward) != 1 || len(forward[0].Provenance) != 2 {
		t.Fatalf("normalized provenance = %#v, want both evidence records", forward)
	}
}

func TestExtractInfoHash(t *testing.T) {
	tests := []struct {
		magnet   string
		expected string
	}{
		{"magnet:?xt=urn:btih:ABC123DEF456&dn=test", "ABC123DEF456"},
		{"magnet:?xt=urn:btih:HASH", "HASH"},
		{"invalid", ""},
		{"", ""},
	}

	for _, tt := range tests {
		result := extractInfoHash(tt.magnet)
		if result != tt.expected {
			t.Errorf("extractInfoHash(%q) = %q, want %q", tt.magnet, result, tt.expected)
		}
	}
}

func TestDeduplicateTorrents(t *testing.T) {
	torrents := []Torrent{
		{Name: "Movie A", Seeds: 100, Magnet: "magnet:?xt=urn:btih:SAMEHASH"},
		{Name: "Movie A Different Name", Seeds: 50, Magnet: "magnet:?xt=urn:btih:SAMEHASH"},
		{Name: "Movie B", Seeds: 75, Magnet: "magnet:?xt=urn:btih:DIFFERENT"},
	}

	unique := deduplicateTorrents(torrents)

	if len(unique) != 2 {
		t.Errorf("Expected 2 unique torrents, got %d", len(unique))
	}
}

func TestDeduplicateTorrentsFallsBackToNameAndSize(t *testing.T) {
	torrents := []Torrent{
		{Name: "Missing", Size: "1 GB"},
		{Name: "Missing", Size: "1 GB", Magnet: "magnet:?dn=no-btih"},
		{Name: "Malformed", Size: "2 GB", Magnet: "not a magnet"},
		{Name: "Malformed", Size: "2 GB", Magnet: "magnet:?"},
	}
	if unique := deduplicateTorrents(torrents); len(unique) != 2 {
		t.Fatalf("deduplicateTorrents() returned %d records, want name+size fallback", len(unique))
	}
}

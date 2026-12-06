package indexer

import "testing"

func TestNormalizeSearchOptionsMapsNumericCategoryIDs(t *testing.T) {
	tests := []struct {
		category string
		want     string
	}{
		{category: "2", want: CategoryMovies},
		{category: "3", want: CategoryTV},
	}
	for _, test := range tests {
		options, err := NormalizeSearchOptions(SearchOptions{Category: test.category}, CategoryMovies, CategoryMovies, CategoryTV)
		if err != nil || options.Category != test.want {
			t.Errorf("NormalizeSearchOptions(%q) = %#v, %v; want category %q", test.category, options, err, test.want)
		}
	}
}

func TestNormalizeSearchOptionsKeepsStructuredFieldsAndDefaultsLimit(t *testing.T) {
	input := SearchOptions{Category: CategoryTV, MediaKind: "episode", ImdbID: "tt0386676", TmdbID: 2316, TvdbID: 73244, Season: 2, Episode: 5, Year: 2005}
	options, err := NormalizeSearchOptions(input, CategoryMovies, CategoryMovies, CategoryTV)
	want := input
	want.Page, want.Limit = 1, 50
	if err != nil || options != want {
		t.Errorf("NormalizeSearchOptions = %#v, %v; want %#v", options, err, want)
	}
}

func TestSafeProvenanceURL(t *testing.T) {
	got := SafeProvenanceURL("https://key:secret@indexer.example/releases/1?token=secret#fragment", "https://fallback.example/root?key=secret")
	if got != "https://indexer.example/releases/1" {
		t.Errorf("SafeProvenanceURL = %q", got)
	}
	got = SafeProvenanceURL("magnet:?xt=urn:btih:abc", "https://fallback.example/root?key=secret")
	if got != "https://fallback.example/root" {
		t.Errorf("fallback provenance = %q", got)
	}
}

func TestNormalizeByteSizeLabels(t *testing.T) {
	tests := []struct {
		bytes    int64
		expected string
	}{
		{0, ""},
		{-5, ""},
		{100, "100 B"},
		{1024, "1.00 KB"},
		{1024 * 1024, "1.00 MB"},
		{1024 * 1024 * 1024, "1.00 GB"},
		{3221225472, "3.00 GB"},
		{1024 * 1024 * 1024 * 1024, "1.00 TB"},
		{7618183168, "7.09 GB"},
	}

	for _, tt := range tests {
		_, result := NormalizeByteSize(tt.bytes)
		if result != tt.expected {
			t.Errorf("NormalizeByteSize(%d) = %s, expected %s", tt.bytes, result, tt.expected)
		}
	}
}

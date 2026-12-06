package fulfillment

import (
	"errors"
	"testing"
)

func TestClassifySearchResultPreservesTerminalFailureOrigin(t *testing.T) {
	tests := []struct {
		name   string
		result *SearchResult
		err    error
		want   RetryFailureClass
	}{
		{name: "no results", result: &SearchResult{}, want: RetryNoResults},
		{name: "all rejected", result: &SearchResult{Reservoir: []*CandidateReservoirEntry{{Accepted: false}}}, want: RetryAllRejected},
		{name: "all blacklisted", result: &SearchResult{Reservoir: []*CandidateReservoirEntry{{Accepted: true}}}, want: RetryAllBlacklisted},
		{name: "indexer outage", result: &SearchResult{Run: &SearchRun{State: SearchFailed}}, want: RetryIndexerUnavailable},
		{name: "configuration", err: errors.Join(ErrSearchConfiguration, errors.New("missing profile")), want: RetryConfiguration},
		{name: "provenance", err: errors.Join(ErrCandidateProvenance, errors.New("magnet mismatch")), want: RetryProvenance},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifySearchResult(tt.result, tt.err); got != tt.want {
				t.Fatalf("classifySearchResult()=%q, want %q", got, tt.want)
			}
		})
	}
}

package subtitles

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

func TestMatchingCorpus(t *testing.T) {
	data, err := os.ReadFile("testdata/matching-corpus-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name       string    `json:"name"`
		Media      Media     `json:"media"`
		Candidate  Candidate `json:"candidate"`
		Wanted     Variant   `json:"wanted"`
		Confidence string    `json:"confidence"`
		Rejected   bool      `json:"rejected"`
		Reason     string    `json:"reason"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			got := Match(MatchInput{Media: tc.Media, Candidate: tc.Candidate, Wanted: tc.Wanted})
			if got.Confidence != tc.Confidence || got.Rejected != tc.Rejected {
				t.Fatalf("got=%#v", got)
			}
			if tc.Reason != "" && !slices.Contains(got.Reasons, tc.Reason) {
				t.Fatalf("reason %q missing from %#v", tc.Reason, got.Reasons)
			}
			if got.Rejected && len(got.Reasons) == 0 {
				t.Fatalf("rejected candidate has no reasons: %#v", got)
			}
		})
	}
}

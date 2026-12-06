package subtitles

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func harborCandidates(t *testing.T) []Candidate {
	t.Helper()
	provider := fixtureProvider(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(fixture(t, "opensubtitles_search_harbor.json"))
	})
	candidates, err := provider.Search(context.Background(), SearchRequest{Languages: []string{"en"}, Title: "Harbor Light", Year: 2001})
	if err != nil {
		t.Fatal(err)
	}
	return candidates
}

func TestSDHVariantIsSatisfiedByHearingImpairedCandidate(t *testing.T) {
	media := Media{Title: "Harbor Light", Year: 2001, Path: "/movies/Harbor Light (2001)/Harbor.Light.2001.1080p.WEBRip.DD5.1.x264-EXAMPLE.mkv"}
	wanted := Variant{Language: "en", Kind: TrackSDH}
	accepted, rejectedNonHI := 0, 0
	for _, candidate := range harborCandidates(t) {
		result := Match(MatchInput{Candidate: candidate, Media: media, Wanted: wanted})
		if candidate.HearingImpaired {
			if result.Rejected {
				t.Fatalf("hearing-impaired candidate must satisfy an sdh variant: %+v", result)
			}
			accepted++
			continue
		}
		if !result.Rejected {
			t.Fatalf("candidate without the hearing-impaired flag must not satisfy an sdh variant: %+v", result)
		}
		rejectedNonHI++
	}
	if accepted != 1 || rejectedNonHI != 3 {
		t.Fatalf("accepted=%d rejectedNonHI=%d", accepted, rejectedNonHI)
	}
}

func TestHearingImpairedCandidateRejectedForFullVariant(t *testing.T) {
	media := Media{Title: "Harbor Light", Year: 2001, Path: "/movies/Harbor Light (2001)/Harbor.Light.2001.1080p.WEBRip.DD5.1.x264-EXAMPLE.mkv"}
	for _, candidate := range harborCandidates(t) {
		if !candidate.HearingImpaired {
			continue
		}
		result := Match(MatchInput{Candidate: candidate, Media: media, Wanted: Variant{Language: "en", Kind: TrackFull}})
		if !result.Rejected || result.Reasons[0] != "hearing-impaired preference mismatch" {
			t.Fatalf("hearing-impaired candidate must be rejected for a plain full variant: %+v", result)
		}
	}
}

func TestProfileWantingFullAndSDHSatisfiesBothFromFixturePayload(t *testing.T) {
	provider := fixtureProvider(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(fixture(t, "opensubtitles_search_harbor.json"))
	})
	media := Media{Title: "Harbor Light", Year: 2001, Path: "/movies/Harbor Light (2001)/Harbor.Light.2001.1080p.BluRay.x264.AAC5.1-GROUP.mkv"}
	profile := SubtitleProfile{Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull, TrackSDH}}
	results, err := (&Monitor{Provider: provider}).Search(context.Background(), media, profile)
	if err != nil {
		t.Fatal(err)
	}
	full, sdh := 0, 0
	for _, result := range results {
		if HardFiltered(result) {
			continue
		}
		if result.Candidate.HearingImpaired {
			sdh++
		} else {
			full++
		}
	}
	if full == 0 || sdh == 0 {
		t.Fatalf("both kinds must be satisfiable from the fixture payload: full=%d sdh=%d", full, sdh)
	}
}

func TestEvaluateEmitsOneRowPerCanonicalVariant(t *testing.T) {
	profile := SubtitleProfile{Enabled: true, Monitored: true, HearingImpaired: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull, TrackSDH}, EmbeddedPolicy: EmbeddedAllowed}
	e := Evaluate(profile, Media{VerifiedMediaID: 1})
	if len(e.Wanted) != 1 || e.Wanted[0].Variant.Kind != TrackSDH || !e.Wanted[0].Variant.HearingImpaired {
		t.Fatalf("hearing-impaired full and sdh must collapse into one row: %+v", e.Wanted)
	}
}

func TestUnsatisfiableVariantStopsSearchingEventually(t *testing.T) {
	db := subtitleTestDB(t)
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Movie.mkv")
	if err := os.WriteFile(mediaPath, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	mediaID, _, _ := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	if err := r.CreateOperation(&Operation{VerifiedMediaFileID: mediaID, Action: "search", State: OperationPending, IdempotencyKey: "subtitle-search:bounded"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for round := 0; round < noCandidateMaxAttempts+1; round++ {
		op, err := r.ClaimDueOperation(now)
		if err != nil {
			t.Fatal(err)
		}
		if op == nil {
			break
		}
		if err := r.FinishOperation(op, ErrNoSafeCandidate, now); err != nil {
			t.Fatal(err)
		}
		now = now.Add(noCandidateRetryInterval + time.Minute)
	}
	var state string
	if err := db.QueryRow(`SELECT state FROM subtitle_operations WHERE action='search'`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if OperationState(state) != OperationFailed {
		t.Fatalf("a variant nothing can satisfy must stop rescheduling, state=%q", state)
	}
	now = now.Add(365 * 24 * time.Hour)
	op, err := r.ClaimDueOperation(now)
	if err != nil {
		t.Fatal(err)
	}
	if op != nil {
		t.Fatalf("a failed search must not be claimed again: %+v", op)
	}
}

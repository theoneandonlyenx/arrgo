package migration

import (
	"encoding/json"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

func TestMapQualityIDRadarrVsSonarrDivergence(t *testing.T) {
	// Remux-1080p / Remux-2160p diverge: 30/31 in Radarr v5 vs 20/21 in Sonarr v4 -> ArrGo 11/15.
	radarrCases := []struct {
		sourceID int
		wantID   int
		wantOK   bool
	}{
		{0, 1, true},   // Unknown
		{1, 2, true},   // SDTV
		{2, 4, true},   // DVD
		{3, 9, true},   // WEBDL-1080p
		{4, 5, true},   // HDTV-720p
		{5, 6, true},   // WEBDL-720p
		{6, 7, true},   // Bluray-720p
		{7, 10, true},  // Bluray-1080p
		{8, 3, true},   // WEBDL-480p
		{9, 8, true},   // HDTV-1080p
		{12, 3, true},  // WEBRip-480p -> WEBDL-480p
		{15, 9, true},  // WEBRip-1080p -> WEBDL-1080p
		{18, 13, true}, // WEBDL-2160p
		{19, 14, true}, // Bluray-2160p
		{20, 4, true},  // Bluray-480p -> DVD (differs from Sonarr!)
		{21, 4, true},  // Bluray-576p -> DVD (differs from Sonarr!)
		{22, 0, false}, // BR-DISK unsupported (differs from Sonarr!)
		{25, 0, false}, // CAM unsupported
		{30, 11, true}, // Remux-1080p -> 11
		{31, 15, true}, // Remux-2160p -> 15
	}
	for _, tc := range radarrCases {
		q, ok := MapQualityID(SourceRadarr, tc.sourceID)
		if ok != tc.wantOK || (ok && q.ID != tc.wantID) {
			t.Errorf("Radarr MapQualityID(%d) = (%d, %v), want (%d, %v)", tc.sourceID, q.ID, ok, tc.wantID, tc.wantOK)
		}
	}

	sonarrCases := []struct {
		sourceID int
		wantID   int
		wantOK   bool
	}{
		{3, 9, true},   // WEBDL-1080p
		{7, 10, true},  // Bluray-1080p
		{13, 4, true},  // Bluray-480p -> DVD
		{20, 11, true}, // Bluray-1080p Remux -> 11
		{21, 15, true}, // Bluray-2160p Remux -> 15
		{22, 4, true},  // Bluray-576p -> DVD
		{30, 0, false}, // Not a Sonarr quality ID
		{31, 0, false}, // Not a Sonarr quality ID
	}
	for _, tc := range sonarrCases {
		q, ok := MapQualityID(SourceSonarr, tc.sourceID)
		if ok != tc.wantOK || (ok && q.ID != tc.wantID) {
			t.Errorf("Sonarr MapQualityID(%d) = (%d, %v), want (%d, %v)", tc.sourceID, q.ID, ok, tc.wantID, tc.wantOK)
		}
	}
}

func TestResolveQualityPrefersNameOverID(t *testing.T) {
	// Sonarr Remux name resolves even if ID differs.
	q, ok := ResolveQuality(SourceSonarr, 999, "Bluray-2160p Remux")
	if !ok || q.ID != 15 {
		t.Fatalf("ResolveQuality(Bluray-2160p Remux) = (%v, %v), want id 15", q, ok)
	}

	// Unsupported named quality must NOT fall through to an ArrGo ID.
	if _, ok := ResolveQuality(SourceRadarr, 7, "BR-DISK"); ok {
		t.Fatalf("BR-DISK should not resolve via fallback ID")
	}

	// Empty name (SQLite DB row) resolves via app-specific ID.
	q, ok = ResolveQuality(SourceRadarr, 30, "")
	if !ok || q.ID != 11 {
		t.Fatalf("ResolveQuality(radarr, 30, '') = (%v, %v), want id 11", q, ok)
	}
	q, ok = ResolveQuality(SourceSonarr, 20, "")
	if !ok || q.ID != 11 {
		t.Fatalf("ResolveQuality(sonarr, 20, '') = (%v, %v), want id 11", q, ok)
	}
}

func TestFlattenQualityProfileGroupsAndCutoffs(t *testing.T) {
	t.Run("SQLite bare integer items with group cutoff", func(t *testing.T) {
		// Real Radarr v5 SQLite QualityProfiles.Items JSON uses bare ints for quality.
		rawJSON := `[
			{"quality": 25, "allowed": false},
			{"id": 1001, "name": "WEB 1080p", "allowed": true, "items": [
				{"quality": 15, "allowed": false},
				{"quality": 3, "allowed": false}
			]},
			{"id": 1002, "name": "Bluray + Remux 1080p", "allowed": true, "items": [
				{"quality": 7, "allowed": false},
				{"quality": 30, "allowed": false}
			]},
			{"quality": 22, "allowed": true}
		]`
		var items []SourceProfileItem
		if err := json.Unmarshal([]byte(rawJSON), &items); err != nil {
			t.Fatalf("unmarshal sqlite items: %v", err)
		}

		flattened, cutoff, warnings := FlattenQualityProfile(SourceRadarr, items, 1002)
		// Group 1002 has Bluray-1080p (10, rank 9) and Remux-1080p (11, rank 10) -> cutoff 11.
		if cutoff != 11 {
			t.Fatalf("cutoff = %d, want 11 (Remux-1080p)", cutoff)
		}
		// WEBRip-1080p (15) and WEBDL-1080p (3) both map to ArrGo 9, allowed via group 1001.
		want := []quality.QualityProfileItem{
			{QualityID: 9, Allowed: true},
			{QualityID: 10, Allowed: true},
			{QualityID: 11, Allowed: true},
		}
		if len(flattened) != len(want) {
			t.Fatalf("flattened = %+v, want %+v", flattened, want)
		}
		for i := range want {
			if flattened[i].QualityID != want[i].QualityID || flattened[i].Allowed != want[i].Allowed {
				t.Errorf("flattened[%d] = %+v, want %+v", i, flattened[i], want[i])
			}
		}
		// Allowed BR-DISK (22) should produce a warning.
		if len(warnings) == 0 {
			t.Fatalf("expected warning for dropped allowed BR-DISK quality")
		}
	})

	t.Run("Sonarr v4 API items with numeric cutoff and alias OR-merge", func(t *testing.T) {
		items := []SourceProfileItem{
			{Quality: &SourceQualityRef{ID: 15, Name: "WEBRip-1080p"}, Allowed: false},
			{Quality: &SourceQualityRef{ID: 3, Name: "WEBDL-1080p"}, Allowed: true},
			{Quality: &SourceQualityRef{ID: 20, Name: "Bluray-1080p Remux"}, Allowed: true},
		}
		flattened, cutoff, warnings := FlattenQualityProfile(SourceSonarr, items, 20)
		if len(warnings) != 0 {
			t.Fatalf("unexpected warnings: %v", warnings)
		}
		if cutoff != 11 {
			t.Fatalf("cutoff = %d, want 11", cutoff)
		}
		// WEBRip-1080p (false) + WEBDL-1080p (true) must merge to QualityID=9 Allowed=true.
		if len(flattened) != 2 || flattened[0].QualityID != 9 || !flattened[0].Allowed || flattened[1].QualityID != 11 || !flattened[1].Allowed {
			t.Fatalf("unexpected flattened items: %+v", flattened)
		}
	})

	t.Run("unmapped cutoff falls back to highest allowed quality with warning", func(t *testing.T) {
		items := []SourceProfileItem{
			{Quality: &SourceQualityRef{ID: 3, Name: "WEBDL-1080p"}, Allowed: true},
			{Quality: &SourceQualityRef{ID: 7, Name: "Bluray-1080p"}, Allowed: true},
			{Quality: &SourceQualityRef{ID: 22, Name: "BR-DISK"}, Allowed: true},
		}
		_, cutoff, warnings := FlattenQualityProfile(SourceRadarr, items, 22)
		if cutoff != 10 {
			t.Fatalf("cutoff = %d, want 10 (highest allowed Bluray-1080p)", cutoff)
		}
		if len(warnings) < 2 {
			t.Fatalf("expected warnings for dropped BR-DISK and fallback cutoff, got %v", warnings)
		}
	})
}

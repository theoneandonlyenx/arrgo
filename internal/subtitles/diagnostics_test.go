package subtitles

import (
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"strings"
	"testing"
	"time"
)

func blockerCodes(t *testing.T, r *Repository) []string {
	t.Helper()
	d, err := r.Diagnostics()
	if err != nil {
		t.Fatal(err)
	}
	codes := make([]string, 0, len(d.Blockers))
	for _, blocker := range d.Blockers {
		codes = append(codes, blocker.Code)
	}
	return codes
}

func hasCode(codes []string, code string) bool {
	for _, current := range codes {
		if current == code {
			return true
		}
	}
	return false
}

func emptyInstall(t *testing.T) *Repository {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return NewRepository(db.DB)
}

func seedProvider(t *testing.T, r *Repository, apiKey string) int64 {
	t.Helper()
	p := &ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, APIKey: apiKey}
	if err := r.UpsertProvider(p); err != nil {
		t.Fatal(err)
	}
	return p.ID
}

func TestDiagnosticsEmptyInstallIsNotReady(t *testing.T) {
	r := emptyInstall(t)
	d, err := r.Diagnostics()
	if err != nil {
		t.Fatal(err)
	}
	if d.Ready {
		t.Fatal("an empty install must never report ready")
	}
	codes := blockerCodes(t, r)
	for _, expected := range []string{"no_profile", "no_provider", "no_verified_media", "monitor_not_scheduled"} {
		if !hasCode(codes, expected) {
			t.Fatalf("missing blocker %s in %v", expected, codes)
		}
	}
	for _, blocker := range d.Blockers {
		if strings.TrimSpace(blocker.Action) == "" || strings.TrimSpace(blocker.Summary) == "" {
			t.Fatalf("blocker %s has no plain-language explanation", blocker.Code)
		}
	}
}

func TestDiagnosticsReportsDisabledDefaultProfile(t *testing.T) {
	_, r, _, _ := defaultProfileFixture(t)
	profile := englishProfile("English")
	profile.Enabled = false
	profile.Monitored = false
	if err := r.CreateProfile(profile); err != nil {
		t.Fatal(err)
	}
	codes := blockerCodes(t, r)
	if !hasCode(codes, "default_profile_disabled") || !hasCode(codes, "default_profile_unmonitored") {
		t.Fatalf("disabled default profile not reported: %v", codes)
	}
	if hasCode(codes, "no_profile") || hasCode(codes, "no_default_profile") {
		t.Fatalf("existing profile reported as missing: %v", codes)
	}
}

func TestDiagnosticsReportsProviderWithoutCredentials(t *testing.T) {
	_, r, _, _ := defaultProfileFixture(t)
	seedProvider(t, r, "")
	codes := blockerCodes(t, r)
	if !hasCode(codes, "provider_no_credentials") || !hasCode(codes, "no_usable_provider") {
		t.Fatalf("missing credential blocker: %v", codes)
	}
	if hasCode(codes, "no_provider") {
		t.Fatalf("existing provider row reported as missing: %v", codes)
	}
}

func TestDiagnosticsReportsUnhealthyProvider(t *testing.T) {
	_, r, _, _ := defaultProfileFixture(t)
	id := seedProvider(t, r, "key")
	if err := r.UpdateProviderHealth(id, "auth_failed", "invalid api key", time.Time{}); err != nil {
		t.Fatal(err)
	}
	codes := blockerCodes(t, r)
	if !hasCode(codes, "provider_auth_failed") || !hasCode(codes, "no_usable_provider") {
		t.Fatalf("unhealthy provider not reported: %v", codes)
	}
}

func TestDiagnosticsReportsNothingWanted(t *testing.T) {
	db, r, _, _ := defaultProfileFixture(t)
	profile := englishProfile("English")
	if err := r.CreateProfile(profile); err != nil {
		t.Fatal(err)
	}
	seedProvider(t, r, "key")
	if !hasCode(blockerCodes(t, r), "never_evaluated") {
		t.Fatalf("unevaluated media not reported: %v", blockerCodes(t, r))
	}
	var mediaID int64
	if err := db.QueryRow(`SELECT id FROM fulfillment_verified_media_files`).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	if err := r.ReplaceEvaluation(Evaluation{MediaID: mediaID, ProfileID: profile.ID, ProfileRevision: profile.Revision, Wanted: []Wanted{{Variant: Variant{Language: "en", Kind: TrackFull}, State: StateSatisfied, Source: "embedded", ReasonCode: ReasonSatisfied, Explanation: "matching subtitle track found"}}}); err != nil {
		t.Fatal(err)
	}
	codes := blockerCodes(t, r)
	if !hasCode(codes, "nothing_wanted") || hasCode(codes, "never_evaluated") {
		t.Fatalf("satisfied evaluation not reported as nothing wanted: %v", codes)
	}
}

func TestDiagnosticsReportsFailedOperationsAndMonitorState(t *testing.T) {
	db, r, _, intentID := defaultProfileFixture(t)
	var mediaID int64
	if err := db.QueryRow(`SELECT id FROM fulfillment_verified_media_files`).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO subtitle_operations (verified_media_file_id,action,state,idempotency_key,error_class,error_message) VALUES (?,'search','failed','k1','provider_auth','invalid api key')`, mediaID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO fulfillment_work_items (kind,intent_id,state,run_at,attempts,last_error,created_at,updated_at) VALUES (?,?,'work.failed','2026-01-01T00:00:00Z',5,'budget exhausted','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, ProviderHealthWorkKind, intentID); err != nil {
		t.Fatal(err)
	}
	d, err := r.Diagnostics()
	if err != nil {
		t.Fatal(err)
	}
	if d.OperationsByState["failed"] != 1 || d.OperationsByErrorClass["provider_auth"] != 1 {
		t.Fatalf("operation counts=%v %v", d.OperationsByState, d.OperationsByErrorClass)
	}
	if len(d.RecentFailures) != 1 || d.RecentFailures[0].ErrorMessage != "invalid api key" {
		t.Fatalf("recent failures=%#v", d.RecentFailures)
	}
	codes := blockerCodes(t, r)
	if !hasCode(codes, "failed_operations") || !hasCode(codes, "monitor_failed") {
		t.Fatalf("failures and monitor state not reported: %v", codes)
	}
}

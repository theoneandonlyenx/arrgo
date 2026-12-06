package subtitles

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

type quotaProvider struct {
	err error
}

func (quotaProvider) Name() string { return "quota" }
func (quotaProvider) Health(context.Context) ProviderHealth {
	return ProviderHealth{Healthy: true}
}
func (p quotaProvider) Search(context.Context, SearchRequest) ([]Candidate, error) {
	return nil, p.err
}
func (quotaProvider) Download(context.Context, Candidate) ([]byte, error) { return nil, nil }

type monitorClock struct{}

func (monitorClock) Now() time.Time { return time.Now().UTC() }

func TestNoSafeCandidateKeepsSearchRetryable(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Movie.mkv")
	if err := os.WriteFile(mediaPath, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	mediaID, _, _ := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	if err := r.CreateOperation(&Operation{VerifiedMediaFileID: mediaID, Action: "search", State: OperationPending, IdempotencyKey: "subtitle-search:1:1:0:en:full"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for round := 0; round < 6; round++ {
		op, err := r.ClaimDueOperation(now)
		if err != nil {
			t.Fatal(err)
		}
		if op == nil {
			t.Fatalf("round %d: search stopped being retried after no acceptable candidate", round)
		}
		if err := r.FinishOperation(op, ErrNoSafeCandidate, now); err != nil {
			t.Fatal(err)
		}
		if claimed, err := r.ClaimDueOperation(now); err != nil || claimed != nil {
			t.Fatalf("round %d: retry must back off instead of hot-looping (claimed=%#v err=%v)", round, claimed, err)
		}
		now = now.Add(noCandidateRetryInterval + time.Minute)
	}
	var rows, attempts int
	var state, class string
	if err := db.QueryRow(`SELECT COUNT(*) FROM subtitle_operations WHERE action='search'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("retry must reuse one row, got %d", rows)
	}
	if err := db.QueryRow(`SELECT state,error_class,attempt_count FROM subtitle_operations WHERE action='search'`).Scan(&state, &class, &attempts); err != nil {
		t.Fatal(err)
	}
	if OperationState(state) != OperationPending || class != "no_safe_candidate" || attempts != 6 {
		t.Fatalf("no-candidate search must stay pending with a legible attempt count: state=%q class=%q attempts=%d", state, class, attempts)
	}
}

func TestSatisfiedWantedEndsSearchRetries(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Movie.mkv")
	if err := os.WriteFile(mediaPath, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	mediaID, movieID, profileID := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	s := NewService(r)
	if err := r.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: profileID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE subtitle_wanted SET state='satisfied' WHERE verified_media_file_id=?`, mediaID); err != nil {
		t.Fatal(err)
	}
	if err := r.CreateOperation(&Operation{VerifiedMediaFileID: mediaID, Action: "search", State: OperationPending, IdempotencyKey: "subtitle-search:1:1:0:en:full"}); err != nil {
		t.Fatal(err)
	}
	if err := s.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := db.QueryRow(`SELECT state FROM subtitle_operations WHERE action='search'`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if OperationState(state) != OperationSucceeded {
		t.Fatalf("a search with nothing left wanted must stop retrying, state=%q", state)
	}
}

func TestOperationErrorsDriveProviderHealth(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Movie.mkv")
	if err := os.WriteFile(mediaPath, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	mediaID, movieID, profileID := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	s := NewService(r)
	if err := r.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: profileID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	provider := ProviderConfig{Name: "Quota", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(provider.ID, quotaProvider{err: ErrProviderQuota})
	if err := r.CreateOperation(&Operation{VerifiedMediaFileID: mediaID, ProviderID: provider.ID, Action: "search", State: OperationPending, IdempotencyKey: "subtitle-search:1:1:0:en:full"}); err != nil {
		t.Fatal(err)
	}
	if err := s.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	configs, err := r.ListProviders()
	if err != nil || len(configs) != 1 {
		t.Fatalf("providers=%#v err=%v", configs, err)
	}
	if configs[0].Health != "quota_exhausted" {
		t.Fatalf("quota failures must mark the provider quota_exhausted, got %q", configs[0].Health)
	}
	if configs[0].QuotaRemaining == nil || *configs[0].QuotaRemaining != 0 {
		t.Fatalf("quota failures must record an exhausted quota, got %v", configs[0].QuotaRemaining)
	}
	if s.providerEligible(configs[0], time.Now().UTC()) {
		t.Fatal("a quota-exhausted provider must not be selected again")
	}

	now := time.Now().UTC()
	if err := s.recordProviderFailure(provider.ID, ErrProviderAuth, now); err != nil {
		t.Fatal(err)
	}
	configs, _ = r.ListProviders()
	if configs[0].Health != "auth_failed" {
		t.Fatalf("auth failures must mark the provider auth_failed, got %q", configs[0].Health)
	}
	if err := s.recordProviderFailure(provider.ID, &RetryAfterError{Cause: ErrProviderRate, RetryAfter: now.Add(time.Hour)}, now); err != nil {
		t.Fatal(err)
	}
	configs, _ = r.ListProviders()
	if configs[0].Health != "rate_limited" || !configs[0].RetryAfter.After(now) {
		t.Fatalf("rate limits must be recorded with a retry-after: health=%q retryAfter=%v", configs[0].Health, configs[0].RetryAfter)
	}
	if s.providerEligible(configs[0], now) {
		t.Fatal("a rate-limited provider must be skipped until its retry-after")
	}
}

func TestProviderMonitorReschedulesAfterError(t *testing.T) {
	work, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { work.Close() })
	broken, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	broken.Close()
	scheduler := fulfillment.NewScheduler(fulfillment.NewRepository(work.DB), monitorClock{})
	monitor := NewProviderMonitor(NewService(NewRepository(broken.DB)), 20*time.Millisecond)
	if err := monitor.Register(scheduler); err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 5; round++ {
		processed, err := scheduler.ProcessDue(context.Background())
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		if processed != 1 {
			t.Fatalf("round %d: recurring subtitle work stopped being due, processed=%d", round, processed)
		}
		time.Sleep(30 * time.Millisecond)
	}
	items, err := fulfillment.NewRepository(work.DB).ListWorkItems()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Kind != fulfillment.WorkKindSubtitleProviderHealth {
			continue
		}
		if item.State == fulfillment.WorkFailed {
			t.Fatalf("subtitle automation must keep running after errors, item=%#v", item)
		}
		return
	}
	t.Fatal("recurring subtitle work item disappeared")
}

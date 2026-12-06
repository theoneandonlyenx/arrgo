package subtitles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

type failingProvider struct {
	searches int
}

func (*failingProvider) Name() string { return "failing" }
func (*failingProvider) Health(context.Context) ProviderHealth {
	return ProviderHealth{Healthy: true}
}
func (p *failingProvider) Search(context.Context, SearchRequest) ([]Candidate, error) {
	p.searches++
	return nil, errors.New("HTTP 500")
}
func (*failingProvider) Download(context.Context, Candidate) ([]byte, error) {
	return nil, errors.New("HTTP 500")
}

type staticProbe struct {
	failFor string
	seen    []string
}

func (p *staticProbe) Probe(_ context.Context, mediaPath string) (ProbeResult, error) {
	p.seen = append(p.seen, mediaPath)
	if mediaPath == p.failFor {
		return ProbeResult{}, errors.New("probe failed")
	}
	return ProbeResult{OriginalAudio: "eng", AudioKnown: true, RuntimeSeconds: 7200}, nil
}

func subtitleTestDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestNotWantedAdoptedFileSurvivesUpgradeOfAnotherLanguage(t *testing.T) {
	db := subtitleTestDB(t)
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Movie.2020.1080p.BluRay.x264-GRP.mkv")
	writeHashableMedia(t, mediaPath)
	mediaID, movieID, _ := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	s := NewService(r)
	profile := SubtitleProfile{Name: "Strict", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}, {Code: "es"}}, Kinds: []TrackKind{TrackFull}, EmbeddedPolicy: EmbeddedAllowed}
	if err := r.CreateProfile(&profile); err != nil {
		t.Fatal(err)
	}
	if err := r.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: profile.ID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM subtitle_wanted WHERE verified_media_file_id=?`, mediaID); err != nil {
		t.Fatal(err)
	}
	sidecarPath := filepath.Join(dir, "Movie.2020.1080p.BluRay.x264-GRP.es.srt")
	if err := os.WriteFile(sidecarPath, []byte(sidecarBody), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncEmbeddedTracks(mediaID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO subtitle_wanted (verified_media_file_id,profile_id,profile_revision,language,kind,hearing_impaired,state,source,reason_code,explanation) VALUES (?,?,?,'en','full',0,'wanted','','missing_subtitle','wanted')`, mediaID, profile.ID, profile.Revision); err != nil {
		t.Fatal(err)
	}
	provider := ProviderConfig{Name: "Probe", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(provider.ID, &upgradeProvider{})
	if err := r.CreateOperation(&Operation{VerifiedMediaFileID: mediaID, ProviderID: provider.ID, Action: "search", State: OperationPending, IdempotencyKey: "subtitle-search:strict"}); err != nil {
		t.Fatal(err)
	}
	if err := s.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Movie.2020.1080p.BluRay.x264-GRP.en.full.srt")); err != nil {
		t.Fatalf("the wanted language must be published: %v", err)
	}
	if _, err := os.Stat(sidecarPath); err != nil {
		t.Fatalf("a language the profile never asked to fall back to must survive: %v", err)
	}
	var state string
	if err := db.QueryRow(`SELECT state FROM subtitle_files WHERE path=?`, sidecarPath).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "active" {
		t.Fatalf("adopted file must stay active without fallback, state=%q", state)
	}
}

func TestTransientFailureTriesSecondProviderOnNextAttempt(t *testing.T) {
	db := subtitleTestDB(t)
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Movie.mkv")
	if err := os.WriteFile(mediaPath, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	mediaID, _, _ := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	s := NewService(r)
	first := ProviderConfig{Name: "Alpha", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	second := ProviderConfig{Name: "Bravo", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	for _, p := range []*ProviderConfig{&first, &second} {
		if err := s.SaveProvider(p); err != nil {
			t.Fatal(err)
		}
		s.AttachProvider(p.ID, &failingProvider{})
	}
	if err := r.CreateOperation(&Operation{VerifiedMediaFileID: mediaID, ProviderID: first.ID, Action: "search", State: OperationPending, IdempotencyKey: "subtitle-search:failover"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	claimed, err := r.ClaimDueOperation(now)
	if err != nil || claimed == nil {
		t.Fatalf("operation must be claimable: %v", err)
	}
	_, usedFirst, err := s.providerForOperation(claimed)
	if err != nil {
		t.Fatal(err)
	}
	if usedFirst != first.ID {
		t.Fatalf("first attempt must use the assigned provider, got %d", usedFirst)
	}
	claimed.ProviderID = usedFirst
	if err := r.FinishOperation(claimed, errors.New("HTTP 500"), now); err != nil {
		t.Fatal(err)
	}
	var history string
	if err := db.QueryRow(`SELECT provider_history FROM subtitle_operations WHERE id=?`, claimed.ID).Scan(&history); err != nil {
		t.Fatal(err)
	}
	var stored []int64
	if err := json.Unmarshal([]byte(history), &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[0] != first.ID {
		t.Fatalf("a transient failure must keep the provider history, got %v", stored)
	}
	next, err := r.ClaimDueOperation(now.Add(time.Hour))
	if err != nil || next == nil {
		t.Fatalf("operation must be retried: %v", err)
	}
	_, usedSecond, err := s.providerForOperation(next)
	if err != nil {
		t.Fatal(err)
	}
	if usedSecond != second.ID {
		t.Fatalf("second attempt must fail over to the other provider, got %d", usedSecond)
	}
}

func TestNoSafeCandidateKeepsAttemptCountLegible(t *testing.T) {
	db := subtitleTestDB(t)
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Movie.mkv")
	if err := os.WriteFile(mediaPath, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	mediaID, _, _ := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	if err := r.CreateOperation(&Operation{VerifiedMediaFileID: mediaID, Action: "search", State: OperationPending, IdempotencyKey: "subtitle-search:counter"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for round := 0; round < 5; round++ {
		op, err := r.ClaimDueOperation(now)
		if err != nil || op == nil {
			t.Fatalf("round %d: operation must stay retryable: %v", round, err)
		}
		if err := r.FinishOperation(op, ErrNoSafeCandidate, now); err != nil {
			t.Fatal(err)
		}
		var attempts int
		if err := db.QueryRow(`SELECT attempt_count FROM subtitle_operations WHERE id=?`, op.ID).Scan(&attempts); err != nil {
			t.Fatal(err)
		}
		if attempts != round+1 {
			t.Fatalf("round %d: attempt count must not be erased, got %d", round, attempts)
		}
		now = now.Add(noCandidateRetryInterval + time.Minute)
	}
	op, err := r.ClaimDueOperation(now)
	if err != nil || op == nil {
		t.Fatalf("operation must be claimable: %v", err)
	}
	if err := r.FinishOperation(op, errors.New("HTTP 500"), now); err != nil {
		t.Fatal(err)
	}
	var state string
	if err := db.QueryRow(`SELECT state FROM subtitle_operations WHERE id=?`, op.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if OperationState(state) != OperationFailed {
		t.Fatalf("a transient failure must inherit the attempt count and terminate, state=%q", state)
	}
}

func TestSeedProviderPreservesOperatorSettings(t *testing.T) {
	db := subtitleTestDB(t)
	r := NewRepository(db.DB)
	s := NewService(r)
	seed := &ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, CredentialRef: "config:opensubtitles", APIKey: "config-key"}
	if err := s.SeedProvider(seed); err != nil {
		t.Fatal(err)
	}
	operator := &ProviderConfig{ID: seed.ID, Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: false, CredentialRef: "operator", APIKey: "operator-key"}
	if err := s.SaveProvider(operator); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedProvider(&ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, CredentialRef: "config:opensubtitles", APIKey: "config-key"}); err != nil {
		t.Fatal(err)
	}
	var enabled bool
	var credentialRef, apiKey string
	if err := db.QueryRow(`SELECT enabled,credential_ref,api_key FROM subtitle_providers WHERE name='OpenSubtitles'`).Scan(&enabled, &credentialRef, &apiKey); err != nil {
		t.Fatal(err)
	}
	if enabled || credentialRef != "operator" || apiKey != "operator-key" {
		t.Fatalf("seeding must not overwrite operator settings: enabled=%v credentialRef=%q apiKey=%q", enabled, credentialRef, apiKey)
	}
}

func TestSearchWithoutCredentialsReportsMissingCredentials(t *testing.T) {
	db := subtitleTestDB(t)
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Movie.mkv")
	if err := os.WriteFile(mediaPath, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	mediaID, _, profileID := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	s := NewService(r)
	provider := &ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, CredentialRef: "config:opensubtitles"}
	if err := s.SeedProvider(provider); err != nil {
		t.Fatal(err)
	}
	if err := s.ReloadProviders(); err != nil {
		t.Fatal(err)
	}
	_, err := s.Search(context.Background(), mediaID, provider.ID, profileID)
	if !errors.Is(err, ErrProviderCredentials) {
		t.Fatalf("a provider without credentials must report missing credentials, got %v", err)
	}
}

func TestAdoptedSidecarIsNotReReadOnEveryScan(t *testing.T) {
	db := subtitleTestDB(t)
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Movie.mkv")
	if err := os.WriteFile(mediaPath, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	mediaID, _, _ := seedOverrideMedia(t, db, mediaPath)
	if err := os.WriteFile(filepath.Join(dir, "Movie.en.srt"), []byte(sidecarBody), 0600); err != nil {
		t.Fatal(err)
	}
	reads := 0
	original := readSubtitleFile
	readSubtitleFile = func(path string) ([]byte, error) {
		reads++
		return original(path)
	}
	t.Cleanup(func() { readSubtitleFile = original })
	s := NewService(NewRepository(db.DB))
	if err := s.SyncEmbeddedTracks(mediaID); err != nil {
		t.Fatal(err)
	}
	if reads != 1 {
		t.Fatalf("first scan must read the sidecar once, got %d", reads)
	}
	if err := s.SyncEmbeddedTracks(mediaID); err != nil {
		t.Fatal(err)
	}
	if reads != 1 {
		t.Fatalf("an already adopted sidecar must not be read again, got %d reads", reads)
	}
}

func TestSyncAllEmbeddedTracksContinuesPastOneFailure(t *testing.T) {
	db := subtitleTestDB(t)
	dir := t.TempDir()
	firstPath := filepath.Join(dir, "Movie.mkv")
	secondPath := filepath.Join(dir, "Other.mkv")
	for _, path := range []string{firstPath, secondPath} {
		if err := os.WriteFile(path, []byte("media"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	firstID, _, _ := seedOverrideMedia(t, db, firstPath)
	var intentID int64
	if err := db.QueryRow(`SELECT intent_id FROM fulfillment_verified_media_files WHERE id=?`, firstID).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO fulfillment_verified_media_files (intent_id,path,size_bytes,kind,verified_at,content_digest) VALUES (?,?,0,'movie','2026-01-02T00:00:00Z','version-b')`, intentID, secondPath); err != nil {
		t.Fatal(err)
	}
	var secondID int64
	if err := db.QueryRow(`SELECT id FROM fulfillment_verified_media_files WHERE content_digest='version-b'`).Scan(&secondID); err != nil {
		t.Fatal(err)
	}
	r := NewRepository(db.DB)
	s := NewService(r)
	probe := &staticProbe{failFor: firstPath}
	s.SetProbe(probe)
	if err := s.SyncAllEmbeddedTracks(); err == nil {
		t.Fatal("a failing media must still be reported")
	}
	if len(probe.seen) != 2 {
		t.Fatalf("every media must be visited, got %v", probe.seen)
	}
	media, err := r.Media(secondID)
	if err != nil {
		t.Fatal(err)
	}
	if !media.AudioKnown {
		t.Fatal("the remaining media must still be synced after an earlier failure")
	}
}

func TestOptionalTimestampsAreOmittedWhenUnset(t *testing.T) {
	for _, value := range []any{ProviderConfig{}, ProviderHealth{}, Operation{}} {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(encoded), "0001-01-01") {
			t.Fatalf("unset timestamps must be omitted: %T -> %s", value, encoded)
		}
	}
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	encoded, err := json.Marshal(ProviderConfig{RetryAfter: &when})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), fmt.Sprintf("%q", when.Format(time.RFC3339))) {
		t.Fatalf("a set retry-after must be serialized: %s", encoded)
	}
}

func TestSeedProviderRejectsConfigPlaceholderKey(t *testing.T) {
	db := subtitleTestDB(t)
	s := NewService(NewRepository(db.DB))
	seed := &ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, CredentialRef: "config:opensubtitles", APIKey: "YOUR_OPENSUBTITLES_API_KEY"}
	if err := s.SeedProvider(seed); err != nil {
		t.Fatal(err)
	}
	if seed.HasCredentials {
		t.Fatal("a placeholder api key must not count as credentials")
	}
	var stored string
	if err := db.QueryRow(`SELECT api_key FROM subtitle_providers WHERE name='OpenSubtitles'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "" {
		t.Fatalf("a placeholder api key must not be stored, got %q", stored)
	}
	if err := s.ReloadProviders(); err != nil {
		t.Fatal(err)
	}
	if s.providers[seed.ID] != nil {
		t.Fatal("a provider seeded with a placeholder must stay detached")
	}
	real := &ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, CredentialRef: "config:opensubtitles", APIKey: "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6"}
	if err := s.SeedProvider(real); err != nil {
		t.Fatal(err)
	}
	if !real.HasCredentials {
		t.Fatal("a real api key must be stored as credentials")
	}
	if err := s.ReloadProviders(); err != nil {
		t.Fatal(err)
	}
	if s.providers[real.ID] == nil {
		t.Fatal("a provider seeded with a real api key must attach")
	}
}

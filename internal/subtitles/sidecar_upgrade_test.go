package subtitles

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

const sidecarBody = "1\n00:00:00,000 --> 00:00:01,000\nSubtitle\n"

type upgradeProvider struct {
	searches int
}

func (*upgradeProvider) Name() string { return "upgrade" }
func (*upgradeProvider) Health(context.Context) ProviderHealth {
	return ProviderHealth{Healthy: true}
}
func (p *upgradeProvider) Search(_ context.Context, request SearchRequest) ([]Candidate, error) {
	p.searches++
	if !slices.Contains(request.Languages, "en") {
		return nil, nil
	}
	return []Candidate{{ProviderID: "upgrade-1", Language: "en", Kind: TrackFull, Title: "Movie", Year: 2020, ReleaseName: "Movie 2020 1080p BluRay x264-GRP", MediaHash: request.MediaHash}}, nil
}
func (*upgradeProvider) Download(context.Context, Candidate) ([]byte, error) {
	return []byte(sidecarBody), nil
}

func seedFallbackProfile(t *testing.T, r *Repository, mediaID, movieID int64) SubtitleProfile {
	t.Helper()
	p := SubtitleProfile{Name: "Fallback", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}, {Code: "es"}}, Kinds: []TrackKind{TrackFull}, AllowFallback: true, CutoffLanguage: "en", EmbeddedPolicy: EmbeddedAllowed}
	if err := r.CreateProfile(&p); err != nil {
		t.Fatal(err)
	}
	if err := r.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: p.ID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.Exec(`DELETE FROM subtitle_wanted WHERE verified_media_file_id=?`, mediaID); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSidecarSubtitleIsAdoptedAndSatisfiesWantedVariant(t *testing.T) {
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
	mediaID, _, profileID := seedOverrideMedia(t, db, mediaPath)
	sidecarPath := filepath.Join(dir, "Movie.en.srt")
	if err := os.WriteFile(sidecarPath, []byte(sidecarBody), 0600); err != nil {
		t.Fatal(err)
	}
	r := NewRepository(db.DB)
	s := NewService(r)
	for round := 0; round < 2; round++ {
		if err := s.SyncEmbeddedTracks(mediaID); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
	}
	files, err := r.ListImported(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("sidecar adoption must be idempotent, files=%#v", files)
	}
	if files[0].Provenance != "adopted" || files[0].ProviderID != 0 || files[0].Path != sidecarPath {
		t.Fatalf("adopted file must never be attributed to a provider: %#v", files[0])
	}
	var events int
	if err := db.QueryRow(`SELECT COUNT(*) FROM subtitle_events WHERE event_type='subtitle.adopted'`).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != 1 {
		t.Fatalf("repeated scans must emit one adoption event, got %d", events)
	}
	wanted, err := r.ListWanted(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(wanted) != 1 || wanted[0].State != StateSatisfied {
		t.Fatalf("adopted sidecar must satisfy its wanted variant: %#v", wanted)
	}
	profile, err := r.GetProfile(profileID)
	if err != nil {
		t.Fatal(err)
	}
	media, err := r.Media(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	evaluation := Evaluate(*profile, media)
	if len(evaluation.Wanted) != 1 || evaluation.Wanted[0].State != StateSatisfied {
		t.Fatalf("evaluation must see the adopted track: %#v", evaluation.Wanted)
	}
}

func TestAmbiguousSidecarNameIsNotAdopted(t *testing.T) {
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
	for _, name := range []string{"Movie.srt", "Movie.zzz.srt", "Movie.english.srt", "Movie.en.director.srt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(sidecarBody), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r := NewRepository(db.DB)
	s := NewService(r)
	if err := s.SyncEmbeddedTracks(mediaID); err != nil {
		t.Fatal(err)
	}
	files, err := r.ListImported(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("an unreadable language must not be adopted: %#v", files)
	}
	wanted, err := r.ListWanted(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(wanted) != 1 || wanted[0].State != StateWanted {
		t.Fatalf("an unadopted sidecar must not claim the variant: %#v", wanted)
	}
}

func TestBelowCutoffSatisfiedVariantIsUpgradedInPlace(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Movie.2020.1080p.BluRay.x264-GRP.mkv")
	writeHashableMedia(t, mediaPath)
	mediaID, movieID, _ := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	s := NewService(r)
	profile := seedFallbackProfile(t, r, mediaID, movieID)
	sidecarPath := filepath.Join(dir, "Movie.2020.1080p.BluRay.x264-GRP.es.srt")
	if err := os.WriteFile(sidecarPath, []byte(sidecarBody), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncEmbeddedTracks(mediaID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO subtitle_wanted (verified_media_file_id,profile_id,profile_revision,language,kind,hearing_impaired,state,source,reason_code,explanation) VALUES (?,?,?,'es','full',0,'satisfied','external','satisfied_adopted','adopted')`, mediaID, profile.ID, profile.Revision); err != nil {
		t.Fatal(err)
	}
	provider := ProviderConfig{Name: "Probe", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(provider.ID, &upgradeProvider{})
	if err := r.CreateOperation(&Operation{VerifiedMediaFileID: mediaID, ProviderID: provider.ID, Action: "search", State: OperationPending, IdempotencyKey: "subtitle-search:upgrade"}); err != nil {
		t.Fatal(err)
	}
	if err := s.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Movie.2020.1080p.BluRay.x264-GRP.en.full.srt")); err != nil {
		t.Fatalf("upgrade must publish the better subtitle: %v", err)
	}
	if _, err := os.Stat(sidecarPath); !os.IsNotExist(err) {
		t.Fatalf("upgrade must replace the superseded file instead of leaving it beside: %v", err)
	}
	var state string
	if err := db.QueryRow(`SELECT state FROM subtitle_files WHERE path=?`, sidecarPath).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "removed" {
		t.Fatalf("superseded file must go through the normal removal path, state=%q", state)
	}
	wanted, err := r.ListWanted(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	if len(wanted) != 1 || wanted[0].Variant.Language != "en" || wanted[0].State != StateSatisfied {
		t.Fatalf("upgraded variant must settle at the cutoff language: %#v", wanted)
	}
}

func TestVariantAtCutoffIsNotResearched(t *testing.T) {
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
	mediaID, movieID, _ := seedOverrideMedia(t, db, mediaPath)
	r := NewRepository(db.DB)
	s := NewService(r)
	profile := seedFallbackProfile(t, r, mediaID, movieID)
	if _, err := db.Exec(`INSERT INTO subtitle_wanted (verified_media_file_id,profile_id,profile_revision,language,kind,hearing_impaired,state,source,reason_code,explanation) VALUES (?,?,?,'en','full',0,'satisfied','external','satisfied_external','imported')`, mediaID, profile.ID, profile.Revision); err != nil {
		t.Fatal(err)
	}
	provider := ProviderConfig{Name: "Probe", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	client := &upgradeProvider{}
	s.AttachProvider(provider.ID, client)
	if err := r.CreateOperation(&Operation{VerifiedMediaFileID: mediaID, ProviderID: provider.ID, Action: "search", State: OperationPending, IdempotencyKey: "subtitle-search:cutoff"}); err != nil {
		t.Fatal(err)
	}
	if err := s.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if client.searches != 0 {
		t.Fatalf("a variant at cutoff must not be re-searched, searches=%d", client.searches)
	}
	var state string
	if err := db.QueryRow(`SELECT state FROM subtitle_operations WHERE action='search'`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if OperationState(state) != OperationSucceeded {
		t.Fatalf("nothing left to upgrade must stop the search, state=%q", state)
	}
}

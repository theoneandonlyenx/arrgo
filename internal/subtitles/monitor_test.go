package subtitles

import (
	"context"
	"errors"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"os"
	"path/filepath"
	"testing"
)

type monitorProvider struct{}

func (monitorProvider) Name() string                          { return "test" }
func (monitorProvider) Health(context.Context) ProviderHealth { return ProviderHealth{Healthy: true} }
func (monitorProvider) Search(context.Context, SearchRequest) ([]Candidate, error) {
	return []Candidate{{ProviderID: "1", Language: "en", Kind: TrackFull, ReleaseName: "Film"}}, nil
}

type convergenceProvider struct{ monitorProvider }

func (convergenceProvider) Search(_ context.Context, request SearchRequest) ([]Candidate, error) {
	return []Candidate{{ProviderID: "safe", Language: "en", Kind: TrackFull, Title: request.Title, Year: request.Year, Season: request.Season, Episode: request.Episode, ReleaseName: request.Title + " 1080p BluRay x264-GRP", DownloadCount: 100, Rating: 10}}, nil
}
func (convergenceProvider) Download(context.Context, Candidate) ([]byte, error) {
	return []byte("1\n00:00:00,000 --> 00:00:01,000\nSubtitle\n"), nil
}
func (monitorProvider) Download(context.Context, Candidate) ([]byte, error) { return []byte("x"), nil }

type sdhProvider struct{ monitorProvider }

func (sdhProvider) Search(_ context.Context, request SearchRequest) ([]Candidate, error) {
	return []Candidate{{ProviderID: "sdh", Language: "en", Kind: TrackSDH, HearingImpaired: true, Title: request.Title, Year: request.Year, ReleaseName: request.Title + " 1080p BluRay x264-GRP", DownloadCount: 100, Rating: 10}}, nil
}
func (sdhProvider) Download(context.Context, Candidate) ([]byte, error) {
	return []byte("1\n00:00:00,000 --> 00:00:01,000\nSubtitle\n"), nil
}

func TestMonitorSearchRanksProviderCandidates(t *testing.T) {
	m := Monitor{Provider: monitorProvider{}}
	got, err := m.Search(context.Background(), Media{Title: "Film"}, SubtitleProfile{Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}})
	if err != nil || len(got) != 1 || got[0].Candidate.ProviderID != "1" {
		t.Fatalf("got=%#v err=%v", got, err)
	}
}

func TestVerifiedMovieConvergesThroughDurableOperation(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Film.2024.1080p.BluRay.x264-GRP.mkv")
	if werr := os.WriteFile(mediaPath, []byte("media"), 0o600); werr != nil {
		t.Fatal(werr)
	}
	if _, err = db.Exec(`INSERT INTO movies (tmdb_id,title,year) VALUES (501,'Film',2024)`); err != nil {
		t.Fatal(err)
	}
	var movieID int64
	if err = db.QueryRow(`SELECT id FROM movies WHERE tmdb_id=501`).Scan(&movieID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_intents (media_type,external_key,title,year,state,created_at,updated_at) VALUES ('movie','tmdb:501','Film',2024,'intent_fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var intentID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_intents WHERE external_key='tmdb:501'`).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_verified_media_files (intent_id,path,size_bytes,kind,verified_at,content_digest) VALUES (?,?,0,'movie','2026-01-01T00:00:00Z','version-a')`, intentID, mediaPath); err != nil {
		t.Fatal(err)
	}
	r := NewRepository(db.DB)
	s := NewService(r)
	p := SubtitleProfile{Name: "English", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}, EmbeddedPolicy: EmbeddedAllowed}
	if err = r.CreateProfile(&p); err != nil {
		t.Fatal(err)
	}
	if err = r.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: p.ID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	provider := ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err = s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(provider.ID, convergenceProvider{})
	if err = s.EvaluateIntent(intentID); err != nil {
		t.Fatal(err)
	}
	if err = s.ProcessDue(context.Background()); err != nil {
		var mediaID int64
		_ = db.QueryRow(`SELECT id FROM fulfillment_verified_media_files WHERE intent_id=?`, intentID).Scan(&mediaID)
		candidates, _ := s.Candidates(mediaID)
		t.Fatalf("%v candidates=%#v", err, candidates)
	}
	if _, err = os.Stat(filepath.Join(dir, "Film.2024.1080p.BluRay.x264-GRP.en.full.srt")); err != nil {
		t.Fatal(err)
	}
	var mediaID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_verified_media_files WHERE intent_id=?`, intentID).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	files, err := r.ListImported(mediaID)
	if err != nil || len(files) != 1 {
		t.Fatalf("files=%#v err=%v", files, err)
	}
	media, err := r.Media(mediaID)
	if err != nil {
		t.Fatal(err)
	}
	evaluation := Evaluate(p, media)
	if len(evaluation.Wanted) != 1 || evaluation.Wanted[0].State != StateSatisfied || evaluation.Wanted[0].Source != "imported" {
		t.Fatalf("evaluation=%#v", evaluation)
	}
	if err = s.QueueRemoval(files[0].ID, "test"); err != nil {
		t.Fatal(err)
	}
	if err = s.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(dir, "Film.2024.1080p.BluRay.x264-GRP.en.full.srt")); !os.IsNotExist(err) {
		t.Fatalf("subtitle remained: %v", err)
	}
}

func TestVerifiedEpisodeConvergesThroughDurableOperation(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Show.S01E01.1080p.BluRay.x264-GRP.mkv")
	if werr := os.WriteFile(mediaPath, []byte("media"), 0o600); werr != nil {
		t.Fatal(werr)
	}
	if _, err = db.Exec(`INSERT INTO shows (tmdb_id,title,year) VALUES (702,'The Show',2024)`); err != nil {
		t.Fatal(err)
	}
	var showID int64
	if err = db.QueryRow(`SELECT id FROM shows WHERE tmdb_id=702`).Scan(&showID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_intents (media_type,external_key,title,year,state,created_at,updated_at) VALUES ('episode','tmdb:702:s01e01','The Show',2024,'intent_fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var intentID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_intents WHERE external_key='tmdb:702:s01e01'`).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_verified_media_files (intent_id,path,size_bytes,kind,verified_at,content_digest) VALUES (?,?,0,'episode','2026-01-01T00:00:00Z','version-b')`, intentID, mediaPath); err != nil {
		t.Fatal(err)
	}
	r := NewRepository(db.DB)
	s := NewService(r)
	p := SubtitleProfile{Name: "English", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}, EmbeddedPolicy: EmbeddedAllowed}
	if err = r.CreateProfile(&p); err != nil {
		t.Fatal(err)
	}
	if err = r.AssignProfile(&ProfileAssignment{OwnerKind: "show", OwnerID: showID, ProfileID: p.ID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	provider := ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err = s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(provider.ID, convergenceProvider{})
	if err = s.EvaluateIntent(intentID); err != nil {
		t.Fatal(err)
	}
	if err = s.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(dir, "Show.S01E01.1080p.BluRay.x264-GRP.en.full.srt")); err != nil {
		t.Fatal(err)
	}
}

func TestProcessDueFailsOverToHealthyProvider(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Film.2024.1080p.BluRay.x264-GRP.mkv")
	if werr := os.WriteFile(mediaPath, []byte("media"), 0o600); werr != nil {
		t.Fatal(werr)
	}
	if _, err = db.Exec(`INSERT INTO movies (tmdb_id,title,year) VALUES (703,'Film',2024)`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_intents (media_type,external_key,title,year,state,created_at,updated_at) VALUES ('movie','tmdb:703','Film',2024,'intent_fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var intentID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_intents WHERE external_key='tmdb:703'`).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_verified_media_files (intent_id,path,size_bytes,kind,verified_at,content_digest) VALUES (?,?,0,'movie','2026-01-01T00:00:00Z','version-c')`, intentID, mediaPath); err != nil {
		t.Fatal(err)
	}
	r := NewRepository(db.DB)
	s := NewService(r)
	p := SubtitleProfile{Name: "English", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}, EmbeddedPolicy: EmbeddedAllowed}
	if err = r.CreateProfile(&p); err != nil {
		t.Fatal(err)
	}
	var movieID int64
	if err = db.QueryRow(`SELECT id FROM movies WHERE tmdb_id=703`).Scan(&movieID); err != nil {
		t.Fatal(err)
	}
	if err = r.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: p.ID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	bad := ProviderConfig{Name: "Bad", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, Health: "healthy"}
	good := ProviderConfig{Name: "Good", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true, Health: "healthy"}
	if err = s.SaveProvider(&bad); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveProvider(&good); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(good.ID, convergenceProvider{})
	if err = s.EvaluateIntent(intentID); err != nil {
		t.Fatal(err)
	}
	if err = s.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(dir, "Film.2024.1080p.BluRay.x264-GRP.en.full.srt")); err != nil {
		t.Fatal(err)
	}
}

func TestProcessDueDoesNotImportUnrequestedVariant(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Film.2024.1080p.BluRay.x264-GRP.mkv")
	if werr := os.WriteFile(mediaPath, []byte("media"), 0o600); werr != nil {
		t.Fatal(werr)
	}
	if _, err = db.Exec(`INSERT INTO movies (tmdb_id,title,year) VALUES (704,'Film',2024)`); err != nil {
		t.Fatal(err)
	}
	var movieID int64
	if err = db.QueryRow(`SELECT id FROM movies WHERE tmdb_id=704`).Scan(&movieID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_intents (media_type,external_key,title,year,state,created_at,updated_at) VALUES ('movie','tmdb:704','Film',2024,'intent_fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var intentID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_intents WHERE external_key='tmdb:704'`).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_verified_media_files (intent_id,path,size_bytes,kind,verified_at,content_digest) VALUES (?,?,0,'movie','2026-01-01T00:00:00Z','version-d')`, intentID, mediaPath); err != nil {
		t.Fatal(err)
	}
	r := NewRepository(db.DB)
	s := NewService(r)
	p := SubtitleProfile{Name: "English", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackForced}, EmbeddedPolicy: EmbeddedAllowed}
	if err = r.CreateProfile(&p); err != nil {
		t.Fatal(err)
	}
	if err = r.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: p.ID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	provider := ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err = s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(provider.ID, convergenceProvider{})
	if err = s.EvaluateIntent(intentID); err != nil {
		t.Fatal(err)
	}
	if err = s.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(dir, "Film.2024.1080p.BluRay.x264-GRP.en.full.srt")); !os.IsNotExist(err) {
		t.Fatalf("unrequested subtitle imported: %v", err)
	}
}

func TestEpisodeAssignmentCanDisableShowProfile(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err = db.Exec(`INSERT INTO shows (tmdb_id,title,year) VALUES (706,'Show',2024)`); err != nil {
		t.Fatal(err)
	}
	var showID int64
	if err = db.QueryRow(`SELECT id FROM shows WHERE tmdb_id=706`).Scan(&showID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO seasons (show_id,season_number,monitored) VALUES (?,1,1)`, showID); err != nil {
		t.Fatal(err)
	}
	var seasonID int64
	if err = db.QueryRow(`SELECT id FROM seasons WHERE show_id=?`, showID).Scan(&seasonID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO episodes (show_id,season_id,season_number,episode_number,title,monitored) VALUES (?,?,1,1,'One',1)`, showID, seasonID); err != nil {
		t.Fatal(err)
	}
	var episodeID int64
	if err = db.QueryRow(`SELECT id FROM episodes WHERE show_id=?`, showID).Scan(&episodeID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_intents (media_type,external_key,title,year,state,created_at,updated_at) VALUES ('episode','tmdb:706:s01e01','Show',2024,'intent_fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var intentID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_intents WHERE external_key='tmdb:706:s01e01'`).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	r := NewRepository(db.DB)
	p := SubtitleProfile{Name: "English", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}, EmbeddedPolicy: EmbeddedAllowed}
	if err = r.CreateProfile(&p); err != nil {
		t.Fatal(err)
	}
	if err = r.AssignProfile(&ProfileAssignment{OwnerKind: "show", OwnerID: showID, ProfileID: p.ID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	if err = r.AssignProfile(&ProfileAssignment{OwnerKind: "episode", OwnerID: episodeID, ProfileID: p.ID, Monitored: false}); err != nil {
		t.Fatal(err)
	}
	profile, err := r.ProfileForIntent(intentID)
	if err != nil {
		t.Fatal(err)
	}
	if profile != nil {
		t.Fatalf("profile=%#v", profile)
	}
}

func TestProcessDueDoesNotUseHearingImpairedCandidateForNormalVariant(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Film.2024.1080p.BluRay.x264-GRP.mkv")
	if werr := os.WriteFile(mediaPath, []byte("media"), 0o600); werr != nil {
		t.Fatal(werr)
	}
	if _, err = db.Exec(`INSERT INTO movies (tmdb_id,title,year) VALUES (705,'Film',2024)`); err != nil {
		t.Fatal(err)
	}
	var movieID int64
	if err = db.QueryRow(`SELECT id FROM movies WHERE tmdb_id=705`).Scan(&movieID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_intents (media_type,external_key,title,year,state,created_at,updated_at) VALUES ('movie','tmdb:705','Film',2024,'intent_fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var intentID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_intents WHERE external_key='tmdb:705'`).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_verified_media_files (intent_id,path,size_bytes,kind,verified_at,content_digest) VALUES (?,?,0,'movie','2026-01-01T00:00:00Z','version-e')`, intentID, mediaPath); err != nil {
		t.Fatal(err)
	}
	r := NewRepository(db.DB)
	s := NewService(r)
	p := SubtitleProfile{Name: "English", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}, EmbeddedPolicy: EmbeddedAllowed}
	if err = r.CreateProfile(&p); err != nil {
		t.Fatal(err)
	}
	if err = r.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: p.ID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	provider := ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err = s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(provider.ID, sdhProvider{})
	if err = s.EvaluateIntent(intentID); err != nil {
		t.Fatal(err)
	}
	if err = s.ProcessDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(dir, "Film.2024.1080p.BluRay.x264-GRP.en.sdh.srt")); !os.IsNotExist(err) {
		t.Fatalf("hearing-impaired subtitle imported: %v", err)
	}
}

func TestManualDownloadRejectsCandidateOutsideWantedVariants(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Film.2024.1080p.BluRay.x264-GRP.mkv")
	if werr := os.WriteFile(mediaPath, []byte("media"), 0o600); werr != nil {
		t.Fatal(werr)
	}
	if _, err = db.Exec(`INSERT INTO movies (tmdb_id,title,year) VALUES (707,'Film',2024)`); err != nil {
		t.Fatal(err)
	}
	var movieID int64
	if err = db.QueryRow(`SELECT id FROM movies WHERE tmdb_id=707`).Scan(&movieID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_intents (media_type,external_key,title,year,state,created_at,updated_at) VALUES ('movie','tmdb:707','Film',2024,'intent_fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var intentID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_intents WHERE external_key='tmdb:707'`).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_verified_media_files (intent_id,path,size_bytes,kind,verified_at,content_digest) VALUES (?,?,0,'movie','2026-01-01T00:00:00Z','version-f')`, intentID, mediaPath); err != nil {
		t.Fatal(err)
	}
	var mediaID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_verified_media_files WHERE intent_id=?`, intentID).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	r := NewRepository(db.DB)
	s := NewService(r)
	p := SubtitleProfile{Name: "English", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackForced}, EmbeddedPolicy: EmbeddedAllowed}
	if err = r.CreateProfile(&p); err != nil {
		t.Fatal(err)
	}
	if err = r.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: p.ID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	provider := ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err = s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(provider.ID, convergenceProvider{})
	if _, err = s.EvaluateMedia(mediaID, p.ID); err != nil {
		t.Fatal(err)
	}
	candidate := Candidate{VerifiedMediaID: mediaID, ProviderRecordID: provider.ID, ProviderID: "wrong", Language: "en", Kind: TrackFull, Title: "Film", Year: 2024}
	if err = r.SaveCandidate(&candidate, Match(MatchInput{Candidate: candidate, Media: Media{Title: "Film", Year: 2024}, Wanted: Variant{Language: "en", Kind: TrackFull}})); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Download(context.Background(), mediaID, candidate.ID); !errors.Is(err, ErrNoSafeCandidate) {
		t.Fatalf("err=%v", err)
	}
}

func TestStoredCandidateKeepsBestVerdictAcrossProfileKinds(t *testing.T) {
	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Film.2024.1080p.BluRay.x264-GRP.mkv")
	if werr := os.WriteFile(mediaPath, []byte("media"), 0o600); werr != nil {
		t.Fatal(werr)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_intents (media_type,external_key,title,year,state,created_at,updated_at) VALUES ('movie','tmdb:801','Film',2024,'intent_fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var intentID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_intents WHERE external_key='tmdb:801'`).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_verified_media_files (intent_id,path,size_bytes,kind,verified_at,content_digest) VALUES (?,?,0,'movie','2026-01-01T00:00:00Z','version-a')`, intentID, mediaPath); err != nil {
		t.Fatal(err)
	}
	var mediaID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_verified_media_files WHERE intent_id=?`, intentID).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	r := NewRepository(db.DB)
	s := NewService(r)
	p := SubtitleProfile{Name: "English", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull, TrackSDH}, EmbeddedPolicy: EmbeddedAllowed}
	if err = r.CreateProfile(&p); err != nil {
		t.Fatal(err)
	}
	provider := ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err = s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(provider.ID, convergenceProvider{})
	if _, err = s.Search(context.Background(), mediaID, provider.ID, p.ID); err != nil {
		t.Fatal(err)
	}
	candidates, err := s.Candidates(mediaID)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("candidates=%#v err=%v", candidates, err)
	}
	if candidates[0].Rejected || candidates[0].Score == 0 {
		t.Fatalf("an unsatisfiable profile kind overwrote the usable verdict: %#v", candidates[0])
	}
}

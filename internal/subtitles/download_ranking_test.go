package subtitles

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
)

// rankingProvider offers two subtitles for the seeded movie; the more popular
// one is ranked first and its download is broken.
type rankingProvider struct {
	firstErr  error
	downloads []string
}

func (*rankingProvider) Name() string                          { return "ranking" }
func (*rankingProvider) Health(context.Context) ProviderHealth { return ProviderHealth{Healthy: true} }
func (*rankingProvider) Search(context.Context, SearchRequest) ([]Candidate, error) {
	return []Candidate{
		{ProviderID: "second", Language: "en", Kind: TrackFull, TMDbID: 501, DownloadCount: 5},
		{ProviderID: "first", Language: "en", Kind: TrackFull, TMDbID: 501, DownloadCount: 500},
	}, nil
}
func (p *rankingProvider) Download(_ context.Context, c Candidate) ([]byte, error) {
	p.downloads = append(p.downloads, c.ProviderID)
	if c.ProviderID == "first" {
		if p.firstErr != nil {
			return nil, p.firstErr
		}
		return []byte("this is not a subtitle"), nil
	}
	return []byte(sidecarBody), nil
}

func runRankedSearch(t *testing.T, client *rankingProvider) (string, error) {
	t.Helper()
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
	s := NewService(r)
	provider := ProviderConfig{Name: "Ranking", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err := s.SaveProvider(&provider); err != nil {
		t.Fatal(err)
	}
	s.AttachProvider(provider.ID, client)
	op := &Operation{VerifiedMediaFileID: mediaID, ProviderID: provider.ID, Action: "search", State: OperationRunning, IdempotencyKey: "subtitle-search:ranking"}
	if err := r.CreateOperation(op); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "Movie.en.full.srt"), s.process(context.Background(), op)
}

func TestSearchFallsBackToTheNextCandidateWhenTheBestFailsValidation(t *testing.T) {
	client := &rankingProvider{}
	published, err := runRankedSearch(t, client)
	if err != nil {
		t.Fatal(err)
	}
	if len(client.downloads) != 2 || client.downloads[0] != "first" || client.downloads[1] != "second" {
		t.Fatalf("downloads must follow the ranking and move past a bad file: %v", client.downloads)
	}
	if data, err := os.ReadFile(published); err != nil || string(data) != sidecarBody {
		t.Fatalf("the next candidate must be installed: %v %q", err, data)
	}
}

func TestSearchStopsAtAProviderFailure(t *testing.T) {
	client := &rankingProvider{firstErr: ErrProviderQuota}
	_, err := runRankedSearch(t, client)
	if err == nil || len(client.downloads) != 1 {
		t.Fatalf("a quota failure must stop the run instead of spending more downloads: err=%v downloads=%v", err, client.downloads)
	}
}

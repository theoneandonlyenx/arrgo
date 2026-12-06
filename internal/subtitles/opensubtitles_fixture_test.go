package subtitles

import (
	"context"
	"github.com/theoneandonlyenx/arrgo/internal/config"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func fixtureProvider(t *testing.T, handler http.HandlerFunc) *OpenSubtitles {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	return &OpenSubtitles{BaseURL: server.URL, APIKey: "test-key", Client: server.Client()}
}

func TestSearchParsesFixturePayload(t *testing.T) {
	var query url.Values
	provider := fixtureProvider(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query()
		_, _ = w.Write(fixture(t, "opensubtitles_search_harbor.json"))
	})
	candidates, err := provider.Search(context.Background(), SearchRequest{Languages: []string{"en"}, Title: "Harbor Light", Year: 2001, MediaHash: "abc123"})
	if err != nil {
		t.Fatal(err)
	}
	if query.Get("query") != "harbor light" || query.Get("type") != "movie" {
		t.Fatalf("free-text query parameter missing, got %v", query)
	}
	if query.Get("languages") != "en" || query.Get("year") != "2001" || query.Get("moviehash") != "abc123" {
		t.Fatalf("search parameters wrong: %v", query)
	}
	// The DVDRip is split over two files (CD1, CD2) and fits no single-file media.
	if len(candidates) != 4 {
		t.Fatalf("candidates=%d", len(candidates))
	}
	first := candidates[0]
	if first.ProviderID != "12076672" || first.Title != "Harbor Light" || first.Year != 2001 || first.Language != "en" || first.Kind != TrackFull || first.DownloadCount != 1486 {
		t.Fatalf("first candidate parsed wrong: %+v", first)
	}
	if first.ReleaseName != "Harbor.Light.2001.1080p.BluRay.x264.AAC5.1-GROUP" {
		t.Fatalf("release parsed wrong: %q", first.ReleaseName)
	}
	hi := 0
	for _, candidate := range candidates {
		if candidate.HearingImpaired {
			hi++
		}
		if candidate.ProviderID == "" {
			t.Fatalf("candidate without a downloadable file id: %+v", candidate)
		}
	}
	if hi != 1 {
		t.Fatalf("expected one hearing-impaired candidate, got %d", hi)
	}
}

func TestMatchAcceptsFixturePayloadForItsOwnMedia(t *testing.T) {
	provider := fixtureProvider(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(fixture(t, "opensubtitles_search_harbor.json"))
	})
	media := Media{Title: "Harbor Light", Year: 2001, Path: "/movies/Harbor Light (2001)/Harbor.Light.2001.1080p.BluRay.x264.AAC5.1-GROUP.mkv"}
	profile := SubtitleProfile{Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}}
	results, err := (&Monitor{Provider: provider}).Search(context.Background(), media, profile)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 4 {
		t.Fatalf("results=%d", len(results))
	}
	high := 0
	for _, result := range results {
		if result.Confidence == "high" && !result.Rejected {
			high++
		}
	}
	if high == 0 {
		t.Fatalf("the fixture payload produced no automatically downloadable candidate: %+v", results)
	}
	for _, result := range results {
		if result.Candidate.HearingImpaired && (!result.Rejected || result.Reasons[0] != "hearing-impaired preference mismatch") {
			t.Fatalf("hearing-impaired candidate must be rejected for a non-HI profile: %+v", result)
		}
	}
}

func TestDownloadFollowsDownloadResponse(t *testing.T) {
	subtitle := fixture(t, "opensubtitles_download_harbor.srt")
	var origin string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/download" {
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), `"file_id":12076672`) {
				t.Errorf("download body wrong: %s", body)
			}
			_, _ = w.Write([]byte(strings.Replace(string(fixture(t, "opensubtitles_download_harbor.json")), "https://www.opensubtitles.com", origin, 1)))
			return
		}
		if !strings.HasSuffix(r.URL.Path, ".en.srt") {
			t.Errorf("unexpected download path %q", r.URL.Path)
		}
		_, _ = w.Write(subtitle)
	}))
	t.Cleanup(server.Close)
	origin = server.URL
	provider := &OpenSubtitles{BaseURL: server.URL, APIKey: "test-key", Client: server.Client()}
	data, err := provider.Download(context.Background(), Candidate{ProviderID: "12076672"})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(subtitle) {
		t.Fatalf("downloaded payload differs: %q", data)
	}
}

func TestManualSearchThenDownloadWithoutPriorEvaluation(t *testing.T) {
	subtitle := fixture(t, "opensubtitles_download_harbor.srt")
	var origin string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/subtitles":
			_, _ = w.Write(fixture(t, "opensubtitles_search_harbor.json"))
		case r.URL.Path == "/api/v1/download":
			_, _ = w.Write([]byte(strings.Replace(string(fixture(t, "opensubtitles_download_harbor.json")), "https://www.opensubtitles.com", origin, 1)))
		default:
			_, _ = w.Write(subtitle)
		}
	}))
	t.Cleanup(server.Close)
	origin = server.URL

	db, err := database.New(config.DatabaseConfig{Path: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	mediaPath := filepath.Join(t.TempDir(), "Harbor.Light.2001.1080p.BluRay.x264.AAC5.1-GROUP.mkv")
	if err = os.WriteFile(mediaPath, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO movies (tmdb_id,title,year) VALUES (4242,'Harbor Light',2001)`); err != nil {
		t.Fatal(err)
	}
	var movieID int64
	if err = db.QueryRow(`SELECT id FROM movies WHERE tmdb_id=4242`).Scan(&movieID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_intents (media_type,external_key,title,year,state,created_at,updated_at) VALUES ('movie','tmdb:4242','Harbor Light',2001,'intent_fulfilled','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var intentID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_intents WHERE external_key='tmdb:4242'`).Scan(&intentID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO fulfillment_verified_media_files (intent_id,path,size_bytes,kind,verified_at,content_digest) VALUES (?,?,0,'movie','2026-01-01T00:00:00Z','version-a')`, intentID, mediaPath); err != nil {
		t.Fatal(err)
	}
	var mediaID int64
	if err = db.QueryRow(`SELECT id FROM fulfillment_verified_media_files WHERE intent_id=?`, intentID).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(db.DB)
	service := NewService(repo)
	profile := SubtitleProfile{Name: "English", Enabled: true, Monitored: true, Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}, EmbeddedPolicy: EmbeddedAllowed}
	if err = repo.CreateProfile(&profile); err != nil {
		t.Fatal(err)
	}
	if err = repo.AssignProfile(&ProfileAssignment{OwnerKind: "movie", OwnerID: movieID, ProfileID: profile.ID, Monitored: true}); err != nil {
		t.Fatal(err)
	}
	providerConfig := ProviderConfig{Name: "OpenSubtitles", Kind: "opensubtitles", BaseURL: "https://api.opensubtitles.com", Enabled: true}
	if err = service.SaveProvider(&providerConfig); err != nil {
		t.Fatal(err)
	}
	service.AttachProvider(providerConfig.ID, &OpenSubtitles{BaseURL: server.URL, APIKey: "test-key", Client: server.Client()})

	results, err := service.Search(context.Background(), mediaID, providerConfig.ID, profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	var downloadable Candidate
	for _, result := range results {
		if !result.Rejected && result.Confidence == "high" {
			downloadable = result.Candidate
			break
		}
	}
	if downloadable.ID == 0 {
		t.Fatalf("no downloadable candidate from the fixture payload: %+v", results)
	}
	path, err := service.Download(context.Background(), mediaID, downloadable.ID)
	if err != nil {
		t.Fatalf("a listed high-confidence candidate must download: %v", err)
	}
	if got, readErr := os.ReadFile(path); readErr != nil || string(got) != string(subtitle) {
		t.Fatalf("imported file wrong: %v %q", readErr, got)
	}
}

func TestMovieHashMatchScoresAsHashMatch(t *testing.T) {
	provider := fixtureProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("moviehash") != "8e245d9679d31e12" {
			t.Errorf("moviehash not sent: %v", r.URL.Query())
		}
		_, _ = w.Write(fixture(t, "opensubtitles_search_harbor.json"))
	})
	media := Media{Title: "Harbor Light", Year: 2001, MovieHash: "8e245d9679d31e12", Path: "/movies/Harbor Light (2001)/Harbor.Light.2001.1080p.BluRay.x264.AAC5.1-GROUP.mkv"}
	profile := SubtitleProfile{Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}}
	results, err := (&Monitor{Provider: provider}).Search(context.Background(), media, profile)
	if err != nil {
		t.Fatal(err)
	}
	if results[0].Rejected || !hasReason(results[0], "media hash matches") {
		t.Fatalf("the hash-matched candidate must score as a hash match: %+v", results[0])
	}
	for _, result := range results[1:] {
		for _, reason := range result.Reasons {
			if reason == "media hash matches" {
				t.Fatalf("a candidate without moviehash_match must not claim a hash match: %+v", result)
			}
		}
	}
}

func TestMatchAcceptsFixturePayloadForProductionShapedMedia(t *testing.T) {
	provider := fixtureProvider(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(fixture(t, "opensubtitles_search_harbor.json"))
	})
	media := Media{Path: "/hostdata/downloads/Harbor Light 2001 BluRay 1080p.H264 Ita Eng AC3 5.1 Sub Ita Eng.mkv"}
	profile := SubtitleProfile{Languages: []Language{{Code: "en"}}, Kinds: []TrackKind{TrackFull}}
	results, err := (&Monitor{Provider: provider}).Search(context.Background(), media, profile)
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range results {
		if result.Confidence == "high" && !result.Rejected {
			return
		}
	}
	t.Fatalf("media without stored title or year produced no downloadable candidate: %+v", results)
}

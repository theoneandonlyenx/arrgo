package fulfillment

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

func newIdentityFixture(t *testing.T, title string, year int, release string) (*Repository, *ContentVerifier, *verificationClient, string, *DownloadAttempt) {
	t.Helper()
	repo, _, _, _, verifier, client, root, attempt := newVerificationFixture(t)
	intent, err := repo.GetIntent(attempt.IntentID)
	if err != nil {
		t.Fatal(err)
	}
	intent.Title, intent.Year = title, year
	if err := repo.UpdateIntent(intent); err != nil {
		t.Fatal(err)
	}
	candidate, err := repo.GetCandidate(attempt.CandidateID)
	if err != nil {
		t.Fatal(err)
	}
	candidate.Title = release
	if err := repo.UpdateCandidate(candidate); err != nil {
		t.Fatal(err)
	}
	return repo, verifier, client, root, attempt
}

func writeTorrentFiles(t *testing.T, client *verificationClient, root string, sizes map[string]int) {
	t.Helper()
	client.files = nil
	for name, size := range sizes {
		if err := os.WriteFile(filepath.Join(root, name), []byte(strings.Repeat("x", size)), 0o644); err != nil {
			t.Fatal(err)
		}
		client.files = append(client.files, downloader.FileInfo{Name: name, Size: int64(size), Progress: 1, IsSeed: true})
	}
}

func verifyOnce(t *testing.T, repo *Repository, verifier *ContentVerifier, attempt *DownloadAttempt) *VerificationResult {
	t.Helper()
	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	result, err := repo.LatestVerificationResult(attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestContentVerifierAcceptsAlternativeTitleFromTarget(t *testing.T) {
	repo, verifier, client, root, attempt := newIdentityFixture(t, "Spirited Away", 2001, "Sen.to.Chihiro.no.Kamikakushi.2001.1080p.BluRay.x264-GRP")
	writeTorrentFiles(t, client, root, map[string]int{"Sen.to.Chihiro.no.Kamikakushi.2001.1080p.BluRay.x264-GRP.mkv": 64})
	if result := verifyOnce(t, repo, verifier, attempt); result.Status != "movie_candidate_metadata_missing" {
		t.Fatalf("without alias status = %q", result.Status)
	}

	repo, verifier, client, root, attempt = newIdentityFixture(t, "Spirited Away", 2001, "Sen.to.Chihiro.no.Kamikakushi.2001.1080p.BluRay.x264-GRP")
	verifier.SetTargetResolver(func(_ context.Context, _ *Intent, target *indexer.Target) error {
		target.Titles = append(target.Titles, "Sen to Chihiro no Kamikakushi")
		return nil
	})
	writeTorrentFiles(t, client, root, map[string]int{"Sen.to.Chihiro.no.Kamikakushi.2001.1080p.BluRay.x264-GRP.mkv": 64})
	if result := verifyOnce(t, repo, verifier, attempt); result.Status != "stable_observation" {
		t.Fatalf("alias status = %q reason = %q", result.Status, result.Reason)
	}
}

func TestContentVerifierAcceptsCJKTitledMovie(t *testing.T) {
	repo, verifier, client, root, attempt := newIdentityFixture(t, "千と千尋の神隠し", 2001, "千と千尋の神隠し.2001.1080p.BluRay.x264-GRP")
	writeTorrentFiles(t, client, root, map[string]int{"千と千尋の神隠し.2001.1080p.BluRay.x264-GRP.mkv": 64})
	if result := verifyOnce(t, repo, verifier, attempt); result.Status != "stable_observation" {
		t.Fatalf("status = %q reason = %q", result.Status, result.Reason)
	}
}

func TestContentVerifierRejectsWrongMovieFile(t *testing.T) {
	repo, verifier, client, root, attempt := newIdentityFixture(t, "Test Movie", 2026, "Test.Movie.2026.1080p.WEB-DL.x264-GRP")
	writeTorrentFiles(t, client, root, map[string]int{"Other.Movie.2019.1080p.WEB-DL.x264-GRP.mkv": 64})
	if result := verifyOnce(t, repo, verifier, attempt); result.Status != "no_valid_media_file" {
		t.Fatalf("status = %q", result.Status)
	}
}

func TestContentVerifierAcceptsSingleDominantObfuscatedFile(t *testing.T) {
	repo, verifier, client, root, attempt := newIdentityFixture(t, "Test Movie", 2026, "Test.Movie.2026.1080p.WEB-DL.x264-GRP")
	writeTorrentFiles(t, client, root, map[string]int{"a8f3k2q9.mkv": 300, "b7d1.mkv": 100})
	if result := verifyOnce(t, repo, verifier, attempt); result.Status != "stable_observation" || filepath.Base(result.Path) != "a8f3k2q9.mkv" {
		t.Fatalf("dominant result = %#v", result)
	}

	repo, verifier, client, root, attempt = newIdentityFixture(t, "Test Movie", 2026, "Test.Movie.2026.1080p.WEB-DL.x264-GRP")
	writeTorrentFiles(t, client, root, map[string]int{"a8f3k2q9.mkv": 200, "b7d1x4z0.mkv": 200})
	if result := verifyOnce(t, repo, verifier, attempt); result.Status != "ambiguous_movie_content" {
		t.Fatalf("similar-sized status = %q", result.Status)
	}
}

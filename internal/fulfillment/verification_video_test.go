package fulfillment

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

type stubVideoProbe struct {
	byPath map[string]VideoInfo
	info   VideoInfo
	err    error
}

func (p stubVideoProbe) ProbeVideo(_ context.Context, path string) (VideoInfo, error) {
	if info, ok := p.byPath[filepath.Base(path)]; ok {
		return info, p.err
	}
	return p.info, p.err
}

func staticCodecPolicy(policy CodecPolicy) func(*Intent) (CodecPolicy, error) {
	return func(*Intent) (CodecPolicy, error) { return policy, nil }
}

func writeMovieFile(t *testing.T, client *verificationClient) {
	t.Helper()
	path := filepath.Join(client.torrent.ContentPath, "Test.Movie.2026.mkv")
	if err := os.WriteFile(path, []byte("verified media"), 0o644); err != nil {
		t.Fatal(err)
	}
	client.files = []downloader.FileInfo{{Name: filepath.Base(path), Size: int64(len("verified media")), Progress: 1, IsSeed: true}}
}

func TestContentVerifierRejectsIncompatibleVideoAndBlacklistsRelease(t *testing.T) {
	cases := []struct {
		name   string
		info   VideoInfo
		policy CodecPolicy
	}{
		{"hevc outside allowed codecs", VideoInfo{Codec: "hevc", BitDepth: 8, Known: true}, CodecPolicy{AllowedCodecs: []string{"x264"}}},
		{"10-bit h264 with 10-bit blocked", VideoInfo{Codec: "h264", BitDepth: 10, Known: true}, CodecPolicy{AllowedCodecs: []string{"x264"}, Block10Bit: true}},
		{"blocked codec", VideoInfo{Codec: "hevc", BitDepth: 8, Known: true}, CodecPolicy{BlockedCodecs: []string{"x265"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, _, clock, verifier, client, attempt := newReverifyFixture(t)
			writeMovieFile(t, client)
			verifier.SetVideoProbe(stubVideoProbe{info: tc.info})
			verifier.SetCodecPolicy(staticCodecPolicy(tc.policy))
			var scheduled []int64
			verifier.SetRetryScheduler(func(id int64) error { scheduled = append(scheduled, id); return nil })
			if entry, err := repo.NextEligibleReplacementCandidate(attempt.IntentID, clock.Now()); err != nil || entry.InfoHash != reverifyHash {
				t.Fatalf("eligible before verification = %#v, %v", entry, err)
			}

			if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
				t.Fatal(err)
			}
			result, err := repo.LatestVerificationResult(attempt.ID)
			if err != nil || result.Status != "incompatible_video" {
				t.Fatalf("result = %#v, %v", result, err)
			}
			var evidence struct {
				Codec    string `json:"codec"`
				BitDepth int    `json:"bitDepth"`
			}
			if err := json.Unmarshal(result.Evidence, &evidence); err != nil || evidence.Codec != tc.info.Codec || evidence.BitDepth != tc.info.BitDepth {
				t.Fatalf("evidence = %s, %v", result.Evidence, err)
			}
			if got, _ := repo.GetAttempt(attempt.ID); got.State != AttemptFailed {
				t.Fatalf("attempt state = %s", got.State)
			}
			rule, err := repo.GetReleaseBlacklistByOriginatingAttempt(attempt.ID)
			if err != nil || rule.CanonicalHash != reverifyHash || rule.ClassificationReason != "verification_failed:incompatible_video" {
				t.Fatalf("blacklist = %#v, %v", rule, err)
			}
			if entry, err := repo.NextEligibleReplacementCandidate(attempt.IntentID, clock.Now()); !errors.Is(err, ErrNotFound) {
				t.Fatalf("blacklisted release still eligible: %#v, %v", entry, err)
			}
			if attempts, _ := repo.ListAttemptsByIntent(attempt.IntentID); len(attempts) != 1 {
				t.Fatalf("attempts = %d, want no re-verify successor", len(attempts))
			}
			if len(scheduled) != 1 || scheduled[0] != attempt.IntentID {
				t.Fatalf("retry scheduled = %#v", scheduled)
			}
		})
	}
}

func TestContentVerifierAcceptsCompatibleOrUnknownVideo(t *testing.T) {
	policy := CodecPolicy{AllowedCodecs: []string{"x264"}, Block10Bit: true}
	cases := []struct {
		name  string
		probe stubVideoProbe
	}{
		{"allowed 8-bit h264", stubVideoProbe{info: VideoInfo{Codec: "h264", BitDepth: 8, Known: true}}},
		{"unknown result", stubVideoProbe{info: VideoInfo{}}},
		{"probe failure", stubVideoProbe{err: errors.New("ffprobe failed")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, _, _, _, verifier, client, _, attempt := newVerificationFixture(t)
			writeMovieFile(t, client)
			verifier.SetVideoProbe(tc.probe)
			verifier.SetCodecPolicy(staticCodecPolicy(policy))

			if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
				t.Fatal(err)
			}
			if result, err := repo.LatestVerificationResult(attempt.ID); err != nil || result.Status != "stable_observation" {
				t.Fatalf("result = %#v, %v", result, err)
			}
		})
	}
}

func TestContentVerifierProbesEveryVerifiedTVFile(t *testing.T) {
	repo, _, _, _, verifier, client, root, attempt := newVerificationFixtureFor(t, MediaTypeEpisode)
	verifier.SetRetryScheduler(func(int64) error { return nil })
	for _, name := range []string{"Test.Show.S01E01.mkv", "Test.Show.S01E02.mkv"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("verified media"), 0o644); err != nil {
			t.Fatal(err)
		}
		client.files = append(client.files, downloader.FileInfo{Name: name, Size: int64(len("verified media")), Progress: 1, IsSeed: true})
	}
	verifier.SetEpisodeProvider(&stubTVProvider{eps: []parser.EpisodeDescriptor{stubEpisode{1, 1}, stubEpisode{1, 2}}})
	verifier.SetVideoProbe(stubVideoProbe{info: VideoInfo{Codec: "h264", BitDepth: 8, Known: true}, byPath: map[string]VideoInfo{"Test.Show.S01E02.mkv": {Codec: "hevc", BitDepth: 10, Known: true}}})
	verifier.SetCodecPolicy(staticCodecPolicy(CodecPolicy{AllowedCodecs: []string{"x264"}}))

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	if result, err := repo.LatestVerificationResult(attempt.ID); err != nil || result.Status != "incompatible_video" {
		t.Fatalf("result = %#v, %v", result, err)
	}
	if blocked, err := repo.IsHashBlacklisted(attempt.IntentID, attempt.InfoHash, verifier.clock.Now()); err != nil || !blocked {
		t.Fatalf("blacklisted = %v, %v", blocked, err)
	}
}

func TestContentVerifierBlacklistsContentFailureWithoutReverify(t *testing.T) {
	repo, _, _, _, verifier, client, root, attempt := newVerificationFixture(t)
	verifier.SetRetryScheduler(func(int64) error { return nil })
	if err := os.WriteFile(filepath.Join(root, "Other.Film.2019.mkv"), []byte("verified media"), 0o644); err != nil {
		t.Fatal(err)
	}
	client.files = []downloader.FileInfo{{Name: "Other.Film.2019.mkv", Size: int64(len("verified media")), Progress: 1, IsSeed: true}}

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	rule, err := repo.GetReleaseBlacklistByOriginatingAttempt(attempt.ID)
	if err != nil || rule.ClassificationReason != "verification_failed:no_valid_media_file" {
		t.Fatalf("blacklist = %#v, %v", rule, err)
	}
}

func TestContentVerifierBlacklistsOnlyAfterReverifyBudget(t *testing.T) {
	repo, _, clock, verifier, client, attempt := newReverifyFixture(t)
	var scheduled []int64
	verifier.SetRetryScheduler(func(id int64) error { scheduled = append(scheduled, id); return nil })
	client.files = []downloader.FileInfo{{Name: "../Test.Movie.2026.mkv", Size: 10, Progress: 1, IsSeed: true}}

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	if blocked, _ := repo.IsHashBlacklisted(attempt.IntentID, reverifyHash, clock.Now()); blocked {
		t.Fatal("release blacklisted although a re-verify successor was created")
	}
	attempts, err := repo.ListAttemptsByIntent(attempt.IntentID)
	if err != nil || len(attempts) != 2 {
		t.Fatalf("attempts = %d, %v", len(attempts), err)
	}
	successor := attempts[1]
	if ok, err := repo.CompareAndSwapAttemptState(successor.ID, string(successor.State), string(AttemptVerifying), ReasonAttemptVerificationStarted, successor.PolicyVersion+1); err != nil || !ok {
		t.Fatalf("advance successor: %v, %v", ok, err)
	}

	if err := verifier.Verify(context.Background(), successor.ID, nil); err != nil {
		t.Fatal(err)
	}
	rule, err := repo.GetReleaseBlacklistByOriginatingAttempt(successor.ID)
	if err != nil || rule.ClassificationReason != "verification_failed:no_valid_media_file" {
		t.Fatalf("blacklist = %#v, %v", rule, err)
	}
	if attempts, _ := repo.ListAttemptsByIntent(attempt.IntentID); len(attempts) != 2 {
		t.Fatalf("attempts = %d, want no second re-verify successor", len(attempts))
	}
	if len(scheduled) != 1 || scheduled[0] != attempt.IntentID {
		t.Fatalf("retry scheduled = %#v", scheduled)
	}
}

func TestContentVerifierRecoveryKeepsLiveAttemptWhenFailedReleaseBlacklisted(t *testing.T) {
	repo, _, verifier, _, intentID := newReverifyStuckFixture(t, 1)
	attempts, err := repo.ListAttemptsByIntent(intentID)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifier.blacklistFailedRelease(repo, attempts[0], "incompatible_video"); err != nil {
		t.Fatal(err)
	}
	const replacementHash = "b1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"
	active := &DownloadAttempt{IntentID: intentID, CandidateID: 1, AttemptNumber: 2, InfoHash: replacementHash, DownloaderHash: replacementHash, State: AttemptQueued, Reason: ReasonAttemptAddSucceeded, PolicyVersion: 1}
	if err := repo.CreateAttempt(active); err != nil {
		t.Fatal(err)
	}

	recovered, err := verifier.RecoverCompletedVerificationFailures(context.Background(), map[string]downloader.Torrent{
		reverifyHash:    {Hash: reverifyHash, State: downloader.StateSeeding, Progress: 1},
		replacementHash: {Hash: replacementHash, State: downloader.StateDownloading, Progress: 0.01},
	})
	if err != nil || recovered != 0 {
		t.Fatalf("recovered = %d, %v", recovered, err)
	}
	if got, _ := repo.GetAttempt(active.ID); got.State != AttemptQueued {
		t.Fatalf("live attempt = %s, want untouched", got.State)
	}
}

func TestContentVerifierCodecVocabulary(t *testing.T) {
	cases := []struct {
		name   string
		codec  string
		policy CodecPolicy
		status string
	}{
		{"mpeg4 allowed as XviD", "mpeg4", CodecPolicy{AllowedCodecs: []string{"x264", "XviD"}}, "stable_observation"},
		{"mpeg4 blocked as XviD", "mpeg4", CodecPolicy{BlockedCodecs: []string{"XviD"}}, "incompatible_video"},
		{"mpeg4 outside allowed", "mpeg4", CodecPolicy{AllowedCodecs: []string{"x264"}}, "incompatible_video"},
		{"unmapped codec is unknown", "prores", CodecPolicy{AllowedCodecs: []string{"x264"}}, "stable_observation"},
		{"unmapped codec blocked by raw name", "prores", CodecPolicy{BlockedCodecs: []string{"ProRes"}}, "incompatible_video"},
		{"mpeg2video allowed as MPEG2", "mpeg2video", CodecPolicy{AllowedCodecs: []string{"MPEG2"}}, "stable_observation"},
		{"vc1 allowed as VC1", "vc1", CodecPolicy{AllowedCodecs: []string{"VC1"}}, "stable_observation"},
		{"h264 allowed as h264", "h264", CodecPolicy{AllowedCodecs: []string{"h264"}}, "stable_observation"},
		{"h264 allowed as padded AVC", "h264", CodecPolicy{AllowedCodecs: []string{" AVC "}}, "stable_observation"},
		{"h264 allowed as H.264", "h264", CodecPolicy{AllowedCodecs: []string{"H.264"}}, "stable_observation"},
		{"h264 allowed as padded x264", "h264", CodecPolicy{AllowedCodecs: []string{" x264 "}}, "stable_observation"},
		{"hevc blocked as h265", "hevc", CodecPolicy{BlockedCodecs: []string{"h265"}}, "incompatible_video"},
		{"hevc outside allowed h.264", "hevc", CodecPolicy{AllowedCodecs: []string{"h.264"}}, "incompatible_video"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, _, _, _, verifier, client, _, attempt := newVerificationFixture(t)
			verifier.SetRetryScheduler(func(int64) error { return nil })
			writeMovieFile(t, client)
			verifier.SetVideoProbe(stubVideoProbe{info: VideoInfo{Codec: tc.codec, BitDepth: 8, Known: true}})
			verifier.SetCodecPolicy(staticCodecPolicy(tc.policy))

			if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
				t.Fatal(err)
			}
			if result, err := repo.LatestVerificationResult(attempt.ID); err != nil || result.Status != tc.status {
				t.Fatalf("result = %#v, %v, want %s", result, err, tc.status)
			}
		})
	}
}

type flakyInspectClient struct {
	*verificationClient
	calls    int
	failFrom int
}

func (c *flakyInspectClient) Inspect(ctx context.Context, hash string) (*downloader.Torrent, error) {
	c.calls++
	if c.failFrom > 0 && c.calls >= c.failFrom {
		return nil, errors.New("downloader down")
	}
	return c.verificationClient.Inspect(ctx, hash)
}

func TestContentVerifierReverifyInspectFailureDoesNotBlacklist(t *testing.T) {
	repo, engine, clock, base, client, attempt := newReverifyFixture(t)
	flaky := &flakyInspectClient{verificationClient: client, failFrom: 2}
	verifier, err := NewContentVerifier(repo, engine, flaky, clock, base.policy)
	if err != nil {
		t.Fatal(err)
	}
	var scheduled []int64
	verifier.SetRetryScheduler(func(id int64) error { scheduled = append(scheduled, id); return nil })
	client.files = []downloader.FileInfo{{Name: "../Test.Movie.2026.mkv", Size: 10, Progress: 1, IsSeed: true}}

	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	if rule, err := repo.GetReleaseBlacklistByOriginatingAttempt(attempt.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("blacklist after inspect failure = %#v, %v", rule, err)
	}
	if len(scheduled) != 1 {
		t.Fatalf("retry scheduled = %#v", scheduled)
	}

	flaky.failFrom = 0
	recovered, err := verifier.RecoverCompletedVerificationFailures(context.Background(), map[string]downloader.Torrent{reverifyHash: client.torrent})
	if err != nil || recovered != 1 {
		t.Fatalf("recovered = %d, %v", recovered, err)
	}
	if attempts, _ := repo.ListAttemptsByIntent(attempt.IntentID); len(attempts) != 2 || attempts[1].State != AttemptQueued {
		t.Fatalf("attempts = %#v, want re-verify successor", attempts)
	}
}

func TestContentVerifierReplayedRejectionKeepsOneBlacklistRow(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(t *testing.T, verifier *ContentVerifier, client *verificationClient, root string)
	}{
		{"incompatible video", func(t *testing.T, verifier *ContentVerifier, client *verificationClient, root string) {
			writeMovieFile(t, client)
			verifier.SetVideoProbe(stubVideoProbe{info: VideoInfo{Codec: "hevc", BitDepth: 8, Known: true}})
			verifier.SetCodecPolicy(staticCodecPolicy(CodecPolicy{AllowedCodecs: []string{"x264"}}))
		}},
		{"no valid media file", func(t *testing.T, verifier *ContentVerifier, client *verificationClient, root string) {
			if err := os.WriteFile(filepath.Join(root, "Other.Film.2019.mkv"), []byte("verified media"), 0o644); err != nil {
				t.Fatal(err)
			}
			client.files = []downloader.FileInfo{{Name: "Other.Film.2019.mkv", Size: int64(len("verified media")), Progress: 1, IsSeed: true}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, _, _, _, verifier, client, root, attempt := newVerificationFixture(t)
			verifier.SetRetryScheduler(func(int64) error { return nil })
			tc.prepare(t, verifier, client, root)

			for delivery := 1; delivery <= 2; delivery++ {
				if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
					t.Fatalf("delivery %d: %v", delivery, err)
				}
			}
			var rows int
			if err := repo.exec().QueryRow(`SELECT COUNT(*) FROM fulfillment_release_blacklists WHERE intent_id=?`, attempt.IntentID).Scan(&rows); err != nil || rows != 1 {
				t.Fatalf("blacklist rows = %d, %v", rows, err)
			}
		})
	}
}

func TestReconcilerRemovesVerificationBlacklistedTorrent(t *testing.T) {
	repo, engine, clock, verifier, client, attempt := newReverifyFixture(t)
	verifier.SetRetryScheduler(func(int64) error { return nil })
	writeMovieFile(t, client)
	verifier.SetVideoProbe(stubVideoProbe{info: VideoInfo{Codec: "hevc", BitDepth: 8, Known: true}})
	verifier.SetCodecPolicy(staticCodecPolicy(CodecPolicy{AllowedCodecs: []string{"x264"}}))
	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	reconciler, err := NewDownloaderReconciler(repo, engine, client, clock, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	if err := reconciler.removeManuallyResumedBlacklisted(context.Background(), map[string]downloader.Torrent{reverifyHash: client.torrent}); err != nil {
		t.Fatalf("reconcile pass: %v", err)
	}
	if len(client.removed) != 1 || client.removed[0] != reverifyHash {
		t.Fatalf("removed = %#v", client.removed)
	}
}

func TestReconcilerKeepsBlacklistedTorrentActiveForAnotherIntent(t *testing.T) {
	repo, engine, clock, verifier, client, attempt := newReverifyFixture(t)
	verifier.SetRetryScheduler(func(int64) error { return nil })
	writeMovieFile(t, client)
	verifier.SetVideoProbe(stubVideoProbe{info: VideoInfo{Codec: "hevc", BitDepth: 8, Known: true}})
	verifier.SetCodecPolicy(staticCodecPolicy(CodecPolicy{AllowedCodecs: []string{"x264"}}))
	if err := verifier.Verify(context.Background(), attempt.ID, nil); err != nil {
		t.Fatal(err)
	}
	other := newIntent(MediaTypeMovie, "shared-pack")
	other.State = IntentAttempting
	if err := repo.CreateIntent(other); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateAttempt(&DownloadAttempt{IntentID: other.ID, AttemptNumber: 1, InfoHash: reverifyHash, DownloaderHash: reverifyHash, State: AttemptActive, Reason: ReasonAttemptObservedActive, PolicyVersion: 1}); err != nil {
		t.Fatal(err)
	}
	reconciler, err := NewDownloaderReconciler(repo, engine, client, clock, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	if err := reconciler.removeManuallyResumedBlacklisted(context.Background(), map[string]downloader.Torrent{reverifyHash: client.torrent}); err != nil {
		t.Fatalf("reconcile pass: %v", err)
	}
	if len(client.removed) != 0 {
		t.Fatalf("removed another intent's live torrent: %#v", client.removed)
	}
}

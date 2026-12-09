package fulfillment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/downloader"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
)

// VerificationPolicy is deliberately narrow: successful verification proves
// only safe, stable downloaded content.
type VerificationPolicy struct {
	Version           int
	MinimumBytes      int64
	AllowedExtensions []string
	StabilityDelay    time.Duration
	ProbeEnabled      bool
	// MinimumConfidence gates TV episode-file mapping; below this a file is
	// never verified (default 0.6).
	MinimumConfidence float64
}

// VideoInfo is the probed video stream of one media file. Known is false when
// the probe could not establish it.
type VideoInfo struct {
	Codec    string
	BitDepth int
	Known    bool
}

type VideoProbe interface {
	ProbeVideo(ctx context.Context, path string) (VideoInfo, error)
}

// CodecPolicy is the quality profile's playable-video constraint for an intent.
type CodecPolicy struct {
	AllowedCodecs []string
	BlockedCodecs []string
	Block10Bit    bool
}

func DefaultVerificationPolicy() VerificationPolicy {
	return VerificationPolicy{Version: 1, MinimumBytes: 10 * 1024 * 1024,
		AllowedExtensions: []string{".mkv", ".mp4", ".avi", ".m4v", ".webm"}, StabilityDelay: time.Minute, MinimumConfidence: 0.6}
}

func (p VerificationPolicy) validate() error {
	if p.Version < 1 || p.MinimumBytes < 1 || p.StabilityDelay <= 0 {
		return fmt.Errorf("invalid verification policy")
	}
	if len(p.AllowedExtensions) == 0 {
		return fmt.Errorf("verification policy requires media extensions")
	}
	return nil
}

// EpisodeMetadataProvider returns only wanted-episode descriptors, so a file
// mapping to a non-wanted episode can never be verified.
type EpisodeMetadataProvider interface {
	EpisodesFor(intent *Intent) ([]parser.EpisodeDescriptor, error)
}

// ContentVerifier rechecks a completed torrent at the downloader boundary and
// records each filesystem decision durably.
type ContentVerifier struct {
	repo      *Repository
	engine    *Engine
	client    downloader.Client
	clock     Clock
	policy    VerificationPolicy
	scheduler *Scheduler
	importer  *Importer
	provider  EpisodeMetadataProvider
	video     VideoProbe
	codecs    func(intent *Intent) (CodecPolicy, error)
	target    TargetResolver
	// retryScheduler restarts automation after a terminal verification
	// rejection: without it the parent intent is never recovered.
	retryScheduler func(intentID int64) error
}

// SetVideoProbe enables the codec check against the intent's codec policy.
func (v *ContentVerifier) SetVideoProbe(probe VideoProbe) { v.video = probe }

func (v *ContentVerifier) SetCodecPolicy(f func(intent *Intent) (CodecPolicy, error)) { v.codecs = f }

func (v *ContentVerifier) SetTargetResolver(f TargetResolver) { v.target = f }

// SetEpisodeProvider enables the TV verification path for non-movie intents.
func (v *ContentVerifier) SetEpisodeProvider(provider EpisodeMetadataProvider) { v.provider = provider }

// SetImporter queues imports only after the verified transition commits.
func (v *ContentVerifier) SetImporter(importer *Importer) { v.importer = importer }

func NewContentVerifier(repo *Repository, engine *Engine, client downloader.Client, clock Clock, policy VerificationPolicy) (*ContentVerifier, error) {
	if repo == nil || engine == nil || client == nil || clock == nil {
		return nil, fmt.Errorf("new content verifier: repository, engine, downloader, and clock are required")
	}
	if err := policy.validate(); err != nil {
		return nil, err
	}
	return &ContentVerifier{repo: repo, engine: engine, client: client, clock: clock, policy: policy}, nil
}

func (v *ContentVerifier) Register(s *Scheduler) error {
	if s == nil {
		return fmt.Errorf("register content verifier: scheduler is required")
	}
	v.scheduler = s
	s.RegisterHandler(WorkKindContentVerification, v.handle)
	attempts, err := v.repo.ListAttemptsNeedingVerification()
	if err != nil {
		return err
	}
	for _, attempt := range attempts {
		if err := v.Schedule(attempt); err != nil && !errors.Is(err, ErrDuplicate) {
			return err
		}
	}
	return nil
}

// Schedule is idempotent through the scheduler's active (kind,intent) key.
func (v *ContentVerifier) Schedule(attempt *DownloadAttempt) error {
	if v.scheduler == nil {
		return fmt.Errorf("schedule verification: verifier is not registered")
	}
	_, err := v.scheduler.Enqueue(WorkKindContentVerification, attempt.IntentID, []byte(fmt.Sprintf("%d", attempt.ID)), v.clock.Now(), 0)
	return err
}

func (v *ContentVerifier) handle(ctx context.Context, item *WorkItem) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	attempts, err := v.repo.ListAttemptsByIntent(item.IntentID)
	if err != nil {
		return err
	}
	for _, attempt := range attempts {
		if attempt.State == AttemptAwaitingVerification || attempt.State == AttemptVerifying {
			return v.Verify(ctx, attempt.ID, item)
		}
	}
	return nil
}

// Verify performs one durable observation. A first valid observation is never
// enough: it is persisted then the same work is rescheduled for confirmation.
func (v *ContentVerifier) Verify(ctx context.Context, attemptID int64, item *WorkItem) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	attempt, err := v.repo.GetAttempt(attemptID)
	if err != nil {
		return err
	}
	if attempt.State == AttemptAwaitingVerification {
		if _, _, err := v.engine.applyAttemptTransitionWith(TransitionCommand{EntityID: attempt.ID, To: AttemptVerifying.State(), Reason: ReasonAttemptVerificationStarted, Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("verification-start:%d", attempt.ID)}, func(tx *Repository) error {
			return v.advanceIntentToVerifying(tx, attempt.IntentID, attempt.ID)
		}); err != nil {
			return err
		}
	}
	intent, err := v.repo.GetIntent(attempt.IntentID)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var candidate *ReleaseCandidate
	var target *indexer.Target
	if intent.MediaType == MediaTypeMovie {
		target, err = intentTarget(ctx, intent, v.target)
		if err != nil {
			return err
		}
		if attempt.CandidateID == 0 {
			return v.reject(ctx, attempt, "movie_candidate_metadata_missing", "movie candidate metadata is missing", nil, item, true)
		}
		candidate, err = v.repo.GetCandidate(attempt.CandidateID)
		if errors.Is(err, ErrNotFound) {
			return v.reject(ctx, attempt, "movie_candidate_metadata_missing", "movie candidate metadata does not match intent", nil, item, true)
		}
		if err != nil {
			return err
		}
		if candidate == nil || strings.TrimSpace(candidate.Title) == "" || !matchesMovieTarget(*target, candidateProvenance(candidate)) {
			return v.reject(ctx, attempt, "movie_candidate_metadata_missing", "movie candidate metadata does not match intent", nil, item, true)
		}
	}
	torrent, err := v.client.Inspect(ctx, attempt.DownloaderHash)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return context.Canceled
		}
		if downloader.KindOf(err) == downloader.ErrKindNotFound {
			return v.reject(ctx, attempt, "downloader_not_complete", "torrent not found", nil, item, true)
		}
		return v.reject(ctx, attempt, "downloader_unavailable", "downloader inspect failed", nil, item, false)
	}
	if torrent != nil && torrent.IsSettling() && canonicalOrLegacyHash(torrent.Hash) == canonicalOrLegacyHash(attempt.DownloaderHash) {
		return v.reject(ctx, attempt, "downloader_settling", "torrent files are moving or rechecking", nil, item, false)
	}
	if torrent == nil || !torrent.IsComplete() || canonicalOrLegacyHash(torrent.Hash) != canonicalOrLegacyHash(attempt.DownloaderHash) {
		return v.reject(ctx, attempt, "downloader_not_complete", "torrent missing, changed, or incomplete", nil, item, true)
	}
	files, err := v.client.GetFiles(ctx, attempt.DownloaderHash)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return context.Canceled
		}
		return v.reject(ctx, attempt, "downloader_files_unavailable", "downloader file list unavailable", nil, item, false)
	}
	candidates, reason, evidence := v.selectCandidates(intent, target, torrent, files)
	if reason != "" {
		return v.reject(ctx, attempt, reason, reason, evidence, item, true)
	}
	if intent.MediaType != MediaTypeMovie {
		return v.verifyTV(ctx, attempt, intent, candidates, evidence, item)
	}
	if rejected, err := v.rejectIncompatibleVideo(ctx, attempt, intent, []string{candidates[0].path}, item); rejected || err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	last, err := v.repo.LatestVerificationResult(attempt.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if last == nil || last.Status != "stable_observation" || !bytes.Equal(last.Evidence, evidence) {
		result := &VerificationResult{IntentID: attempt.IntentID, AttemptID: attempt.ID, Status: "stable_observation", Reason: "awaiting_second_stable_observation", Path: candidates[0].path, SizeBytes: candidates[0].size, Evidence: evidence, CreatedAt: v.clock.Now()}
		if err := v.repo.CreateVerificationResult(result); err != nil {
			return err
		}
		return v.deferWork(item)
	}
	result := &VerificationResult{IntentID: attempt.IntentID, AttemptID: attempt.ID, Status: "accepted", Reason: "content_verified", Path: candidates[0].path, SizeBytes: candidates[0].size, Evidence: evidence, CreatedAt: v.clock.Now()}
	_, _, err = v.engine.applyAttemptTransitionWith(TransitionCommand{EntityID: attempt.ID, To: AttemptVerified.State(), Reason: ReasonAttemptVerificationPassed, Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("verification-pass:%d:%d", attempt.ID, last.ID)}, func(tx *Repository) error {
		if err := tx.CreateVerificationResult(result); err != nil {
			return err
		}
		for _, candidate := range candidates {
			digest, err := contentDigest(candidate.path)
			if err != nil {
				return fmt.Errorf("verify movie content digest: %w", err)
			}
			if err := tx.CreateVerifiedMediaFile(&VerifiedMediaFile{IntentID: attempt.IntentID, AttemptID: attempt.ID, Path: candidate.path, SizeBytes: candidate.size, Kind: string(intent.MediaType), Confidence: 1, ContentDigest: digest, VerifiedAt: v.clock.Now()}); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && v.importer != nil {
		err = v.importer.Schedule(attempt)
	}
	return err
}

// verifyTV maps a completed torrent's files to wanted episodes and records one
// VerifiedMediaFile per physical file, claiming every episode it maps to.
// Unmapped, low-confidence, sample or extra files are never verified, so they
// cannot fabricate coverage. The attempt is verified only if an episode verified.
func (v *ContentVerifier) verifyTV(ctx context.Context, attempt *DownloadAttempt, intent *Intent, candidates []verifiedCandidate, evidence []byte, item *WorkItem) error {
	if v.provider == nil {
		return v.reject(ctx, attempt, "tv_verification_unavailable", "TV verification requires an episode metadata provider", nil, item, true)
	}
	descs, err := v.provider.EpisodesFor(intent)
	if err != nil {
		return v.reject(ctx, attempt, "tv_episode_metadata_unavailable", fmt.Sprintf("episode metadata unavailable: %v", err), nil, item, true)
	}
	paths := make([]string, 0, len(candidates))
	for _, c := range candidates {
		paths = append(paths, c.path)
	}
	mappings := parser.MapFiles(paths, descs)
	type tvFile struct {
		path       string
		size       int64
		showID     int
		episodes   []parser.EpisodeRef
		confidence float64
		warnings   []string
		digest     string
	}
	var verified []tvFile
	var rejected []string
	for _, m := range mappings {
		if len(m.Episodes) == 0 || m.Confidence < v.policy.MinimumConfidence {
			rejected = append(rejected, m.File)
			continue
		}
		var bad bool
		for _, w := range m.Warnings {
			if w == "sample_file" || w == "extra_file" {
				bad = true
				break
			}
		}
		if bad {
			rejected = append(rejected, m.File)
			continue
		}
		var size int64
		for _, c := range candidates {
			if c.path == m.File {
				size = c.size
				break
			}
		}
		digest, err := contentDigest(m.File)
		if err != nil {
			// Unreadable content is transient, not a verification outcome: retry
			// the observation instead of failing the torrent.
			return fmt.Errorf("verify tv content digest %s: %w", m.File, err)
		}
		verified = append(verified, tvFile{path: m.File, size: size, showID: showIDFromExternalKey(intent.ExternalKey), episodes: m.Episodes, confidence: m.Confidence, warnings: m.Warnings, digest: digest})
	}
	if len(verified) == 0 {
		return v.reject(ctx, attempt, "tv_no_verified_episodes", "no mapped episode files met the verification threshold", evidenceJSON(map[string]any{"rejected": rejected, "confidence": v.policy.MinimumConfidence}), item, true)
	}
	// The stable-observation evidence covers only files that will be committed,
	// with their full mapping, so a changed mapping between observations is
	// never accepted.
	ev := verificationEvidence{Root: evidenceRoot(evidence), ProbeEnabled: v.policy.ProbeEnabled, CoverageHandoff: true}
	for _, f := range verified {
		ev.Files = append(ev.Files, verificationFile{Path: f.path, SizeBytes: f.size, ShowTMDbID: f.showID, Episodes: f.episodes, Confidence: f.confidence, Warnings: f.warnings, ContentDigest: f.digest})
	}
	evidence = evidenceJSON(ev)
	verifiedPaths := make([]string, 0, len(verified))
	for _, f := range verified {
		verifiedPaths = append(verifiedPaths, f.path)
	}
	if rejected, err := v.rejectIncompatibleVideo(ctx, attempt, intent, verifiedPaths, item); rejected || err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	verifiedCandidates := make([]verifiedCandidate, 0, len(verified))
	for _, f := range verified {
		verifiedCandidates = append(verifiedCandidates, verifiedCandidate{path: f.path, size: f.size})
	}
	last, err := v.repo.LatestVerificationResult(attempt.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if last == nil || last.Status != "stable_observation" || !bytes.Equal(last.Evidence, evidence) {
		result := &VerificationResult{IntentID: attempt.IntentID, AttemptID: attempt.ID, Status: "stable_observation", Reason: "awaiting_second_stable_observation", Path: verifiedCandidates[0].path, SizeBytes: verifiedCandidates[0].size, Evidence: evidence, CreatedAt: v.clock.Now()}
		if err := v.repo.CreateVerificationResult(result); err != nil {
			return err
		}
		return v.deferWork(item)
	}
	result := &VerificationResult{IntentID: attempt.IntentID, AttemptID: attempt.ID, Status: "accepted", Reason: "content_verified", Path: verifiedCandidates[0].path, SizeBytes: verifiedCandidates[0].size, Evidence: evidence, CreatedAt: v.clock.Now()}
	_, _, err = v.engine.applyAttemptTransitionWith(TransitionCommand{EntityID: attempt.ID, To: AttemptVerified.State(), Reason: ReasonAttemptVerificationPassed, Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("verification-pass:%d:%d", attempt.ID, last.ID)}, func(tx *Repository) error {
		if err := tx.CreateVerificationResult(result); err != nil {
			return err
		}
		for _, f := range verified {
			if err := tx.CreateVerifiedMediaFile(&VerifiedMediaFile{IntentID: attempt.IntentID, AttemptID: attempt.ID, Path: f.path, SizeBytes: f.size, Kind: string(intent.MediaType), ShowTMDbID: f.showID, Episodes: f.episodes, Confidence: f.confidence, Warnings: f.warnings, ContentDigest: f.digest, VerifiedAt: v.clock.Now()}); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && v.importer != nil {
		err = v.importer.Schedule(attempt)
	}
	return err
}

type verifiedCandidate struct {
	path string
	size int64
}

type verificationEvidence struct {
	Root            string             `json:"root"`
	Files           []verificationFile `json:"files"`
	ProbeEnabled    bool               `json:"probeEnabled"`
	CoverageHandoff bool               `json:"coverageHandoff"`
}

type verificationFile struct {
	Path          string              `json:"path"`
	SizeBytes     int64               `json:"sizeBytes"`
	ShowTMDbID    int                 `json:"showTmdId,omitempty"`
	Episodes      []parser.EpisodeRef `json:"episodes,omitempty"`
	Confidence    float64             `json:"confidence,omitempty"`
	Warnings      []string            `json:"warnings,omitempty"`
	ContentDigest string              `json:"contentDigest,omitempty"`
}

func (v *ContentVerifier) selectCandidates(intent *Intent, target *indexer.Target, torrent *downloader.Torrent, files []downloader.FileInfo) ([]verifiedCandidate, string, []byte) {
	root, err := canonicalContentRoot(torrent.ContentPath, torrent.SavePath)
	if err != nil {
		return nil, "unsafe_content_root", evidenceJSON(map[string]any{"error": err.Error()})
	}
	allowed := make(map[string]bool, len(v.policy.AllowedExtensions))
	for _, ext := range v.policy.AllowedExtensions {
		allowed[strings.ToLower(ext)] = true
	}
	var matches, videos []verifiedCandidate
	for _, file := range files {
		// qBittorrent reports IsSeed unreliably per file for a paused/queued
		// multi-file torrent; Progress reflects hash-verified bytes and is the
		// reliable per-file completeness signal.
		if file.Size < v.policy.MinimumBytes || file.Progress < 1 || !allowed[strings.ToLower(filepath.Ext(file.Name))] || excludedFile(file.Name) {
			continue
		}
		path, info, ok := resolveDownloadedFile(root, torrent.SavePath, file)
		if !ok {
			continue
		}
		video := verifiedCandidate{path: path, size: info.Size()}
		videos = append(videos, video)
		if intent.MediaType == MediaTypeMovie && !matchesMovieTarget(*target, []indexer.Torrent{{Name: filepath.Base(path)}}) {
			continue
		}
		matches = append(matches, video)
	}
	if intent.MediaType == MediaTypeMovie && len(matches) == 0 {
		var ambiguous bool
		matches, ambiguous = dominantMovieFile(videos)
		if ambiguous {
			return nil, "ambiguous_movie_content", evidenceJSON(map[string]any{"matches": 0, "videos": len(videos)})
		}
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].path < matches[j].path })
	if len(matches) == 0 {
		return nil, "no_valid_media_file", evidenceJSON(map[string]any{"root": root, "files": len(files)})
	}
	if intent.MediaType == MediaTypeMovie && len(matches) != 1 {
		return nil, "ambiguous_movie_content", evidenceJSON(map[string]any{"matches": len(matches)})
	}
	evidence := verificationEvidence{Root: root, ProbeEnabled: v.policy.ProbeEnabled, CoverageHandoff: intent.MediaType != MediaTypeMovie}
	for _, match := range matches {
		evidence.Files = append(evidence.Files, verificationFile{Path: match.path, SizeBytes: match.size})
	}
	return matches, "", evidenceJSON(evidence)
}

func (v *ContentVerifier) rejectIncompatibleVideo(ctx context.Context, attempt *DownloadAttempt, intent *Intent, paths []string, item *WorkItem) (bool, error) {
	if v.video == nil || v.codecs == nil {
		return false, nil
	}
	policy, err := v.codecs(intent)
	if err != nil {
		return false, err
	}
	if len(policy.AllowedCodecs) == 0 && len(policy.BlockedCodecs) == 0 && !policy.Block10Bit {
		return false, nil
	}
	for _, path := range paths {
		info, err := v.video.ProbeVideo(ctx, path)
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return false, context.Canceled
		}
		if err != nil || !info.Known {
			continue
		}
		names := probedCodecNames(info.Codec)
		matchesName := func(entry string) bool {
			return slices.Contains(names, indexer.CanonicalCodec(entry))
		}
		blocked := slices.ContainsFunc(policy.BlockedCodecs, func(entry string) bool {
			return indexer.CanonicalCodec(info.Codec) != "" && indexer.CanonicalCodec(entry) == indexer.CanonicalCodec(info.Codec) || matchesName(entry)
		})
		notAllowed := len(names) > 0 && len(policy.AllowedCodecs) > 0 && !slices.ContainsFunc(policy.AllowedCodecs, matchesName)
		if blocked || notAllowed || policy.Block10Bit && info.BitDepth > 8 {
			evidence := evidenceJSON(map[string]any{"path": path, "codec": info.Codec, "bitDepth": info.BitDepth})
			return true, v.reject(ctx, attempt, "incompatible_video", fmt.Sprintf("video %s %d-bit is not allowed by the quality profile", info.Codec, info.BitDepth), evidence, item, true)
		}
	}
	return false, nil
}

func probedCodecNames(codec string) []string {
	switch canonical := indexer.CanonicalCodec(codec); canonical {
	case "mpeg4":
		return []string{"xvid", "divx"}
	case "x264", "x265", "mpeg2", "vc1", "av1", "vp9":
		return []string{canonical}
	default:
		return nil
	}
}

var verificationFailureBlacklistStatuses = map[string]bool{
	"incompatible_video":               true,
	"no_valid_media_file":              true,
	"ambiguous_movie_content":          true,
	"movie_candidate_metadata_missing": true,
	"tv_no_verified_episodes":          true,
}

func (v *ContentVerifier) blacklistFailedRelease(repo *Repository, attempt *DownloadAttempt, status string) error {
	err := repo.CreateReleaseBlacklist(&ReleaseBlacklist{IntentID: attempt.IntentID, CanonicalHash: attempt.InfoHash, OriginatingAttemptID: attempt.ID,
		ClassificationReason: "verification_failed:" + status, Actor: ActorSystem, CreatedAt: v.clock.Now()})
	if errors.Is(err, ErrDuplicate) {
		return nil
	}
	return err
}

func (v *ContentVerifier) reject(ctx context.Context, attempt *DownloadAttempt, status, reason string, evidence []byte, item *WorkItem, terminal bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	result := &VerificationResult{IntentID: attempt.IntentID, AttemptID: attempt.ID, Status: status, Reason: reason, Evidence: evidence, CreatedAt: v.clock.Now()}
	if !terminal {
		if err := v.repo.CreateVerificationResult(result); err != nil {
			return err
		}
		return v.deferWork(item)
	}
	remember := verificationFailureBlacklistStatuses[status] && canonicalOrLegacyHash(attempt.InfoHash) != ""
	blacklisted := false
	_, _, err := v.engine.applyAttemptTransitionWith(TransitionCommand{EntityID: attempt.ID, To: AttemptFailed.State(), Reason: ReasonAttemptVerificationFailed, Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("verification-fail:%d:%s", attempt.ID, status)}, func(tx *Repository) error {
		if err := tx.CreateVerificationResult(result); err != nil {
			return err
		}
		if err := v.returnIntentToAttempting(tx, attempt.IntentID, attempt.ID); err != nil || !remember {
			return err
		}
		if status != "incompatible_video" {
			failures, err := tx.CountVerificationFailuresWithHash(attempt.IntentID, attempt.InfoHash)
			if err != nil || failures < reverifyAttemptBudget {
				return err
			}
		}
		blacklisted = true
		return v.blacklistFailedRelease(tx, attempt, status)
	})
	if err != nil {
		return err
	}
	if blacklisted {
		if v.retryScheduler != nil {
			return v.retryScheduler(attempt.IntentID)
		}
		return nil
	}
	reverted, rerr := v.ReverifyPresentContent(ctx, attempt.IntentID)
	if remember && rerr == nil && !reverted {
		if err := v.blacklistFailedRelease(v.repo, attempt, status); err != nil {
			return err
		}
	}
	if rerr != nil {
		// The downloader refused the re-verify inspection; the retry
		// controller absorbs the outage on its own cadence.
		if v.retryScheduler != nil {
			return v.retryScheduler(attempt.IntentID)
		}
		return nil
	}
	if !reverted && v.retryScheduler != nil {
		if err := v.retryScheduler(attempt.IntentID); err != nil {
			return err
		}
	}
	return nil
}

// advanceIntentToVerifying moves the intent attempting -> verifying when
// verification begins; import gates on IntentVerifying. An intent that is not
// attempting (restart, already advanced) is left untouched.
func (v *ContentVerifier) advanceIntentToVerifying(tx *Repository, intentID, attemptID int64) error {
	intent, err := tx.GetIntent(intentID)
	if err != nil {
		return err
	}
	if intent.State != IntentAttempting {
		return nil
	}
	ok, err := tx.CompareAndSwapIntentState(intent.ID, string(IntentAttempting), string(IntentVerifying), ReasonAttemptObservedComplete, intent.PolicyVersion+1, v.clock.Now())
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	return tx.AppendTransition(&Transition{EntityType: EntityIntent, EntityID: intent.ID, FromState: string(IntentAttempting), ToState: string(IntentVerifying), Reason: ReasonAttemptObservedComplete, Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("verification-advance:%d:%d", intent.ID, attemptID), CreatedAt: v.clock.Now()})
}

// returnIntentToAttempting steps a verifying intent back to attempting when
// verification fails so the retry controller can recover it. An intent that is
// not verifying is left untouched.
func (v *ContentVerifier) returnIntentToAttempting(tx *Repository, intentID, attemptID int64) error {
	intent, err := tx.GetIntent(intentID)
	if err != nil {
		return err
	}
	if intent.State != IntentVerifying {
		return nil
	}
	ok, err := tx.CompareAndSwapIntentState(intent.ID, string(IntentVerifying), string(IntentAttempting), ReasonAttemptVerificationFailed, intent.PolicyVersion+1, v.clock.Now())
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	return tx.AppendTransition(&Transition{EntityType: EntityIntent, EntityID: intent.ID, FromState: string(IntentVerifying), ToState: string(IntentAttempting), Reason: ReasonAttemptVerificationFailed, Actor: ActorSystem, IdempotencyKey: fmt.Sprintf("verification-return:%d:%d", intent.ID, attemptID), CreatedAt: v.clock.Now()})
}

// SetRetryScheduler installs the fallback recovery path invoked after a
// terminal verification rejection when the failed content cannot be re-verified
// in place. The scheduler restarts the search loop for the intent.
func (v *ContentVerifier) SetRetryScheduler(f func(intentID int64) error) { v.retryScheduler = f }

// reverifyInspectTimeout bounds the downloader inspection during boot recovery
// so a dead downloader cannot stall startup.
const reverifyInspectTimeout = 30 * time.Second

// ReverifyPresentContent re-verifies an already-downloaded torrent after a
// terminal verification rejection instead of re-searching. It returns true
// when a re-verify successor was queued for the latest verification-failed
// attempt whose torrent is still present and complete. Bounded by
// reverifyAttemptBudget.
func (v *ContentVerifier) ReverifyPresentContent(ctx context.Context, intentID int64) (bool, error) {
	attempts, err := v.repo.ListAttemptsByIntent(intentID)
	if err != nil {
		return false, err
	}
	for i := len(attempts) - 1; i >= 0; i-- {
		attempt := attempts[i]
		if attempt.State != AttemptFailed || attempt.Reason != ReasonAttemptVerificationFailed || attempt.DownloaderHash == "" {
			continue
		}
		torrent, err := v.client.Inspect(ctx, attempt.DownloaderHash)
		if downloader.KindOf(err) == downloader.ErrKindNotFound {
			continue
		}
		if err != nil {
			return false, err
		}
		if torrent == nil || !torrent.IsComplete() || canonicalOrLegacyHash(torrent.Hash) != canonicalOrLegacyHash(attempt.DownloaderHash) {
			continue
		}
		return v.reverifyCompletedAttempt(ctx, intentID, attempt, torrent, nil)
	}
	return false, nil
}

// RecoverCompletedVerificationFailures makes completed historical content the
// first recovery choice: a failed verifier record does not prove the bytes are
// unusable, so a still-complete torrent is verified before any fresh download.
func (v *ContentVerifier) RecoverCompletedVerificationFailures(ctx context.Context, torrents map[string]downloader.Torrent) (int, error) {
	failures, err := v.repo.ListTerminalVerificationFailures()
	if err != nil {
		return 0, err
	}
	seen := make(map[int64]struct{})
	recovered := 0
	for _, attempt := range failures {
		if _, ok := seen[attempt.IntentID]; ok {
			continue
		}
		seen[attempt.IntentID] = struct{}{}
		torrent, ok := torrents[canonicalOrLegacyHash(attempt.DownloaderHash)]
		if !ok || !torrent.IsComplete() {
			continue
		}
		requeued, err := v.reverifyCompletedAttempt(ctx, attempt.IntentID, attempt, &torrent, torrents)
		if err != nil {
			return recovered, err
		}
		if requeued {
			recovered++
		}
	}
	return recovered, nil
}

func (v *ContentVerifier) reverifyCompletedAttempt(ctx context.Context, intentID int64, source *DownloadAttempt, sourceTorrent *downloader.Torrent, observed map[string]downloader.Torrent) (bool, error) {
	if blacklisted, err := v.repo.IsHashBlacklisted(intentID, source.InfoHash, v.clock.Now()); err != nil || blacklisted {
		return false, err
	}
	if failures, err := v.repo.CountVerificationFailuresWithHash(intentID, source.InfoHash); err != nil || failures >= reverifyAttemptBudget {
		return false, err
	}
	attempts, err := v.repo.ListAttemptsByIntent(intentID)
	if err != nil {
		return false, err
	}
	for _, attempt := range attempts {
		if IsTerminal(attempt.State.State()) {
			continue
		}
		var torrent *downloader.Torrent
		if observed != nil {
			if candidate, ok := observed[canonicalOrLegacyHash(attempt.DownloaderHash)]; ok {
				torrent = &candidate
			}
		} else if attempt.DownloaderHash != "" {
			torrent, err = v.client.Inspect(ctx, attempt.DownloaderHash)
			if downloader.KindOf(err) == downloader.ErrKindNotFound {
				torrent = nil
			} else if err != nil {
				return false, err
			}
		}
		// A newer completed attempt is already the best recovery target.
		if torrent != nil && torrent.IsComplete() {
			return false, nil
		}
		if torrent != nil {
			if err := v.client.Pause(ctx, torrent.Hash); err != nil {
				return false, err
			}
		}
	}
	if _, err := v.engine.SupersedeAttemptsForReverify(intentID, ActorSystem, fmt.Sprintf("reverify-supersede:%d:%d", intentID, source.ID)); err != nil {
		return false, err
	}
	successor, err := v.engine.CreateReverifySuccessor(intentID, source.ID, ActorSystem, fmt.Sprintf("reverify:%d:%d", intentID, source.ID))
	if err != nil {
		if isReverifyNotEligible(err) {
			return false, nil
		}
		return false, err
	}
	if _, err := v.engine.QueueControllerSuccessor(successor.ID, canonicalOrLegacyHash(sourceTorrent.Hash)); err != nil {
		return false, err
	}
	return true, nil
}

// isReverifyNotEligible reports whether a re-verify successor could not be
// created for a durable reason (budget exhausted, candidate no longer in the
// reservoir, blacklisted, active attempt), in which case search must take over.
func isReverifyNotEligible(err error) bool {
	var cmdErr *CommandError
	if !errors.As(err, &cmdErr) {
		return false
	}
	return cmdErr.Kind == ErrKindConflict || cmdErr.Kind == ErrKindInvalidTransition
}

// RecoverStuckIntents routes intents stranded at attempting after every attempt
// failed terminally back through the retry controller, since nothing else
// advances them. Returns the number recovered.
func (v *ContentVerifier) RecoverStuckIntents() (int, error) {
	if v.retryScheduler == nil {
		return 0, nil
	}
	ids, err := v.repo.ListStuckAttemptingIntents()
	if err != nil {
		return 0, err
	}
	recovered := 0
	for _, id := range ids {
		ctx, cancel := context.WithTimeout(context.Background(), reverifyInspectTimeout)
		reverted, rerr := v.ReverifyPresentContent(ctx, id)
		cancel()
		if rerr == nil && reverted {
			recovered++
			continue
		}
		// An unreachable downloader cannot re-verify anything nor spawn a fresh
		// download, so fall back to search-based recovery for this intent.
		if err := v.retryScheduler(id); err != nil {
			return recovered, err
		}
		recovered++
	}
	return recovered, nil
}

func (v *ContentVerifier) deferWork(item *WorkItem) error {
	if item == nil {
		return nil
	}
	if err := v.repo.RescheduleWork(item.ID, v.clock.Now().Add(v.policy.StabilityDelay), v.clock.Now()); err != nil {
		return err
	}
	return ErrWorkDeferred
}

func canonicalContentRoot(contentPath, savePath string) (string, error) {
	root := contentPath
	if root == "" {
		root = savePath
	}
	if root == "" || !filepath.IsAbs(root) {
		return "", fmt.Errorf("content root is not absolute")
	}
	info, err := os.Stat(root)
	if err != nil {
		return "", fmt.Errorf("content root is unavailable")
	}
	if info.Mode().IsRegular() {
		root = filepath.Dir(root)
	} else if !info.IsDir() {
		return "", fmt.Errorf("content root is not a directory or regular file")
	}
	return filepath.EvalSymlinks(root)
}

func containedRegularFile(root, name string) (string, os.FileInfo, error) {
	if name == "" || filepath.IsAbs(name) {
		return "", nil, fmt.Errorf("absolute or empty file name")
	}
	clean := filepath.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", nil, fmt.Errorf("traversal file name")
	}
	path := filepath.Join(root, clean)
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", nil, fmt.Errorf("file escapes root")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", nil, fmt.Errorf("not regular")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, err
	}
	rel, err = filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", nil, fmt.Errorf("symlink escapes root")
	}
	return resolved, info, nil
}

func excludedFile(name string) bool {
	n := strings.ToLower(filepath.Base(name))
	return strings.Contains(n, "sample") || strings.Contains(n, "extra") || strings.Contains(n, "trailer")
}

// resolveDownloadedFile maps a downloader-reported file to a real file on disk.
// qBittorrent reports names relative to the save path rather than the content
// root, so it tries the content root, then the save path, then a unique-basename
// search for drifted folder names. Every resolution is containment-checked.
func resolveDownloadedFile(root, savePath string, file downloader.FileInfo) (string, os.FileInfo, bool) {
	if path, info, err := containedRegularFile(root, file.Name); err == nil && info.Size() == file.Size {
		return path, info, true
	}
	if savePath != "" && savePath != root {
		if path, info, err := containedRegularFile(savePath, file.Name); err == nil && info.Size() == file.Size {
			return path, info, true
		}
	}
	// A broken or adversarial downloader reports traversal or absolute names;
	// those must fail rather than be reinterpreted. The basename fallback is
	// only for well-formed relative names that fail to resolve on disk.
	if safeRelativeName(file.Name) {
		if path, info, ok := uniqueFileByBasename(root, filepath.Base(file.Name), file.Size); ok {
			return path, info, true
		}
	}
	return "", nil, false
}

// safeRelativeName reports whether name is a structurally well-formed
// relative path: non-empty, non-absolute, and free of traversal components.
func safeRelativeName(name string) bool {
	if name == "" || filepath.IsAbs(name) {
		return false
	}
	clean := filepath.Clean(name)
	return clean != "." && clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator))
}

var errStopBasenameWalk = errors.New("stop")

// uniqueFileByBasename finds the single regular file under root matching the
// reported base name and size, then re-validates it with the standard
// containment checks. It returns false unless exactly one such file exists.
func uniqueFileByBasename(root, base string, size int64) (string, os.FileInfo, bool) {
	if base == "" || base == "." || base == ".." || strings.ContainsRune(base, filepath.Separator) {
		return "", nil, false
	}
	var found string
	matches := 0
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != base {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() != size {
			return nil
		}
		matches++
		found = path
		if matches > 1 {
			return errStopBasenameWalk
		}
		return nil
	})
	if matches != 1 {
		return "", nil, false
	}
	rel, err := filepath.Rel(root, found)
	if err != nil {
		return "", nil, false
	}
	resolved, info, err := containedRegularFile(root, rel)
	if err != nil || info.Size() != size {
		return "", nil, false
	}
	return resolved, info, true
}

func matchesMovieTarget(target indexer.Target, provenance []indexer.Torrent) bool {
	for _, candidate := range indexer.NormalizeCandidates(provenance) {
		reasons := indexer.MatchTarget(candidate, target)
		if !slices.Contains(reasons, "identity_mismatch") && !slices.Contains(reasons, "year_mismatch") {
			return true
		}
	}
	return false
}

func candidateProvenance(candidate *ReleaseCandidate) []indexer.Torrent {
	var provenance []indexer.Torrent
	if json.Unmarshal([]byte(candidate.Raw), &provenance) != nil || len(provenance) == 0 {
		return []indexer.Torrent{{Name: candidate.Title}}
	}
	return provenance
}

func dominantMovieFile(videos []verifiedCandidate) ([]verifiedCandidate, bool) {
	var total int64
	for _, video := range videos {
		total += video.size
	}
	var dominant []verifiedCandidate
	for _, video := range videos {
		if 2*video.size >= total {
			dominant = append(dominant, video)
		}
	}
	if len(dominant) > 1 {
		return nil, true
	}
	if len(dominant) == 1 && parser.Parse(filepath.Base(dominant[0].path)).Year == 0 {
		return dominant, false
	}
	return nil, false
}

// evidenceRoot extracts the content root from a selectCandidates evidence blob.
func evidenceRoot(raw []byte) string {
	var ev verificationEvidence
	if json.Unmarshal(raw, &ev) != nil {
		return ""
	}
	return ev.Root
}

// contentDigest returns the streaming SHA-256 fingerprint of a verified file.
// It is the durable identity an import plan adopts, so a plan created from one
// attempt can be completed by a later attempt carrying the same content.
func contentDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// showIDFromExternalKey extracts the owning show id from a show-scoped intent
// external key. Both the show form ("tmdb:12345") and the episode form
// ("tmdb:12345:s1e2") resolve to the same id; non-show keys yield 0.
func showIDFromExternalKey(key string) int {
	rest, ok := strings.CutPrefix(key, "tmdb:")
	if !ok {
		return 0
	}
	id, _ := strconv.Atoi(strings.SplitN(rest, ":", 2)[0])
	return id
}

func evidenceJSON(v any) []byte { b, _ := json.Marshal(v); return b }

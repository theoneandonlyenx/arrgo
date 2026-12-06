package subtitles

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type Service struct {
	repo       *Repository
	mu         sync.RWMutex
	providers  map[int64]Provider
	onImported func(Media, string)
	eventHooks map[string][]EventHandler
	probe      MediaProbe
}

type EventHandler func(SubtitleEvent) error

var readSubtitleFile = os.ReadFile

func NewService(repo *Repository) *Service {
	return &Service{repo: repo, providers: map[int64]Provider{}, eventHooks: map[string][]EventHandler{}}
}

func (s *Service) RegisterEventHandler(eventType string, handler EventHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.eventHooks[eventType] = append(s.eventHooks[eventType], handler)
}

func (s *Service) CreateProfile(p *SubtitleProfile) error {
	if err := ValidateProfile(*p); err != nil {
		return err
	}
	if err := s.repo.CreateProfile(p); err != nil {
		return err
	}
	return s.BackfillEvaluations()
}

func (s *Service) ListProfiles() ([]SubtitleProfile, error) { return s.repo.ListProfiles() }

func (s *Service) GetProfile(id int) (*SubtitleProfile, error) { return s.repo.GetProfile(id) }
func (s *Service) SetDefaultProfile(id int) error {
	if err := s.repo.SetDefaultProfile(id); err != nil {
		return err
	}
	return s.BackfillEvaluations()
}
func (s *Service) UpdateProfile(p *SubtitleProfile) error { return s.repo.UpdateProfile(p) }
func (s *Service) DeleteProfile(id int, reassignTo ...int) error {
	if len(reassignTo) > 0 {
		return s.repo.DeleteProfileReassign(id, reassignTo[0])
	}
	return s.repo.DeleteProfile(id)
}
func (s *Service) Wanted(mediaID int64) ([]Wanted, error) { return s.repo.ListWanted(mediaID) }
func (s *Service) Providers() ([]ProviderConfig, error)   { return s.repo.ListProviders() }

// SeedProvider ensures the bootstrap provider row exists. It never overwrites
// configuration an operator changed, so callers follow it with ReloadProviders.
func (s *Service) SeedProvider(p *ProviderConfig) error { return s.repo.SeedProvider(p) }

func (s *Service) SaveProvider(p *ProviderConfig) error {
	if err := s.repo.UpsertProvider(p); err != nil {
		return err
	}
	p.APIKey, p.Username, p.Password = "", "", ""
	return s.attach(*p)
}

// ReloadProviders rebuilds every live provider client from persisted
// configuration and credentials. It runs at startup and after a provider is
// saved so credential changes take effect without a restart.
func (s *Service) ReloadProviders() error {
	providers, err := s.repo.ListProviders()
	if err != nil {
		return err
	}
	for _, p := range providers {
		if err := s.attach(p); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) attach(p ProviderConfig) error {
	if !p.HasCredentials {
		s.AttachProvider(p.ID, nil)
		return nil
	}
	credentials, err := s.repo.ProviderCredentials(p.ID)
	if err != nil {
		return err
	}
	s.AttachProvider(p.ID, newProviderClient(p, credentials))
	return nil
}

// newProviderClient builds the live client for a provider kind. The repository
// only accepts "opensubtitles", so an unknown kind detaches the provider
// instead of failing the save.
func newProviderClient(p ProviderConfig, c ProviderCredentials) Provider {
	if p.Kind != "opensubtitles" {
		return nil
	}
	return &OpenSubtitles{BaseURL: p.BaseURL, APIKey: c.APIKey, Username: c.Username, Password: c.Password}
}
func (s *Service) AssignProfile(a *ProfileAssignment) error { return s.repo.AssignProfile(a) }
func (s *Service) Assignments(ownerKind string, ownerID int64) ([]ProfileAssignment, error) {
	return s.repo.ListAssignments(ownerKind, ownerID)
}
func (s *Service) SetAssignmentMonitored(ownerKind string, ownerID int64, monitored bool) error {
	return s.repo.SetAssignmentMonitored(ownerKind, ownerID, monitored)
}
func (s *Service) Assignment(ownerKind string, ownerID int64) (*ProfileAssignment, error) {
	return s.repo.Assignment(ownerKind, ownerID)
}
func (s *Service) OwnerMedia(ownerKind string, ownerID int64) ([]MediaStatus, error) {
	media, err := s.repo.OwnerMedia(ownerKind, ownerID)
	if err != nil {
		return nil, err
	}
	out := make([]MediaStatus, 0, len(media))
	for _, m := range media {
		wanted, err := s.repo.ListWanted(m.VerifiedMediaID)
		if err != nil {
			return nil, err
		}
		files, err := s.repo.ListImported(m.VerifiedMediaID)
		if err != nil {
			return nil, err
		}
		operations, err := s.repo.ListOperations(m.VerifiedMediaID)
		if err != nil {
			return nil, err
		}
		out = append(out, MediaStatus{Media: m, Wanted: wanted, Files: files, Operations: operations})
	}
	return out, nil
}
func (s *Service) QueueRemoval(id int64, actor string) error {
	return s.repo.RemoveImported(id, actor)
}

func (s *Service) SetEmbeddedTracks(mediaID int64, tracks []EmbeddedTrack) error {
	return s.repo.SaveEmbeddedTracks(mediaID, tracks)
}

func (s *Service) DispatchOutbox() error {
	events, err := s.repo.PendingEvents(100)
	if err != nil {
		return err
	}
	for _, event := range events {
		s.mu.RLock()
		hooks := s.eventHooks[event.EventType]
		s.mu.RUnlock()
		if len(hooks) == 0 {
			continue
		}
		for _, hook := range hooks {
			if err := hook(event); err != nil {
				return err
			}
		}
		if err := s.repo.MarkEventPublished(event.ID, time.Now().UTC()); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) SetProbe(probe MediaProbe) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.probe = probe
}

func (s *Service) HasProbe() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.probe != nil
}

func (s *Service) SyncEmbeddedTracks(mediaID int64) error {
	media, err := s.repo.Media(mediaID)
	if err != nil {
		return err
	}
	if _, err := os.Stat(media.Path); err != nil {
		return nil
	}
	adoptErr := s.adoptSidecars(media)
	if err := s.repo.SaveMovieHash(mediaID, MovieHash(media.Path)); err != nil {
		return err
	}
	s.mu.RLock()
	probe := s.probe
	s.mu.RUnlock()
	if probe == nil {
		return adoptErr
	}
	result, err := probe.Probe(context.Background(), media.Path)
	if err != nil {
		return err
	}
	if err := s.repo.SaveProbeResult(mediaID, result); err != nil {
		return err
	}
	return adoptErr
}

func (s *Service) SyncAllEmbeddedTracks() error {
	media, err := s.repo.AllMedia()
	if err != nil {
		return err
	}
	var firstErr error
	for _, m := range media {
		if err := s.SyncEmbeddedTracks(m.VerifiedMediaID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *Service) Recover() error {
	if err := s.RecoverRemovals(); err != nil {
		return err
	}
	return s.recoverPublications()
}
func (s *Service) AttachProvider(id int64, provider Provider) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if provider == nil {
		delete(s.providers, id)
		return
	}
	s.providers[id] = provider
}
func (s *Service) SetImportedNotifier(notify func(Media, string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onImported = notify
}
func (s *Service) TestProvider(ctx context.Context, id int64) (ProviderHealth, error) {
	s.mu.RLock()
	provider := s.providers[id]
	s.mu.RUnlock()
	if provider == nil {
		return ProviderHealth{}, ErrProviderCredentials
	}
	health := provider.Health(ctx)
	state := "healthy"
	if !health.Healthy {
		state = "unavailable"
		if strings.HasPrefix(health.Message, "authentication failed") {
			state = "auth_failed"
		}
	}
	if err := s.repo.UpdateProviderHealth(id, state, health.Message, timeValue(health.RetryAfter)); err != nil {
		return ProviderHealth{}, err
	}
	if health.QuotaRemaining != nil {
		if err := s.repo.UpdateProviderQuota(id, health.QuotaRemaining, timeValue(health.RetryAfter)); err != nil {
			return ProviderHealth{}, err
		}
	}
	return health, nil
}
func (s *Service) Candidates(mediaID int64) ([]Candidate, error) {
	return s.repo.ListCandidates(mediaID)
}

// Search resolves the profile and provider when the caller supplies neither:
// profile 0 means the media's assignment or the default profile, provider 0
// means every eligible provider in turn until one answers.
func (s *Service) Search(ctx context.Context, mediaID, providerID int64, profileID int) ([]MatchResult, error) {
	if profileID == 0 {
		profile, err := s.repo.ProfileForMedia(mediaID)
		if err != nil {
			return nil, err
		}
		if profile == nil {
			return nil, ErrNoProfile
		}
		profileID = profile.ID
	}
	if providerID != 0 {
		return s.searchWithProvider(ctx, mediaID, providerID, profileID)
	}
	providers, err := s.repo.ListProviders()
	if err != nil {
		return nil, err
	}
	err = ErrProviderDown
	for _, provider := range providers {
		if !s.providerEligible(provider, time.Now().UTC()) {
			continue
		}
		results, searchErr := s.searchWithProvider(ctx, mediaID, provider.ID, profileID)
		if searchErr == nil {
			return results, nil
		}
		err = searchErr
	}
	return nil, err
}

func (s *Service) searchWithProvider(ctx context.Context, mediaID, providerID int64, profileID int) ([]MatchResult, error) {
	media, err := s.repo.Media(mediaID)
	if err != nil {
		return nil, err
	}
	profile, err := s.repo.GetProfile(profileID)
	if err != nil {
		return nil, err
	}
	providers, err := s.repo.ListProviders()
	if err != nil {
		return nil, err
	}
	eligible := false
	for _, p := range providers {
		if p.ID == providerID && s.providerEligible(p, time.Now().UTC()) {
			eligible = true
			break
		}
	}
	if !eligible {
		return nil, ErrProviderDown
	}
	s.mu.RLock()
	provider := s.providers[providerID]
	s.mu.RUnlock()
	if provider == nil {
		return nil, ErrProviderCredentials
	}
	if _, err := s.EvaluateAndStore(*profile, media); err != nil {
		return nil, err
	}
	results, err := (&Monitor{Provider: provider}).Search(ctx, media, *profile)
	if err != nil {
		return nil, err
	}
	best := map[string]int{}
	for index, result := range results {
		previous, seen := best[result.Candidate.ProviderID]
		if !seen || betterVerdict(result, results[previous]) {
			best[result.Candidate.ProviderID] = index
		}
	}
	order := make([]int, 0, len(best))
	for _, index := range best {
		order = append(order, index)
	}
	slices.Sort(order)
	saved := map[string]Candidate{}
	for _, index := range order {
		candidate := results[index].Candidate
		candidate.VerifiedMediaID = mediaID
		candidate.ProviderRecordID = providerID
		if err := s.repo.SaveCandidate(&candidate, results[index]); err != nil {
			return nil, err
		}
		saved[candidate.ProviderID] = candidate
	}
	for index := range results {
		candidate := saved[results[index].Candidate.ProviderID]
		results[index].Candidate.ID = candidate.ID
		results[index].Candidate.VerifiedMediaID = candidate.VerifiedMediaID
		results[index].Candidate.ProviderRecordID = candidate.ProviderRecordID
	}
	return results, nil
}

func (s *Service) Download(ctx context.Context, mediaID, candidateID int64) (string, error) {
	return s.DownloadWithOverride(ctx, mediaID, candidateID, false, "")
}

func (s *Service) DownloadWithOverride(ctx context.Context, mediaID, candidateID int64, override bool, actor string) (string, error) {
	media, err := s.repo.Media(mediaID)
	if err != nil {
		return "", err
	}
	candidate, err := s.repo.Candidate(mediaID, candidateID)
	if err != nil {
		return "", err
	}
	if candidate.VerifiedMediaID != media.VerifiedMediaID || candidate.ProviderID == "" {
		return "", ErrNoSafeCandidate
	}
	if err := s.providerAvailable(candidate.ProviderRecordID); err != nil {
		return "", err
	}
	wanted, err := s.repo.ListWanted(mediaID)
	if err != nil {
		return "", err
	}
	approved := false
	var wantedVariant Variant
	for _, requirement := range wanted {
		if requirement.State == StateWanted &&
			NormalizeLanguage(requirement.Variant.Language) == NormalizeLanguage(candidate.Language) &&
			sameTrack(requirement.Variant.Kind, requirement.Variant.HearingImpaired, candidate.Kind, candidate.HearingImpaired) {
			approved = true
			wantedVariant = requirement.Variant
			break
		}
	}
	if !approved {
		targets, err := s.upgradeTargets(mediaID)
		if err != nil {
			return "", err
		}
		for _, target := range targets {
			if NormalizeLanguage(target.Language) == NormalizeLanguage(candidate.Language) && sameTrack(target.Kind, target.HearingImpaired, candidate.Kind, candidate.HearingImpaired) {
				approved, wantedVariant = true, target
				break
			}
		}
	}
	if !approved {
		return "", ErrNoSafeCandidate
	}
	match := Match(MatchInput{Candidate: candidate, Media: media, Wanted: wantedVariant})
	if override {
		if HardFiltered(match) {
			return "", ErrNoSafeCandidate
		}
	} else if match.Rejected || match.Confidence != "high" {
		return "", ErrNoSafeCandidate
	}
	s.mu.RLock()
	provider := s.providers[candidate.ProviderRecordID]
	s.mu.RUnlock()
	if provider == nil {
		return "", ErrProviderCredentials
	}
	data, err := provider.Download(ctx, candidate)
	if err != nil {
		return "", err
	}
	path, err := s.Import(media, candidate.ProviderRecordID, candidate, wantedVariant, data)
	if err != nil {
		return "", err
	}
	if err := s.supersede(media, wantedVariant); err != nil {
		return "", err
	}
	if override {
		if actor == "" {
			actor = "operator"
		}
		evidence, _ := json.Marshal(OverrideEvidence{Actor: actor, Candidate: candidate, Reasons: match.Reasons, Scope: "current-media-version-and-requested-variant"})
		if err := s.repo.CreateOperation(&Operation{VerifiedMediaFileID: media.VerifiedMediaID, ProviderID: candidate.ProviderRecordID, CandidateID: candidate.ID, Action: "download", State: OperationSucceeded, IdempotencyKey: fmt.Sprintf("subtitle-manual-override:%d:%d:%s", media.VerifiedMediaID, candidate.ID, media.Digest), Actor: actor, OverrideEvidence: string(evidence)}); err != nil && !strings.Contains(err.Error(), "duplicate") {
			return "", err
		}
	}
	return path, nil
}

func (s *Service) providerAvailable(providerID int64) error {
	providers, err := s.repo.ListProviders()
	if err != nil {
		return err
	}
	for _, provider := range providers {
		if provider.ID == providerID && s.providerEligible(provider, time.Now().UTC()) {
			return nil
		}
	}
	return ErrProviderDown
}

// Import validates the candidate payload, rechecks the immutable media version,
// stages it beside that version, then publishes it through a durable journal so
// a crash between the filesystem rename and the provenance commit is recovered
// deterministically on the next import or restart.
func (s *Service) Import(media Media, providerID int64, candidate Candidate, variant Variant, data []byte) (string, error) {
	if err := s.recoverPublications(); err != nil {
		return "", err
	}
	current, err := s.repo.MediaCurrent(media)
	if err != nil {
		return "", err
	}
	if !current {
		return "", ErrMediaReplaced
	}
	extracted, err := ExtractSubtitle(data)
	if err != nil {
		return "", err
	}
	normalized, _, err := NormalizeSubtitle(extracted)
	if err != nil {
		return "", err
	}
	staged, path, cleanup, err := StageSubtitle(media.Path, variant.Language, variant.Kind, normalized)
	if err != nil {
		return "", err
	}
	defer cleanup()
	digest := fmt.Sprintf("%x", sha256.Sum256(normalized))
	if info, statErr := os.Lstat(path); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", ErrUnsafeSubtitle
		}
		existing, readErr := os.ReadFile(path)
		if readErr != nil {
			return "", readErr
		}
		if sha256.Sum256(existing) != sha256.Sum256(normalized) {
			return "", fmt.Errorf("a different subtitle file already has the name this one would take; remove it from the media folder and search again")
		}
		cleanup()
		if err := s.repo.RecordImportedPublished(media, providerID, candidate, variant, path, normalized); err != nil {
			return "", err
		}
		return s.finishImport(media, path), nil
	} else if !os.IsNotExist(statErr) {
		return "", statErr
	}
	if err := s.repo.JournalPublication(PendingPublication{VerifiedMediaFileID: media.VerifiedMediaID, StagedPath: staged, ProviderID: providerID, CandidateID: candidate.ID, Language: variant.Language, Kind: variant.Kind, HearingImpaired: variant.HearingImpaired, FinalPath: path, Digest: digest}); err != nil {
		return "", err
	}
	if err := publishStaged(staged, path); err != nil {
		if errors.Is(err, errSubtitleDestinationCollision) {
			return "", s.recoverPublication(PendingPublication{VerifiedMediaFileID: media.VerifiedMediaID, StagedPath: staged, ProviderID: providerID, CandidateID: candidate.ID, Language: variant.Language, Kind: variant.Kind, HearingImpaired: variant.HearingImpaired, FinalPath: path, Digest: digest})
		}
		return "", err
	}
	cleanup = func() {}
	if err := s.repo.RecordImportedPublished(media, providerID, candidate, variant, path, normalized); err != nil {
		return "", err
	}
	if err := s.repo.ClearPublication(path); err != nil {
		return "", err
	}
	return s.finishImport(media, path), nil
}

func (s *Service) finishImport(media Media, path string) string {
	s.mu.RLock()
	notify := s.onImported
	s.mu.RUnlock()
	if notify != nil {
		notify(media, path)
	}
	return path
}

// recoverPublications completes or rolls back interrupted publications recorded
// before a crash. A final file present with the recorded digest is completed
// (provenance ensured, journal cleared); anything else is rolled back so there
// is never an untracked final subtitle or a tracked missing file.
func (s *Service) recoverPublications() error {
	pending, err := s.repo.PendingPublications()
	if err != nil {
		return err
	}
	for _, p := range pending {
		if err := s.recoverPublication(p); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) recoverPublication(p PendingPublication) error {
	data, err := os.ReadFile(p.FinalPath)
	if err != nil {
		if os.IsNotExist(err) {
			if p.StagedPath != "" {
				if staged, stagedErr := os.ReadFile(p.StagedPath); stagedErr == nil {
					if fmt.Sprintf("%x", sha256.Sum256(staged)) == p.Digest {
						if renameErr := publishStaged(p.StagedPath, p.FinalPath); renameErr != nil {
							if errors.Is(renameErr, errSubtitleDestinationCollision) {
								return s.recoverPublication(p)
							}
							return renameErr
						}
						return s.completePublication(p, staged)
					}
					_ = os.Remove(p.StagedPath)
					_ = s.repo.RemoveTrackedByPath(p.FinalPath)
					return s.repo.ClearPublication(p.FinalPath)
				}
			}
			// Rollback: no final and no valid staged file; drop any tracked row.
			_ = s.repo.RemoveTrackedByPath(p.FinalPath)
			return s.repo.ClearPublication(p.FinalPath)
		}
		return err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != p.Digest {
		if p.StagedPath != "" {
			_ = os.Remove(p.StagedPath)
		}
		// A mismatched final file may have been created by another owner after
		// the crash. Never delete it while recovering our stale journal row.
		return s.repo.ClearPublication(p.FinalPath)
	}
	return s.completePublication(p, data)
}

func (s *Service) completePublication(p PendingPublication, data []byte) error {
	media, err := s.repo.Media(p.VerifiedMediaFileID)
	if err != nil {
		return err
	}
	if media.Digest == "" || media.Path == "" || !sameDirectory(media.Path, p.FinalPath) {
		if p.StagedPath != "" {
			_ = os.Remove(p.StagedPath)
		}
		if tracked, trackedErr := s.repo.TrackedByPath(p.FinalPath); trackedErr != nil {
			return trackedErr
		} else if !tracked {
			if err := os.Remove(p.FinalPath); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		return s.repo.ClearPublication(p.FinalPath)
	}
	tracked, err := s.repo.TrackedByPath(p.FinalPath)
	if err != nil {
		return err
	}
	if !tracked {
		candidate := Candidate{ID: p.CandidateID}
		variant := Variant{Language: p.Language, Kind: p.Kind, HearingImpaired: p.HearingImpaired}
		if err := s.repo.RecordImportedPublished(media, p.ProviderID, candidate, variant, p.FinalPath, data); err != nil {
			return err
		}
	}
	return s.repo.ClearPublication(p.FinalPath)
}

func publishStaged(staged, final string) error {
	if err := os.Link(staged, final); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errSubtitleDestinationCollision
		}
		return err
	}
	return os.Remove(staged)
}

var errSubtitleDestinationCollision = errors.New("a different subtitle file already has the name this one would take; remove it from the media folder and search again")

func sameDirectory(mediaPath, subtitlePath string) bool {
	return filepath.Dir(mediaPath) == filepath.Dir(subtitlePath)
}

func (s *Service) EvaluateAndStore(profile SubtitleProfile, media Media) (Evaluation, error) {
	e := Evaluate(profile, media)
	if err := s.repo.ReplaceEvaluation(e); err != nil {
		return Evaluation{}, err
	}
	return e, nil
}

// EvaluateMedia evaluates against the requested profile, or against the media's
// assignment or the default profile when no profile is supplied.
func (s *Service) EvaluateMedia(mediaID int64, profileID int) (Evaluation, error) {
	media, err := s.repo.Media(mediaID)
	if err != nil {
		return Evaluation{}, err
	}
	var profile *SubtitleProfile
	if profileID == 0 {
		profile, err = s.repo.ProfileForMedia(mediaID)
	} else {
		profile, err = s.repo.GetProfile(profileID)
	}
	if err != nil {
		return Evaluation{}, err
	}
	if profile == nil {
		return Evaluation{}, ErrNoProfile
	}
	return s.EvaluateAndStore(*profile, media)
}

// BackfillEvaluations reconciles a library that predates subtitle monitoring:
// every verified media file gets a reconcile operation for its effective
// profile revision, and the idempotency key makes a repeat run a no-op.
func (s *Service) BackfillEvaluations() error {
	ids, err := s.repo.MediaIDs()
	if err != nil {
		return err
	}
	for _, id := range ids {
		profile, err := s.repo.ProfileForMedia(id)
		if err != nil {
			return err
		}
		if profile == nil || !profile.Enabled || !profile.Monitored {
			continue
		}
		if err := s.repo.EnqueueReconcile(id, profile.ID, profile.Revision); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) EvaluateIntent(intentID int64) error {
	profile, err := s.repo.ProfileForIntent(intentID)
	if err != nil || profile == nil || !profile.Enabled || !profile.Monitored {
		return err
	}
	media, err := s.repo.MediaByIntent(intentID)
	if err != nil {
		return err
	}
	providers, err := s.repo.ListProviders()
	if err != nil {
		return err
	}
	var providerID int64
	for _, p := range providers {
		if s.providerEligible(p, time.Now().UTC()) {
			providerID = p.ID
			break
		}
	}
	if providerID == 0 {
		for _, file := range media {
			if _, err := s.evaluateAndScheduleWithProvider(*profile, file, 0); err != nil {
				return err
			}
		}
		return nil
	}
	for _, file := range media {
		if _, err := s.evaluateAndScheduleWithProvider(*profile, file, providerID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) evaluateAndScheduleWithProvider(profile SubtitleProfile, media Media, providerID int64) (Evaluation, error) {
	evaluation, err := s.EvaluateAndStore(profile, media)
	if err != nil {
		return Evaluation{}, err
	}
	for _, wanted := range evaluation.Wanted {
		if wanted.State != StateWanted {
			continue
		}
		if err := s.repo.CreateOperation(&Operation{VerifiedMediaFileID: media.VerifiedMediaID, ProviderID: providerID, Action: "search", State: OperationPending, IdempotencyKey: fmt.Sprintf("subtitle-search:%d:%d:%d:%s:%s", media.VerifiedMediaID, profile.ID, profile.Revision, wanted.Variant.Language, wanted.Variant.Kind)}); err != nil && !strings.Contains(err.Error(), "duplicate") {
			return Evaluation{}, err
		}
	}
	return evaluation, nil
}

func (s *Service) providerForOperation(op *Operation) (Provider, int64, error) {
	providers, err := s.repo.ListProviders()
	if err != nil {
		return nil, 0, err
	}
	ordered := make([]ProviderConfig, 0, len(providers))
	for _, candidate := range providers {
		if candidate.ID == op.ProviderID {
			ordered = append(ordered, candidate)
		}
	}
	for _, candidate := range providers {
		if candidate.ID != op.ProviderID {
			ordered = append(ordered, candidate)
		}
	}
	for _, candidate := range ordered {
		if !s.providerEligible(candidate, time.Now().UTC()) || containsProvider(op.ProviderHistory, candidate.ID) {
			continue
		}
		var provider Provider
		s.mu.RLock()
		provider = s.providers[candidate.ID]
		s.mu.RUnlock()
		if provider != nil {
			op.ProviderHistory = append(op.ProviderHistory, candidate.ID)
			return provider, candidate.ID, nil
		}
	}
	return nil, 0, ErrProviderDown
}

func containsProvider(history []int64, id int64) bool {
	for _, seen := range history {
		if seen == id {
			return true
		}
	}
	return false
}
func (s *Service) providerEligible(p ProviderConfig, now time.Time) bool {
	if !p.Enabled || p.Health == "auth_failed" || p.Health == "unavailable" || p.Health == "quota_exhausted" || p.QuotaRemaining != nil && *p.QuotaRemaining <= 0 {
		return false
	}
	return p.RetryAfter == nil || !p.RetryAfter.After(now)
}

func (s *Service) eligibleProviderID() (int64, error) {
	providers, err := s.repo.ListProviders()
	if err != nil {
		return 0, err
	}
	for _, p := range providers {
		if s.providerEligible(p, time.Now().UTC()) {
			return p.ID, nil
		}
	}
	return 0, nil
}

func (s *Service) ProcessDue(ctx context.Context) error {
	var firstErr error
	for {
		op, err := s.repo.ClaimDueOperation(time.Now().UTC())
		if err != nil {
			return err
		}
		if op == nil {
			if err := s.DispatchOutbox(); err != nil && firstErr == nil {
				firstErr = err
			}
			return firstErr
		}
		err = s.process(ctx, op)
		if healthErr := s.recordProviderFailure(op.ProviderID, err, time.Now().UTC()); healthErr != nil && firstErr == nil {
			firstErr = healthErr
		}
		if finishErr := s.repo.FinishOperation(op, err, time.Now().UTC()); finishErr != nil {
			if firstErr == nil {
				firstErr = finishErr
			}
		}
	}
}

func (s *Service) recordProviderFailure(providerID int64, err error, now time.Time) error {
	if providerID <= 0 || err == nil {
		return nil
	}
	var retryAfter time.Time
	var retry *RetryAfterError
	if errors.As(err, &retry) {
		retryAfter = retry.RetryAfter.UTC()
	}
	switch {
	case errors.Is(err, ErrProviderQuota):
		if healthErr := s.repo.UpdateProviderHealth(providerID, "quota_exhausted", err.Error(), retryAfter); healthErr != nil {
			return healthErr
		}
		exhausted := 0
		return s.repo.UpdateProviderQuota(providerID, &exhausted, retryAfter)
	case errors.Is(err, ErrProviderAuth):
		return s.repo.UpdateProviderHealth(providerID, "auth_failed", err.Error(), retryAfter)
	case errors.Is(err, ErrProviderRate):
		if retryAfter.IsZero() {
			retryAfter = now.Add(15 * time.Minute).UTC()
		}
		return s.repo.UpdateProviderHealth(providerID, "rate_limited", err.Error(), retryAfter)
	}
	return nil
}

func (s *Service) RecoverRemovals() error { return s.repo.RecoverRemovals() }

func (s *Service) Events(mediaID int64) ([]SubtitleEvent, error) { return s.repo.ListEvents(mediaID) }

func (s *Service) processRemoval(op *Operation) error {
	var path, mediaPath, state, actor string
	if err := s.repo.db.QueryRow(`SELECT s.path,`+libraryPathExpr+`,s.state,COALESCE(s.removed_by,'system') FROM subtitle_files s JOIN fulfillment_verified_media_files f ON f.id=s.verified_media_file_id WHERE s.id=?`, op.SubtitleFileID).Scan(&path, &mediaPath, &state, &actor); err != nil {
		return err
	}
	if state == "removed" {
		return nil
	}
	if state != "removing" {
		if _, err := s.repo.db.Exec(`UPDATE subtitle_files SET state='removing',removed_by=? WHERE id=? AND state IN ('staged','active')`, op.Actor, op.SubtitleFileID); err != nil {
			return err
		}
	}
	return s.repo.recoverRemoval(op.SubtitleFileID, path, mediaPath, actor)
}

func (s *Service) process(ctx context.Context, op *Operation) error {
	if op.Action == "remove" {
		return s.processRemoval(op)
	}
	if op.Action != "search" {
		return fmt.Errorf("this server does not know how to run that kind of subtitle job")
	}
	media, err := s.repo.Media(op.VerifiedMediaFileID)
	if err != nil {
		return err
	}
	var intentID int64
	if err = s.repo.db.QueryRow(`SELECT intent_id FROM fulfillment_verified_media_files WHERE id=?`, media.VerifiedMediaID).Scan(&intentID); err != nil {
		return err
	}
	profile, err := s.repo.ProfileForIntent(intentID)
	if err != nil {
		return err
	}
	if profile == nil {
		return nil
	}
	if strings.HasPrefix(op.IdempotencyKey, "subtitle-reconcile:") {
		if !profile.Enabled || !profile.Monitored {
			return s.repo.CancelOperations(media.VerifiedMediaID)
		}
		providerID, err := s.eligibleProviderID()
		if err != nil {
			return err
		}
		_, err = s.evaluateAndScheduleWithProvider(*profile, media, providerID)
		return err
	}
	wanted, err := s.repo.ListWanted(media.VerifiedMediaID)
	if err != nil {
		return err
	}
	upgrades := UpgradeVariants(*profile, wanted)
	outstanding := len(upgrades) > 0
	for _, requirement := range wanted {
		if requirement.State == StateWanted {
			outstanding = true
			break
		}
	}
	if !outstanding {
		return nil
	}
	_, providerID, err := s.providerForOperation(op)
	if err != nil {
		return err
	}
	if providerID != op.ProviderID {
		op.ProviderID = providerID
	}
	if err := s.repo.PersistOperationProvider(op); err != nil {
		return err
	}
	results, err := s.Search(ctx, media.VerifiedMediaID, providerID, profile.ID)
	if err != nil {
		return err
	}
	return s.downloadBest(ctx, media.VerifiedMediaID, results, wanted, upgrades)
}

// maxDownloadsPerVariant bounds how many candidates one run spends download
// quota on for a variant whose best candidates keep failing validation.
const maxDownloadsPerVariant = 3

// downloadBest installs the best-ranked automatic candidate for every variant
// still wanted or due an upgrade. A candidate whose file fails validation is
// skipped for the next best; a provider failure stops the run so the provider
// backoff applies. Any variant left without a subtitle reports
// ErrNoSafeCandidate so the operation is retried later.
func (s *Service) downloadBest(ctx context.Context, mediaID int64, results []MatchResult, wanted []Wanted, upgrades []Variant) error {
	RankResults(results)
	pending := map[Variant]bool{}
	for _, requirement := range wanted {
		if requirement.State == StateWanted {
			pending[variantKey(requirement.Variant)] = true
		}
	}
	for _, upgrade := range upgrades {
		pending[variantKey(upgrade)] = true
	}
	attempts := map[Variant]int{}
	var lastErr error
	for _, result := range results {
		if result.Rejected || result.Confidence != "high" {
			continue
		}
		key := variantKey(Variant{Language: result.Candidate.Language, Kind: result.Candidate.Kind, HearingImpaired: result.Candidate.HearingImpaired})
		if !pending[key] || attempts[key] >= maxDownloadsPerVariant {
			continue
		}
		attempts[key]++
		_, err := s.Download(ctx, mediaID, result.Candidate.ID)
		if err == nil {
			delete(pending, key)
			continue
		}
		if providerFailure(err) {
			return err
		}
		lastErr = err
	}
	if len(pending) == 0 {
		return nil
	}
	if lastErr != nil {
		return fmt.Errorf("%w (last download failed: %v)", ErrNoSafeCandidate, lastErr)
	}
	return ErrNoSafeCandidate
}

func variantKey(v Variant) Variant {
	v = canonicalVariant(v)
	v.Language = NormalizeLanguage(v.Language)
	return v
}

// providerFailure reports an error about the provider rather than the
// candidate: trying another candidate from the same provider cannot help.
func providerFailure(err error) bool {
	var retry *RetryAfterError
	return errors.As(err, &retry) || errors.Is(err, ErrProviderAuth) || errors.Is(err, ErrProviderQuota) ||
		errors.Is(err, ErrProviderRate) || errors.Is(err, ErrProviderDown) || errors.Is(err, ErrProviderCredentials) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// adoptSidecars records subtitle files that already sit beside the media file,
// so a library migrated from another manager is not downloaded a second time.
// A file already tracked is skipped before it is read, and a failure on one
// file does not stop the remaining ones.
func (s *Service) adoptSidecars(media Media) error {
	var firstErr error
	for _, sidecar := range DiscoverSidecars(media.Path) {
		tracked, err := s.repo.TrackedByPath(sidecar.Path)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if tracked {
			continue
		}
		data, err := readSubtitleFile(sidecar.Path)
		if err != nil {
			continue
		}
		if _, _, err := NormalizeSubtitle(data); err != nil {
			continue
		}
		if err := s.repo.AdoptImported(media, sidecar.Variant, sidecar.Path, data); err != nil {
			if errors.Is(err, ErrMediaReplaced) {
				return firstErr
			}
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (s *Service) upgradeTargets(mediaID int64) ([]Variant, error) {
	profile, err := s.repo.ProfileForMedia(mediaID)
	if err != nil || profile == nil {
		return nil, err
	}
	wanted, err := s.repo.ListWanted(mediaID)
	if err != nil {
		return nil, err
	}
	return UpgradeVariants(*profile, wanted), nil
}

// supersede retires imported subtitles this import outranks in the profile
// fallback order, so an upgrade replaces the previous file instead of leaving a
// second one beside it. It retires only what UpgradeVariants considers
// upgradable, so a language the profile never asked for is left alone.
func (s *Service) supersede(media Media, variant Variant) error {
	profile, err := s.repo.ProfileForMedia(media.VerifiedMediaID)
	if err != nil || profile == nil {
		return err
	}
	NormalizeProfile(profile)
	if !profile.Enabled || !profile.Monitored || !profile.AllowFallback || profile.CutoffLanguage == "" {
		return nil
	}
	cutoff := languageIndex(profile.Languages, profile.CutoffLanguage)
	if cutoff < 0 {
		return nil
	}
	kept := languageIndex(profile.Languages, variant.Language)
	if kept < 0 || kept > cutoff {
		return nil
	}
	files, err := s.repo.ListImported(media.VerifiedMediaID)
	if err != nil {
		return err
	}
	replaced := false
	for _, file := range files {
		if file.State == "removing" || file.State == "removed" || file.Kind != variant.Kind {
			continue
		}
		index := languageIndex(profile.Languages, file.Language)
		if index < 0 || index <= kept || index <= cutoff {
			continue
		}
		if err := s.repo.RemoveImported(file.ID, "system"); err != nil {
			return err
		}
		replaced = true
	}
	if !replaced {
		return nil
	}
	current, err := s.repo.Media(media.VerifiedMediaID)
	if err != nil {
		return err
	}
	_, err = s.EvaluateAndStore(*profile, current)
	return err
}

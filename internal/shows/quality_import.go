package shows

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

// QualityImportCommitter records a committed episode import in its quality history; the current
// pointer swaps atomically inside the import transaction.
type QualityImportCommitter struct {
	shows       *Repository
	fulfillment *fulfillment.Repository
	quality     *quality.Service
}

func NewQualityImportCommitter(shows *Repository, repo *fulfillment.Repository, profiles *quality.Service) (*QualityImportCommitter, error) {
	if shows == nil || repo == nil || profiles == nil {
		return nil, fmt.Errorf("episode quality import committer requires repositories and profiles")
	}
	return &QualityImportCommitter{shows: shows, fulfillment: repo, quality: profiles}, nil
}

// decodeEpisodeRelease returns the zero release for an empty payload.
func decodeEpisodeRelease(encoded []byte) (parser.ParsedRelease, error) {
	if len(encoded) == 0 {
		return parser.ParsedRelease{}, nil
	}
	return indexer.DecodeParsedRelease(encoded)
}

func attemptParsedEvidence(c *QualityImportCommitter, attempt *fulfillment.DownloadAttempt) ([]byte, error) {
	if attempt.CandidateID == 0 {
		return nil, nil
	}
	candidate, err := c.fulfillment.GetCandidate(attempt.CandidateID)
	if err != nil {
		return nil, err
	}
	return candidate.Parsed, nil
}

// ValidateImport repeats the versioned profile and upgrade comparison after a
// download completes, before its bytes can become visible or committed.
func (c *QualityImportCommitter) ValidateImport(_ context.Context, attemptID int64) error {
	attempt, err := c.fulfillment.GetAttempt(attemptID)
	if err != nil {
		return err
	}
	intent, err := c.fulfillment.GetIntent(attempt.IntentID)
	if err != nil {
		return err
	}
	if intent == nil {
		return fmt.Errorf("episode import has no intent")
	}
	showID, _, _, ok := ParseEpisodeKey(intent.ExternalKey)
	if !ok {
		return fmt.Errorf("episode import intent is not episode-scoped")
	}
	show, err := c.shows.GetByTmdbID(showID)
	if err != nil {
		return fmt.Errorf("get show: %w", err)
	}
	if show == nil {
		return fmt.Errorf("get show: tmdb id %d not found", showID)
	}
	profile, err := c.quality.Get(show.QualityProfileID)
	if err != nil {
		return err
	}
	if profile == nil || attempt.SelectedProfileID != profile.ID || attempt.SelectedProfileVersion != profile.PolicyVersion {
		return fmt.Errorf("episode quality profile changed before import")
	}
	if attempt.CandidateID == 0 {
		return fmt.Errorf("episode import has no candidate quality evidence")
	}
	candidate, err := c.fulfillment.GetCandidate(attempt.CandidateID)
	if err != nil {
		return err
	}
	parsed, err := decodeEpisodeRelease(candidate.Parsed)
	if err != nil {
		return fmt.Errorf("decode imported candidate evidence: %w", err)
	}
	current, err := c.shows.CurrentEpisodeQualityVersion(attempt.IntentID)
	if err != nil {
		return err
	}
	if current != nil && current.AttemptID == attemptID {
		return nil
	}
	decision := EvaluateUpgrade(profile, current, quality.GetQualityByAttributes(&parsed).ID, parsed,
		indexer.FormatInput{SizeBytes: candidate.SizeBytes, OriginalLanguage: indexer.LanguageName(show.OriginalLanguage)})
	if !decision.Wanted {
		return fmt.Errorf("episode import no longer wanted: %s", decision.Reason)
	}
	return nil
}

// CommitImportedMedia records the current version in the import transaction, but only for a file
// that covers this intent's own episode. Pack siblings are fanned out by coverage sync; recording a
// sibling's file as current would make EvaluateUpgrade reject every later candidate as not_an_upgrade.
func (c *QualityImportCommitter) CommitImportedMedia(_ context.Context, tx *sql.Tx, file *fulfillment.ImportedMediaFile) error {
	if file == nil {
		return fmt.Errorf("episode quality import commit requires imported media")
	}
	intent, err := c.fulfillment.GetIntent(file.IntentID)
	if err != nil {
		return err
	}
	if !episodeFileCovers(intent, file) {
		return nil
	}
	attempt, err := c.fulfillment.GetAttempt(file.AttemptID)
	if err != nil {
		return err
	}
	parsedBytes, err := attemptParsedEvidence(c, attempt)
	if err != nil {
		return err
	}
	parsed, err := decodeEpisodeRelease(parsedBytes)
	if err != nil {
		return fmt.Errorf("decode imported candidate evidence: %w", err)
	}
	evidence, err := json.Marshal(parsed)
	if err != nil {
		return fmt.Errorf("encode imported candidate evidence: %w", err)
	}
	return c.shows.RecordEpisodeQualityVersionTx(tx, &EpisodeQualityVersion{
		IntentID:        file.IntentID,
		AttemptID:       attempt.ID,
		ImportedMediaID: file.ID,
		QualityID:       quality.GetQualityByAttributes(&parsed).ID,
		ParsedEvidence:  evidence,
		ProfileID:       attempt.SelectedProfileID,
		ProfileVersion:  attempt.SelectedProfileVersion,
		CreatedAt:       file.ImportedAt,
	})
}

// episodeFileCovers reports whether a committed file's claimed episodes
// include the intent's own episode. Non-episode-scoped external keys (movies,
// keys that do not parse) are always covered, preserving single-file flows.
func episodeFileCovers(intent *fulfillment.Intent, file *fulfillment.ImportedMediaFile) bool {
	_, season, episode, ok := ParseEpisodeKey(intent.ExternalKey)
	if !ok {
		return true
	}
	for _, ref := range file.Episodes {
		if ref.Season == season && ref.Episode == episode {
			return true
		}
	}
	return false
}

// RecoverNonCoveringCurrentVersions clears current-version rows whose file does not cover the
// intent's own episode, since such a row blocks re-selection forever. It runs once at startup.
func (c *QualityImportCommitter) RecoverNonCoveringCurrentVersions() (int, error) {
	versions, err := c.shows.ListCurrentEpisodeQualityVersions()
	if err != nil {
		return 0, err
	}
	recovered := 0
	for _, v := range versions {
		intent, err := c.fulfillment.GetIntent(v.IntentID)
		if err != nil {
			return recovered, err
		}
		file, err := c.fulfillment.GetImportedMedia(v.ImportedMediaID)
		if err != nil {
			return recovered, err
		}
		if episodeFileCovers(intent, file) {
			continue
		}
		if err := c.shows.ClearCurrentEpisodeQualityVersion(v.ID); err != nil {
			return recovered, err
		}
		recovered++
	}
	return recovered, nil
}

package movies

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

// QualityImportCommitter records a committed movie import in its quality history; the current pointer swaps atomically.
type QualityImportCommitter struct {
	movies      *Repository
	fulfillment *fulfillment.Repository
	quality     *quality.Service
}

// decodeMovieRelease returns the zero release for an empty payload.
func decodeMovieRelease(encoded []byte) (parser.ParsedRelease, error) {
	if len(encoded) == 0 {
		return parser.ParsedRelease{}, nil
	}
	return indexer.DecodeParsedRelease(encoded)
}

func NewQualityImportCommitter(movies *Repository, repo *fulfillment.Repository, profiles *quality.Service) (*QualityImportCommitter, error) {
	if movies == nil || repo == nil || profiles == nil {
		return nil, fmt.Errorf("movie quality import committer requires repositories and profiles")
	}
	return &QualityImportCommitter{movies: movies, fulfillment: repo, quality: profiles}, nil
}

// ValidateImport repeats the versioned profile and upgrade comparison after a
// download completes, before its bytes can become visible or committed.
func (c *QualityImportCommitter) ValidateImport(_ context.Context, attemptID int64) error {
	attempt, err := c.fulfillment.GetAttempt(attemptID)
	if err != nil {
		return err
	}
	movie, err := c.movies.GetByFulfillmentIntentID(attempt.IntentID)
	if err != nil || movie == nil {
		return err
	}
	profile, err := c.quality.Get(movie.QualityProfileID)
	if err != nil {
		return err
	}
	// Judge the download against the profile as it is now, not the version it was grabbed under:
	// any profile or custom-format edit bumps the version, and refusing on that alone failed
	// imports the current profile still wants, permanently.
	if profile == nil {
		return fmt.Errorf("movie quality profile %d not found", movie.QualityProfileID)
	}
	if attempt.CandidateID == 0 {
		return fmt.Errorf("movie import has no candidate quality evidence")
	}
	candidate, err := c.fulfillment.GetCandidate(attempt.CandidateID)
	if err != nil {
		return err
	}
	parsed, err := decodeMovieRelease(candidate.Parsed)
	if err != nil {
		return fmt.Errorf("decode imported candidate evidence: %w", err)
	}
	current, err := c.movies.CurrentQualityVersion(movie.ID)
	if err != nil {
		return err
	}
	decision := EvaluateUpgrade(profile, current, quality.GetQualityByAttributes(&parsed).ID, parsed,
		indexer.FormatInput{SizeBytes: candidate.SizeBytes, OriginalLanguage: indexer.LanguageName(movie.OriginalLanguage)})
	if !decision.Wanted {
		return fmt.Errorf("movie import no longer wanted: %s", decision.Reason)
	}
	return nil
}

func (c *QualityImportCommitter) CommitImportedMedia(_ context.Context, tx *sql.Tx, file *fulfillment.ImportedMediaFile) error {
	if file == nil {
		return fmt.Errorf("movie quality import commit requires imported media")
	}
	movie, err := c.movies.GetByFulfillmentIntentID(file.IntentID)
	if err != nil {
		return err
	}
	if movie == nil {
		return nil
	}
	// Committed in the same transaction as the imported media, so availability cannot precede the import.
	if _, err := tx.Exec(`UPDATE movies SET has_file=TRUE WHERE id=?`, movie.ID); err != nil {
		return fmt.Errorf("project imported movie availability: %w", err)
	}
	attempt, err := c.fulfillment.GetAttempt(file.AttemptID)
	if err != nil {
		return err
	}
	parsed := parser.ParsedRelease{}
	if attempt.CandidateID != 0 {
		candidate, err := c.fulfillment.GetCandidate(attempt.CandidateID)
		if err != nil {
			return err
		}
		parsed, err = decodeMovieRelease(candidate.Parsed)
		if err != nil {
			return fmt.Errorf("decode imported candidate evidence: %w", err)
		}
	}
	evidence, err := json.Marshal(parsed)
	if err != nil {
		return fmt.Errorf("encode imported candidate evidence: %w", err)
	}
	return c.movies.RecordCurrentQualityVersionTx(tx, &MovieQualityVersion{
		MovieID:         movie.ID,
		AttemptID:       attempt.ID,
		ImportedMediaID: file.ID,
		QualityID:       quality.GetQualityByAttributes(&parsed).ID,
		ParsedEvidence:  evidence,
		ProfileID:       attempt.SelectedProfileID,
		ProfileVersion:  attempt.SelectedProfileVersion,
		CreatedAt:       file.ImportedAt,
	})
}

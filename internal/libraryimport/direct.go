package libraryimport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
)

// Typed file-validation errors returned by CheckFile, RegisterMovieFile, and
// RegisterEpisodeFile before any database state is mutated.
var (
	ErrFileMissing     = errors.New("media file does not exist")
	ErrFileSymlink     = errors.New("media file is a symlink")
	ErrFileNotRegular  = errors.New("media path is not a regular file")
	ErrPathOutsideRoot = errors.New("media file escapes root folder")
)

// DirectMovieFile describes an existing movie file on disk to register in place
// without moving, copying, or scanning.
type DirectMovieFile struct {
	TmdbID              int
	MovieID             int // optional existing movies.id; when 0, matched by TmdbID or created via Movies.Add after fulfilling the intent
	Title               string
	Year                int
	Monitored           bool
	QualityProfileID    int
	RootFolderPath      string
	MinimumAvailability string // optional; applied when RegisterMovieFile creates the movie row
	FilePath            string
	QualityID           int    // optional ArrGo quality ID (1..15); 0 falls back to filename/ffprobe detection
	ReleaseGroup        string // optional release group hint (e.g. from Radarr)
	SceneName           string // optional original release/scene name hint (e.g. from Radarr)
}

// DirectEpisodeFile describes an existing episode (or multi-episode) file on
// disk to register in place without moving, copying, or scanning.
type DirectEpisodeFile struct {
	ShowTmdbID       int
	ShowTitle        string
	ShowYear         int
	Monitored        bool
	QualityProfileID int
	RootFolderPath   string
	FilePath         string
	Episodes         []parser.EpisodeRef // one or more episodes covered by FilePath
	QualityID        int                 // optional ArrGo quality ID (1..15); 0 falls back to filename/ffprobe detection
	ReleaseGroup     string              // optional release group hint (e.g. from Sonarr)
	SceneName        string              // optional original release/scene name hint (e.g. from Sonarr)
}

// RegisterOutcome summarizes the result of RegisterMovieFile or RegisterEpisodeFile.
type RegisterOutcome struct {
	IntentID           int64
	IntentIDs          []int64
	MovieID            int
	ImportedMediaID    int64
	ImportedMediaIDs   []int64
	QualityID          int
	RegisteredEpisodes int
	AlreadyFulfilled   bool
}

// CheckFile verifies that filePath is an existing, regular, non-symlink file
// contained within rootPath (including after resolving parent symlinks). It
// never moves, modifies, or deletes files.
func CheckFile(rootPath, filePath string) error {
	_, _, err := validateDirectFile(rootPath, filePath)
	return err
}

func validateDirectFile(rootPath, filePath string) (string, int64, error) {
	if strings.TrimSpace(rootPath) == "" || !filepath.IsAbs(rootPath) {
		return "", 0, fmt.Errorf("%w: root folder path must be absolute", ErrInvalidRequest)
	}
	if strings.TrimSpace(filePath) == "" {
		return "", 0, fmt.Errorf("%w: file path is required", ErrInvalidRequest)
	}
	if !filepath.IsAbs(filePath) {
		return "", 0, fmt.Errorf("%w: %s", ErrPathOutsideRoot, filePath)
	}
	cleanRoot := filepath.Clean(rootPath)
	cleanPath := filepath.Clean(filePath)
	rel, err := filepath.Rel(cleanRoot, cleanPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", 0, fmt.Errorf("%w: %s", ErrPathOutsideRoot, cleanPath)
	}
	info, err := os.Lstat(cleanPath)
	if errors.Is(err, os.ErrNotExist) {
		return "", 0, fmt.Errorf("%w: %s", ErrFileMissing, cleanPath)
	}
	if err != nil {
		return "", 0, fmt.Errorf("stat %s: %w", cleanPath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", 0, fmt.Errorf("%w: %s", ErrFileSymlink, cleanPath)
	}
	if !info.Mode().IsRegular() {
		return "", 0, fmt.Errorf("%w: %s", ErrFileNotRegular, cleanPath)
	}
	checkedPath, size, err := checkFile(cleanRoot, cleanPath)
	if err != nil {
		var permanent *permanentError
		if errors.As(err, &permanent) {
			switch {
			case strings.HasPrefix(permanent.reason, reasonFileMissing):
				return "", 0, fmt.Errorf("%w: %s", ErrFileMissing, cleanPath)
			case strings.Contains(permanent.reason, "outside the library root"):
				return "", 0, fmt.Errorf("%w: %s", ErrPathOutsideRoot, cleanPath)
			default:
				return "", 0, fmt.Errorf("%w: %s", ErrFileNotRegular, cleanPath)
			}
		}
		return "", 0, err
	}
	return checkedPath, size, nil
}

// RegisterMovieFile validates an existing movie file on disk and registers it
// in place as fulfilled media (mode='existing') with quality version evidence.
// The movie intent is fulfilled before adding a missing movie row so lifecycle
// automation never triggers a spurious download. Re-registering an already
// adopted file or fulfilled intent is idempotent and returns AlreadyFulfilled=true.
func (s *Service) RegisterMovieFile(ctx context.Context, req DirectMovieFile) (RegisterOutcome, error) {
	if err := ctx.Err(); err != nil {
		return RegisterOutcome{}, err
	}
	path, size, err := validateDirectFile(req.RootFolderPath, req.FilePath)
	if err != nil {
		return RegisterOutcome{}, err
	}
	movieRepo := movies.NewRepository(s.deps.DB)
	var existingMovie *movies.Movie
	if req.MovieID > 0 {
		existingMovie, err = movieRepo.Get(req.MovieID)
		if err != nil {
			return RegisterOutcome{}, fmt.Errorf("load movie %d: %w", req.MovieID, err)
		}
		if existingMovie == nil {
			return RegisterOutcome{}, fmt.Errorf("movie %d not found: %w", req.MovieID, ErrInvalidRequest)
		}
		if req.TmdbID == 0 {
			req.TmdbID = existingMovie.TmdbID
		} else if existingMovie.TmdbID != req.TmdbID {
			return RegisterOutcome{}, fmt.Errorf("movie %d has tmdb id %d, not %d: %w", req.MovieID, existingMovie.TmdbID, req.TmdbID, ErrInvalidRequest)
		}
	} else {
		if req.TmdbID <= 0 {
			return RegisterOutcome{}, fmt.Errorf("movie tmdb id is required: %w", ErrInvalidRequest)
		}
		existingMovie, err = movieRepo.GetByTmdbID(req.TmdbID)
		if err != nil {
			return RegisterOutcome{}, fmt.Errorf("load movie by tmdb id %d: %w", req.TmdbID, err)
		}
		if existingMovie == nil && s.deps.Movies == nil {
			return RegisterOutcome{}, fmt.Errorf("movies service unavailable")
		}
	}

	q, err := s.resolveDirectQuality(ctx, path, req.QualityProfileID, req.QualityID, req.ReleaseGroup, req.SceneName)
	if err != nil {
		return RegisterOutcome{}, err
	}

	cleanRoot := filepath.Clean(req.RootFolderPath)
	intent, _, err := s.engine.CreateIntent(fulfillment.CreateIntentCommand{
		MediaType:        fulfillment.MediaTypeMovie,
		ExternalKey:      fmt.Sprintf("tmdb:%d", req.TmdbID),
		Title:            req.Title,
		Year:             req.Year,
		Monitored:        req.Monitored,
		QualityProfileID: req.QualityProfileID,
		RootFolderPath:   cleanRoot,
		Actor:            fulfillment.ActorSystem,
		IdempotencyKey:   fmt.Sprintf("movie-intake:%d", req.TmdbID),
	})
	if err != nil {
		return RegisterOutcome{}, fmt.Errorf("create movie intent: %w", err)
	}

	file, created, conflict, err := s.adoptDirect(fulfillment.AdoptExistingCommand{
		IntentID:       intent.ID,
		Path:           path,
		SizeBytes:      size,
		Actor:          fulfillment.ActorSystem,
		IdempotencyKey: fmt.Sprintf("libraryimport:%d:%s", intent.ID, path),
	})
	if err != nil {
		return RegisterOutcome{}, fmt.Errorf("adopt %s: %w", filepath.Base(path), err)
	}
	if conflict {
		outcome := RegisterOutcome{
			IntentID:         intent.ID,
			IntentIDs:        []int64{intent.ID},
			AlreadyFulfilled: true,
		}
		if existingMovie != nil {
			outcome.MovieID = existingMovie.ID
			if current, err := movieRepo.CurrentQualityVersion(existingMovie.ID); err == nil && current != nil {
				outcome.ImportedMediaID = current.ImportedMediaID
				outcome.ImportedMediaIDs = []int64{current.ImportedMediaID}
				outcome.QualityID = current.QualityID
			}
		}
		return outcome, nil
	}

	// The intent is fulfilled before the movie is added, so the lifecycle never searches for it.
	movie := existingMovie
	if movie == nil {
		movie = &movies.Movie{
			TmdbID:              req.TmdbID,
			Title:               req.Title,
			Year:                req.Year,
			Monitored:           req.Monitored,
			QualityProfileID:    req.QualityProfileID,
			RootFolderPath:      cleanRoot,
			MinimumAvailability: req.MinimumAvailability,
		}
		if err := s.deps.Movies.Add(movie, false); err != nil {
			return RegisterOutcome{}, fmt.Errorf("add movie: %w", err)
		}
	}

	current, err := movieRepo.CurrentQualityVersion(movie.ID)
	if err != nil {
		return RegisterOutcome{}, fmt.Errorf("load movie quality version: %w", err)
	}
	recordedQualityID := q.id
	if current != nil {
		recordedQualityID = current.QualityID
	} else {
		tx, err := s.deps.DB.DB.Begin()
		if err != nil {
			return RegisterOutcome{}, fmt.Errorf("begin movie quality tx: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.Exec(`UPDATE movies SET has_file=TRUE, fulfillment_intent_id=COALESCE(NULLIF(fulfillment_intent_id, 0), ?) WHERE id=?`, intent.ID, movie.ID); err != nil {
			return RegisterOutcome{}, fmt.Errorf("mark movie available: %w", err)
		}
		if err := movieRepo.RecordCurrentQualityVersionTx(tx, &movies.MovieQualityVersion{
			MovieID:         movie.ID,
			AttemptID:       file.AttemptID,
			ImportedMediaID: file.ID,
			QualityID:       q.id,
			ParsedEvidence:  q.evidence,
			ProfileID:       q.profileID,
			ProfileVersion:  q.profileVersion,
			CreatedAt:       file.ImportedAt,
		}); err != nil {
			return RegisterOutcome{}, fmt.Errorf("record movie quality version: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return RegisterOutcome{}, fmt.Errorf("commit movie quality version: %w", err)
		}
	}

	return RegisterOutcome{
		IntentID:         intent.ID,
		IntentIDs:        []int64{intent.ID},
		MovieID:          movie.ID,
		ImportedMediaID:  file.ID,
		ImportedMediaIDs: []int64{file.ID},
		QualityID:        recordedQualityID,
		AlreadyFulfilled: !created && current != nil,
	}, nil
}

// RegisterEpisodeFile validates an existing episode (or multi-episode) file on
// disk and registers it in place for every covered episode intent with quality
// version evidence. Re-registering already-fulfilled episodes is idempotent and
// returns AlreadyFulfilled=true without duplicating records.
func (s *Service) RegisterEpisodeFile(ctx context.Context, req DirectEpisodeFile) (RegisterOutcome, error) {
	if err := ctx.Err(); err != nil {
		return RegisterOutcome{}, err
	}
	if req.ShowTmdbID <= 0 {
		return RegisterOutcome{}, fmt.Errorf("show tmdb id is required: %w", ErrInvalidRequest)
	}
	covers, err := normalizeEpisodes(req.Episodes)
	if err != nil {
		return RegisterOutcome{}, err
	}
	path, size, err := validateDirectFile(req.RootFolderPath, req.FilePath)
	if err != nil {
		return RegisterOutcome{}, err
	}
	q, err := s.resolveDirectQuality(ctx, path, req.QualityProfileID, req.QualityID, req.ReleaseGroup, req.SceneName)
	if err != nil {
		return RegisterOutcome{}, err
	}

	cleanRoot := filepath.Clean(req.RootFolderPath)
	showRepo := shows.NewRepository(s.deps.DB)
	outcome := RegisterOutcome{
		IntentIDs:        make([]int64, 0, len(covers)),
		ImportedMediaIDs: make([]int64, 0, len(covers)),
		QualityID:        q.id,
	}
	alreadyFulfilledCount := 0
	existingQualityID := 0

	for _, ep := range covers {
		if err := ctx.Err(); err != nil {
			return RegisterOutcome{}, err
		}
		intent, _, err := s.engine.CreateIntent(fulfillment.CreateIntentCommand{
			MediaType:        fulfillment.MediaTypeEpisode,
			ExternalKey:      fmt.Sprintf("tmdb:%d:s%de%d", req.ShowTmdbID, ep.Season, ep.Episode),
			Title:            fmt.Sprintf("%s S%02dE%02d", req.ShowTitle, ep.Season, ep.Episode),
			Year:             req.ShowYear,
			Monitored:        req.Monitored,
			QualityProfileID: req.QualityProfileID,
			RootFolderPath:   cleanRoot,
			Actor:            fulfillment.ActorSystem,
			IdempotencyKey:   fmt.Sprintf("episode-intent:%d:%d:%d", req.ShowTmdbID, ep.Season, ep.Episode),
		})
		if err != nil {
			return RegisterOutcome{}, fmt.Errorf("create episode intent s%de%d: %w", ep.Season, ep.Episode, err)
		}
		outcome.IntentIDs = append(outcome.IntentIDs, intent.ID)

		file, created, conflict, err := s.adoptDirect(fulfillment.AdoptExistingCommand{
			IntentID:       intent.ID,
			Path:           path,
			SizeBytes:      size,
			ShowTMDbID:     req.ShowTmdbID,
			Episodes:       covers,
			Actor:          fulfillment.ActorSystem,
			IdempotencyKey: fmt.Sprintf("libraryimport:%d:%s", intent.ID, path),
		})
		if err != nil {
			return RegisterOutcome{}, fmt.Errorf("adopt episode s%de%d: %w", ep.Season, ep.Episode, err)
		}
		if conflict {
			alreadyFulfilledCount++
			if current, err := showRepo.CurrentEpisodeQualityVersion(intent.ID); err == nil && current != nil {
				outcome.ImportedMediaIDs = append(outcome.ImportedMediaIDs, current.ImportedMediaID)
				if existingQualityID == 0 {
					existingQualityID = current.QualityID
				}
			}
			continue
		}

		outcome.ImportedMediaIDs = append(outcome.ImportedMediaIDs, file.ID)
		current, err := showRepo.CurrentEpisodeQualityVersion(intent.ID)
		if err != nil {
			return RegisterOutcome{}, fmt.Errorf("load episode quality version for intent %d: %w", intent.ID, err)
		}
		if current != nil {
			if existingQualityID == 0 {
				existingQualityID = current.QualityID
			}
			if !created {
				alreadyFulfilledCount++
				continue
			}
			outcome.RegisteredEpisodes++
			continue
		}

		tx, err := s.deps.DB.DB.Begin()
		if err != nil {
			return RegisterOutcome{}, fmt.Errorf("begin episode quality tx: %w", err)
		}
		if err := showRepo.RecordEpisodeQualityVersionTx(tx, &shows.EpisodeQualityVersion{
			IntentID:        intent.ID,
			AttemptID:       file.AttemptID,
			ImportedMediaID: file.ID,
			QualityID:       q.id,
			ParsedEvidence:  q.evidence,
			ProfileID:       q.profileID,
			ProfileVersion:  q.profileVersion,
			CreatedAt:       file.ImportedAt,
		}); err != nil {
			_ = tx.Rollback()
			return RegisterOutcome{}, fmt.Errorf("record episode quality version: %w", err)
		}
		if err := tx.Commit(); err != nil {
			_ = tx.Rollback()
			return RegisterOutcome{}, fmt.Errorf("commit episode quality version: %w", err)
		}
		outcome.RegisteredEpisodes++
	}

	if len(outcome.IntentIDs) > 0 {
		outcome.IntentID = outcome.IntentIDs[0]
	}
	if len(outcome.ImportedMediaIDs) > 0 {
		outcome.ImportedMediaID = outcome.ImportedMediaIDs[0]
	}
	if outcome.RegisteredEpisodes == 0 && alreadyFulfilledCount == len(covers) {
		outcome.AlreadyFulfilled = true
		if existingQualityID != 0 {
			outcome.QualityID = existingQualityID
		}
	}
	return outcome, nil
}

// adoptDirect wraps AdoptExisting and distinguishes a fresh adoption (created),
// a same-path replay (!created && !conflict), and an intent already fulfilled
// with different media (conflict).
func (s *Service) adoptDirect(cmd fulfillment.AdoptExistingCommand) (file *fulfillment.ImportedMediaFile, created, conflict bool, err error) {
	file, created, err = s.engine.AdoptExisting(cmd)
	var cmdErr *fulfillment.CommandError
	if errors.As(err, &cmdErr) && cmdErr.Kind == fulfillment.ErrKindConflict {
		intent, getErr := s.engine.GetIntent(cmd.IntentID)
		if getErr == nil && intent.State == fulfillment.IntentFulfilled {
			return nil, false, true, nil
		}
	}
	return file, created, false, err
}

func normalizeEpisodes(episodes []parser.EpisodeRef) ([]parser.EpisodeRef, error) {
	if len(episodes) == 0 {
		return nil, fmt.Errorf("at least one episode is required: %w", ErrInvalidRequest)
	}
	seen := make(map[parser.EpisodeRef]bool, len(episodes))
	out := make([]parser.EpisodeRef, 0, len(episodes))
	for _, ep := range episodes {
		if ep.Season < 0 || ep.Episode <= 0 {
			return nil, fmt.Errorf("invalid episode s%de%d: %w", ep.Season, ep.Episode, ErrInvalidRequest)
		}
		if seen[ep] {
			continue
		}
		seen[ep] = true
		out = append(out, ep)
	}
	return out, nil
}

// resolveDirectQuality resolves quality metadata for direct registration:
// explicit QualityID (1..15) takes precedence, while 0 falls back to qualityOf
// filename/ffprobe detection. ReleaseGroup and SceneName enrich parsed evidence.
func (s *Service) resolveDirectQuality(ctx context.Context, path string, profileID, qualityID int, releaseGroup, sceneName string) (fileQuality, error) {
	if s.deps.Quality == nil {
		return fileQuality{}, fmt.Errorf("quality service unavailable")
	}
	var explicit quality.Quality
	if qualityID != 0 {
		var ok bool
		explicit, ok = quality.GetQualityByID(qualityID)
		if !ok {
			return fileQuality{}, fmt.Errorf("quality id %d is outside valid range 1..15: %w", qualityID, ErrInvalidRequest)
		}
	}
	profile, err := s.deps.Quality.Get(profileID)
	if err != nil || profile == nil {
		return fileQuality{}, fmt.Errorf("load quality profile %d: %w", profileID, errors.Join(err, ErrInvalidRequest))
	}

	sceneName = strings.TrimSpace(sceneName)
	releaseGroup = strings.TrimSpace(releaseGroup)
	if qualityID == 0 && releaseGroup == "" && sceneName == "" {
		return s.qualityOf(ctx, path, profileID)
	}

	var parsed *parser.ParsedRelease
	if sceneName != "" {
		parsed = parser.Parse(sceneName)
		if parsed.Resolution == "" || parsed.Source == "" || parsed.Codec == "" {
			fromName := parser.Parse(filepath.Base(path))
			if parsed.Resolution == "" {
				parsed.Resolution = fromName.Resolution
			}
			if parsed.Source == "" {
				parsed.Source = fromName.Source
			}
			if parsed.Codec == "" {
				parsed.Codec = fromName.Codec
			}
		}
		parsed.RawTitle = sceneName
	} else {
		parsed = parser.Parse(filepath.Base(path))
	}

	if qualityID == 0 && s.deps.Probe != nil && (parsed.Resolution == "" || parsed.Codec == "") {
		if info, err := s.deps.Probe.ProbeVideo(ctx, path); err == nil {
			if parsed.Resolution == "" {
				parsed.Resolution = resolutionFor(info.Height)
			}
			if parsed.Codec == "" {
				parsed.Codec = codecFor(info.Codec)
			}
		}
	}
	if releaseGroup != "" {
		parsed.Group = releaseGroup
	}

	resolvedID := qualityID
	if resolvedID == 0 {
		resolvedID = quality.GetQualityByAttributes(parsed).ID
	} else {
		if parsed.Resolution == "" && explicit.Resolution != "" && explicit.Resolution != "Unknown" {
			parsed.Resolution = explicit.Resolution
		}
		if parsed.Source == "" && explicit.Source != "" && explicit.Source != "Unknown" {
			parsed.Source = explicit.Source
		}
	}
	evidence, err := json.Marshal(parsed)
	if err != nil {
		return fileQuality{}, fmt.Errorf("encode quality evidence: %w", err)
	}
	return fileQuality{
		id:             resolvedID,
		evidence:       evidence,
		profileID:      profile.ID,
		profileVersion: profile.PolicyVersion,
	}, nil
}

package libraryimport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
)

const importWorkAttempts = 5

// Reasons recorded on items; the UI shows them as-is.
const (
	reasonAlreadyHasMedia = "already_has_media"
	reasonFileMissing     = "file_missing"
	reasonUnsafeFile      = "unsafe_file"
	reasonNoVideo         = "no_video_file"
	reasonNoEpisodes      = "no_files_matched_to_episodes"
)

type jobPayload struct {
	ItemID int64 `json:"itemId"`
}

// permanentError is a problem a retry cannot fix; the item fails with Reason.
type permanentError struct{ reason string }

func (e *permanentError) Error() string { return e.reason }

// Register wires the import handler into the scheduler.
func (s *Service) Register(sched *fulfillment.Scheduler) error {
	if sched == nil || s.deps.Movies == nil || s.deps.Shows == nil || s.deps.Quality == nil {
		return fmt.Errorf("library import requires scheduler, movies, shows and quality services")
	}
	sched.RegisterHandler(WorkKindImportTitle, s.handle)
	return nil
}

// Queue turns reviewed items into durable import work. Items that are not
// matched (or failed with a match) are ignored; none eligible is an error.
func (s *Service) Queue(ctx context.Context, req QueueRequest) (*QueueResult, error) {
	if len(req.ItemIDs) == 0 {
		return nil, fmt.Errorf("no items selected: %w", ErrInvalidRequest)
	}
	mode := req.MonitoringMode
	switch mode {
	case "":
		mode = string(shows.MonitoringModeAll)
	case "all", "future", "missing":
	case "none":
		req.Monitored, mode = false, string(shows.MonitoringModeAll)
	default:
		return nil, fmt.Errorf("monitoring mode %q: %w", req.MonitoringMode, ErrInvalidRequest)
	}
	profile, err := s.deps.Quality.Get(req.QualityProfileID)
	if err != nil {
		return nil, fmt.Errorf("load quality profile %d: %w", req.QualityProfileID, err)
	}
	if profile == nil {
		return nil, fmt.Errorf("quality profile %d does not exist: %w", req.QualityProfileID, ErrInvalidRequest)
	}

	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	queued := 0
	seen := map[int64]bool{}
	for _, id := range req.ItemIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		item, err := s.repo.Get(id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if item.Match == nil || (item.State != StateMatched && item.State != StateFailed) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		intent, err := s.createIntent(item, req.Monitored, req.QualityProfileID)
		if err != nil {
			return nil, fmt.Errorf("create intent for %s: %w", item.Path, err)
		}
		item.State, item.Reason, item.IntentID = StateQueued, "", intent.ID
		item.QualityProfileID, item.Monitored, item.MonitoringMode = req.QualityProfileID, req.Monitored, ""
		if item.MediaType == MediaShow {
			item.MonitoringMode = mode
		}
		item.UpdatedAt = s.deps.Clock.Now()
		if err := s.repo.Upsert(item); err != nil {
			return nil, err
		}
		payload, _ := json.Marshal(jobPayload{ItemID: item.ID})
		if _, err := s.deps.Scheduler.Enqueue(WorkKindImportTitle, intent.ID, payload, s.deps.Clock.Now(), importWorkAttempts); err != nil && !errors.Is(err, fulfillment.ErrDuplicate) {
			return nil, fmt.Errorf("enqueue import of %s: %w", item.Path, err)
		}
		queued++
	}
	if queued == 0 {
		return nil, ErrNothingToImport
	}
	return &QueueResult{Queued: queued}, nil
}

func (s *Service) createIntent(item *Item, monitored bool, profileID int) (*fulfillment.Intent, error) {
	cmd := fulfillment.CreateIntentCommand{
		ExternalKey: fmt.Sprintf("tmdb:%d", item.Match.TmdbID), Title: item.Match.Title, Year: item.Match.Year,
		Monitored: monitored, QualityProfileID: profileID, RootFolderPath: item.RootPath, Actor: fulfillment.ActorSystem,
	}
	if item.MediaType == MediaMovie {
		cmd.MediaType, cmd.IdempotencyKey = fulfillment.MediaTypeMovie, fmt.Sprintf("movie-intake:%d", item.Match.TmdbID)
	} else {
		cmd.MediaType, cmd.IdempotencyKey = fulfillment.MediaTypeShow, fmt.Sprintf("show-intent:%d", item.Match.TmdbID)
	}
	intent, _, err := s.engine.CreateIntent(cmd)
	return intent, err
}

// update reloads the item under the scan lock so a concurrent scan never
// overwrites the result (or is overwritten by a stale copy).
func (s *Service) update(id int64, change func(*Item)) error {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	item, err := s.repo.Get(id)
	if err != nil {
		return err
	}
	change(item)
	item.UpdatedAt = s.deps.Clock.Now()
	return s.repo.Upsert(item)
}

func (s *Service) handle(ctx context.Context, work *fulfillment.WorkItem) error {
	var payload jobPayload
	if err := json.Unmarshal(work.Payload, &payload); err != nil {
		return nil // an undecodable payload can never succeed
	}
	item, err := s.repo.Get(payload.ItemID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if item.State != StateQueued || item.Match == nil {
		return nil
	}

	var result importResult
	if item.MediaType == MediaMovie {
		result, err = s.importMovie(ctx, item)
	} else {
		result, err = s.importShow(ctx, item)
	}
	var permanent *permanentError
	switch {
	case err == nil:
		return s.update(item.ID, func(it *Item) {
			it.State, it.Reason, it.ImportedFiles = StateImported, result.reason, result.files
		})
	case errors.As(err, &permanent):
		return s.update(item.ID, func(it *Item) { it.State, it.Reason = StateFailed, permanent.reason })
	case ctx.Err() != nil:
		return err
	case work.Attempts+1 >= work.MaxAttempts:
		saveErr := s.update(item.ID, func(it *Item) { it.State, it.Reason = StateFailed, "import_failed: "+err.Error() })
		return errors.Join(err, saveErr)
	default:
		saveErr := s.update(item.ID, func(it *Item) { it.Reason = "retrying: " + err.Error() })
		return errors.Join(err, saveErr)
	}
}

type importResult struct {
	files  int
	reason string
}

// checkFile accepts only a regular, non-symlink file whose resolved location
// stays inside the item's root; the import registers it where it is.
func checkFile(root, path string) (string, int64, error) {
	path = filepath.Clean(path)
	rel, err := filepath.Rel(filepath.Clean(root), path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", 0, &permanentError{reasonUnsafeFile + ": outside the library root"}
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", 0, &permanentError{reasonFileMissing + ": " + filepath.Base(path)}
	}
	if err != nil {
		return "", 0, fmt.Errorf("stat %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return "", 0, &permanentError{reasonUnsafeFile + ": not a regular file: " + filepath.Base(path)}
	}
	resolvedRoot, rootErr := filepath.EvalSymlinks(root)
	resolvedDir, dirErr := filepath.EvalSymlinks(filepath.Dir(path))
	if rootErr != nil || dirErr != nil {
		return "", 0, fmt.Errorf("resolve %s: %w", path, errors.Join(rootErr, dirErr))
	}
	if r, err := filepath.Rel(resolvedRoot, resolvedDir); err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", 0, &permanentError{reasonUnsafeFile + ": resolves outside the library root"}
	}
	return path, info.Size(), nil
}

// adopt registers path for the intent. conflict reports an intent that already
// holds other media, which is not an error.
func (s *Service) adopt(cmd fulfillment.AdoptExistingCommand) (file *fulfillment.ImportedMediaFile, conflict bool, err error) {
	file, _, err = s.engine.AdoptExisting(cmd)
	var cmdErr *fulfillment.CommandError
	if errors.As(err, &cmdErr) && cmdErr.Kind == fulfillment.ErrKindConflict {
		intent, getErr := s.engine.GetIntent(cmd.IntentID)
		if getErr == nil && intent.State == fulfillment.IntentFulfilled {
			return nil, true, nil
		}
	}
	return file, false, err
}

func (s *Service) importMovie(ctx context.Context, item *Item) (importResult, error) {
	var largest *ScannedFile
	for i := range item.Files {
		if largest == nil || item.Files[i].SizeBytes > largest.SizeBytes {
			largest = &item.Files[i]
		}
	}
	if largest == nil {
		return importResult{}, &permanentError{reasonNoVideo}
	}
	path, size, err := checkFile(item.RootPath, largest.Path)
	if err != nil {
		return importResult{}, err
	}
	file, conflict, err := s.adopt(fulfillment.AdoptExistingCommand{
		IntentID: item.IntentID, Path: path, SizeBytes: size, Actor: fulfillment.ActorSystem,
		IdempotencyKey: fmt.Sprintf("libraryimport:%d:%s", item.ID, path),
	})
	if err != nil {
		return importResult{}, fmt.Errorf("adopt %s: %w", filepath.Base(path), err)
	}
	if conflict {
		return importResult{reason: reasonAlreadyHasMedia}, nil
	}

	// The intent is fulfilled before the movie is added, so the lifecycle never searches for it.
	movie := &movies.Movie{TmdbID: item.Match.TmdbID, Title: item.Match.Title, Year: item.Match.Year, Monitored: item.Monitored, QualityProfileID: item.QualityProfileID, RootFolderPath: item.RootPath}
	if err := s.deps.Movies.Add(movie, false); err != nil {
		return importResult{}, fmt.Errorf("add movie: %w", err)
	}
	repo := movies.NewRepository(s.deps.DB)
	current, err := repo.CurrentQualityVersion(movie.ID)
	if err != nil {
		return importResult{}, err
	}
	if current == nil {
		q, err := s.qualityOf(ctx, path, item.QualityProfileID)
		if err != nil {
			return importResult{}, err
		}
		tx, err := s.deps.DB.DB.Begin()
		if err != nil {
			return importResult{}, err
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.Exec(`UPDATE movies SET has_file=TRUE WHERE id=?`, movie.ID); err != nil {
			return importResult{}, fmt.Errorf("mark movie available: %w", err)
		}
		if err := repo.RecordCurrentQualityVersionTx(tx, &movies.MovieQualityVersion{
			MovieID: movie.ID, AttemptID: file.AttemptID, ImportedMediaID: file.ID, QualityID: q.id, ParsedEvidence: q.evidence,
			ProfileID: q.profileID, ProfileVersion: q.profileVersion, CreatedAt: file.ImportedAt,
		}); err != nil {
			return importResult{}, err
		}
		if err := tx.Commit(); err != nil {
			return importResult{}, err
		}
	}
	return importResult{files: 1}, nil
}

type episodeDescriptor struct{ shows.Episode }

func (d episodeDescriptor) SeasonNumber() int       { return d.Episode.SeasonNumber }
func (d episodeDescriptor) EpisodeNumber() int      { return d.Episode.EpisodeNumber }
func (d episodeDescriptor) AirDate() string         { return d.Episode.AirDate }
func (d episodeDescriptor) IsSpecial() bool         { return d.Episode.IsSpecial }
func (d episodeDescriptor) YearEpisode() (int, int) { return 0, 0 }
func (d episodeDescriptor) AbsoluteNumber() (int, bool) {
	if d.Episode.AbsoluteNumber == nil {
		return 0, false
	}
	return *d.Episode.AbsoluteNumber, true
}

func (s *Service) importShow(ctx context.Context, item *Item) (importResult, error) {
	show := &shows.Show{
		TmdbID: item.Match.TmdbID, Title: item.Match.Title, Year: item.Match.Year, Monitored: item.Monitored,
		QualityProfileID: item.QualityProfileID, RootFolderPath: item.RootPath, MonitoringMode: shows.MonitoringMode(item.MonitoringMode),
	}
	if _, err := s.deps.Shows.Add(show); err != nil {
		return importResult{}, fmt.Errorf("add show: %w", err)
	}
	showRepo := shows.NewRepository(s.deps.DB)
	episodes, err := showRepo.Episodes(show.ID)
	if err != nil {
		return importResult{}, fmt.Errorf("load episodes: %w", err)
	}
	descs := make([]parser.EpisodeDescriptor, 0, len(episodes))
	byRef := map[parser.EpisodeRef]shows.Episode{}
	for _, ep := range episodes {
		descs = append(descs, episodeDescriptor{ep})
		byRef[parser.EpisodeRef{Season: ep.SeasonNumber, Episode: ep.EpisodeNumber}] = ep
	}
	rels := make([]string, 0, len(item.Files))
	byRel := map[string]string{}
	for _, f := range item.Files {
		rel, err := filepath.Rel(item.Path, f.Path)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		rels = append(rels, rel)
		byRel[rel] = f.Path
	}

	var registered, unmatched, vanished, hadMedia int
	var firstPermanent error
	for _, mapping := range parser.MapFiles(rels, descs) {
		if len(mapping.Episodes) == 0 {
			unmatched++
			continue
		}
		path, size, err := checkFile(item.RootPath, byRel[mapping.File])
		var permanent *permanentError
		if errors.As(err, &permanent) {
			vanished++
			if firstPermanent == nil {
				firstPermanent = err
			}
			continue
		}
		if err != nil {
			return importResult{}, err
		}
		q, err := s.qualityOf(ctx, path, item.QualityProfileID)
		if err != nil {
			return importResult{}, err
		}
		fileRegistered := false
		for _, ref := range mapping.Episodes {
			ok, conflict, err := s.adoptEpisode(show, byRef[ref], path, size, mapping.Episodes, q, showRepo)
			if err != nil {
				return importResult{}, err
			}
			fileRegistered = fileRegistered || ok
			if conflict {
				hadMedia++
			}
		}
		if fileRegistered {
			registered++
		}
	}
	if registered == 0 && hadMedia == 0 {
		if firstPermanent != nil {
			return importResult{}, firstPermanent
		}
		return importResult{}, &permanentError{reasonNoEpisodes}
	}
	var notes []string
	if unmatched > 0 {
		notes = append(notes, fmt.Sprintf("%d files not matched to episodes", unmatched))
	}
	if vanished > 0 {
		notes = append(notes, fmt.Sprintf("%d files unavailable", vanished))
	}
	if hadMedia > 0 {
		notes = append(notes, fmt.Sprintf("%d episodes already had media", hadMedia))
	}
	return importResult{files: registered, reason: strings.Join(notes, "; ")}, nil
}

func (s *Service) adoptEpisode(show *shows.Show, ep shows.Episode, path string, size int64, covers []parser.EpisodeRef, q fileQuality, repo *shows.Repository) (registered, conflict bool, err error) {
	intent, _, err := s.engine.CreateIntent(fulfillment.CreateIntentCommand{
		MediaType:        fulfillment.MediaTypeEpisode,
		ExternalKey:      fmt.Sprintf("tmdb:%d:s%de%d", show.TmdbID, ep.SeasonNumber, ep.EpisodeNumber),
		Title:            fmt.Sprintf("%s S%02dE%02d", show.Title, ep.SeasonNumber, ep.EpisodeNumber),
		Year:             show.Year,
		Monitored:        true,
		QualityProfileID: show.QualityProfileID,
		RootFolderPath:   show.RootFolderPath,
		Actor:            fulfillment.ActorSystem,
		IdempotencyKey:   fmt.Sprintf("episode-intent:%d:%d:%d", show.TmdbID, ep.SeasonNumber, ep.EpisodeNumber),
	})
	if err != nil {
		return false, false, fmt.Errorf("create episode intent: %w", err)
	}
	file, conflict, err := s.adopt(fulfillment.AdoptExistingCommand{
		IntentID: intent.ID, Path: path, SizeBytes: size, ShowTMDbID: show.TmdbID, Episodes: covers, Actor: fulfillment.ActorSystem,
		IdempotencyKey: fmt.Sprintf("libraryimport:%d:%s", intent.ID, path),
	})
	if err != nil || conflict {
		return false, conflict, err
	}
	current, err := repo.CurrentEpisodeQualityVersion(intent.ID)
	if err != nil || current != nil {
		return err == nil, false, err
	}
	tx, err := s.deps.DB.DB.Begin()
	if err != nil {
		return false, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := repo.RecordEpisodeQualityVersionTx(tx, &shows.EpisodeQualityVersion{
		IntentID: intent.ID, AttemptID: file.AttemptID, ImportedMediaID: file.ID, QualityID: q.id, ParsedEvidence: q.evidence,
		ProfileID: q.profileID, ProfileVersion: q.profileVersion, CreatedAt: file.ImportedAt,
	}); err != nil {
		return false, false, err
	}
	return true, false, tx.Commit()
}

type fileQuality struct {
	id             int
	evidence       []byte
	profileID      int
	profileVersion int
}

// qualityOf derives a file's quality from its name, falling back to a probe
// for what the name does not say.
func (s *Service) qualityOf(ctx context.Context, path string, profileID int) (fileQuality, error) {
	profile, err := s.deps.Quality.Get(profileID)
	if err != nil || profile == nil {
		return fileQuality{}, fmt.Errorf("load quality profile %d: %w", profileID, errors.Join(err, ErrInvalidRequest))
	}
	parsed := parser.Parse(filepath.Base(path))
	if s.deps.Probe != nil && (parsed.Resolution == "" || parsed.Codec == "") {
		// A probe failure only loses precision; the filename reading stands.
		if info, err := s.deps.Probe.ProbeVideo(ctx, path); err == nil {
			if parsed.Resolution == "" {
				parsed.Resolution = resolutionFor(info.Height)
			}
			if parsed.Codec == "" {
				parsed.Codec = codecFor(info.Codec)
			}
		}
	}
	evidence, err := json.Marshal(parsed)
	if err != nil {
		return fileQuality{}, fmt.Errorf("encode quality evidence: %w", err)
	}
	return fileQuality{id: quality.GetQualityByAttributes(parsed).ID, evidence: evidence, profileID: profile.ID, profileVersion: profile.PolicyVersion}, nil
}

func resolutionFor(height int) string {
	switch {
	case height >= 2000:
		return "2160p"
	case height >= 1000:
		return "1080p"
	case height >= 700:
		return "720p"
	case height > 0:
		return "480p"
	}
	return ""
}

func codecFor(name string) string {
	switch strings.ToLower(name) {
	case "hevc", "h265":
		return "x265"
	case "h264", "avc":
		return "x264"
	case "av1":
		return "AV1"
	}
	return ""
}

// FFprobe reads a file's first video stream with the ffprobe binary.
type FFprobe struct{ Binary string }

func (f FFprobe) ProbeVideo(ctx context.Context, path string) (VideoInfo, error) {
	binary := f.Binary
	if binary == "" {
		binary = "ffprobe"
	}
	cmd := exec.CommandContext(ctx, binary, "-v", "quiet", "-print_format", "json", "-select_streams", "v:0",
		"-show_entries", "stream=width,height,codec_name", path)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return VideoInfo{}, nil
		}
		return VideoInfo{}, fmt.Errorf("ffprobe %s: %w", filepath.Base(path), err)
	}
	var result struct {
		Streams []struct {
			Width, Height int
			CodecName     string `json:"codec_name"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		return VideoInfo{}, fmt.Errorf("decode ffprobe output: %w", err)
	}
	if len(result.Streams) == 0 {
		return VideoInfo{}, nil
	}
	v := result.Streams[0]
	return VideoInfo{Width: v.Width, Height: v.Height, Codec: v.CodecName}, nil
}

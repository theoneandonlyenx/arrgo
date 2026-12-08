package libraryimport

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/movies"
	"github.com/theoneandonlyenx/arrgo/internal/shows"
)

func countRows(t *testing.T, env *jobEnv, table string) int {
	t.Helper()
	var n int
	if err := env.svc.deps.DB.DB.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func assertZeroDirectTables(t *testing.T, env *jobEnv) {
	t.Helper()
	tables := []string{
		"fulfillment_intents",
		"fulfillment_download_attempts",
		"fulfillment_verified_media_files",
		"fulfillment_import_plans",
		"fulfillment_imported_media_files",
		"movies",
		"movie_quality_versions",
		"episode_quality_versions",
	}
	for _, table := range tables {
		if n := countRows(t, env, table); n != 0 {
			t.Fatalf("expected 0 rows in %s after rejected registration, got %d", table, n)
		}
	}
}

func TestCheckFile(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	siblingRoot := root + "-evil"
	if err := os.MkdirAll(siblingRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(siblingRoot) })

	valid := filepath.Join(root, "The Matrix (1999)", "The.Matrix.1999.mkv")
	writeFile(t, valid, "video-bytes")
	before, err := os.Stat(valid)
	if err != nil {
		t.Fatal(err)
	}

	outsideFile := filepath.Join(outsideDir, "outside.mkv")
	writeFile(t, outsideFile, "outside")

	siblingFile := filepath.Join(siblingRoot, "sibling.mkv")
	writeFile(t, siblingFile, "sibling")

	linkInside := filepath.Join(root, "link-inside.mkv")
	if err := os.Symlink(valid, linkInside); err != nil {
		t.Fatal(err)
	}
	linkOutside := filepath.Join(root, "link-outside.mkv")
	if err := os.Symlink(outsideFile, linkOutside); err != nil {
		t.Fatal(err)
	}
	brokenLink := filepath.Join(root, "broken-link.mkv")
	if err := os.Symlink(filepath.Join(root, "does-not-exist.mkv"), brokenLink); err != nil {
		t.Fatal(err)
	}
	escapedDirLink := filepath.Join(root, "escape-dir")
	if err := os.Symlink(outsideDir, escapedDirLink); err != nil {
		t.Fatal(err)
	}

	if err := CheckFile(root, valid); err != nil {
		t.Fatalf("valid file rejected: %v", err)
	}
	after, err := os.Stat(valid)
	if err != nil {
		t.Fatal(err)
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("CheckFile modified the file")
	}

	cases := []struct {
		name     string
		rootPath string
		filePath string
		wantErr  error
	}{
		{"missing file", root, filepath.Join(root, "missing.mkv"), ErrFileMissing},
		{"symlink inside root", root, linkInside, ErrFileSymlink},
		{"symlink outside root", root, linkOutside, ErrFileSymlink},
		{"broken symlink", root, brokenLink, ErrFileSymlink},
		{"directory not regular file", root, filepath.Dir(valid), ErrFileNotRegular},
		{"root itself", root, root, ErrFileNotRegular},
		{"lexical traversal", root, filepath.Join(root, "..", filepath.Base(outsideDir), "outside.mkv"), ErrPathOutsideRoot},
		{"direct outside path", root, outsideFile, ErrPathOutsideRoot},
		{"sibling prefix collision", root, siblingFile, ErrPathOutsideRoot},
		{"relative file path", root, "../outside.mkv", ErrPathOutsideRoot},
		{"symlinked parent escaping root", root, filepath.Join(escapedDirLink, "outside.mkv"), ErrPathOutsideRoot},
		{"empty root", "", valid, ErrInvalidRequest},
		{"relative root", "movies", valid, ErrInvalidRequest},
		{"empty file path", root, "", ErrInvalidRequest},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckFile(tc.rootPath, tc.filePath)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("CheckFile(%q, %q) = %v, want %v", tc.rootPath, tc.filePath, err, tc.wantErr)
			}
		})
	}
}

func TestRegisterMovieFileExplicitMetadata(t *testing.T) {
	env := newJobEnv(t)
	ctx := context.Background()

	video := filepath.Join(env.moviesDir, "The Matrix (1999)", "The Matrix (1999).mkv")
	payload := strings.Repeat("m", 256)
	writeFile(t, video, payload)
	before, err := os.Stat(video)
	if err != nil {
		t.Fatal(err)
	}

	sceneName := "The.Matrix.1999.1080p.BluRay.Remux.AVC.TrueHD.7.1-FraMeSToR"
	outcome, err := env.svc.RegisterMovieFile(ctx, DirectMovieFile{
		TmdbID:              movieTMDb,
		Title:               "The Matrix",
		Year:                1999,
		Monitored:           true,
		QualityProfileID:    env.profileID,
		RootFolderPath:      env.moviesDir,
		MinimumAvailability: "released",
		FilePath:            video,
		QualityID:           11, // Remux-1080p
		ReleaseGroup:        "FraMeSToR",
		SceneName:           sceneName,
	})
	if err != nil {
		t.Fatalf("RegisterMovieFile: %v", err)
	}
	if outcome.AlreadyFulfilled {
		t.Fatalf("first registration reported AlreadyFulfilled=true: %+v", outcome)
	}
	if outcome.IntentID == 0 || outcome.MovieID == 0 || outcome.ImportedMediaID == 0 || outcome.QualityID != 11 {
		t.Fatalf("unexpected outcome: %+v", outcome)
	}

	// Disk file must remain untouched.
	after, err := os.Stat(video)
	if err != nil {
		t.Fatalf("file vanished: %v", err)
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("registration modified the user's file on disk")
	}

	// Movie row, fulfillment intent, verified/imported files, and quality version must all be populated.
	movie, err := env.movies.GetByTmdbID(movieTMDb)
	if err != nil || movie == nil {
		t.Fatalf("movie not found: %v", err)
	}
	if !movie.HasFile || movie.FulfillmentIntentID != outcome.IntentID || movie.MinimumAvailability != "released" {
		t.Fatalf("unexpected movie state: %+v", movie)
	}
	intent, err := env.repo.GetIntent(outcome.IntentID)
	if err != nil || intent.State != fulfillment.IntentFulfilled {
		t.Fatalf("intent not fulfilled: %+v %v", intent, err)
	}
	files := importedFiles(t, env)
	if len(files) != 1 || files[0].Path != video || files[0].Mode != fulfillment.ImportModeExisting || files[0].SizeBytes != int64(len(payload)) {
		t.Fatalf("imported files: %+v", files)
	}
	if countRows(t, env, "fulfillment_verified_media_files") != 1 || countRows(t, env, "fulfillment_import_plans") != 1 {
		t.Fatalf("verified=%d plans=%d", countRows(t, env, "fulfillment_verified_media_files"), countRows(t, env, "fulfillment_import_plans"))
	}

	version, err := movies.NewRepository(env.svc.deps.DB).CurrentQualityVersion(movie.ID)
	if err != nil || version == nil {
		t.Fatalf("movie quality version missing: %v", err)
	}
	if version.QualityID != 11 || !version.Current || version.ProfileID != env.profileID || version.ImportedMediaID != outcome.ImportedMediaID {
		t.Fatalf("unexpected quality version: %+v", version)
	}
	var parsed parser.ParsedRelease
	if err := json.Unmarshal(version.ParsedEvidence, &parsed); err != nil {
		t.Fatalf("unmarshal parsed evidence: %v", err)
	}
	if parsed.Group != "FraMeSToR" || parsed.RawTitle != sceneName {
		t.Fatalf("parsed evidence missing hints: group=%q rawTitle=%q", parsed.Group, parsed.RawTitle)
	}

	// Intent was fulfilled before Movies.Add, so running the scheduler must never trigger a search.
	env.run(t)
	if env.search.calls != 0 {
		t.Fatalf("spurious search triggered %d times", env.search.calls)
	}
}

func TestRegisterMovieFileFallbackQualityDetection(t *testing.T) {
	t.Run("filename detection", func(t *testing.T) {
		env := newJobEnv(t)
		video := filepath.Join(env.moviesDir, "The Matrix (1999)", "The.Matrix.1999.1080p.BluRay.x264-GROUP.mkv")
		writeFile(t, video, "bluray-bytes")

		outcome, err := env.svc.RegisterMovieFile(context.Background(), DirectMovieFile{
			TmdbID:           movieTMDb,
			Title:            "The Matrix",
			Year:             1999,
			Monitored:        true,
			QualityProfileID: env.profileID,
			RootFolderPath:   env.moviesDir,
			FilePath:         video,
			QualityID:        0, // fall back to qualityOf
		})
		if err != nil {
			t.Fatalf("RegisterMovieFile: %v", err)
		}
		if outcome.QualityID != 10 { // Bluray-1080p
			t.Fatalf("detected quality id = %d, want 10 (Bluray-1080p)", outcome.QualityID)
		}
		version, err := movies.NewRepository(env.svc.deps.DB).CurrentQualityVersion(outcome.MovieID)
		if err != nil || version == nil || version.QualityID != 10 {
			t.Fatalf("recorded quality version = %+v, err=%v", version, err)
		}
	})

	t.Run("ffprobe fallback when filename is silent", func(t *testing.T) {
		env := newJobEnv(t)
		env.svc.deps.Probe = fakeProbe{VideoInfo{Height: 2160, Codec: "hevc"}}
		video := filepath.Join(env.moviesDir, "The Matrix (1999)", "Movie.mkv")
		writeFile(t, video, "4k-bytes")

		outcome, err := env.svc.RegisterMovieFile(context.Background(), DirectMovieFile{
			TmdbID:           movieTMDb,
			Title:            "The Matrix",
			Year:             1999,
			Monitored:        true,
			QualityProfileID: env.profileID,
			RootFolderPath:   env.moviesDir,
			FilePath:         video,
			QualityID:        0,
		})
		if err != nil {
			t.Fatalf("RegisterMovieFile: %v", err)
		}
		if outcome.QualityID != 13 { // WEBDL-2160p (resolution-only maps to webdl)
			t.Fatalf("detected quality id = %d, want 13", outcome.QualityID)
		}
		version, err := movies.NewRepository(env.svc.deps.DB).CurrentQualityVersion(outcome.MovieID)
		if err != nil || version == nil {
			t.Fatalf("quality version: %v", err)
		}
		if !strings.Contains(string(version.ParsedEvidence), "2160p") || !strings.Contains(string(version.ParsedEvidence), "x265") {
			t.Fatalf("probe evidence not captured: %s", version.ParsedEvidence)
		}
	})

	t.Run("scene name and release group hints with quality fallback", func(t *testing.T) {
		env := newJobEnv(t)
		video := filepath.Join(env.moviesDir, "The Matrix (1999)", "The Matrix (1999).mkv")
		writeFile(t, video, "remux-bytes")
		scene := "The.Matrix.1999.2160p.UHD.BluRay.Remux.HEVC-OrigGrp"

		outcome, err := env.svc.RegisterMovieFile(context.Background(), DirectMovieFile{
			TmdbID:           movieTMDb,
			Title:            "The Matrix",
			Year:             1999,
			Monitored:        true,
			QualityProfileID: env.profileID,
			RootFolderPath:   env.moviesDir,
			FilePath:         video,
			QualityID:        0,
			ReleaseGroup:     "OverrideGrp",
			SceneName:        scene,
		})
		if err != nil {
			t.Fatalf("RegisterMovieFile: %v", err)
		}
		if outcome.QualityID != 15 { // Remux-2160p
			t.Fatalf("detected quality id = %d, want 15 (Remux-2160p)", outcome.QualityID)
		}
		version, err := movies.NewRepository(env.svc.deps.DB).CurrentQualityVersion(outcome.MovieID)
		if err != nil || version == nil {
			t.Fatalf("quality version: %v", err)
		}
		var parsed parser.ParsedRelease
		if err := json.Unmarshal(version.ParsedEvidence, &parsed); err != nil {
			t.Fatalf("unmarshal evidence: %v", err)
		}
		if parsed.Group != "OverrideGrp" || parsed.RawTitle != scene {
			t.Fatalf("hints not preserved: group=%q rawTitle=%q", parsed.Group, parsed.RawTitle)
		}
	})
}

func TestRegisterMovieFileIdempotentAndConflict(t *testing.T) {
	env := newJobEnv(t)
	ctx := context.Background()

	video := filepath.Join(env.moviesDir, "The Matrix (1999)", "The.Matrix.1999.1080p.BluRay.mkv")
	writeFile(t, video, "matrix-bytes")
	req := DirectMovieFile{
		TmdbID:           movieTMDb,
		Title:            "The Matrix",
		Year:             1999,
		Monitored:        true,
		QualityProfileID: env.profileID,
		RootFolderPath:   env.moviesDir,
		FilePath:         video,
		QualityID:        10,
		ReleaseGroup:     "CtrlHD",
	}

	first, err := env.svc.RegisterMovieFile(ctx, req)
	if err != nil {
		t.Fatalf("first RegisterMovieFile: %v", err)
	}
	if first.AlreadyFulfilled {
		t.Fatalf("first call reported AlreadyFulfilled=true")
	}

	// Re-registering the exact same file must be idempotent with zero new rows.
	second, err := env.svc.RegisterMovieFile(ctx, req)
	if err != nil {
		t.Fatalf("second RegisterMovieFile: %v", err)
	}
	if !second.AlreadyFulfilled {
		t.Fatalf("second call expected AlreadyFulfilled=true, got %+v", second)
	}
	if second.IntentID != first.IntentID || second.MovieID != first.MovieID || second.ImportedMediaID != first.ImportedMediaID || second.QualityID != first.QualityID {
		t.Fatalf("idempotent replay mismatch: first=%+v second=%+v", first, second)
	}

	// Attempting to register a second different file for the same already-fulfilled movie
	// must also succeed cleanly with AlreadyFulfilled=true and keep existing media untouched.
	other := filepath.Join(env.moviesDir, "The Matrix (1999)", "The.Matrix.1999.2160p.Remux.mkv")
	writeFile(t, other, "other-bytes")
	otherReq := req
	otherReq.FilePath = other
	otherReq.QualityID = 15
	third, err := env.svc.RegisterMovieFile(ctx, otherReq)
	if err != nil {
		t.Fatalf("third RegisterMovieFile (conflict): %v", err)
	}
	if !third.AlreadyFulfilled || third.IntentID != first.IntentID || third.ImportedMediaID != first.ImportedMediaID || third.QualityID != first.QualityID {
		t.Fatalf("conflict call mismatch: first=%+v third=%+v", first, third)
	}

	for _, table := range []string{
		"fulfillment_intents",
		"fulfillment_download_attempts",
		"fulfillment_verified_media_files",
		"fulfillment_import_plans",
		"fulfillment_imported_media_files",
		"movies",
		"movie_quality_versions",
	} {
		if n := countRows(t, env, table); n != 1 {
			t.Fatalf("table %s has %d rows after idempotent replays, want 1", table, n)
		}
	}
}

func TestRegisterMovieFileExistingMovieRow(t *testing.T) {
	env := newJobEnv(t)
	ctx := context.Background()

	pre := &movies.Movie{
		TmdbID:           movieTMDb,
		Title:            "The Matrix",
		Year:             1999,
		Monitored:        false,
		QualityProfileID: env.profileID,
		RootFolderPath:   env.moviesDir,
	}
	if err := env.movies.Add(pre, false); err != nil {
		t.Fatalf("pre-add movie: %v", err)
	}

	video := filepath.Join(env.moviesDir, "The Matrix (1999)", "The.Matrix.1999.mkv")
	writeFile(t, video, "matrix")
	outcome, err := env.svc.RegisterMovieFile(ctx, DirectMovieFile{
		TmdbID:           movieTMDb,
		Title:            "The Matrix",
		Year:             1999,
		Monitored:        false,
		QualityProfileID: env.profileID,
		RootFolderPath:   env.moviesDir,
		FilePath:         video,
		QualityID:        14,
	})
	if err != nil {
		t.Fatalf("RegisterMovieFile on existing movie: %v", err)
	}
	if outcome.AlreadyFulfilled || outcome.MovieID != pre.ID {
		t.Fatalf("unexpected outcome: %+v (pre.ID=%d)", outcome, pre.ID)
	}
	got, err := env.movies.GetByTmdbID(movieTMDb)
	if err != nil || got == nil || !got.HasFile || got.Monitored {
		t.Fatalf("movie after registration: %+v %v", got, err)
	}
	if countRows(t, env, "movies") != 1 || countRows(t, env, "movie_quality_versions") != 1 {
		t.Fatalf("movies=%d versions=%d", countRows(t, env, "movies"), countRows(t, env, "movie_quality_versions"))
	}
}

func TestRegisterEpisodeFileMultiEpisodeAndIdempotent(t *testing.T) {
	env := newJobEnv(t)
	ctx := context.Background()

	show := &shows.Show{
		TmdbID:           showTMDb,
		Title:            "Breaking Bad",
		Year:             2008,
		Monitored:        true,
		QualityProfileID: env.profileID,
		RootFolderPath:   env.showsDir,
		MonitoringMode:   shows.MonitoringModeAll,
	}
	if _, err := env.shows.Add(show); err != nil {
		t.Fatalf("add show: %v", err)
	}

	video := filepath.Join(env.showsDir, "Breaking Bad (2008)", "Season 01", "Breaking Bad - S01E01-E02.mkv")
	writeFile(t, video, "two-episodes-in-one-file")
	before, err := os.Stat(video)
	if err != nil {
		t.Fatal(err)
	}

	sceneName := "Breaking.Bad.S01E01E02.1080p.NF.WEB-DL.DDP5.1.H.264-NTb"
	req := DirectEpisodeFile{
		ShowTmdbID:       showTMDb,
		ShowTitle:        "Breaking Bad",
		ShowYear:         2008,
		Monitored:        true,
		QualityProfileID: env.profileID,
		RootFolderPath:   env.showsDir,
		FilePath:         video,
		// Include a duplicate entry to confirm deduplication.
		Episodes: []parser.EpisodeRef{
			{Season: 1, Episode: 1},
			{Season: 1, Episode: 2},
			{Season: 1, Episode: 1},
		},
		QualityID:    9, // WEBDL-1080p
		ReleaseGroup: "NTb",
		SceneName:    sceneName,
	}

	first, err := env.svc.RegisterEpisodeFile(ctx, req)
	if err != nil {
		t.Fatalf("RegisterEpisodeFile: %v", err)
	}
	if first.AlreadyFulfilled || first.RegisteredEpisodes != 2 || len(first.IntentIDs) != 2 || len(first.ImportedMediaIDs) != 2 || first.QualityID != 9 {
		t.Fatalf("unexpected outcome: %+v", first)
	}

	// Disk file must remain untouched.
	after, err := os.Stat(video)
	if err != nil || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("disk file altered: %v", err)
	}

	// Both episodes must be fulfilled and share the multi-episode file coverage.
	fulfilled, err := env.shows.FulfilledEpisodes(show.ID)
	if err != nil || len(fulfilled) != 2 {
		t.Fatalf("fulfilled episodes = %d, err=%v", len(fulfilled), err)
	}
	files := importedFiles(t, env)
	if len(files) != 2 {
		t.Fatalf("expected 2 imported rows for multi-episode file, got %d", len(files))
	}
	for _, f := range files {
		if f.Path != video || f.Mode != fulfillment.ImportModeExisting || f.ShowTMDbID != showTMDb || len(f.Episodes) != 2 {
			t.Fatalf("unexpected imported episode file: %+v", f)
		}
	}

	versions, err := shows.NewRepository(env.svc.deps.DB).ListCurrentEpisodeQualityVersions()
	if err != nil || len(versions) != 2 {
		t.Fatalf("episode quality versions = %d, err=%v", len(versions), err)
	}
	for _, v := range versions {
		if v.QualityID != 9 || !v.Current || v.ProfileID != env.profileID {
			t.Fatalf("unexpected episode quality version: %+v", v)
		}
		var parsed parser.ParsedRelease
		if err := json.Unmarshal(v.ParsedEvidence, &parsed); err != nil {
			t.Fatalf("unmarshal evidence: %v", err)
		}
		if parsed.Group != "NTb" || parsed.RawTitle != sceneName {
			t.Fatalf("evidence missing hints: group=%q rawTitle=%q", parsed.Group, parsed.RawTitle)
		}
	}

	// Re-registering the same multi-episode file must be idempotent with zero duplicate rows.
	second, err := env.svc.RegisterEpisodeFile(ctx, req)
	if err != nil {
		t.Fatalf("second RegisterEpisodeFile: %v", err)
	}
	if !second.AlreadyFulfilled || second.RegisteredEpisodes != 0 {
		t.Fatalf("expected AlreadyFulfilled=true RegisteredEpisodes=0, got %+v", second)
	}
	if countRows(t, env, "fulfillment_verified_media_files") != 2 ||
		countRows(t, env, "fulfillment_import_plans") != 2 ||
		countRows(t, env, "fulfillment_imported_media_files") != 2 ||
		countRows(t, env, "fulfillment_download_attempts") != 2 ||
		countRows(t, env, "episode_quality_versions") != 2 {
		t.Fatalf("duplicate rows created on episode replay: verified=%d plans=%d imported=%d attempts=%d versions=%d",
			countRows(t, env, "fulfillment_verified_media_files"),
			countRows(t, env, "fulfillment_import_plans"),
			countRows(t, env, "fulfillment_imported_media_files"),
			countRows(t, env, "fulfillment_download_attempts"),
			countRows(t, env, "episode_quality_versions"))
	}

	// Fallback quality detection when QualityID == 0 for episode 3.
	ep3 := filepath.Join(env.showsDir, "Breaking Bad (2008)", "Season 01", "Breaking.Bad.S01E03.720p.HDTV.x264.mkv")
	writeFile(t, ep3, "ep3-bytes")
	ep3Out, err := env.svc.RegisterEpisodeFile(ctx, DirectEpisodeFile{
		ShowTmdbID:       showTMDb,
		ShowTitle:        "Breaking Bad",
		ShowYear:         2008,
		Monitored:        true,
		QualityProfileID: env.profileID,
		RootFolderPath:   env.showsDir,
		FilePath:         ep3,
		Episodes:         []parser.EpisodeRef{{Season: 1, Episode: 3}},
		QualityID:        0,
	})
	if err != nil {
		t.Fatalf("RegisterEpisodeFile fallback: %v", err)
	}
	if ep3Out.QualityID != 5 || ep3Out.RegisteredEpisodes != 1 || ep3Out.AlreadyFulfilled {
		t.Fatalf("unexpected ep3 outcome: %+v", ep3Out)
	}

	// Attempting to register a different file for already-fulfilled episodes succeeds
	// cleanly with AlreadyFulfilled=true and leaves existing rows untouched.
	otherEp3 := filepath.Join(env.showsDir, "Breaking Bad (2008)", "Season 01", "Breaking.Bad.S01E03.1080p.BluRay.mkv")
	writeFile(t, otherEp3, "ep3-other")
	conflictOut, err := env.svc.RegisterEpisodeFile(ctx, DirectEpisodeFile{
		ShowTmdbID:       showTMDb,
		ShowTitle:        "Breaking Bad",
		ShowYear:         2008,
		Monitored:        true,
		QualityProfileID: env.profileID,
		RootFolderPath:   env.showsDir,
		FilePath:         otherEp3,
		Episodes:         []parser.EpisodeRef{{Season: 1, Episode: 3}},
		QualityID:        10,
	})
	if err != nil {
		t.Fatalf("RegisterEpisodeFile conflict: %v", err)
	}
	if !conflictOut.AlreadyFulfilled || conflictOut.RegisteredEpisodes != 0 || conflictOut.QualityID != 5 {
		t.Fatalf("unexpected conflict outcome: %+v", conflictOut)
	}
	if countRows(t, env, "episode_quality_versions") != 3 || countRows(t, env, "fulfillment_imported_media_files") != 3 {
		t.Fatalf("conflict added rows: versions=%d imported=%d",
			countRows(t, env, "episode_quality_versions"),
			countRows(t, env, "fulfillment_imported_media_files"))
	}
}

func TestRegisterRejectionsMakeZeroDBWrites(t *testing.T) {
	env := newJobEnv(t)
	ctx := context.Background()

	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "outside.mkv")
	writeFile(t, outsideFile, "outside")

	validMovie := filepath.Join(env.moviesDir, "Valid (1999)", "Valid.1999.mkv")
	writeFile(t, validMovie, "ok")

	movieSymlink := filepath.Join(env.moviesDir, "Symlink (1999)", "link.mkv")
	if err := os.MkdirAll(filepath.Dir(movieSymlink), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, movieSymlink); err != nil {
		t.Fatal(err)
	}

	escapedMovieDir := filepath.Join(env.moviesDir, "escape")
	if err := os.Symlink(outsideDir, escapedMovieDir); err != nil {
		t.Fatal(err)
	}

	movieCases := []struct {
		name    string
		req     DirectMovieFile
		wantErr error
	}{
		{
			name: "missing movie file",
			req: DirectMovieFile{
				TmdbID: movieTMDb, Title: "The Matrix", Year: 1999, QualityProfileID: env.profileID,
				RootFolderPath: env.moviesDir, FilePath: filepath.Join(env.moviesDir, "missing.mkv"),
			},
			wantErr: ErrFileMissing,
		},
		{
			name: "symlink movie file",
			req: DirectMovieFile{
				TmdbID: movieTMDb, Title: "The Matrix", Year: 1999, QualityProfileID: env.profileID,
				RootFolderPath: env.moviesDir, FilePath: movieSymlink,
			},
			wantErr: ErrFileSymlink,
		},
		{
			name: "traversal outside movie root",
			req: DirectMovieFile{
				TmdbID: movieTMDb, Title: "The Matrix", Year: 1999, QualityProfileID: env.profileID,
				RootFolderPath: env.moviesDir, FilePath: filepath.Join(env.moviesDir, "..", filepath.Base(outsideDir), "outside.mkv"),
			},
			wantErr: ErrPathOutsideRoot,
		},
		{
			name: "symlinked parent escaping movie root",
			req: DirectMovieFile{
				TmdbID: movieTMDb, Title: "The Matrix", Year: 1999, QualityProfileID: env.profileID,
				RootFolderPath: env.moviesDir, FilePath: filepath.Join(escapedMovieDir, "outside.mkv"),
			},
			wantErr: ErrPathOutsideRoot,
		},
		{
			name: "directory instead of movie file",
			req: DirectMovieFile{
				TmdbID: movieTMDb, Title: "The Matrix", Year: 1999, QualityProfileID: env.profileID,
				RootFolderPath: env.moviesDir, FilePath: filepath.Dir(validMovie),
			},
			wantErr: ErrFileNotRegular,
		},
		{
			name: "invalid quality id",
			req: DirectMovieFile{
				TmdbID: movieTMDb, Title: "The Matrix", Year: 1999, QualityProfileID: env.profileID,
				RootFolderPath: env.moviesDir, FilePath: validMovie, QualityID: 99,
			},
			wantErr: ErrInvalidRequest,
		},
		{
			name: "unknown quality profile",
			req: DirectMovieFile{
				TmdbID: movieTMDb, Title: "The Matrix", Year: 1999, QualityProfileID: 99999,
				RootFolderPath: env.moviesDir, FilePath: validMovie,
			},
			wantErr: ErrInvalidRequest,
		},
	}

	for _, tc := range movieCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := env.svc.RegisterMovieFile(ctx, tc.req); !errors.Is(err, tc.wantErr) {
				t.Fatalf("RegisterMovieFile(%s) = %v, want %v", tc.name, err, tc.wantErr)
			}
			assertZeroDirectTables(t, env)
		})
	}

	showSymlink := filepath.Join(env.showsDir, "link.mkv")
	if err := os.Symlink(outsideFile, showSymlink); err != nil {
		t.Fatal(err)
	}
	validEp := filepath.Join(env.showsDir, "Show", "S01E01.mkv")
	writeFile(t, validEp, "ok")

	episodeCases := []struct {
		name    string
		req     DirectEpisodeFile
		wantErr error
	}{
		{
			name: "missing episode file",
			req: DirectEpisodeFile{
				ShowTmdbID: showTMDb, ShowTitle: "Breaking Bad", QualityProfileID: env.profileID,
				RootFolderPath: env.showsDir, FilePath: filepath.Join(env.showsDir, "missing.mkv"),
				Episodes: []parser.EpisodeRef{{Season: 1, Episode: 1}},
			},
			wantErr: ErrFileMissing,
		},
		{
			name: "symlink episode file",
			req: DirectEpisodeFile{
				ShowTmdbID: showTMDb, ShowTitle: "Breaking Bad", QualityProfileID: env.profileID,
				RootFolderPath: env.showsDir, FilePath: showSymlink,
				Episodes: []parser.EpisodeRef{{Season: 1, Episode: 1}},
			},
			wantErr: ErrFileSymlink,
		},
		{
			name: "traversal outside show root",
			req: DirectEpisodeFile{
				ShowTmdbID: showTMDb, ShowTitle: "Breaking Bad", QualityProfileID: env.profileID,
				RootFolderPath: env.showsDir, FilePath: outsideFile,
				Episodes: []parser.EpisodeRef{{Season: 1, Episode: 1}},
			},
			wantErr: ErrPathOutsideRoot,
		},
		{
			name: "empty episodes slice",
			req: DirectEpisodeFile{
				ShowTmdbID: showTMDb, ShowTitle: "Breaking Bad", QualityProfileID: env.profileID,
				RootFolderPath: env.showsDir, FilePath: validEp,
			},
			wantErr: ErrInvalidRequest,
		},
		{
			name: "invalid episode quality id",
			req: DirectEpisodeFile{
				ShowTmdbID: showTMDb, ShowTitle: "Breaking Bad", QualityProfileID: env.profileID,
				RootFolderPath: env.showsDir, FilePath: validEp,
				Episodes:  []parser.EpisodeRef{{Season: 1, Episode: 1}},
				QualityID: -1,
			},
			wantErr: ErrInvalidRequest,
		},
	}

	for _, tc := range episodeCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := env.svc.RegisterEpisodeFile(ctx, tc.req); !errors.Is(err, tc.wantErr) {
				t.Fatalf("RegisterEpisodeFile(%s) = %v, want %v", tc.name, err, tc.wantErr)
			}
			assertZeroDirectTables(t, env)
		})
	}
}

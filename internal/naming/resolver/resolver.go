// Package resolver names library files from the stored naming config, title
// metadata in the database and the grabbed release's recorded metadata.
package resolver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/naming"
)

// Querier is satisfied by *sql.DB and *database.DB.
type Querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type Resolver struct {
	db         Querier
	getSetting func(string) (string, error)
}

func New(db Querier, getSetting func(string) (string, error)) *Resolver {
	return &Resolver{db: db, getSetting: getSetting}
}

// Destination returns the absolute path for source under root. Release
// quality, codec and group come only from the attempt's stored candidate;
// files on disk are never inspected. Missing metadata falls back to intent data.
func (r *Resolver) Destination(ctx context.Context, intent *fulfillment.Intent, attemptID int64, source string, eps []parser.EpisodeRef, root string) (string, error) {
	root = filepath.Clean(root)
	if root == "." || !filepath.IsAbs(root) {
		return "", fmt.Errorf("import root must be absolute")
	}
	ext := filepath.Ext(source)
	if ext == "" {
		return "", fmt.Errorf("verified source has no extension")
	}
	cfg, err := naming.Load(r.getSetting)
	if err != nil {
		return "", err
	}
	release, err := r.release(ctx, attemptID)
	if err != nil {
		return "", err
	}
	var rel string
	if intent.MediaType == fulfillment.MediaTypeMovie {
		m, err := r.movie(ctx, intent)
		if err != nil {
			return "", err
		}
		m.Release = release
		rel = cfg.MoviePath(m, ext)
	} else {
		e, err := r.episode(ctx, intent, eps)
		if err != nil {
			return "", err
		}
		e.Release = release
		rel = cfg.EpisodePath(e, ext)
	}
	dest := filepath.Join(root, rel)
	if back, err := filepath.Rel(root, dest); err != nil || back == "." || back == ".." || strings.HasPrefix(back, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("import destination escapes root")
	}
	return dest, nil
}

func tmdbFromKey(key string) int {
	rest, ok := strings.CutPrefix(key, "tmdb:")
	if !ok {
		return 0
	}
	id, _ := strconv.Atoi(strings.SplitN(rest, ":", 2)[0])
	return id
}

func (r *Resolver) release(ctx context.Context, attemptID int64) (naming.Release, error) {
	var parsed sql.NullString
	err := r.db.QueryRowContext(ctx, `SELECT c.parsed FROM fulfillment_download_attempts a
		JOIN fulfillment_release_candidates c ON c.id = a.candidate_id WHERE a.id = ?`, attemptID).Scan(&parsed)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && strings.TrimSpace(parsed.String) == "") {
		return naming.Release{}, nil
	}
	if err != nil {
		return naming.Release{}, fmt.Errorf("read release candidate: %w", err)
	}
	p, err := indexer.DecodeParsedRelease([]byte(parsed.String))
	if err != nil {
		return naming.Release{}, nil // unreadable evidence only costs the optional tokens
	}
	src := strings.NewReplacer("-", "", " ", "").Replace(p.Source)
	full := src
	switch {
	case src != "" && p.Resolution != "":
		full = src + "-" + p.Resolution
	case src == "":
		full = p.Resolution
	}
	return naming.Release{QualityFull: full, QualityTitle: src, VideoCodec: p.Codec, AudioCodec: p.Audio, Group: p.Group, Edition: p.Edition}, nil
}

func (r *Resolver) movie(ctx context.Context, intent *fulfillment.Intent) (naming.Movie, error) {
	m := naming.Movie{Title: intent.Title, Year: intent.Year, TmdbID: tmdbFromKey(intent.ExternalKey)}
	var title, imdb sql.NullString
	var year, tmdb sql.NullInt64
	err := r.db.QueryRowContext(ctx, `SELECT title, year, tmdb_id, imdb_id FROM movies WHERE tmdb_id = ?`, m.TmdbID).Scan(&title, &year, &tmdb, &imdb)
	if errors.Is(err, sql.ErrNoRows) {
		return m, nil
	}
	if err != nil {
		return m, fmt.Errorf("read movie: %w", err)
	}
	if title.String != "" {
		m.Title = title.String
	}
	if year.Int64 > 0 {
		m.Year = int(year.Int64)
	}
	m.ImdbID = imdb.String
	return m, nil
}

func (r *Resolver) episode(ctx context.Context, intent *fulfillment.Intent, eps []parser.EpisodeRef) (naming.Episode, error) {
	e := naming.Episode{SeriesTitle: fulfillment.IntentShowTitle(intent.Title), Season: 1, TmdbID: tmdbFromKey(intent.ExternalKey)}
	if len(eps) == 0 {
		var s, n int
		if i := strings.LastIndex(intent.ExternalKey, ":s"); i >= 0 {
			if c, _ := fmt.Sscanf(intent.ExternalKey[i+1:], "s%de%d", &s, &n); c == 2 {
				eps = []parser.EpisodeRef{{Season: s, Episode: n}}
			}
		}
	}
	if len(eps) > 0 {
		e.Season = eps[0].Season
	}
	for _, ep := range eps {
		e.Episodes = append(e.Episodes, ep.Episode)
	}
	var title, imdb, kind sql.NullString
	var year, tvdb sql.NullInt64
	var showID int64
	err := r.db.QueryRowContext(ctx, `SELECT id, title, year, imdb_id, tvdb_id, series_type FROM shows WHERE tmdb_id = ?`, e.TmdbID).Scan(&showID, &title, &year, &imdb, &tvdb, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return e, nil
	}
	if err != nil {
		return e, fmt.Errorf("read show: %w", err)
	}
	if title.String != "" {
		e.SeriesTitle = title.String
	}
	e.SeriesYear, e.TvdbID, e.ImdbID, e.SeriesType = int(year.Int64), int(tvdb.Int64), imdb.String, kind.String
	for i, ep := range eps {
		var t, air sql.NullString
		var abs sql.NullInt64
		err := r.db.QueryRowContext(ctx, `SELECT title, air_date, absolute_number FROM episodes WHERE show_id = ? AND season_number = ? AND episode_number = ?`,
			showID, ep.Season, ep.Episode).Scan(&t, &air, &abs)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return e, fmt.Errorf("read episode: %w", err)
		}
		if abs.Int64 > 0 {
			e.Absolute = append(e.Absolute, int(abs.Int64))
		}
		if i == 0 || e.EpisodeTitle == "" {
			e.EpisodeTitle = t.String
		}
		if e.AirDate == "" && len(air.String) >= 10 {
			e.AirDate = air.String[:10]
		}
	}
	return e, nil
}

package movies

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"time"
)

type Repository struct {
	db *database.DB
}

func NewRepository(db *database.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) Create(movie *Movie) error {
	movie.MinimumAvailability = NormalizeMinimumAvailability(movie.MinimumAvailability)
	query := `
		INSERT INTO movies (tmdb_id, title, year, overview, poster_path, monitored, quality_profile_id, root_folder_path, has_file, is_available, fulfillment_intent_id, metadata_status, release_at, original_title, original_language, imdb_id, runtime_minutes, alternate_titles, identity_synced_at, minimum_availability, in_cinemas_at, digital_release_at, physical_release_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, 0), ?, NULLIF(?, ''), ?, ?, ?, ?, ?, NULLIF(?, ''), ?, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''))
		ON CONFLICT(tmdb_id) DO UPDATE SET
			title = excluded.title, year = excluded.year, overview = excluded.overview,
			poster_path = excluded.poster_path, monitored = excluded.monitored,
			quality_profile_id = excluded.quality_profile_id, root_folder_path = excluded.root_folder_path,
			has_file = excluded.has_file, is_available = excluded.is_available,
			fulfillment_intent_id = excluded.fulfillment_intent_id,
			metadata_status = excluded.metadata_status, release_at = excluded.release_at,
			original_title = excluded.original_title, original_language = excluded.original_language,
			imdb_id = excluded.imdb_id, runtime_minutes = excluded.runtime_minutes,
			alternate_titles = excluded.alternate_titles, identity_synced_at = excluded.identity_synced_at,
			minimum_availability = excluded.minimum_availability, in_cinemas_at = excluded.in_cinemas_at,
			digital_release_at = excluded.digital_release_at, physical_release_at = excluded.physical_release_at,
			removed_at = NULL, removal_revision = movies.removal_revision + 1
		WHERE movies.removed_at IS NOT NULL
		RETURNING id, added_at
	`

	err := r.db.QueryRow(query,
		movie.TmdbID,
		movie.Title,
		movie.Year,
		movie.Overview,
		movie.PosterPath,
		movie.Monitored,
		movie.QualityProfileID,
		movie.RootFolderPath,
		movie.HasFile,
		movie.IsAvailable,
		movie.FulfillmentIntentID,
		movie.MetadataStatus,
		nullableTime(movie.ReleaseAt),
		movie.OriginalTitle,
		movie.OriginalLanguage,
		movie.ImdbID,
		movie.RuntimeMinutes,
		jsonList(movie.AlternateTitles),
		nullableTime(movie.IdentitySyncedAt),
		movie.MinimumAvailability,
		nullableTime(movie.InCinemasAt),
		nullableTime(movie.DigitalReleaseAt),
		nullableTime(movie.PhysicalReleaseAt),
	).Scan(&movie.ID, &movie.AddedAt)

	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("failed to create movie: movie with TMDb ID %d already exists", movie.TmdbID)
	}
	if err != nil {
		return fmt.Errorf("failed to create movie: %w", err)
	}

	return nil
}

// Get returns nil, nil when the movie does not exist.
func (r *Repository) Get(id int) (*Movie, error) {
	m, err := scanMovie(r.db.QueryRow(`SELECT `+movieColumns+` FROM movies WHERE id = ? AND removed_at IS NULL`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get movie: %w", err)
	}
	return m, nil
}

// GetByTmdbID returns nil, nil when the movie does not exist.
func (r *Repository) GetByTmdbID(tmdbID int) (*Movie, error) {
	m, err := scanMovie(r.db.QueryRow(`SELECT `+movieColumns+` FROM movies WHERE tmdb_id = ? AND removed_at IS NULL`, tmdbID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get movie by tmdb id: %w", err)
	}
	return m, nil
}

func (r *Repository) List() ([]Movie, error) {
	rows, err := r.db.Query(`SELECT ` + movieColumns + ` FROM movies WHERE removed_at IS NULL ORDER BY title ASC`)
	if err != nil {
		return nil, fmt.Errorf("failed to list movies: %w", err)
	}
	defer rows.Close()

	movies := make([]Movie, 0)
	for rows.Next() {
		m, err := scanMovie(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan movie: %w", err)
		}
		movies = append(movies, *m)
	}

	return movies, rows.Err()
}

const movieColumns = `id, tmdb_id, title, year, overview, poster_path, monitored, quality_profile_id, root_folder_path, added_at, has_file, is_available, fulfillment_intent_id, metadata_status, release_at, removal_revision, removed_at, original_title, original_language, imdb_id, runtime_minutes, alternate_titles, identity_synced_at, minimum_availability, in_cinemas_at, digital_release_at, physical_release_at`

func scanMovie(row interface{ Scan(...any) error }) (*Movie, error) {
	var m Movie
	var metadataStatus, releaseAt, removedAt, identitySyncedAt, inCinemasAt, digitalReleaseAt, physicalReleaseAt sql.NullString
	var intentID sql.NullInt64
	var alternateTitles string
	if err := row.Scan(
		&m.ID,
		&m.TmdbID,
		&m.Title,
		&m.Year,
		&m.Overview,
		&m.PosterPath,
		&m.Monitored,
		&m.QualityProfileID,
		&m.RootFolderPath,
		&m.AddedAt,
		&m.HasFile,
		&m.IsAvailable,
		&intentID,
		&metadataStatus,
		&releaseAt,
		&m.RemovalRevision,
		&removedAt,
		&m.OriginalTitle,
		&m.OriginalLanguage,
		&m.ImdbID,
		&m.RuntimeMinutes,
		&alternateTitles,
		&identitySyncedAt,
		&m.MinimumAvailability,
		&inCinemasAt,
		&digitalReleaseAt,
		&physicalReleaseAt,
	); err != nil {
		return nil, err
	}
	m.FulfillmentIntentID = intentID.Int64
	m.MetadataStatus = metadataStatus.String
	if err := json.Unmarshal([]byte(alternateTitles), &m.AlternateTitles); err != nil {
		return nil, fmt.Errorf("decode alternate titles: %w", err)
	}
	var err error
	if m.ReleaseAt, err = parseNullableTime(releaseAt); err != nil {
		return nil, fmt.Errorf("parse release time: %w", err)
	}
	if m.RemovedAt, err = parseNullableTime(removedAt); err != nil {
		return nil, fmt.Errorf("parse removal time: %w", err)
	}
	if m.IdentitySyncedAt, err = parseNullableTime(identitySyncedAt); err != nil {
		return nil, fmt.Errorf("parse identity sync time: %w", err)
	}
	if m.InCinemasAt, err = parseNullableTime(inCinemasAt); err != nil {
		return nil, fmt.Errorf("parse in-cinemas time: %w", err)
	}
	if m.DigitalReleaseAt, err = parseNullableTime(digitalReleaseAt); err != nil {
		return nil, fmt.Errorf("parse digital release time: %w", err)
	}
	if m.PhysicalReleaseAt, err = parseNullableTime(physicalReleaseAt); err != nil {
		return nil, fmt.Errorf("parse physical release time: %w", err)
	}
	return &m, nil
}

func parseNullableTime(value sql.NullString) (time.Time, error) {
	if !value.Valid {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, value.String)
}

// Tombstone removes a movie from active projections while preserving its
// fulfillment history and durable removal audit.
func (r *Repository) Tombstone(id int, now time.Time) error {
	result, err := r.db.Exec(`UPDATE movies SET removed_at=?, removal_revision=removal_revision+1 WHERE id=? AND removed_at IS NULL`, nullableTime(now), id)
	if err != nil {
		return fmt.Errorf("tombstone movie: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("tombstone movie rows: %w", err)
	}

	if rows == 0 {
		return fmt.Errorf("movie not found")
	}

	return nil
}

func (r *Repository) Update(movie *Movie) error {
	query := `
		UPDATE movies 
		SET title = ?, year = ?, overview = ?, poster_path = ?, monitored = ?, 
		    quality_profile_id = ?, root_folder_path = ?, has_file = ?, 
		    is_available = ?, fulfillment_intent_id = NULLIF(?, 0),
		    metadata_status = ?, release_at = NULLIF(?, ''),
		    original_title = ?, original_language = ?, imdb_id = ?, runtime_minutes = ?,
		    alternate_titles = ?, identity_synced_at = NULLIF(?, ''),
		    minimum_availability = ?, in_cinemas_at = NULLIF(?, ''),
		    digital_release_at = NULLIF(?, ''), physical_release_at = NULLIF(?, ''),
		    removal_revision = removal_revision + 1
		WHERE id = ? AND removed_at IS NULL
	`

	_, err := r.db.Exec(query,
		movie.Title,
		movie.Year,
		movie.Overview,
		movie.PosterPath,
		movie.Monitored,
		movie.QualityProfileID,
		movie.RootFolderPath,
		movie.HasFile,
		movie.IsAvailable,
		movie.FulfillmentIntentID,
		movie.MetadataStatus,
		nullableTime(movie.ReleaseAt),
		movie.OriginalTitle,
		movie.OriginalLanguage,
		movie.ImdbID,
		movie.RuntimeMinutes,
		jsonList(movie.AlternateTitles),
		nullableTime(movie.IdentitySyncedAt),
		movie.MinimumAvailability,
		nullableTime(movie.InCinemasAt),
		nullableTime(movie.DigitalReleaseAt),
		nullableTime(movie.PhysicalReleaseAt),
		movie.ID,
	)

	if err != nil {
		return fmt.Errorf("failed to update movie: %w", err)
	}

	return nil
}

func (r *Repository) UpdateIdentity(movie *Movie) error {
	_, err := r.db.Exec(`UPDATE movies SET original_title = ?, original_language = ?, imdb_id = ?, runtime_minutes = ?, alternate_titles = ?, identity_synced_at = NULLIF(?, ''), in_cinemas_at = NULLIF(?, ''), digital_release_at = NULLIF(?, ''), physical_release_at = NULLIF(?, '') WHERE id = ? AND removed_at IS NULL`,
		movie.OriginalTitle, movie.OriginalLanguage, movie.ImdbID, movie.RuntimeMinutes, jsonList(movie.AlternateTitles), nullableTime(movie.IdentitySyncedAt), nullableTime(movie.InCinemasAt), nullableTime(movie.DigitalReleaseAt), nullableTime(movie.PhysicalReleaseAt), movie.ID)
	if err != nil {
		return fmt.Errorf("update movie identity: %w", err)
	}
	return nil
}

func jsonList(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	data, _ := json.Marshal(values)
	return string(data)
}

func nullableTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func (r *Repository) GetByFulfillmentIntentID(intentID int64) (*Movie, error) {
	row := r.db.QueryRow(`SELECT id FROM movies WHERE fulfillment_intent_id = ?`, intentID)
	var id int
	if err := row.Scan(&id); err == sql.ErrNoRows {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("get movie by fulfillment intent: %w", err)
	}
	return r.Get(id)
}

func (r *Repository) CurrentQualityVersion(movieID int) (*MovieQualityVersion, error) {
	row := r.db.QueryRow(`SELECT id, movie_id, attempt_id, imported_media_id, quality_id, parsed_evidence, profile_id, profile_version, is_current, created_at FROM movie_quality_versions WHERE movie_id=? AND is_current=1`, movieID)
	return scanMovieQualityVersion(row)
}

// HasOtherQualityVersion reports whether the movie already had an imported
// version, still on disk, besides the one backed by importedMediaID.
func (r *Repository) HasOtherQualityVersion(movieID int, importedMediaID int64) (bool, error) {
	var n int
	err := r.db.QueryRow(`SELECT COUNT(*) FROM movie_quality_versions v JOIN fulfillment_imported_media_files f ON f.id=v.imported_media_id WHERE v.movie_id=? AND v.imported_media_id<>? AND f.removed_at IS NULL`, movieID, importedMediaID).Scan(&n)
	return n > 0, err
}

// RecordCurrentQualityVersionTx swaps the current version using the caller's
// transaction, so fulfillment availability and quality state commit together.
func (r *Repository) RecordCurrentQualityVersionTx(tx *sql.Tx, version *MovieQualityVersion) error {
	existing, err := scanMovieQualityVersion(tx.QueryRow(`SELECT id, movie_id, attempt_id, imported_media_id, quality_id, parsed_evidence, profile_id, profile_version, is_current, created_at FROM movie_quality_versions WHERE imported_media_id=?`, version.ImportedMediaID))
	if err != nil {
		return fmt.Errorf("get existing movie quality version: %w", err)
	}
	if existing != nil {
		*version = *existing
		return nil
	}
	if _, err := tx.Exec(`UPDATE movie_quality_versions SET is_current=0 WHERE movie_id=? AND is_current=1`, version.MovieID); err != nil {
		return err
	}
	result, err := tx.Exec(`INSERT INTO movie_quality_versions (movie_id, attempt_id, imported_media_id, quality_id, parsed_evidence, profile_id, profile_version, is_current, created_at) VALUES (?,?,?,?,?,?,?,?,?)`, version.MovieID, version.AttemptID, version.ImportedMediaID, version.QualityID, string(version.ParsedEvidence), version.ProfileID, version.ProfileVersion, true, nullableTime(version.CreatedAt))
	if err != nil {
		return fmt.Errorf("insert movie quality version: %w", err)
	}
	version.ID, err = result.LastInsertId()
	if err != nil {
		return err
	}
	version.Current = true
	return nil
}

func scanMovieQualityVersion(row interface{ Scan(...any) error }) (*MovieQualityVersion, error) {
	var version MovieQualityVersion
	var evidence, created string
	if err := row.Scan(&version.ID, &version.MovieID, &version.AttemptID, &version.ImportedMediaID, &version.QualityID, &evidence, &version.ProfileID, &version.ProfileVersion, &version.Current, &created); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	version.ParsedEvidence = []byte(evidence)
	var err error
	version.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return nil, err
	}
	return &version, nil
}

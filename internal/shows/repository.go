package shows

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/database"
)

type Repository struct {
	db *database.DB
}

func NewRepository(db *database.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) DB() *database.DB {
	return r.db
}

func (r *Repository) Create(show *Show) error {
	query := `
		INSERT INTO shows (tmdb_id, title, year, overview, poster_path, backdrop_path, status, network, first_air_date, last_air_date, imdb_id, tvdb_id, monitored, quality_profile_id, root_folder_path, watch_order, monitoring_mode, start_from_season, start_from_episode, fulfillment_intent_id, metadata_status, original_title, original_language, origin_countries, alternate_titles, episode_runtime_minutes, identity_synced_at, series_type, next_count)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, 0), ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?)
		RETURNING id, added_at, updated_at
	`
	err := r.db.QueryRow(query,
		show.TmdbID,
		show.Title,
		show.Year,
		show.Overview,
		show.PosterPath,
		show.BackdropPath,
		show.Status,
		show.Network,
		show.FirstAirDate,
		show.LastAirDate,
		show.ImdbID,
		show.TvdbID,
		show.Monitored,
		show.QualityProfileID,
		show.RootFolderPath,
		string(show.WatchOrder),
		show.MonitoringMode,
		nullableInt(show.StartFromSeason),
		nullableInt(show.StartFromEpisode),
		show.FulfillmentIntentID,
		show.MetadataStatus,
		show.OriginalTitle,
		show.OriginalLanguage,
		jsonList(show.OriginCountries),
		jsonList(show.AlternateTitles),
		show.EpisodeRuntimeMinutes,
		nullableTime(show.IdentitySyncedAt),
		seriesTypeOrDefault(show.SeriesType),
		nullableInt(show.NextCount),
	).Scan(&show.ID, &show.AddedAt, &show.UpdatedAt)
	if err != nil {
		return fmt.Errorf("failed to create show: %w", err)
	}
	return nil
}

func (r *Repository) Get(id int) (*Show, error) {
	return r.getBy("WHERE id = ?", id)
}

func (r *Repository) GetByTmdbID(tmdbID int) (*Show, error) {
	return r.getBy("WHERE tmdb_id = ?", tmdbID)
}

func (r *Repository) GetByFulfillmentIntentID(intentID int64) (*Show, error) {
	return r.getBy("WHERE fulfillment_intent_id = ?", intentID)
}

func (r *Repository) getBy(clause string, arg any) (*Show, error) {
	s, err := scanShow(r.db.QueryRow(`SELECT `+showColumns+` FROM shows `+clause, arg))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get show: %w", err)
	}
	return s, nil
}

func (r *Repository) List() ([]Show, error) {
	rows, err := r.db.Query(`SELECT ` + showColumns + ` FROM shows ORDER BY title COLLATE NOCASE`)
	if err != nil {
		return nil, fmt.Errorf("failed to list shows: %w", err)
	}
	defer rows.Close()

	var shows []Show
	for rows.Next() {
		s, err := scanShow(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan show: %w", err)
		}
		shows = append(shows, *s)
	}
	return shows, rows.Err()
}

const showColumns = `id, tmdb_id, title, year, overview, poster_path, backdrop_path, status, network,
	first_air_date, last_air_date, imdb_id, tvdb_id, monitored, quality_profile_id,
	root_folder_path, watch_order, monitoring_mode, start_from_season, start_from_episode, fulfillment_intent_id, metadata_status, added_at, updated_at,
	original_title, original_language, origin_countries, alternate_titles, episode_runtime_minutes, identity_synced_at, series_type, next_count`

func scanShow(row interface{ Scan(...any) error }) (*Show, error) {
	var s Show
	var metadataStatus, firstAir, lastAir, imdbID sql.NullString
	var tvdbID, year sql.NullInt64
	var intentID sql.NullInt64
	var mode sql.NullString
	var startSeason, startEpisode, nextCount sql.NullInt64
	var originCountries, alternateTitles string
	var identitySyncedAt sql.NullString
	if err := row.Scan(
		&s.ID, &s.TmdbID, &s.Title, &year, &s.Overview, &s.PosterPath, &s.BackdropPath,
		&s.Status, &s.Network, &firstAir, &lastAir, &imdbID, &tvdbID, &s.Monitored,
		&s.QualityProfileID, &s.RootFolderPath, &s.WatchOrder, &mode, &startSeason, &startEpisode,
		&intentID, &metadataStatus,
		&s.AddedAt, &s.UpdatedAt,
		&s.OriginalTitle, &s.OriginalLanguage, &originCountries, &alternateTitles, &s.EpisodeRuntimeMinutes, &identitySyncedAt, &s.SeriesType, &nextCount,
	); err != nil {
		return nil, err
	}
	s.Year = int(year.Int64)
	s.TvdbID = int(tvdbID.Int64)
	s.FirstAirDate = firstAir.String
	s.LastAirDate = lastAir.String
	s.ImdbID = imdbID.String
	s.FulfillmentIntentID = intentID.Int64
	s.MetadataStatus = metadataStatus.String
	s.MonitoringMode = MonitoringMode(mode.String)
	if startSeason.Valid {
		v := int(startSeason.Int64)
		s.StartFromSeason = &v
	}
	if startEpisode.Valid {
		v := int(startEpisode.Int64)
		s.StartFromEpisode = &v
	}
	if nextCount.Valid {
		v := int(nextCount.Int64)
		s.NextCount = &v
	}
	if err := json.Unmarshal([]byte(originCountries), &s.OriginCountries); err != nil {
		return nil, fmt.Errorf("decode origin countries: %w", err)
	}
	if err := json.Unmarshal([]byte(alternateTitles), &s.AlternateTitles); err != nil {
		return nil, fmt.Errorf("decode alternate titles: %w", err)
	}
	if identitySyncedAt.Valid {
		t, err := time.Parse(time.RFC3339Nano, identitySyncedAt.String)
		if err != nil {
			return nil, fmt.Errorf("parse identity sync time: %w", err)
		}
		s.IdentitySyncedAt = t
	}
	return &s, nil
}

func (r *Repository) Update(show *Show) error {
	query := `
		UPDATE shows SET title = ?, year = ?, overview = ?, poster_path = ?, backdrop_path = ?,
		       status = ?, network = ?, first_air_date = ?, last_air_date = ?, imdb_id = ?, tvdb_id = ?,
		       monitored = ?, quality_profile_id = ?, root_folder_path = ?, watch_order = ?,
		       monitoring_mode = ?, start_from_season = ?, start_from_episode = ?,
		       metadata_status = ?, original_title = ?, original_language = ?, origin_countries = ?,
		       alternate_titles = ?, episode_runtime_minutes = ?, identity_synced_at = NULLIF(?, ''), series_type = ?, next_count = ?, updated_at = ?
		WHERE id = ?
	`
	_, err := r.db.Exec(query,
		show.Title, show.Year, show.Overview, show.PosterPath, show.BackdropPath,
		show.Status, show.Network, show.FirstAirDate, show.LastAirDate, show.ImdbID, show.TvdbID,
		show.Monitored, show.QualityProfileID, show.RootFolderPath, string(show.WatchOrder),
		show.MonitoringMode, nullableInt(show.StartFromSeason), nullableInt(show.StartFromEpisode),
		show.MetadataStatus, show.OriginalTitle, show.OriginalLanguage, jsonList(show.OriginCountries),
		jsonList(show.AlternateTitles), show.EpisodeRuntimeMinutes, nullableTime(show.IdentitySyncedAt), seriesTypeOrDefault(show.SeriesType), nullableInt(show.NextCount), r.dbNow(), show.ID,
	)
	if err != nil {
		return fmt.Errorf("failed to update show: %w", err)
	}
	return nil
}

func (r *Repository) UpdateIdentity(show *Show) error {
	_, err := r.db.Exec(`UPDATE shows SET original_title = ?, original_language = ?, origin_countries = ?, alternate_titles = ?, episode_runtime_minutes = ?, identity_synced_at = NULLIF(?, '') WHERE id = ?`,
		show.OriginalTitle, show.OriginalLanguage, jsonList(show.OriginCountries), jsonList(show.AlternateTitles), show.EpisodeRuntimeMinutes, nullableTime(show.IdentitySyncedAt), show.ID)
	if err != nil {
		return fmt.Errorf("update show identity: %w", err)
	}
	return nil
}

func (r *Repository) Backfill(showID int, intentID int64) error {
	_, err := r.db.Exec(`UPDATE shows SET fulfillment_intent_id = ?, updated_at = ? WHERE id = ? AND fulfillment_intent_id IS NULL`, intentID, r.dbNow(), showID)
	if err != nil {
		return fmt.Errorf("failed to backfill show intent: %w", err)
	}
	return nil
}

// ReplaceInventory upserts seasons and episodes from a TMDb refresh. It never
// deletes rows: episodes that disappear from TMDb are retained. Existing
// monitored flags are preserved on both seasons and episodes.
func (r *Repository) ReplaceInventory(showID int, seasons []Season, episodes []Episode) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, season := range seasons {
		if _, err := tx.Exec(`INSERT INTO seasons (show_id, season_number, aired_episode_count, overview, poster_path, monitored) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (show_id, season_number) DO UPDATE SET aired_episode_count = excluded.aired_episode_count, overview = excluded.overview, poster_path = excluded.poster_path`, showID, season.SeasonNumber, season.AiredEpisodeCount, season.Overview, season.PosterPath, season.Monitored); err != nil {
			return fmt.Errorf("failed to upsert season: %w", err)
		}
	}
	for _, ep := range episodes {
		if _, err := tx.Exec(`INSERT INTO episodes (show_id, season_id, season_number, episode_number, absolute_number, title, overview, air_date, is_special, monitored, runtime_minutes) VALUES (?, (SELECT id FROM seasons WHERE show_id = ? AND season_number = ?), ?, ?, ?, ?, ?, ?, ?, 0, ?)
			ON CONFLICT (show_id, season_number, episode_number) DO UPDATE SET absolute_number = excluded.absolute_number, title = excluded.title, overview = excluded.overview, air_date = excluded.air_date, is_special = excluded.is_special, runtime_minutes = excluded.runtime_minutes`,
			showID, showID, ep.SeasonNumber, ep.SeasonNumber, ep.EpisodeNumber, ep.AbsoluteNumber, ep.Title, ep.Overview, ep.AirDate, ep.IsSpecial, ep.RuntimeMinutes); err != nil {
			return fmt.Errorf("failed to upsert episode: %w", err)
		}
	}
	return tx.Commit()
}

func (r *Repository) Seasons(showID int) ([]Season, error) {
	rows, err := r.db.Query(`SELECT id, show_id, season_number, aired_episode_count, overview, poster_path, monitored FROM seasons WHERE show_id = ? ORDER BY season_number`, showID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var seasons []Season
	for rows.Next() {
		var s Season
		if err := rows.Scan(&s.ID, &s.ShowID, &s.SeasonNumber, &s.AiredEpisodeCount, &s.Overview, &s.PosterPath, &s.Monitored); err != nil {
			return nil, err
		}
		seasons = append(seasons, s)
	}
	return seasons, rows.Err()
}

func (r *Repository) Episodes(showID int) ([]Episode, error) {
	rows, err := r.db.Query(`SELECT id, show_id, season_id, season_number, episode_number, absolute_number, title, overview, air_date, is_special, monitored, runtime_minutes FROM episodes WHERE show_id = ? ORDER BY season_number, episode_number`, showID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var episodes []Episode
	for rows.Next() {
		var e Episode
		var abs sql.NullInt64
		var title, overview, airDate sql.NullString
		if err := rows.Scan(&e.ID, &e.ShowID, &e.SeasonID, &e.SeasonNumber, &e.EpisodeNumber, &abs, &title, &overview, &airDate, &e.IsSpecial, &e.Monitored, &e.RuntimeMinutes); err != nil {
			return nil, err
		}
		if abs.Valid {
			v := int(abs.Int64)
			e.AbsoluteNumber = &v
		}
		e.Title = title.String
		e.Overview = overview.String
		e.AirDate = airDate.String
		episodes = append(episodes, e)
	}
	return episodes, rows.Err()
}

func (r *Repository) Episode(showID, season, episode int) (*Episode, error) {
	row := r.db.QueryRow(`SELECT id, show_id, season_id, season_number, episode_number, absolute_number, title, overview, air_date, is_special, monitored, runtime_minutes FROM episodes WHERE show_id = ? AND season_number = ? AND episode_number = ?`, showID, season, episode)
	var e Episode
	var abs sql.NullInt64
	var title, overview, airDate sql.NullString
	if err := row.Scan(&e.ID, &e.ShowID, &e.SeasonID, &e.SeasonNumber, &e.EpisodeNumber, &abs, &title, &overview, &airDate, &e.IsSpecial, &e.Monitored, &e.RuntimeMinutes); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if abs.Valid {
		v := int(abs.Int64)
		e.AbsoluteNumber = &v
	}
	e.Title = title.String
	e.Overview = overview.String
	e.AirDate = airDate.String
	return &e, nil
}

func (r *Repository) SetEpisodeMonitored(episodeID int, monitored bool) error {
	_, err := r.db.Exec(`UPDATE episodes SET monitored = ? WHERE id = ?`, monitored, episodeID)
	if err != nil {
		return fmt.Errorf("failed to set episode monitored: %w", err)
	}
	return nil
}

// SetSeasonMonitored flips a season's monitored flag together with every
// episode in the season, so an operator cancellation sticks for the whole
// season regardless of the show's monitoring template.
func (r *Repository) SetSeasonMonitored(seasonID int, monitored bool) error {
	if _, err := r.db.Exec(`UPDATE seasons SET monitored = ? WHERE id = ?`, monitored, seasonID); err != nil {
		return fmt.Errorf("failed to set season monitored: %w", err)
	}
	if _, err := r.db.Exec(`UPDATE episodes SET monitored = ? WHERE season_id = ?`, monitored, seasonID); err != nil {
		return fmt.Errorf("failed to set season episodes monitored: %w", err)
	}
	return nil
}

// Delete removes a show and its seasons/episodes in FK order. The caller is
// responsible for cancelling the show's fulfillment intents first.
func (r *Repository) Delete(showID int) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM episodes WHERE show_id = ?`, showID); err != nil {
		return fmt.Errorf("delete episodes: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM seasons WHERE show_id = ?`, showID); err != nil {
		return fmt.Errorf("delete seasons: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM shows WHERE id = ?`, showID); err != nil {
		return fmt.Errorf("delete show: %w", err)
	}
	return tx.Commit()
}

func (r *Repository) dbNow() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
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

func nullableInt(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

func seriesTypeOrDefault(t SeriesType) string {
	if t == "" {
		return string(SeriesTypeStandard)
	}
	return string(t)
}

package quality

import (
	"database/sql"
	"errors"
	"fmt"
	"github.com/theoneandonlyenx/arrgo/internal/database"
	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

var (
	ErrNotFound           = errors.New("quality profile not found")
	ErrInUse              = errors.New("quality profile is in use")
	ErrStalePolicyVersion = errors.New("quality profile policy version is stale")
)

type Repository struct {
	db *database.DB
}

func NewRepository(db *database.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) Create(profile *QualityProfile) error {
	if profile.Policy.AllowMultiLanguage == nil {
		profile.Policy.AllowMultiLanguage = indexer.DefaultPolicy().AllowMultiLanguage
	}
	if profile.PolicyVersion == 0 {
		profile.PolicyVersion = 1
	}
	if err := indexer.NormalizePolicy(&profile.Policy); err != nil {
		return err
	}
	query := `
		INSERT INTO quality_profiles (name, upgrade_allowed, cutoff, items, policy, policy_version, format_items, min_format_score, cutoff_format_score)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING id
	`

	err := r.db.QueryRow(query,
		profile.Name,
		profile.UpgradeAllowed,
		profile.Cutoff,
		profile.Items,
		profile.Policy,
		profile.PolicyVersion,
		storedFormatItems(profile.FormatItems),
		profile.MinFormatScore,
		profile.CutoffFormatScore,
	).Scan(&profile.ID)

	if err != nil {
		return fmt.Errorf("failed to create quality profile: %w", err)
	}

	return nil
}

func (r *Repository) Get(id int) (*QualityProfile, error) {
	query := `
		SELECT id, name, upgrade_allowed, cutoff, items, policy, policy_version, format_items, min_format_score, cutoff_format_score
		FROM quality_profiles
		WHERE id = ?
	`

	var p QualityProfile
	err := r.db.QueryRow(query, id).Scan(
		&p.ID,
		&p.Name,
		&p.UpgradeAllowed,
		&p.Cutoff,
		&p.Items,
		&p.Policy,
		&p.PolicyVersion,
		(*storedFormatItems)(&p.FormatItems),
		&p.MinFormatScore,
		&p.CutoffFormatScore,
	)

	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get quality profile: %w", err)
	}

	return &p, nil
}

func (r *Repository) List() ([]QualityProfile, error) {
	query := `
		SELECT id, name, upgrade_allowed, cutoff, items, policy, policy_version, format_items, min_format_score, cutoff_format_score
		FROM quality_profiles
		ORDER BY id ASC
	`

	rows, err := r.db.Query(query)
	if err != nil {
		return nil, fmt.Errorf("failed to list quality profiles: %w", err)
	}
	defer rows.Close()

	profiles := make([]QualityProfile, 0)
	for rows.Next() {
		var p QualityProfile
		if err := rows.Scan(
			&p.ID,
			&p.Name,
			&p.UpgradeAllowed,
			&p.Cutoff,
			&p.Items,
			&p.Policy,
			&p.PolicyVersion,
			(*storedFormatItems)(&p.FormatItems),
			&p.MinFormatScore,
			&p.CutoffFormatScore,
		); err != nil {
			return nil, fmt.Errorf("failed to scan quality profile: %w", err)
		}
		profiles = append(profiles, p)
	}

	return profiles, rows.Err()
}

func (r *Repository) Update(profile *QualityProfile) error {
	if profile.Policy.AllowMultiLanguage == nil {
		profile.Policy.AllowMultiLanguage = indexer.DefaultPolicy().AllowMultiLanguage
	}
	if profile.PolicyVersion <= 0 {
		return fmt.Errorf("policy version is required")
	}
	if err := indexer.NormalizePolicy(&profile.Policy); err != nil {
		return err
	}
	query := `
		UPDATE quality_profiles
		SET name = ?, upgrade_allowed = ?, cutoff = ?, items = ?, policy = ?, format_items = ?, min_format_score = ?, cutoff_format_score = ?, policy_version = policy_version + 1
		WHERE id = ? AND policy_version = ?
	`

	result, err := r.db.Exec(query,
		profile.Name,
		profile.UpgradeAllowed,
		profile.Cutoff,
		profile.Items,
		profile.Policy,
		storedFormatItems(profile.FormatItems),
		profile.MinFormatScore,
		profile.CutoffFormatScore,
		profile.ID,
		profile.PolicyVersion,
	)

	if err != nil {
		return fmt.Errorf("failed to update quality profile: %w", err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check quality profile update: %w", err)
	}
	if updated == 1 {
		profile.PolicyVersion++
		return nil
	}
	if profileExists, err := r.profileExists(profile.ID); err != nil {
		return err
	} else if !profileExists {
		return ErrNotFound
	}
	return ErrStalePolicyVersion
}

func (r *Repository) Delete(id int) error {
	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("start quality profile deletion: %w", err)
	}
	defer tx.Rollback()

	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM quality_profiles WHERE id = ?)`, id).Scan(&exists); err != nil {
		return fmt.Errorf("check quality profile: %w", err)
	}
	if !exists {
		return ErrNotFound
	}
	var inUse bool
	if err := tx.QueryRow(`
		SELECT EXISTS(
			SELECT 1 FROM movies WHERE quality_profile_id = ?
			UNION ALL
			SELECT 1 FROM fulfillment_intents WHERE quality_profile_id = ?
			UNION ALL
			SELECT 1 FROM shows WHERE quality_profile_id = ?
		)
	`, id, id, id).Scan(&inUse); err != nil {
		return fmt.Errorf("check quality profile references: %w", err)
	}
	if inUse {
		return ErrInUse
	}
	if _, err := tx.Exec(`DELETE FROM quality_profiles WHERE id = ?`, id); err != nil {
		return fmt.Errorf("delete quality profile: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit quality profile deletion: %w", err)
	}
	return nil
}

func (r *Repository) profileExists(id int) (bool, error) {
	var exists bool
	if err := r.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM quality_profiles WHERE id = ?)`, id).Scan(&exists); err != nil {
		return false, fmt.Errorf("check quality profile: %w", err)
	}
	return exists, nil
}

func (r *Repository) Count() (int, error) {
	var count int
	err := r.db.QueryRow(`SELECT count(*) FROM quality_profiles`).Scan(&count)
	return count, err
}

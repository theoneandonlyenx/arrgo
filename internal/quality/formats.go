package quality

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

var (
	ErrFormatNotFound  = errors.New("custom format not found")
	ErrFormatNameTaken = errors.New("custom format name is already taken")
	// ErrFormatInvalid and ErrDefinitionInvalid mark errors caused by the caller's input, as opposed to storage failures.
	ErrFormatInvalid     = errors.New("invalid custom format")
	ErrDefinitionInvalid = errors.New("invalid quality definition")
)

// storedFormatItems persists only format ids and scores; names are filled in from custom_formats on read.
type storedFormatItems []FormatItem

type storedFormatItem struct {
	Format int `json:"format"`
	Score  int `json:"score"`
}

func (items storedFormatItems) Value() (driver.Value, error) {
	out := make([]storedFormatItem, 0, len(items))
	for _, item := range items {
		out = append(out, storedFormatItem{Format: item.Format, Score: item.Score})
	}
	data, err := json.Marshal(out)
	return string(data), err
}

func (items *storedFormatItems) Scan(value any) error {
	var data []byte
	switch v := value.(type) {
	case []byte:
		data = v
	case string:
		data = []byte(v)
	default:
		return fmt.Errorf("unsupported type for format items: %T", value)
	}
	var stored []storedFormatItem
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	*items = make(storedFormatItems, 0, len(stored))
	for _, item := range stored {
		*items = append(*items, FormatItem{Format: item.Format, Score: item.Score})
	}
	return nil
}

type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

func listFormats(q querier) ([]indexer.CustomFormat, error) {
	rows, err := q.Query(`SELECT id, name, include_when_renaming, specifications FROM custom_formats ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list custom formats: %w", err)
	}
	defer rows.Close()
	formats := make([]indexer.CustomFormat, 0)
	for rows.Next() {
		var f indexer.CustomFormat
		var specs string
		if err := rows.Scan(&f.ID, &f.Name, &f.IncludeCustomFormatWhenRenaming, &specs); err != nil {
			return nil, fmt.Errorf("scan custom format: %w", err)
		}
		if err := json.Unmarshal([]byte(specs), &f.Specifications); err != nil {
			return nil, fmt.Errorf("decode custom format %d: %w", f.ID, err)
		}
		formats = append(formats, f)
	}
	return formats, rows.Err()
}

func (s *Service) ListFormats() ([]indexer.CustomFormat, error) {
	return listFormats(s.repo.db)
}

func (s *Service) GetFormat(id int) (*indexer.CustomFormat, error) {
	formats, err := s.ListFormats()
	if err != nil {
		return nil, err
	}
	for i := range formats {
		if formats[i].ID == id {
			return &formats[i], nil
		}
	}
	return nil, nil
}

func normalizeFormat(f *indexer.CustomFormat) error {
	f.Name = strings.TrimSpace(f.Name)
	if f.Specifications == nil {
		f.Specifications = []indexer.FormatSpecification{}
	}
	if _, err := indexer.CompileFormat(*f); err != nil {
		return fmt.Errorf("%w: %w", ErrFormatInvalid, err)
	}
	return nil
}

func (s *Service) CreateFormat(f *indexer.CustomFormat) error {
	if err := normalizeFormat(f); err != nil {
		return err
	}
	return s.inTx(func(tx *sql.Tx) error {
		_, err := saveFormat(tx, f)
		return err
	})
}

func (s *Service) UpdateFormat(f *indexer.CustomFormat) error {
	if err := normalizeFormat(f); err != nil {
		return err
	}
	return s.inTx(func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM custom_formats WHERE id = ?)`, f.ID).Scan(&exists); err != nil {
			return fmt.Errorf("check custom format: %w", err)
		}
		if !exists {
			return ErrFormatNotFound
		}
		changed, err := saveFormat(tx, f)
		if err != nil || !changed {
			return err
		}
		return bumpPolicyVersions(tx)
	})
}

func (s *Service) DeleteFormat(id int) error {
	return s.inTx(func(tx *sql.Tx) error {
		result, err := tx.Exec(`DELETE FROM custom_formats WHERE id = ?`, id)
		if err != nil {
			return fmt.Errorf("delete custom format: %w", err)
		}
		if n, err := result.RowsAffected(); err != nil {
			return fmt.Errorf("check custom format deletion: %w", err)
		} else if n == 0 {
			return ErrFormatNotFound
		}
		if _, err := tx.Exec(`
			UPDATE quality_profiles SET format_items = (
				SELECT json_group_array(json(value)) FROM json_each(format_items)
				WHERE json_extract(value, '$.format') != ?
			)`, id); err != nil {
			return fmt.Errorf("remove custom format from profiles: %w", err)
		}
		return bumpPolicyVersions(tx)
	})
}

// ImportFormats upserts by name so re-importing the same TRaSH files changes nothing.
func (s *Service) ImportFormats(app ArrApp, data []byte) ([]indexer.CustomFormat, error) {
	formats, err := DecodeArrFormats(app, data)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrFormatInvalid, err)
	}
	if len(formats) == 0 {
		return nil, fmt.Errorf("%w: no custom formats to import", ErrFormatInvalid)
	}
	seen := make(map[string]bool, len(formats))
	for i := range formats {
		if err := normalizeFormat(&formats[i]); err != nil {
			return nil, err
		}
		key := strings.ToLower(formats[i].Name)
		if seen[key] {
			return nil, fmt.Errorf("%w: %q appears more than once", ErrFormatInvalid, formats[i].Name)
		}
		seen[key] = true
	}
	err = s.inTx(func(tx *sql.Tx) error {
		bump := false
		for i := range formats {
			formats[i].ID = 0
			if err := tx.QueryRow(`SELECT id FROM custom_formats WHERE name = ?`, formats[i].Name).Scan(&formats[i].ID); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("find custom format %q: %w", formats[i].Name, err)
			}
			existed := formats[i].ID != 0
			changed, err := saveFormat(tx, &formats[i])
			if err != nil {
				return err
			}
			bump = bump || (existed && changed)
		}
		if bump {
			return bumpPolicyVersions(tx)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return formats, nil
}

// saveFormat inserts a format without an ID or updates one with an ID, reporting whether stored data changed.
// New formats score 0 in every profile, so only changes to existing ones need a policy version bump.
func saveFormat(tx *sql.Tx, f *indexer.CustomFormat) (bool, error) {
	var taken bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM custom_formats WHERE name = ? AND id != ?)`, f.Name, f.ID).Scan(&taken); err != nil {
		return false, fmt.Errorf("check custom format name: %w", err)
	}
	if taken {
		return false, ErrFormatNameTaken
	}
	specs, err := json.Marshal(f.Specifications)
	if err != nil {
		return false, fmt.Errorf("encode custom format: %w", err)
	}
	if f.ID == 0 {
		if err := tx.QueryRow(`INSERT INTO custom_formats (name, include_when_renaming, specifications) VALUES (?, ?, ?) RETURNING id`,
			f.Name, f.IncludeCustomFormatWhenRenaming, string(specs)).Scan(&f.ID); err != nil {
			return false, fmt.Errorf("create custom format: %w", err)
		}
		return true, nil
	}
	var old indexer.CustomFormat
	var oldSpecs string
	if err := tx.QueryRow(`SELECT name, include_when_renaming, specifications FROM custom_formats WHERE id = ?`, f.ID).
		Scan(&old.Name, &old.IncludeCustomFormatWhenRenaming, &oldSpecs); err != nil {
		return false, fmt.Errorf("read custom format: %w", err)
	}
	// Compare decoded specs: the stored JSON text may differ in layout from what we would write.
	if err := json.Unmarshal([]byte(oldSpecs), &old.Specifications); err == nil && old.Name == f.Name &&
		old.IncludeCustomFormatWhenRenaming == f.IncludeCustomFormatWhenRenaming && slices.Equal(old.Specifications, f.Specifications) {
		return false, nil
	}
	if _, err := tx.Exec(`UPDATE custom_formats SET name = ?, include_when_renaming = ?, specifications = ? WHERE id = ?`,
		f.Name, f.IncludeCustomFormatWhenRenaming, string(specs), f.ID); err != nil {
		return false, fmt.Errorf("update custom format: %w", err)
	}
	return true, nil
}

func bumpPolicyVersions(tx *sql.Tx) error {
	if _, err := tx.Exec(`UPDATE quality_profiles SET policy_version = policy_version + 1`); err != nil {
		return fmt.Errorf("bump quality profile policy versions: %w", err)
	}
	return nil
}

func (s *Service) inTx(fn func(*sql.Tx) error) error {
	tx, err := s.repo.db.Begin()
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

// enrichFormats lists every format in FormatItems, compiles the scored ones into Formats and loads the sizes.
func (s *Service) enrichFormats(profiles []QualityProfile) error {
	formats, err := s.ListFormats()
	if err != nil {
		return err
	}
	sizes, err := s.qualitySizes()
	if err != nil {
		return err
	}
	compiled := make(map[int]*indexer.CompiledFormat, len(formats))
	for i := range profiles {
		p := &profiles[i]
		scores := make(map[int]int, len(p.FormatItems))
		for _, item := range p.FormatItems {
			scores[item.Format] = item.Score
		}
		p.FormatItems = make([]FormatItem, 0, len(formats))
		p.Formats = nil
		p.QualitySizes = sizes
		for _, f := range formats {
			score := scores[f.ID]
			p.FormatItems = append(p.FormatItems, FormatItem{Format: f.ID, Name: f.Name, Score: score})
			if score == 0 {
				continue
			}
			cf, ok := compiled[f.ID]
			if !ok {
				if cf, err = indexer.CompileFormat(f); err != nil {
					// A stored format that no longer compiles must not take every search down with it.
					slog.Warn("skipping custom format that does not compile", "format", f.Name, "error", err)
				}
				compiled[f.ID] = cf
			}
			if cf != nil {
				p.Formats = append(p.Formats, indexer.ScoredFormat{Format: cf, Score: score})
			}
		}
	}
	return nil
}

// validateFormatItems keeps only nonzero scores and rejects unknown or duplicate format ids.
func (s *Service) validateFormatItems(p *QualityProfile) error {
	formats, err := s.ListFormats()
	if err != nil {
		return err
	}
	known := make(map[int]bool, len(formats))
	for _, f := range formats {
		known[f.ID] = true
	}
	seen := make(map[int]bool, len(p.FormatItems))
	items := make([]FormatItem, 0, len(p.FormatItems))
	for _, item := range p.FormatItems {
		if !known[item.Format] {
			return fmt.Errorf("quality profile contains unknown custom format %d", item.Format)
		}
		if seen[item.Format] {
			return fmt.Errorf("quality profile contains duplicate custom format %d", item.Format)
		}
		seen[item.Format] = true
		if item.Score != 0 {
			items = append(items, FormatItem{Format: item.Format, Score: item.Score})
		}
	}
	p.FormatItems = items
	return nil
}

func (s *Service) qualitySizes() (map[int]indexer.QualitySize, error) {
	defs, err := s.ListQualityDefinitions()
	if err != nil {
		return nil, err
	}
	sizes := make(map[int]indexer.QualitySize, len(defs))
	for _, d := range defs {
		sizes[d.Quality.ID] = indexer.QualitySize{Min: d.MinSize, Preferred: d.PreferredSize, Max: d.MaxSize}
	}
	return sizes, nil
}

func (s *Service) ListQualityDefinitions() ([]QualityDefinition, error) {
	return listQualityDefinitions(s.repo.db)
}

func listQualityDefinitions(q querier) ([]QualityDefinition, error) {
	rows, err := q.Query(`SELECT quality_id, min_size, preferred_size, max_size FROM quality_definitions`)
	if err != nil {
		return nil, fmt.Errorf("list quality definitions: %w", err)
	}
	defer rows.Close()
	overrides := make(map[int]indexer.QualitySize)
	for rows.Next() {
		var id int
		var size indexer.QualitySize
		if err := rows.Scan(&id, &size.Min, &size.Preferred, &size.Max); err != nil {
			return nil, fmt.Errorf("scan quality definition: %w", err)
		}
		overrides[id] = size
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	defaults := indexer.DefaultQualitySizes()
	defs := make([]QualityDefinition, 0, len(Qualities))
	for _, q := range Qualities {
		size, ok := overrides[q.ID]
		if !ok {
			size = defaults[q.ID]
		}
		defs = append(defs, QualityDefinition{Quality: q, MinSize: size.Min, PreferredSize: size.Preferred, MaxSize: size.Max})
	}
	return defs, nil
}

// UpdateQualityDefinitions stores only sizes that differ from the built-in table; definitions not listed keep
// their current values.
func (s *Service) UpdateQualityDefinitions(defs []QualityDefinition) error {
	defaults := indexer.DefaultQualitySizes()
	return s.inTx(func(tx *sql.Tx) error {
		current, err := listQualityDefinitions(tx)
		if err != nil {
			return err
		}
		byID := make(map[int]QualityDefinition, len(current))
		for _, d := range current {
			byID[d.Quality.ID] = d
		}
		changed := false
		for _, d := range defs {
			old, ok := byID[d.Quality.ID]
			if !ok {
				return fmt.Errorf("%w: unknown quality %d", ErrDefinitionInvalid, d.Quality.ID)
			}
			if err := validateSizes(d); err != nil {
				return fmt.Errorf("%w: quality %s: %w", ErrDefinitionInvalid, old.Quality.Name, err)
			}
			if old.MinSize == d.MinSize && old.PreferredSize == d.PreferredSize && old.MaxSize == d.MaxSize {
				continue
			}
			changed = true
			if (indexer.QualitySize{Min: d.MinSize, Preferred: d.PreferredSize, Max: d.MaxSize}) == defaults[d.Quality.ID] {
				_, err = tx.Exec(`DELETE FROM quality_definitions WHERE quality_id = ?`, d.Quality.ID)
			} else {
				_, err = tx.Exec(`
					INSERT INTO quality_definitions (quality_id, min_size, preferred_size, max_size) VALUES (?, ?, ?, ?)
					ON CONFLICT(quality_id) DO UPDATE SET min_size = excluded.min_size, preferred_size = excluded.preferred_size, max_size = excluded.max_size`,
					d.Quality.ID, d.MinSize, d.PreferredSize, d.MaxSize)
			}
			if err != nil {
				return fmt.Errorf("save quality definition %d: %w", d.Quality.ID, err)
			}
		}
		if !changed {
			return nil
		}
		return bumpPolicyVersions(tx)
	})
}

func validateSizes(d QualityDefinition) error {
	for _, v := range []float64{d.MinSize, d.PreferredSize, d.MaxSize} {
		if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return errors.New("sizes must be finite and not negative")
		}
	}
	if d.PreferredSize < d.MinSize {
		return errors.New("preferred size is below the minimum")
	}
	if d.MaxSize > 0 && d.MaxSize < d.PreferredSize {
		return errors.New("maximum size is below the preferred size")
	}
	return nil
}

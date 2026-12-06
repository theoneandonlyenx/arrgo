package quality

import (
	"fmt"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
)

type Service struct {
	repo *Repository
}

// NewService re-seeds the default profiles when the table is empty.
func NewService(repo *Repository) *Service {
	s := &Service{repo: repo}
	s.seedDefaults()
	return s
}

func (s *Service) Create(p *QualityProfile) error {
	if p.Policy.AllowMultiLanguage == nil {
		p.Policy.AllowMultiLanguage = indexer.DefaultPolicy().AllowMultiLanguage
	}
	p.PolicyVersion = 1
	if err := validateProfile(p); err != nil {
		return err
	}
	if err := s.validateFormatItems(p); err != nil {
		return err
	}
	return s.repo.Create(p)
}

func (s *Service) Get(id int) (*QualityProfile, error) {
	p, err := s.repo.Get(id)
	if err != nil {
		return nil, err
	}
	if p != nil {
		s.enrichProfile(p)
		one := []QualityProfile{*p}
		if err := s.enrichFormats(one); err != nil {
			return nil, err
		}
		*p = one[0]
	}
	return p, nil
}

func (s *Service) List() ([]QualityProfile, error) {
	profiles, err := s.repo.List()
	if err != nil {
		return nil, err
	}
	for i := range profiles {
		s.enrichProfile(&profiles[i])
	}
	if err := s.enrichFormats(profiles); err != nil {
		return nil, err
	}
	return profiles, nil
}

func (s *Service) Update(p *QualityProfile) error {
	if p.Policy.AllowMultiLanguage == nil {
		p.Policy.AllowMultiLanguage = indexer.DefaultPolicy().AllowMultiLanguage
	}
	if err := validateProfile(p); err != nil {
		return err
	}
	if err := s.validateFormatItems(p); err != nil {
		return err
	}
	return s.repo.Update(p)
}

func (s *Service) Delete(id int) error {
	return s.repo.Delete(id)
}

func (s *Service) GetDefinitions() []Quality {
	return Qualities
}

func (s *Service) enrichProfile(p *QualityProfile) {
	if p.Policy.AllowMultiLanguage == nil {
		p.Policy.AllowMultiLanguage = indexer.DefaultPolicy().AllowMultiLanguage
	}
	if p.PolicyVersion == 0 {
		p.PolicyVersion = 1
	}
	for i, item := range p.Items {
		if q, ok := GetQualityByID(item.QualityID); ok {
			qCopy := q
			p.Items[i].Quality = &qCopy
		}
	}
}

func validateProfile(p *QualityProfile) error {
	if strings.TrimSpace(p.Name) == "" {
		return fmt.Errorf("profile name is required")
	}
	seen := make(map[int]struct{}, len(p.Items))
	for _, item := range p.Items {
		if _, ok := seen[item.QualityID]; ok {
			return fmt.Errorf("quality profile contains duplicate quality %d", item.QualityID)
		}
		if _, ok := GetQualityByID(item.QualityID); !ok {
			return fmt.Errorf("quality profile contains unknown quality %d", item.QualityID)
		}
		seen[item.QualityID] = struct{}{}
	}
	if p.Cutoff != 0 {
		if _, ok := GetQualityByID(p.Cutoff); !ok {
			return fmt.Errorf("quality profile contains unknown cutoff %d", p.Cutoff)
		}
	}
	return indexer.NormalizePolicy(&p.Policy)
}

func (s *Service) seedDefaults() {
	count, err := s.repo.Count()
	if err != nil || count > 0 {
		return
	}

	defaults := []QualityProfile{
		{
			Name:           "Any",
			UpgradeAllowed: true,
			Cutoff:         10, // Bluray-1080p
			Policy:         defaultQualityPolicy(defaultTierByName("Any")),
			Items: []QualityProfileItem{
				{QualityID: 1, Allowed: true},  // Unknown
				{QualityID: 2, Allowed: true},  // SDTV
				{QualityID: 3, Allowed: true},  // WEBDL-480p
				{QualityID: 4, Allowed: true},  // DVD
				{QualityID: 5, Allowed: true},  // HDTV-720p
				{QualityID: 6, Allowed: true},  // WEBDL-720p
				{QualityID: 7, Allowed: true},  // Bluray-720p
				{QualityID: 8, Allowed: true},  // HDTV-1080p
				{QualityID: 9, Allowed: true},  // WEBDL-1080p
				{QualityID: 10, Allowed: true}, // Bluray-1080p
				{QualityID: 11, Allowed: true}, // Remux-1080p
				{QualityID: 12, Allowed: true}, // HDTV-2160p
				{QualityID: 13, Allowed: true}, // WEBDL-2160p
				{QualityID: 14, Allowed: true}, // Bluray-2160p
				{QualityID: 15, Allowed: true}, // Remux-2160p
			},
		},
		{
			Name:           "HD-720p",
			UpgradeAllowed: true,
			Cutoff:         7, // Bluray-720p
			Policy:         defaultQualityPolicy(defaultTierByName("HD-720p")),
			Items: []QualityProfileItem{
				{QualityID: 5, Allowed: true}, // HDTV-720p
				{QualityID: 6, Allowed: true}, // WEBDL-720p
				{QualityID: 7, Allowed: true}, // Bluray-720p
			},
		},
		{
			Name:           "HD-1080p",
			UpgradeAllowed: true,
			Cutoff:         11, // Remux-1080p
			Policy:         defaultQualityPolicy(defaultTierByName("HD-1080p")),
			Items: []QualityProfileItem{
				{QualityID: 8, Allowed: true},  // HDTV-1080p
				{QualityID: 9, Allowed: true},  // WEBDL-1080p
				{QualityID: 10, Allowed: true}, // Bluray-1080p
				{QualityID: 11, Allowed: true}, // Remux-1080p
			},
		},
		{
			Name:           "Ultra-HD",
			UpgradeAllowed: true,
			Cutoff:         15, // Remux-2160p
			Policy:         defaultQualityPolicy(defaultTierByName("Ultra-HD")),
			Items: []QualityProfileItem{
				{QualityID: 12, Allowed: true}, // HDTV-2160p
				{QualityID: 13, Allowed: true}, // WEBDL-2160p
				{QualityID: 14, Allowed: true}, // Bluray-2160p
				{QualityID: 15, Allowed: true}, // Remux-2160p
			},
		},
	}

	for _, p := range defaults {
		s.repo.Create(&p)
	}
}

// defaultTierConfig holds one default profile's preferences; they mirror the 000001_baseline seed.
type defaultTierConfig struct {
	name       string
	qualityIDs []int
	codecs     []string
	sizeBytes  int64
}

func defaultTierByName(name string) defaultTierConfig {
	for _, cfg := range defaultTiers {
		if cfg.name == name {
			return cfg
		}
	}
	return defaultTiers[0]
}

var defaultTiers = []defaultTierConfig{
	{name: "Any", qualityIDs: []int{14, 13, 12, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 15, 11}, codecs: []string{"x264"}, sizeBytes: 8 << 30},
	{name: "HD-720p", qualityIDs: []int{7, 6, 5}, codecs: []string{"x264"}, sizeBytes: 2 << 30},
	{name: "HD-1080p", qualityIDs: []int{10, 9, 8, 11}, codecs: []string{"x264"}, sizeBytes: 6 << 30},
	{name: "Ultra-HD", qualityIDs: []int{14, 13, 12, 15}, codecs: []string{"x265"}, sizeBytes: 25 << 30},
}

func defaultQualityPolicy(cfg defaultTierConfig) indexer.Policy {
	policy := indexer.DefaultPolicy()
	policy.PreferredQualityIDs = cfg.qualityIDs
	policy.PreferredCodecs = cfg.codecs
	policy.PreferredSizeBytes = cfg.sizeBytes
	policy.BlockForeignOnly = true
	return policy
}

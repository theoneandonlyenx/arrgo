package indexer

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// maxSyncedNameAttempts bounds the suffixes tried for a free internal name.
const maxSyncedNameAttempts = 20

// SyncedConfigurations lists the Prowlarr-synced indexers of one *arr API.
func (s *Service) SyncedConfigurations(ctx context.Context, app string) ([]ConfigurationView, error) {
	configurations, err := s.repo.ListConfigurations(ctx)
	if err != nil {
		return nil, err
	}
	views := make([]ConfigurationView, 0)
	for _, configuration := range configurations {
		if isSyncedBy(configuration, app) {
			views = append(views, ProjectConfiguration(configuration))
		}
	}
	return views, nil
}

// SyncedConfiguration returns one synced indexer, or ErrConfigurationNotFound
// when id is not a Prowlarr row of app, so one API never sees another's rows.
func (s *Service) SyncedConfiguration(ctx context.Context, app string, id int64) (ConfigurationView, error) {
	configuration, err := s.repo.GetConfiguration(ctx, id)
	if err != nil {
		return ConfigurationView{}, err
	}
	if !isSyncedBy(configuration, app) {
		return ConfigurationView{}, ErrConfigurationNotFound
	}
	return ProjectConfiguration(configuration), nil
}

// SaveSyncedConfiguration creates or replaces a Prowlarr-synced indexer of
// configuration.ArrApp. A create whose endpoint that app already synced
// updates that row, so a retried POST does not duplicate it. A blank APIKey
// keeps the stored key. Name is Prowlarr's; it gets an app suffix when another
// indexer already uses it.
func (s *Service) SaveSyncedConfiguration(ctx context.Context, configuration Configuration) (ConfigurationView, error) {
	if configuration.ArrApp == "" {
		return ConfigurationView{}, errors.New("synced indexer needs its *arr app")
	}
	configuration.Source = SourceProwlarr
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	configurations, err := s.repo.ListConfigurations(ctx)
	if err != nil {
		return ConfigurationView{}, err
	}
	var current *Configuration
	for i := range configurations {
		existing := &configurations[i]
		if !isSyncedBy(*existing, configuration.ArrApp) {
			continue
		}
		if existing.ID == configuration.ID || (configuration.ID == 0 && existing.BaseURL == configuration.BaseURL) {
			current = existing
			break
		}
	}
	if configuration.ID != 0 && current == nil {
		return ConfigurationView{}, ErrConfigurationNotFound
	}
	if current != nil {
		configuration.ID = current.ID
	}
	configuration.Name, err = freeSyncedName(configurations, configuration)
	if err != nil {
		return ConfigurationView{}, err
	}
	if current == nil {
		return s.createLocked(ctx, configuration)
	}
	return s.updateLocked(ctx, configuration, *current)
}

// DeleteSyncedConfiguration deletes a synced indexer of app; any other row is
// reported missing so the *arr API can never delete an operator's own indexer.
func (s *Service) DeleteSyncedConfiguration(ctx context.Context, app string, id int64) error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	return s.deleteLocked(ctx, id, func(c Configuration) error {
		if !isSyncedBy(c, app) {
			return ErrConfigurationNotFound
		}
		return nil
	})
}

// ProbeDraft builds an adapter for an unsaved configuration and probes it under
// its timeout without persisting anything. Newznab is never searched, so it is
// never probed. A blank APIKey on a draft of a synced row uses the stored key.
func (s *Service) ProbeDraft(ctx context.Context, configuration Configuration) error {
	if err := validateConfiguration(configuration); err != nil {
		return &Error{Kind: ErrKindInvalidConfiguration, Op: "probe", Msg: "invalid indexer configuration", Err: err}
	}
	if configuration.Kind == KindNewznab {
		return nil
	}
	if configuration.APIKey == "" && configuration.ID != 0 {
		current, err := s.repo.GetConfiguration(ctx, configuration.ID)
		if err == nil && current.Source == configuration.Source && current.ArrApp == configuration.ArrApp {
			configuration.APIKey = current.APIKey
		}
	}
	adapter, err := s.registry.Build(configuration)
	if err != nil {
		return safeContactError("probe", err)
	}
	callCtx, cancel := context.WithTimeout(ctx, configuration.Timeout)
	defer cancel()
	err = adapter.Probe(callCtx)
	if err == nil && callCtx.Err() != nil {
		err = callCtx.Err()
	}
	return safeContactError("probe", err)
}

func isSyncedBy(c Configuration, app string) bool {
	return c.Source == SourceProwlarr && c.ArrApp == app
}

func freeSyncedName(configurations []Configuration, configuration Configuration) (string, error) {
	taken := make(map[string]bool, len(configurations))
	for _, existing := range configurations {
		if existing.ID != configuration.ID {
			taken[existing.Name] = true
		}
	}
	base := strings.TrimSpace(configuration.Name)
	label := strings.ToUpper(configuration.ArrApp[:1]) + configuration.ArrApp[1:]
	candidates := []string{base, fmt.Sprintf("%s (%s)", base, label)}
	for n := 2; len(candidates) < maxSyncedNameAttempts; n++ {
		candidates = append(candidates, fmt.Sprintf("%s (%s %d)", base, label, n))
	}
	for _, candidate := range candidates {
		if !taken[candidate] {
			return candidate, nil
		}
	}
	return "", errors.New("no free indexer name")
}

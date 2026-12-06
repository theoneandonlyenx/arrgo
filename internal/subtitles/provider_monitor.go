package subtitles

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
)

// ProviderMonitor keeps provider health durable and restart-safe. It is a
// recurring global job; downloads remain separately media-version-scoped.
type ProviderMonitor struct {
	service  *Service
	interval time.Duration
}

func NewProviderMonitor(service *Service, interval time.Duration) *ProviderMonitor {
	if interval <= 0 {
		interval = 15 * time.Minute
	}
	return &ProviderMonitor{service: service, interval: interval}
}

func (m *ProviderMonitor) Register(scheduler *fulfillment.Scheduler) error {
	if scheduler == nil || m.service == nil {
		return nil
	}
	scheduler.RegisterRecurringHandler(fulfillment.WorkKindSubtitleProviderHealth, m.run)
	scheduler.RegisterHandler(fulfillment.WorkKindSubtitleEvaluate, func(ctx context.Context, item *fulfillment.WorkItem) error {
		if err := m.service.EvaluateIntent(item.IntentID); err != nil {
			return err
		}
		return m.service.ProcessDue(ctx)
	})
	_, err := scheduler.EnqueueGlobal(fulfillment.WorkKindSubtitleProviderHealth, nil, time.Time{}, 0)
	if err == fulfillment.ErrDuplicate {
		return nil
	}
	return err
}

func (m *ProviderMonitor) run(ctx context.Context, _ *fulfillment.WorkItem) (time.Time, error) {
	failures := []error{m.service.SyncAllEmbeddedTracks(), m.service.Recover(), m.service.BackfillEvaluations()}
	providers, err := m.service.Providers()
	failures = append(failures, err)
	for _, provider := range providers {
		if !provider.Enabled {
			continue
		}
		_, _ = m.service.TestProvider(ctx, provider.ID)
	}
	failures = append(failures, m.service.ProcessDue(ctx))
	err = errors.Join(failures...)
	if err != nil {
		log.Printf("subtitle monitor run: %v", err)
	}
	return time.Now().UTC().Add(m.interval), err
}

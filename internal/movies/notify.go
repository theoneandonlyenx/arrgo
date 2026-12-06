package movies

import (
	"fmt"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"
)

// HandleFulfillmentEvent is an events.Manager subscriber. The engine publishes
// after commit but holds its lock, so this only reads and hands off to Notify.
func (s *Service) HandleFulfillmentEvent(eventType string, payload any) {
	if s.notificationSvc == nil {
		return
	}
	switch v := payload.(type) {
	case *fulfillment.DownloadAttempt:
		if eventType == fulfillment.EventAttemptTransitioned && v.State == fulfillment.AttemptFailed {
			s.notifyIntent(v.IntentID, notifications.EventTypeDownloadFailure, "Download Failed", "download failed", v.Reason, fmt.Sprintf("failure:%d", v.ID))
		}
	case *fulfillment.Intent:
		if eventType == fulfillment.EventIntentTransitioned && v.State == fulfillment.IntentNeedsAttention {
			s.notifyIntent(v.ID, notifications.EventTypeManualInteraction, "Manual Interaction Required", "needs attention", v.Reason, fmt.Sprintf("attention:%d:%d", v.ID, v.PolicyVersion))
		}
	}
}

func (s *Service) notifyIntent(intentID int64, eventType notifications.EventType, subject, what, reason, key string) {
	movie, err := s.repo.GetByFulfillmentIntentID(intentID)
	if err != nil || movie == nil {
		return
	}
	payload := notificationPayload(movie)
	payload.Reason = reason
	payload.DedupKey = key
	s.notificationSvc.Notify(eventType, subject, fmt.Sprintf("%s (%d) %s", movie.Title, movie.Year, what), payload)
}

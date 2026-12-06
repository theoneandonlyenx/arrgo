package testkit

import (
	"sync"
	"testing"
	"time"

	"github.com/theoneandonlyenx/arrgo/internal/events"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"
)

type RecordingNotifier struct {
	mu      sync.Mutex
	imports int
	grabs   int
}

func (r *RecordingNotifier) Notify(eventType notifications.EventType, subject, message string, payload *notifications.NotificationPayload) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch eventType {
	case notifications.EventTypeImport:
		r.imports++
	case notifications.EventTypeGrab:
		r.grabs++
	}
}

func (r *RecordingNotifier) Imports() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.imports
}

func (r *RecordingNotifier) Grabs() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.grabs
}

// EventCollector collects broadcast event types from an events.Manager without
// sleeps: a subscriber forwards events to a buffered channel; assertions
// receive from it with a deadline. If the buffer fills, further events are
// dropped (subscribers must never block Broadcast).
type EventCollector struct {
	ch chan string
}

func NewEventCollector(mgr *events.Manager) *EventCollector {
	c := &EventCollector{ch: make(chan string, 256)}
	mgr.Subscribe(func(eventType string, payload interface{}) {
		select {
		case c.ch <- eventType:
		default:
		}
	})
	return c
}

// RequireEvent waits up to timeout for an event of the given type. It returns
// false on timeout. The event is consumed.
func (c *EventCollector) RequireEvent(t *testing.T, eventType string, timeout time.Duration) bool {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case got := <-c.ch:
			if got == eventType {
				return true
			}
		case <-timer.C:
			return false
		}
	}
}

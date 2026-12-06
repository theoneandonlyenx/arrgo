package main

import (
	"fmt"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/logger"
)

// pipelineAuditPublisher records every durable fulfillment event after commit
// while preserving the websocket event stream used by the UI.
type pipelineAuditPublisher struct {
	events fulfillment.EventPublisher
	logs   *logger.Service
}

func (p pipelineAuditPublisher) Broadcast(eventType string, payload any) {
	if p.events != nil {
		p.events.Broadcast(eventType, payload)
	}
	if p.logs == nil {
		return
	}
	switch value := payload.(type) {
	case *fulfillment.Intent:
		p.logs.Log(logger.LevelInfo, "Pipeline", fmt.Sprintf("Intent %d: %s (%s)", value.ID, value.State, value.Reason), fmt.Sprintf("title=%q media_type=%s", value.Title, value.MediaType), "")
	case *fulfillment.DownloadAttempt:
		p.logs.Log(logger.LevelInfo, "Pipeline", fmt.Sprintf("Attempt %d for intent %d: %s (%s)", value.ID, value.IntentID, value.State, value.Reason), "", "")
	case fulfillment.AttemptObserved:
		p.logs.Log(logger.LevelInfo, "qBittorrent", fmt.Sprintf("Attempt %d: %s %.1f%%", value.AttemptID, value.DownloadState, value.Progress*100), fmt.Sprintf("intent=%d speed=%d eta=%d peers=%d seeds=%d", value.IntentID, value.Speed, value.ETA, value.Peers, value.Seeds), "")
	default:
		p.logs.Log(logger.LevelInfo, "Pipeline", eventType, "", "")
	}
}

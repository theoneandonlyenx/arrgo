package arrcommon

import (
	"strconv"
	"sync/atomic"
	"time"
)

// CommandResource is Radarr's and Sonarr's CommandResource. ArrGo runs every
// command to completion inside the request, so a command is never observed in
// any other state and nothing about it is stored.
type CommandResource struct {
	ID                  int            `json:"id"`
	Name                string         `json:"name"`
	CommandName         string         `json:"commandName"`
	Message             string         `json:"message"`
	Body                map[string]any `json:"body"`
	Priority            string         `json:"priority"`
	Status              string         `json:"status"`
	Result              string         `json:"result"`
	Queued              time.Time      `json:"queued"`
	Started             time.Time      `json:"started"`
	Ended               time.Time      `json:"ended"`
	Duration            string         `json:"duration"`
	Trigger             string         `json:"trigger"`
	StateChangeTime     time.Time      `json:"stateChangeTime"`
	SendUpdatesToClient bool           `json:"sendUpdatesToClient"`
	UpdateScheduledTask bool           `json:"updateScheduledTask"`
}

// commandSeq hands out ids that are positive and fit in 32 bits, as Radarr's
// and Sonarr's int ids do; the seed keeps ids from repeating across restarts.
var commandSeq atomic.Int64

func init() { commandSeq.Store(time.Now().Unix()) }

// NewCommand returns a completed command. body is echoed back as the request's parameters.
func NewCommand(name string, body map[string]any, now time.Time) CommandResource {
	if body == nil {
		body = map[string]any{}
	}
	body["name"] = name
	now = now.UTC()
	return CommandResource{
		ID: int(commandSeq.Add(1) & 0x7fffffff), Name: name, CommandName: name, Message: "Completed", Body: body,
		Priority: "normal", Status: "completed", Result: "successful",
		Queued: now, Started: now, Ended: now, Duration: "00:00:00", Trigger: "manual", StateChangeTime: now,
		UpdateScheduledTask: true,
	}
}

// CommandByID answers a poll for a command id. Commands are not stored: every
// valid id was completed when it was issued, so any valid id reads as completed.
func CommandByID(raw string, now time.Time) (CommandResource, bool) {
	id, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || id < 1 {
		return CommandResource{}, false
	}
	cmd := NewCommand("Command", nil, now)
	cmd.ID = int(id)
	return cmd, true
}

// event.go — the decoded platform event (the notifier's internal shape).
package notifier

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/beardedparrott/orchicon/internal/eventbus"
)

// Event is the decoded envelope. Fields beyond the envelope (WorkItemID, Recurring, Level,
// Duration, CostUSD, Title, Summary, ProjectName) are filled by the Enricher from the DB rows.
type Event struct {
	ID          string
	Type        string
	TenantID    string
	ProjectID   string
	WorkItemID  string
	TaskID      string // recovery events carry the task (work item) id
	RunID       string
	WorkflowID  string
	RecoveryID  string
	Title       string
	Status      string
	Summary     string
	ProjectName string
	Level       int32
	Recurring   bool
	Duration    time.Duration
	CostUSD     float64
	OccurredAt  time.Time
}

// envelope is the wire shape the producers marshal (workitem/service.go
// buildWorkItemEventPayload, workflow_reconciler.go enqueueRunEvent/enqueueStepEvent,
// recovery/engine.go enqueueRecoveryEvent). All values are JSON strings or numbers.
type envelope struct {
	EventType     string  `json:"event_type"`
	TenantID      string  `json:"tenant_id"`
	ProjectID     string  `json:"project_id"`
	WorkItemID    string  `json:"work_item_id"`
	Title         string  `json:"title"`
	Status        string  `json:"status"`
	WorkflowID    string  `json:"workflow_id"`
	WorkflowRunID string  `json:"workflow_run_id"`
	StepID        string  `json:"step_id"`
	RecoveryID    string  `json:"recovery_id"`
	TaskID        string  `json:"task_id"`
	Level         float64 `json:"level"`
	OccurredAt    string  `json:"occurred_at"`
}

// decode parses one bus message exactly the way the webhook dispatcher does (JSON payload). The
// event id is the JetStream MsgID (= the outbox event_id); when absent, a hash of the bytes —
// a redelivery carries identical bytes, so the hash is a stable fallback key.
func decode(msg eventbus.EventMsg) (Event, bool) {
	var env envelope
	if err := json.Unmarshal(msg.Data, &env); err != nil {
		return Event{}, false
	}
	ev := Event{
		Type:       env.EventType,
		TenantID:   env.TenantID,
		ProjectID:  env.ProjectID,
		WorkItemID: env.WorkItemID,
		TaskID:     env.TaskID,
		Title:      env.Title,
		Status:     env.Status,
		WorkflowID: env.WorkflowID,
		RunID:      env.WorkflowRunID,
		RecoveryID: env.RecoveryID,
		Level:      int32(env.Level),
	}
	if ev.Type == "" {
		// Fallback: the subject is orchicon.events.<aggregate>.<event_type>.
		parts := strings.Split(msg.Subject, ".")
		if len(parts) >= 2 {
			ev.Type = parts[len(parts)-1]
		}
	}
	if ev.ID = msg.MsgID; ev.ID == "" {
		sum := sha256.Sum256(msg.Data)
		ev.ID = "sha256:" + hex.EncodeToString(sum[:16])
	}
	if t, err := time.Parse(time.RFC3339Nano, env.OccurredAt); err == nil {
		ev.OccurredAt = t
	}
	if ev.TenantID == "" || ev.Type == "" {
		return Event{}, false
	}
	return ev, true
}

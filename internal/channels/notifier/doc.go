// Package notifier delivers proactive alerts from platform events to linked chat users
// (Messaging epic, task 7/11). It is a SECOND, independent subscriber on orchicon.events.> —
// the webhook dispatcher (internal/webhook) is untouched and keeps its own consumer.
//
// Flow: an event is decoded (JSON, exactly as the webhook dispatcher decodes it), enriched from
// the run/work-item rows (run events carry no project_id/work_item_id themselves), classified
// into an alert class, matched against the link's alert prefs and quiet hours, authorized with
// the linked user's LIVE entitlements, and delivered as one messaging_deliveries row
// (kind="alert") through the bridge — idempotent per (link, event id) via the
// messaging_alert_events primary key plus the deliveries unique (link, source_message_id, seq).
//
// # Event-type → alert-class mapping (from the REAL published event types)
//
// Every event type below is emitted by internal/ producers; the test
// TestMappedEventTypesAreEmitted asserts each string occurs in non-test code under internal/.
//
//	| Class key    | Class                              | Event type(s)                             | Condition (enricher-resolved)                    | Emitted at                                              |
//	|--------------|------------------------------------|-------------------------------------------|--------------------------------------------------|---------------------------------------------------------|
//	| work_item    | work item succeeded / failed      | workflow.run_completed, workflow.run_failed | run has a bound WorkItemID, item NOT recurring   | domain.WorkflowEventRunCompleted/RunFailed — internal/scheduler/workflow_reconciler.go:1146,1209,1428 |
//	| run_failed   | workflow run failed                | workflow.run_failed                       | run has NO bound work item                       | same                                                     |
//	| run_succeeded| workflow run succeeded             | workflow.run_completed                    | run has NO bound work item                       | same                                                     |
//	| approval     | approval required                  | workflow.step_approval_pending            | —                                                | domain.WorkflowEventStepApproval — internal/scheduler/workflow_reconciler.go:2742 |
//	| recovery     | recovery escalated (L2/L3)         | recovery.escalated                        | payload level >= 2                               | domain.RecoveryEventEscalated — internal/recovery/engine.go:240,1300,1320 |
//	| automation   | recurring fire finished            | workflow.run_completed, workflow.run_failed | bound work item has a non-empty RecurringSchedule | same as work_item                                       |
//	| automation   | ideas spawned (Idea Cloud)         | work_item.created                         | payload status == "idea"                         | internal/workitem/service.go:377                         |
//	| stalled      | execution stalled / nudged         | NONE — no event today                     | —                                                | internal/scheduler/reconciler.go:2110 OnStall writes health_state with NO outbox row |
//
// Classes with no event today: `stalled` (execution stalled / nudged) has NO producer — OnStall
// only updates health_state; "execution.stalled" appears solely in a proto status mapping in
// internal/execution/service.go:1070, and the stall nudge is conversation-local. The class exists
// (the toggle is honoured, preset "everything" includes it) but cannot fire until a producer emits
// an event. Candidate follow-up idea.
//
// Deliberately NOT mapped: work_item.updated with status=failed. It is also emitted by every
// later edit of an already-failed item with the same status, so it cannot be told apart from an
// edit and would spam. A dedicated work_item.succeeded/failed event is a follow-up idea.
//
// # Presets (link alert prefs, db/migrations messaging foundation `messaging_links.alert_prefs`)
//
//	| Class        | important (default) | everything | off |
//	|--------------|---------------------|------------|-----|
//	| work_item    | ✓                   | ✓          | ✗   |
//	| run_failed   | ✓                   | ✓          | ✗   |
//	| run_succeeded| ✗                   | ✓          | ✗   |
//	| approval     | ✓                   | ✓          | ✗   |
//	| recovery     | ✓                   | ✓          | ✗   |
//	| automation   | ✓                   | ✓          | ✗   |
//	| stalled      | ✗                   | ✓          | ✗   |
//
// alert_prefs JSON schema (owned by this task; the tasks 9/10 editor builds on it):
//
//	{"preset":"important"|"everything"|"off","classes":{"<class key>":bool},"project_ids":["…"]}
//
// `{}` or an unknown preset ⇒ important. Unknown keys are ignored. A per-class override beats the
// preset; an empty project_ids list means all projects.
//
// # Quiet hours, bursts, digests
//
// A link whose quiet_hours_start/end/tz window contains "now" holds every alert (approvals too,
// flagged ❗ first) and gets ONE digest at window end ("While you were away: …"). More than
// BurstMax (default 5) alerts for one link within BurstWindow (default 2m) collapse into ONE
// digest. Idea-spawned events coalesce (default 60s) into one "N new ideas" message per project.
//
// # Three clients
//
// This task is server-only: the alert preset / per-class toggles / quiet-hours editor is
// explicitly tasks 9/10 (web + TUI; the desktop wraps the web SPA). No client change here.
//
// Action buttons are signed payloads (messaging.ButtonActionAlert) — see notifier/actions.go.
// Approving an approval from chat is out of scope (candidate follow-up idea).
package notifier

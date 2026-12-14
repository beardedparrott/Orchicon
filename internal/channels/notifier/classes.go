// classes.go — the alert classes and the event-type → class mapping (doc.go §mapping).
package notifier

import (
	"sort"

	"github.com/beardedparrott/orchicon/internal/domain"
)

// Class is an alert class key. The strings are the wire keys of alert_prefs.classes and the
// rows of doc.go's mapping table.
type Class string

const (
	ClassWorkItem     Class = "work_item"     // work item succeeded / failed (bound run)
	ClassRunFailed    Class = "run_failed"    // workflow run failed (no bound work item)
	ClassRunSucceeded Class = "run_succeeded" // workflow run succeeded (no bound work item)
	ClassApproval     Class = "approval"      // approval required
	ClassRecovery     Class = "recovery"      // recovery escalated (L2/L3)
	ClassAutomation   Class = "automation"    // recurring fire finished / ideas spawned
	ClassStalled      Class = "stalled"       // execution stalled / nudged — NO event today (see doc.go)
)

// AllClasses is every class key, doc-table order.
var AllClasses = []Class{
	ClassWorkItem, ClassRunFailed, ClassRunSucceeded, ClassApproval,
	ClassRecovery, ClassAutomation, ClassStalled,
}

// MappedEventTypes maps each REAL published event type to the classes it can produce. The single
// source of truth both the notifier's cheap reject and the mapping test read. Event types with no
// class at all (or the deliberately-unmapped work_item.updated) are absent — that IS the reject.
var MappedEventTypes = map[string][]Class{
	domain.WorkflowEventRunCompleted: {ClassWorkItem, ClassRunSucceeded, ClassAutomation},
	domain.WorkflowEventRunFailed:    {ClassWorkItem, ClassRunFailed, ClassAutomation},
	domain.WorkflowEventStepApproval: {ClassApproval},
	domain.RecoveryEventEscalated:    {ClassRecovery},
	"work_item.created":              {ClassAutomation},
}

// eventTypes is the sorted key set of MappedEventTypes (cheap reject + the mapping test).
var eventTypes = func() []string {
	out := make([]string, 0, len(MappedEventTypes))
	for k := range MappedEventTypes {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}()

// classify resolves one enriched event to its single class, or false when the event maps to no
// class (unknown type, wrong status, level below the recovery bar — the §1 conditions).
func classify(ev Event) (Class, bool) {
	switch ev.Type {
	case domain.WorkflowEventRunCompleted, domain.WorkflowEventRunFailed:
		if ev.WorkItemID != "" {
			if ev.Recurring {
				return ClassAutomation, true // a recurring fire's run is an automation alert
			}
			return ClassWorkItem, true
		}
		if ev.Type == domain.WorkflowEventRunFailed {
			return ClassRunFailed, true
		}
		return ClassRunSucceeded, true
	case domain.WorkflowEventStepApproval:
		return ClassApproval, true
	case domain.RecoveryEventEscalated:
		if ev.Level >= domain.RecoveryLevelL2 {
			return ClassRecovery, true
		}
		return "", false // L0/L1 escalations are noise, not alerts
	case "work_item.created":
		if ev.Status == domain.WorkItemIdea {
			return ClassAutomation, true // an idea spawned into the Idea Cloud
		}
		return "", false
	default:
		return "", false
	}
}

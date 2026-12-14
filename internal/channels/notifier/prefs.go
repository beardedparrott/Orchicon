// prefs.go — the alert prefs JSON schema (doc.go) and quiet-hours window maths.
package notifier

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// Preset names (the alert_prefs.preset values).
const (
	PresetImportant  = "important"
	PresetEverything = "everything"
	PresetOff        = "off"
)

// Prefs is one link's alert preferences: the schema doc.go owns. Unknown keys are ignored.
type Prefs struct {
	Preset     string          `json:"preset"`
	Classes    map[string]bool `json:"classes"`
	ProjectIDs []string        `json:"project_ids"`
}

// ParsePrefs decodes the link's alert_prefs JSON. Empty, malformed or unknown-preset ⇒ important.
func ParsePrefs(raw []byte) Prefs {
	var p Prefs
	if len(strings.TrimSpace(string(raw))) == 0 {
		return Prefs{Preset: PresetImportant}
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return Prefs{Preset: PresetImportant}
	}
	switch p.Preset {
	case PresetImportant, PresetEverything, PresetOff:
	default:
		p.Preset = PresetImportant
	}
	return p
}

// presetDefault is the doc.go presets table.
func presetDefault(preset string, c Class) bool {
	important := map[Class]bool{
		ClassWorkItem: true, ClassRunFailed: true, ClassRunSucceeded: false,
		ClassApproval: true, ClassRecovery: true, ClassAutomation: true, ClassStalled: false,
	}
	switch preset {
	case PresetOff:
		return false
	case PresetEverything:
		return true
	default: // important (also the fallback for any unknown preset)
		return important[c]
	}
}

// Wants reports whether this link's prefs deliver class c for projectID: the preset table, then a
// per-class override (beats the preset), then the optional project filter.
func (p Prefs) Wants(c Class, projectID string) bool {
	if len(p.ProjectIDs) > 0 {
		allowed := false
		for _, pid := range p.ProjectIDs {
			if pid == projectID {
				allowed = true
				break
			}
		}
		if !allowed {
			return false
		}
	}
	if v, ok := p.Classes[string(c)]; ok {
		return v
	}
	return presetDefault(p.Preset, c)
}

// QuietHours is one link's quiet window: "HH:MM" start/end (empty = none) in an IANA zone.
type QuietHours struct {
	Start string
	End   string
	TZ    string
}

// Window reports whether now is inside the quiet window and the absolute UTC instant at which the
// window ends (the next occurrence of End in the link's zone after now). ok=false means the config
// is unusable (empty parts, bad format, unknown zone) and quiet hours must be IGNORED. A window
// with Start > End wraps past midnight.
func (q QuietHours) Window(now time.Time) (inside bool, end time.Time, ok bool) {
	if q.Start == "" || q.End == "" || q.TZ == "" {
		return false, time.Time{}, false
	}
	loc, err := time.LoadLocation(q.TZ)
	if err != nil {
		return false, time.Time{}, false
	}
	startMin, ok1 := parseHM(q.Start)
	endMin, ok2 := parseHM(q.End)
	if !ok1 || !ok2 {
		return false, time.Time{}, false
	}
	local := now.In(loc)
	minNow := local.Hour()*60 + local.Minute()

	// nextEnd returns the next occurrence of endMin at/after minute `from` (same day, or tomorrow).
	nextEnd := func(from int) time.Time {
		t := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
		cand := t.Add(time.Duration(endMin) * time.Minute)
		if cand.Before(local) || (cand.Sub(local) == 0 && from > endMin) {
			cand = cand.Add(24 * time.Hour)
		}
		return cand
	}

	if startMin <= endMin {
		// Same-day window [start, end).
		if minNow >= startMin && minNow < endMin {
			return true, nextEnd(minNow), true
		}
		return false, time.Time{}, true
	}
	// Wrap window [start, 24:00) ∪ [00:00, end).
	if minNow >= startMin || minNow < endMin {
		return true, nextEnd(minNow), true
	}
	return false, time.Time{}, true
}

func parseHM(s string) (int, bool) {
	parts := strings.SplitN(s, ":", 2)
	if len(parts) != 2 {
		return 0, false
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, false
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, false
	}
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

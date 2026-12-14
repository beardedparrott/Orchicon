// render.go — the alert shape, its rendering, the console deep link and the signed action
// buttons (plan §3.4/§4). Alert persists into messaging_alert_events.alert so a held row renders
// the same at flush time as it would have immediately.
package notifier

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
	"github.com/beardedparrott/orchicon/internal/messaging"
)

// IdeaRef is one idea in an ideas digest.
type IdeaRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// Alert is the rendered-able alert. The json tags ARE the persisted schema.
type Alert struct {
	EventID     string        `json:"event_id"`
	Class       string        `json:"class"`
	Headline    string        `json:"headline"`
	Detail      string        `json:"detail"`
	Link        string        `json:"link"`
	WorkItemID  string        `json:"work_item_id,omitempty"`
	RunID       string        `json:"run_id,omitempty"`
	WorkflowID  string        `json:"workflow_id,omitempty"`
	ProjectID   string        `json:"project_id"`
	ProjectName string        `json:"project_name,omitempty"`
	Title       string        `json:"title"`
	Summary     string        `json:"summary,omitempty"`
	Approval    bool          `json:"approval,omitempty"`
	Failed      bool          `json:"failed,omitempty"`
	Ideas       []IdeaRef     `json:"ideas,omitempty"`
	CostUSD     float64       `json:"cost_usd,omitempty"`
	Duration    time.Duration `json:"duration,omitempty"`
}

// buildAlert renders the alert text fields from one classified, enriched event.
func buildAlert(ev Event, c Class, consoleBase string) Alert {
	a := Alert{
		EventID: ev.ID, Class: string(c), ProjectID: ev.ProjectID,
		ProjectName: ev.ProjectName, WorkItemID: ev.WorkItemID, RunID: ev.RunID,
		WorkflowID: ev.WorkflowID, Title: ev.Title, Summary: ev.Summary,
		CostUSD: ev.CostUSD, Duration: ev.Duration,
		Failed: ev.Status == domain.WorkflowRunFailed,
	}
	switch {
	case c == ClassApproval:
		a.Approval = true
		a.Headline = fmt.Sprintf("⏸️ Approval needed: %s", displayName(ev))
	case c == ClassRecovery:
		a.Headline = fmt.Sprintf("🚨 Recovery escalated (L%d): %s", ev.Level, displayName(ev))
	case c == ClassAutomation && ev.Type == "work_item.created":
		a.Headline = fmt.Sprintf("💡 New idea: %s", displayName(ev))
	case c == ClassAutomation:
		a.Headline = fmt.Sprintf("🤖 Automation fire %s: %s", statusVerb(ev.Status), displayName(ev))
	case a.Failed || c == ClassRunFailed:
		a.Headline = fmt.Sprintf("❌ %s failed: %s", classNoun(c), displayName(ev))
	case c == ClassWorkItem:
		a.Headline = fmt.Sprintf("✅ Work item done: %s", displayName(ev))
	case c == ClassRunSucceeded:
		a.Headline = fmt.Sprintf("🔁 Run succeeded: %s", displayName(ev))
	default:
		a.Headline = fmt.Sprintf("📣 %s: %s", classNoun(c), displayName(ev))
	}
	if d := detailParts(ev); d != "" {
		a.Detail = d
	}
	a.Link = alertLink(ev, c, consoleBase)
	return a
}

func displayName(ev Event) string {
	if strings.TrimSpace(ev.Title) != "" {
		return ev.Title
	}
	if ev.WorkItemID != "" {
		return "work item " + shortID(ev.WorkItemID)
	}
	if ev.RunID != "" {
		return "run " + shortID(ev.RunID)
	}
	return ev.Type
}

func classNoun(c Class) string {
	switch c {
	case ClassWorkItem:
		return "Work item"
	case ClassRunFailed:
		return "Workflow run"
	case ClassRunSucceeded:
		return "Workflow run"
	case ClassApproval:
		return "Approval"
	case ClassRecovery:
		return "Recovery"
	case ClassAutomation:
		return "Automation"
	default:
		return "Execution"
	}
}

func statusVerb(status string) string {
	if status == domain.WorkflowRunFailed {
		return "failed"
	}
	return "succeeded"
}

// detailParts is the short detail line: "status · 3m12s · $0.42" (omit unknown parts).
func detailParts(ev Event) string {
	var parts []string
	if ev.Status != "" {
		parts = append(parts, ev.Status)
	}
	if ev.Duration > 0 {
		parts = append(parts, formatDuration(ev.Duration))
	}
	if ev.CostUSD > 0 {
		parts = append(parts, fmt.Sprintf("$%.2f", ev.CostUSD))
	}
	if strings.TrimSpace(ev.Summary) != "" && ev.Status != domain.WorkflowRunFailed {
		parts = append(parts, firstRunes(strings.TrimSpace(ev.Summary), 160))
	}
	return strings.Join(parts, " · ")
}

// alertLink is the console deep link (paths mirror messaging/commands_lists.go).
func alertLink(ev Event, c Class, base string) string {
	path := "/idea-cloud"
	switch {
	case ev.Type == "work_item.created":
		path = "/idea-cloud"
	case ev.WorkItemID != "":
		path = "/work-items/" + ev.WorkItemID
	case ev.RunID != "":
		if ev.WorkflowID != "" {
			path = "/workflows/" + ev.WorkflowID + "/runs/" + ev.RunID
		} else {
			path = "/runs/" + ev.RunID
		}
	}
	_ = c
	return consoleLink(base, path)
}

// consoleLink joins the console base (empty ⇒ bare path) with a path.
func consoleLink(base, path string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return path
	}
	return base + path
}

// renderAlert is the single-alert DM body.
func renderAlert(a Alert) string {
	var b strings.Builder
	b.WriteString(a.Headline)
	if a.Detail != "" {
		b.WriteString("\n")
		b.WriteString(a.Detail)
	}
	if a.Link != "" {
		b.WriteString("\n")
		b.WriteString(a.Link)
	}
	return b.String()
}

// renderDigest renders one digest: the title, then the approval rows FIRST each prefixed ❗,
// then the count line ("3 items succeeded, 1 run failed") and one bullet per remaining alert
// with its link.
func renderDigest(title string, as []Alert) string {
	var b strings.Builder
	b.WriteString(title)
	b.WriteString("\n")
	approvals := make([]Alert, 0, len(as))
	rest := make([]Alert, 0, len(as))
	for _, a := range as {
		if a.Approval {
			approvals = append(approvals, a)
		} else {
			rest = append(rest, a)
		}
	}
	for _, a := range approvals {
		line := fmt.Sprintf("❗ %s", a.Headline)
		if a.Link != "" {
			line += " — " + a.Link
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	counts := map[string]int{}
	for _, a := range as {
		counts[alertTallyKey(a)]++
	}
	var countsList []string
	for _, k := range []string{"work_item", "run_failed", "run_succeeded", "approval", "recovery", "automation"} {
		if n := counts[k]; n > 0 {
			countsList = append(countsList, fmt.Sprintf("%d %s", n, alertTallyLabel(k)))
		}
	}
	if len(countsList) > 0 {
		b.WriteString(strings.Join(countsList, ", "))
		b.WriteString("\n")
	}
	for _, a := range rest {
		line := fmt.Sprintf("• %s", a.Headline)
		if a.Link != "" {
			line += " — " + a.Link
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func alertTallyKey(a Alert) string {
	if a.Approval {
		return "approval"
	}
	return a.Class
}

func alertTallyLabel(classKey string) string {
	switch classKey {
	case "work_item":
		return "items succeeded"
	case "run_failed":
		return "runs failed"
	case "run_succeeded":
		return "runs succeeded"
	case "approval":
		return "approvals"
	case "recovery":
		return "escalations"
	case "automation":
		return "automation events"
	default:
		return "alerts"
	}
}

// renderIdeas renders one per-project ideas digest: "💡 N new ideas in <project>" + titles.
func renderIdeas(projectName string, ideas []IdeaRef, link string) string {
	name := projectName
	if name == "" {
		name = "the Idea Cloud"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "💡 %d new %s in %s", len(ideas), pluralS(len(ideas)), name)
	for _, idea := range ideas {
		fmt.Fprintf(&b, "\n• %s", idea.Title)
	}
	if link != "" {
		fmt.Fprintf(&b, "\n%s", link)
	}
	return b.String()
}

func pluralS(n int) string {
	if n == 1 {
		return "idea"
	}
	return "ideas"
}

// alertButton builds one signed alert button. Verbs (plan §4): followup, open, diagnose, retry,
// ideas, promote, approval. The payload cap is enforced by Sign.
func alertButton(signer *messaging.ButtonSigner, linkID, label, verb, id string) (channels.Button, error) {
	raw, err := signer.Sign(messaging.ButtonPayload{
		Action: messaging.ButtonActionAlert, LinkID: linkID, Extra: verb + ":" + id,
	})
	if err != nil {
		return channels.Button{}, err
	}
	return channels.Button{
		ID:      "alert_" + verb + "_" + shortID(id),
		Label:   label,
		Style:   channels.ButtonPrimary,
		Payload: raw,
	}, nil
}

// buttonsFor renders one alert's buttons (plan §4). canRetry gates the Retry button on the
// user's entitlement (checked at render time). Ideas digests pass ideas=true.
func buttonsFor(a Alert, link db.MessagingLinkRow, canRetry bool, signer *messaging.ButtonSigner) []channels.Button {
	var out []channels.Button
	add := func(label, verb, id string) {
		if signer == nil || link.ID == "" {
			return
		}
		if btn, err := alertButton(signer, link.ID, label, verb, id); err == nil {
			out = append(out, btn)
		}
	}
	switch {
	case a.Approval:
		add("Open approval", "approval", a.WorkflowID+"/"+a.RunID)
	case len(a.Ideas) > 0:
		add("Show ideas", "ideas", a.ProjectID)
		if len(a.Ideas) <= 3 {
			for _, idea := range a.Ideas {
				add(firstRunes(idea.Title, 30), "promote", idea.ID)
			}
		}
	case a.Class == string(ClassWorkItem):
		if a.Failed {
			// work item FAILED: the diagnose/retry trio (plan §4 row 2).
			add("Diagnose", "diagnose", a.RunID)
			if canRetry && a.RunID != "" {
				add("Retry", "retry", a.RunID)
			}
			add("Open", "open", "wi:"+a.WorkItemID)
		} else {
			// work item succeeded: exactly Ask a follow-up + Open (AC2).
			add("Ask a follow-up", "followup", a.WorkItemID)
			add("Open", "open", "wi:"+a.WorkItemID)
		}
	case a.Class == string(ClassRunFailed):
		add("Diagnose", "diagnose", a.RunID)
		if canRetry && a.RunID != "" {
			add("Retry", "retry", a.RunID)
		}
		add("Open", "open", "run:"+a.RunID)
	default:
		add("Open", "open", "path:"+a.Link)
	}
	return out
}

func shortID(id string) string {
	r := []rune(id)
	if len(r) <= 8 {
		return id
	}
	return string(r[:8])
}

func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func formatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return d.String()
	}
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	if h > 0 {
		return fmt.Sprintf("%dh%02dm", h, m)
	}
	return fmt.Sprintf("%dm%02ds", m, int(d.Seconds())%60)
}

// marshalAlert / unmarshalAlert are the alert jsonb (de)serializers.
func marshalAlert(a Alert) ([]byte, error) { return json.Marshal(a) }
func unmarshalAlert(raw []byte) Alert {
	var a Alert
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &a)
	}
	return a
}

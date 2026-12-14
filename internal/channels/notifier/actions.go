// actions.go — the alert action buttons' click handling (plan §4). The bridge routes a
// ButtonActionAlert click here through messaging.AlertActionHandler. Every RPC re-authorizes
// through the acting-as context the inbound pipeline already built (the click arrives acting as
// the linked user), so a stale or forged click can never do what the user cannot do.
package notifier

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	apiv1connect "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/messaging"
	"github.com/beardedparrott/orchicon/internal/middleware"
)

// ActionDeps is the action handler's dependency bundle (narrow RPC surfaces — plan §3.4).
type ActionDeps struct {
	// Turns is the conversation surface (the *Bridge itself in production).
	Turns interface {
		StartSeededConversation(ctx context.Context, li messaging.LinkInfo, text string) (string, error)
		ReplyText(ctx context.Context, li messaging.LinkInfo, text string) error
	}
	// WorkItems / Workflows are the RPC handlers (compile-checked in api.go's wiring).
	WorkItems WorkItemRPC
	Workflows WorkflowRPC
	// Ents builds the acting-as context for the render-time retry check.
	Ents messaging.EntitlementResolver
	Pool *db.Pool
}

// WorkItemRPC is the work-item surface the ideas actions use.
type WorkItemRPC interface {
	GetWorkItem(context.Context, *connect.Request[apiv1.GetWorkItemRequest]) (*connect.Response[apiv1.GetWorkItemResponse], error)
	ListWorkItems(context.Context, *connect.Request[apiv1.ListWorkItemsRequest]) (*connect.Response[apiv1.ListWorkItemsResponse], error)
	PromoteIdea(context.Context, *connect.Request[apiv1.PromoteIdeaRequest]) (*connect.Response[apiv1.PromoteIdeaResponse], error)
}

// WorkflowRPC is the workflow surface the diagnose/retry actions use.
type WorkflowRPC interface {
	RetryFailedWorkflowRun(context.Context, *connect.Request[apiv1.RetryFailedWorkflowRunRequest]) (*connect.Response[apiv1.RetryFailedWorkflowRunResponse], error)
	GetWorkflowRun(context.Context, *connect.Request[apiv1.GetWorkflowRunRequest]) (*connect.Response[apiv1.GetWorkflowRunResponse], error)
}

// canRetry reports whether the linked user may retry the alert's run (render-time gate for the
// Retry button). Best effort: any error means "no button".
func (n *Notifier) canRetry(ctx context.Context, link db.MessagingLinkRow, a Alert) bool {
	if n.opts.Actions.Ents == nil || n.opts.Actions.Pool == nil || a.RunID == "" {
		return false
	}
	actx, _, err := messaging.ActingAs(ctx, n.opts.Actions.Pool, n.opts.Actions.Ents, link.TenantID, link)
	if err != nil {
		return false
	}
	return middleware.Authorize(actx, apiv1connect.WorkflowServiceRetryFailedWorkflowRunProcedure) == nil
}

// HandleAlertButton implements messaging.AlertActionHandler. Unknown verbs and malformed Extra are
// a silent drop (log Debug) — the forged-click policy handleButton already follows.
func (n *Notifier) HandleAlertButton(ctx context.Context, li messaging.LinkInfo, ev channels.InboundEvent, p messaging.ButtonPayload) error {
	verb, id, ok := strings.Cut(p.Extra, ":")
	if !ok || verb == "" || id == "" {
		n.log.Debug("messaging notifier: malformed alert button", "extra", p.Extra)
		return nil
	}
	switch verb {
	case "followup":
		return n.actFollowUp(ctx, li, id)
	case "diagnose":
		return n.actDiagnose(ctx, li, id)
	case "retry":
		return n.actRetry(ctx, li, id)
	case "ideas":
		return n.actShowIdeas(ctx, li, id)
	case "promote":
		return n.actPromote(ctx, li, id)
	case "open", "approval":
		// Approve/reject-from-chat is out of scope (candidate follow-up idea): the buttons reply
		// with the deep link, which the alert text already carries.
		return n.actOpen(ctx, li, verb, id)
	default:
		n.log.Debug("messaging notifier: unknown alert verb", "verb", verb)
		return nil
	}
}

// actFollowUp: GetWorkItem (the RPC authorizes) then a SEEDED conversation — "Ask a follow-up".
func (n *Notifier) actFollowUp(ctx context.Context, li messaging.LinkInfo, wiID string) error {
	if n.opts.Actions.WorkItems == nil {
		return n.opts.Actions.Turns.ReplyText(ctx, li, "⚠️ Follow-up is not available on this server.")
	}
	resp, err := n.opts.Actions.WorkItems.GetWorkItem(ctx, connect.NewRequest(&apiv1.GetWorkItemRequest{Id: wiID}))
	if err != nil {
		return n.opts.Actions.Turns.ReplyText(ctx, li, "⚠️ Couldn't open that work item: "+shortReason(err))
	}
	wi := resp.Msg.GetWorkItem()
	summary := wiResultSummary(wi)
	text := fmt.Sprintf("Follow up on work item %s: %s. Its result: %s", wiID, wi.GetTitle(), summary)
	if _, err := n.opts.Actions.Turns.StartSeededConversation(ctx, li, text); err != nil {
		return n.opts.Actions.Turns.ReplyText(ctx, li, "⚠️ Couldn't start the follow-up: "+shortReason(err))
	}
	return nil
}

// actDiagnose starts a turn asking to diagnose the run — the same ask as orchicon_diagnose_failure.
func (n *Notifier) actDiagnose(ctx context.Context, li messaging.LinkInfo, runID string) error {
	text := fmt.Sprintf("Diagnose why workflow run %s failed (use orchicon_diagnose_failure).", runID)
	if _, err := n.opts.Actions.Turns.StartSeededConversation(ctx, li, text); err != nil {
		return n.opts.Actions.Turns.ReplyText(ctx, li, "⚠️ Couldn't start the diagnosis: "+shortReason(err))
	}
	return nil
}

// actRetry calls the existing retry-failed-run RPC (the RPC authorizes as the user).
func (n *Notifier) actRetry(ctx context.Context, li messaging.LinkInfo, runID string) error {
	if n.opts.Actions.Workflows == nil {
		return n.opts.Actions.Turns.ReplyText(ctx, li, "⚠️ Retry is not available on this server.")
	}
	if _, err := n.opts.Actions.Workflows.RetryFailedWorkflowRun(ctx, connect.NewRequest(&apiv1.RetryFailedWorkflowRunRequest{RunId: runID})); err != nil {
		return n.opts.Actions.Turns.ReplyText(ctx, li, "⚠️ Couldn't retry: "+shortReason(err))
	}
	return n.opts.Actions.Turns.ReplyText(ctx, li, "🔁 Retrying run "+runID)
}

// actShowIdeas lists the project's idea items (Idea Cloud scope) and replies with the titles.
func (n *Notifier) actShowIdeas(ctx context.Context, li messaging.LinkInfo, projectID string) error {
	if n.opts.Actions.WorkItems == nil {
		return n.opts.Actions.Turns.ReplyText(ctx, li, "⚠️ The Idea Cloud is not available on this server.")
	}
	resp, err := n.opts.Actions.WorkItems.ListWorkItems(ctx, connect.NewRequest(&apiv1.ListWorkItemsRequest{
		ProjectId: projectID, IdeaScope: apiv1.IdeaScope_IDEA_SCOPE_ONLY_IDEA, PageSize: 10,
	}))
	if err != nil {
		return n.opts.Actions.Turns.ReplyText(ctx, li, "⚠️ Couldn't list the ideas: "+shortReason(err))
	}
	items := resp.Msg.GetWorkItems()
	if len(items) == 0 {
		return n.opts.Actions.Turns.ReplyText(ctx, li, "No open ideas in this project.")
	}
	var b strings.Builder
	b.WriteString("💡 Ideas:")
	for _, it := range items {
		fmt.Fprintf(&b, "\n• %s", it.GetTitle())
	}
	fmt.Fprintf(&b, "\n%s", consoleLink(n.opts.ConsoleBaseURL, "/idea-cloud"))
	return n.opts.Actions.Turns.ReplyText(ctx, li, b.String())
}

// actPromote promotes one idea to a normal work item.
func (n *Notifier) actPromote(ctx context.Context, li messaging.LinkInfo, ideaID string) error {
	if n.opts.Actions.WorkItems == nil {
		return n.opts.Actions.Turns.ReplyText(ctx, li, "⚠️ Idea promotion is not available on this server.")
	}
	resp, err := n.opts.Actions.WorkItems.PromoteIdea(ctx, connect.NewRequest(&apiv1.PromoteIdeaRequest{Id: ideaID}))
	if err != nil {
		return n.opts.Actions.Turns.ReplyText(ctx, li, "⚠️ Couldn't promote: "+shortReason(err))
	}
	return n.opts.Actions.Turns.ReplyText(ctx, li, "✅ Promoted: "+resp.Msg.GetWorkItem().GetTitle())
}

// actOpen replies with the deep link (open / approval verbs).
func (n *Notifier) actOpen(ctx context.Context, li messaging.LinkInfo, verb, id string) error {
	link := ""
	switch {
	case strings.HasPrefix(id, "wi:"):
		link = consoleLink(n.opts.ConsoleBaseURL, "/work-items/"+strings.TrimPrefix(id, "wi:"))
	case strings.HasPrefix(id, "run:"):
		link = consoleLink(n.opts.ConsoleBaseURL, "/runs/"+strings.TrimPrefix(id, "run:"))
	case strings.HasPrefix(id, "path:"):
		link = consoleLink(n.opts.ConsoleBaseURL, strings.TrimPrefix(id, "path:"))
	case verb == "approval":
		// "<workflowID>/<runID>"
		wf, run, _ := strings.Cut(id, "/")
		if wf != "" && run != "" {
			link = consoleLink(n.opts.ConsoleBaseURL, "/workflows/"+wf+"/runs/"+run)
		} else {
			link = consoleLink(n.opts.ConsoleBaseURL, "/idea-cloud")
		}
	}
	if link == "" {
		return nil
	}
	return n.opts.Actions.Turns.ReplyText(ctx, li, "🔗 "+link)
}

// wiResultSummary mirrors enrich.resultSummary on the proto shape.
func wiResultSummary(wi *apiv1.WorkItem) string {
	if s := strings.TrimSpace(wi.GetAcceptanceReview()); s != "" {
		return firstRunes(s, 300)
	}
	if s := resultSummaryFromJSON(wi.GetResults()); s != "" {
		return firstRunes(s, 300)
	}
	return "(no summary recorded)"
}

func resultSummaryFromJSON(results string) string {
	if results == "" {
		return ""
	}
	var m map[string]any
	if json.Unmarshal([]byte(results), &m) != nil {
		return ""
	}
	for _, k := range []string{"_summary", "summary"} {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func shortReason(err error) string {
	msg := err.Error()
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		msg = strings.TrimSpace(msg[:i])
	}
	return firstRunes(msg, 200)
}

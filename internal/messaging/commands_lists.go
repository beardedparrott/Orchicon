// commands_lists.go — /items and /runs (Messaging epic, task 6/11).
package messaging

import (
	"context"
	"fmt"
	"strings"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	apiv1connect "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/channels/commands"
	"github.com/beardedparrott/orchicon/internal/middleware"
)

// workItemStatusNames are the lowercase /items filter names, in enum order.
var workItemStatusNames = []string{
	"unspecified", "pending", "ready", "assigned", "running", "checkpointing", "succeeded", "failed", "cancelled", "recovering",
}

// cmdItems lists up to 10 work items in the current project.
func (b *Bridge) cmdItems(ctx context.Context, c *cmdCtx, inv commands.Invocation) error {
	if b.opts.WorkItems == nil || b.opts.Control == nil {
		b.reply(ctx, c, cmdNotAvailable)
		return nil
	}
	convID := b.currentOrEmpty(ctx, c)
	conv := b.getConversation(ctx, convID)
	projID := ""
	if conv != nil {
		projID = conv.GetProjectId()
	}
	if projID == "" {
		b.reply(ctx, c, "Set a project first: /project")
		return nil
	}
	req := &apiv1.ListWorkItemsRequest{ProjectId: projID, PageSize: 10, SortBy: "created_at", SortOrder: "desc"}
	if len(inv.Args) > 0 {
		st, ok := workItemStatusFromArg(inv.Args[0])
		if !ok {
			b.reply(ctx, c, "Unknown status \""+inv.Args[0]+"\". Valid: "+strings.Join(workItemStatusNames, ", ")+".")
			return nil
		}
		if st != apiv1.WorkItemStatus_WORK_ITEM_STATUS_UNSPECIFIED {
			req.Status = &st
		}
	}
	if err := middleware.Authorize(ctx, apiv1connect.WorkItemServiceListWorkItemsProcedure); err != nil {
		b.reply(ctx, c, "You don't have permission to list work items.")
		return nil
	}
	resp, err := b.opts.WorkItems.ListWorkItems(ctx, connect.NewRequest(req))
	if err != nil {
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	items := resp.Msg.GetWorkItems()
	if len(items) == 0 {
		b.reply(ctx, c, "No work items in this project.")
		return nil
	}
	var sb strings.Builder
	for _, w := range items {
		sb.WriteString("• " + first40Runes(w.GetTitle()) + " — " + workItemStatusName(w.GetStatus()) + " — " + b.consoleLinkPath("/work-items/"+w.GetId()) + "\n")
	}
	b.reply(ctx, c, strings.TrimRight(sb.String(), "\n"))
	return nil
}

// cmdRuns lists up to 10 recent workflow runs.
func (b *Bridge) cmdRuns(ctx context.Context, c *cmdCtx, inv commands.Invocation) error {
	if b.opts.Runs == nil || b.opts.Control == nil {
		b.reply(ctx, c, cmdNotAvailable)
		return nil
	}
	projID := ""
	if conv := b.getConversation(ctx, b.currentOrEmpty(ctx, c)); conv != nil {
		projID = conv.GetProjectId()
	}
	if err := middleware.Authorize(ctx, apiv1connect.WorkflowServiceListWorkflowRunsProcedure); err != nil {
		b.reply(ctx, c, "You don't have permission to list runs.")
		return nil
	}
	resp, err := b.opts.Runs.ListWorkflowRuns(ctx, connect.NewRequest(&apiv1.ListWorkflowRunsRequest{
		ProjectId: projID,
		PageSize:  10,
		SortBy:    "started_at",
		SortOrder: "desc",
	}))
	if err != nil {
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	runs := resp.Msg.GetRuns()
	if len(runs) == 0 {
		b.reply(ctx, c, "No workflow runs yet.")
		return nil
	}
	var sb strings.Builder
	for _, r := range runs {
		sb.WriteString(fmt.Sprintf("• run %s (workflow %s) — %s — %s\n",
			first8(r.GetId()), r.GetWorkflowId(), runStatusName(r.GetStatus()),
			b.consoleLinkPath("/workflows/"+r.GetWorkflowId()+"/runs/"+r.GetId())))
	}
	b.reply(ctx, c, strings.TrimRight(sb.String(), "\n"))
	return nil
}

// consoleLinkPath builds a console deep link for a path (Bare path when ConsoleBaseURL is empty).
func (b *Bridge) consoleLinkPath(path string) string {
	base := strings.TrimRight(b.opts.ConsoleBaseURL, "/")
	return base + path
}

// workItemStatusFromArg maps a lowercase status word to its enum.
func workItemStatusFromArg(s string) (apiv1.WorkItemStatus, bool) {
	switch strings.ToLower(s) {
	case "unspecified":
		return apiv1.WorkItemStatus_WORK_ITEM_STATUS_UNSPECIFIED, true
	case "pending":
		return apiv1.WorkItemStatus_WORK_ITEM_STATUS_PENDING, true
	case "ready":
		return apiv1.WorkItemStatus_WORK_ITEM_STATUS_READY, true
	case "assigned":
		return apiv1.WorkItemStatus_WORK_ITEM_STATUS_ASSIGNED, true
	case "running":
		return apiv1.WorkItemStatus_WORK_ITEM_STATUS_RUNNING, true
	case "checkpointing":
		return apiv1.WorkItemStatus_WORK_ITEM_STATUS_CHECKPOINTING, true
	case "succeeded", "done":
		return apiv1.WorkItemStatus_WORK_ITEM_STATUS_SUCCEEDED, true
	case "failed":
		return apiv1.WorkItemStatus_WORK_ITEM_STATUS_FAILED, true
	case "cancelled":
		return apiv1.WorkItemStatus_WORK_ITEM_STATUS_CANCELLED, true
	case "recovering":
		return apiv1.WorkItemStatus_WORK_ITEM_STATUS_RECOVERING, true
	}
	return apiv1.WorkItemStatus_WORK_ITEM_STATUS_UNSPECIFIED, false
}

func workItemStatusName(s apiv1.WorkItemStatus) string {
	name := strings.TrimPrefix(s.String(), "WORK_ITEM_STATUS_")
	return strings.ToLower(name)
}

func runStatusName(s apiv1.WorkflowRunStatus) string {
	return strings.ToLower(strings.TrimPrefix(s.String(), "WORKFLOW_RUN_STATUS_"))
}

// first8 shortens an id for display.
func first8(s string) string {
	if len(s) <= 8 {
		return s
	}
	return s[:8]
}

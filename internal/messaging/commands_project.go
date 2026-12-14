// commands_project.go — /project (Messaging epic, task 6/11).
package messaging

import (
	"context"
	"fmt"
	"strings"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	apiv1connect "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/commands"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/middleware"
)

// cmdProject shows the current project with up to 10 buttons, or sets it from a fuzzy name/id.
func (b *Bridge) cmdProject(ctx context.Context, c *cmdCtx, inv commands.Invocation) error {
	if b.opts.Projects == nil {
		b.reply(ctx, c, cmdNotAvailable)
		return nil
	}
	convID := b.currentOrEmpty(ctx, c)
	conv := b.getConversation(ctx, convID)

	// Candidates: authorized projects (top 10 by recent use first, then the rest by name).
	if err := middleware.Authorize(ctx, apiv1connect.ProjectServiceListProjectsProcedure); err != nil {
		b.reply(ctx, c, "You don't have permission to list projects.")
		return nil
	}
	resp, err := b.opts.Projects.ListProjects(ctx, connect.NewRequest(&apiv1.ListProjectsRequest{PageSize: 200}))
	if err != nil {
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	projects := resp.Msg.GetProjects()
	order := b.projectRank(ctx, c, projects)
	byID := make(map[string]*apiv1.Project, len(projects))
	for i := range projects {
		byID[projects[i].GetId()] = projects[i]
	}
	cands := make([]commands.Candidate, 0, len(order))
	for _, p := range order {
		cands = append(cands, commands.Candidate{ID: p.GetId(), Name: p.GetName(), Aliases: []string{p.GetSlug()}})
	}

	if len(inv.Args) == 0 {
		// Show the current project + up to 10 buttons ranked by recent use.
		var sb strings.Builder
		cur := ""
		if conv != nil {
			cur = conv.GetProjectId()
		}
		if cur != "" {
			if p := byID[cur]; p != nil {
				sb.WriteString("📁 Project: " + p.GetName() + "\n")
			} else {
				sb.WriteString("📁 Project: " + cur + "\n")
			}
		} else {
			sb.WriteString("📁 Project: none\n")
		}
		sb.WriteString("Pick a project (top 10 by recent use):")
		var buttons []cmdButton
		for i, p := range order {
			if i >= 10 {
				break
			}
			style := channels.ButtonDefault
			if cur != "" && p.GetId() == cur {
				style = channels.ButtonPrimary
			}
			buttons = append(buttons, cmdButton{
				Label:  p.GetName(),
				Style:  style,
				Action: ButtonActionCommand,
				Extra:  "project " + p.GetId(),
			})
		}
		b.reply(ctx, c, sb.String(), buttons...)
		return nil
	}

	arg := strings.Join(inv.Args, " ")
	if strings.EqualFold(arg, "none") {
		// /project none clears the assignment.
		if convID == "" {
			b.reply(ctx, c, "This conversation has no project.")
			return nil
		}
		if err := middleware.Authorize(ctx, apiv1connect.AskOrchiconServiceSetConversationProjectProcedure); err != nil {
			b.reply(ctx, c, "You don't have permission to change the project.")
			return nil
		}
		if _, err := b.opts.Control.SetConversationProject(ctx, connect.NewRequest(&apiv1.SetConversationProjectRequest{
			Id: convID, ProjectId: "",
		})); err != nil {
			b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
			return nil
		}
		b.reply(ctx, c, "📁 Project cleared.")
		return nil
	}

	best, sugg := commands.Match(arg, cands)
	if best == nil {
		msg := fmt.Sprintf("No project matches \"%s\".", arg)
		if d := commands.DidYouMean(sugg); d != "" {
			msg += " " + d
		}
		b.reply(ctx, c, msg)
		return nil
	}
	if b.opts.Control == nil {
		b.reply(ctx, c, cmdNotAvailable)
		return nil
	}
	if convID == "" {
		convID, err = b.ensureConversation(ctx, c)
		if err != nil {
			b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
			return nil
		}
	}
	if err := middleware.Authorize(ctx, apiv1connect.AskOrchiconServiceSetConversationProjectProcedure); err != nil {
		b.reply(ctx, c, "You don't have permission to change the project.")
		return nil
	}
	if _, err := b.opts.Control.SetConversationProject(ctx, connect.NewRequest(&apiv1.SetConversationProjectRequest{
		Id: convID, ProjectId: best.ID,
	})); err != nil {
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	b.reply(ctx, c, "📁 Project set to "+best.Name+".")
	return nil
}

// projectRank orders projects by THIS link's recent use (latest thread-conversation activity),
// then the remaining active projects by name.
func (b *Bridge) projectRank(ctx context.Context, c *cmdCtx, projects []*apiv1.Project) []*apiv1.Project {
	lastUse := map[string]int64{}
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, c.tenantID)
	if err == nil {
		rows, rerr := db.ListRecentMessagingThreadConversations(ctx, ttx.Tx, c.tenantID, c.link.ID, 200)
		_ = ttx.Rollback(ctx)
		if rerr == nil {
			for _, r := range rows {
				if r.ProjectID == "" {
					continue
				}
				if t := r.UpdatedAt.Unix(); t > lastUse[r.ProjectID] {
					lastUse[r.ProjectID] = t
				}
			}
		}
	}
	var used, rest []*apiv1.Project
	for i := range projects {
		p := projects[i]
		if lastUse[p.GetId()] > 0 {
			used = append(used, p)
		} else {
			rest = append(rest, p)
		}
	}
	insertionSortByFunc(used, func(a, b *apiv1.Project) bool { return lastUse[a.GetId()] > lastUse[b.GetId()] })
	insertionSortByFunc(rest, func(a, b *apiv1.Project) bool { return a.GetName() < b.GetName() })
	return append(used, rest...)
}

func insertionSortByFunc[T any](xs []T, less func(a, b T) bool) {
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && less(xs[j], xs[j-1]); j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
}

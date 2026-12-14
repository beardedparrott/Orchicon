// authz.go — the read-authorization seam (plan decision 6). Orchicon has no per-project ACL:
// "the linked user can read the event's project" = the link's tenant matches the event's tenant
// AND the user's LIVE entitlements pass middleware.Authorize for the project read AND the class's
// resource read. The Authorizer seam keeps a future per-project ACL plug-in-able. Events with no
// resolvable project are dropped (fail closed) before this runs.
package notifier

import (
	"context"

	apiv1connect "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/messaging"
	"github.com/beardedparrott/orchicon/internal/middleware"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// Authorizer answers "may this linked user read this class's alert for this project?".
type Authorizer interface {
	CanRead(ctx context.Context, tenantID, userID, projectID string, c Class) bool
}

type entAuthorizer struct {
	ents messaging.EntitlementResolver
}

// NewEntitlementAuthorizer builds the live-entitlement authorizer. *auth.Resolver satisfies
// messaging.EntitlementResolver.
func NewEntitlementAuthorizer(ents messaging.EntitlementResolver) *entAuthorizer {
	return &entAuthorizer{ents: ents}
}

// CanRead builds the SAME acting-as entitlement context the inbound pipeline builds and runs the
// project read plus the class's resource read through middleware.Authorize — exactly the check
// an RPC from that user would go through.
func (a *entAuthorizer) CanRead(ctx context.Context, tenantID, userID, projectID string, c Class) bool {
	if tenantID == "" || userID == "" || projectID == "" {
		return false
	}
	ents, isAdmin, err := a.ents.ResolveIdentity(ctx, tenantID, userID)
	if err != nil {
		return false
	}
	if isAdmin && !hasStar(ents) {
		ents = append(append([]string{}, ents...), "*")
	}
	actx := auth.WithIdentity(ctx, auth.ResolvedIdentity{
		IdentityID:   userID,
		TenantID:     tenantID,
		Entitlements: ents,
		IsAdmin:      isAdmin,
		AuthMethod:   "messaging",
	})
	actx = tenant.WithID(actx, tenantID)
	if middleware.Authorize(actx, apiv1connect.ProjectServiceGetProjectProcedure) != nil {
		return false
	}
	return middleware.Authorize(actx, classProcedure(c)) == nil
}

// classProcedure is the class's resource read (plan decision 6, with the recovery correction:
// recovery payloads carry task_id/project_id, not a run).
func classProcedure(c Class) string {
	switch c {
	case ClassWorkItem, ClassAutomation:
		return apiv1connect.WorkItemServiceGetWorkItemProcedure
	case ClassRecovery:
		return apiv1connect.WorkItemServiceGetWorkItemProcedure
	default: // run_failed, run_succeeded, approval
		return apiv1connect.WorkflowServiceGetWorkflowRunProcedure
	}
}

func hasStar(ents []string) bool {
	for _, e := range ents {
		if e == "*" || e == "*:*" {
			return true
		}
	}
	return false
}

var _ Authorizer = (*entAuthorizer)(nil)

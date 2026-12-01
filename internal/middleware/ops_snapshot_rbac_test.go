package middleware

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"

	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/rbac"
)

// TestOpsSnapshotPermissionDenied is AC2's second half: a caller whose entitlements lack
// workflow:read is refused with PermissionDenied by the RBAC interceptor that guards every RPC —
// and a caller carrying workflow:read passes. It drives the interceptor's own `check` (the exact
// function WrapUnary and WrapStreamingHandler call) because connect.AnyRequest carries an
// unexported method and cannot be stubbed.
func TestOpsSnapshotPermissionDenied(t *testing.T) {
	const procedure = "/orchicon.api.v1.WorkflowService/GetOpsSnapshot"

	if got := rbac.EntitlementFor(procedure); got != "workflow:read" {
		t.Fatalf("EntitlementFor(%q) = %q, want workflow:read", procedure, got)
	}

	cases := []struct {
		name         string
		entitlements []string
		isAdmin      bool
		wantDenied   bool
	}{
		{name: "no entitlements", entitlements: nil, wantDenied: true},
		{name: "unrelated entitlements", entitlements: []string{"project:read", "worker:write"}, wantDenied: true},
		{name: "workflow:write is not workflow:read", entitlements: []string{"workflow:write"}, wantDenied: true},
		{name: "workflow:read", entitlements: []string{"workflow:read"}, wantDenied: false},
		{name: "workflow wildcard", entitlements: []string{"workflow:*"}, wantDenied: false},
		{name: "admin", entitlements: nil, isAdmin: true, wantDenied: false},
	}

	interceptor := NewRBACInterceptor()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := auth.WithIdentity(context.Background(), auth.ResolvedIdentity{
				IdentityID:   "idn_test",
				TenantID:     "tnt_test",
				Entitlements: tc.entitlements,
				IsAdmin:      tc.isAdmin,
			})
			err := interceptor.check(ctx, procedure)

			if tc.wantDenied {
				if err == nil {
					t.Fatalf("%s: want PermissionDenied, got nil", tc.name)
				}
				var ce *connect.Error
				if !errors.As(err, &ce) || ce.Code() != connect.CodePermissionDenied {
					t.Fatalf("%s: want CodePermissionDenied, got %v", tc.name, err)
				}
				t.Logf("AC2 %s → PermissionDenied (%v)", tc.name, err)
				return
			}
			if err != nil {
				t.Fatalf("%s: want the call to pass, got %v", tc.name, err)
			}
			t.Logf("AC2 %s → allowed", tc.name)
		})
	}

	// An UNAUTHENTICATED call is refused too — the RPC is never reachable without an identity.
	if err := interceptor.check(context.Background(), procedure); err == nil {
		t.Errorf("want Unauthenticated with no identity in context, got nil")
	} else {
		var ce *connect.Error
		if errors.As(err, &ce) && ce.Code() == connect.CodeUnauthenticated {
			t.Logf("AC2 no identity → Unauthenticated (%v)", err)
		} else {
			t.Errorf("want CodeUnauthenticated without an identity, got %v", err)
		}
	}
}

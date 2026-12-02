package middleware

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"

	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/rbac"
)

// TestOpsPulsePermissionDenied is AC1's second half: a caller whose entitlements lack execution:read is
// refused with PermissionDenied by the RBAC interceptor that guards every RPC — and a caller carrying
// execution:read passes. It drives the interceptor's own `check` (the exact function WrapUnary and
// WrapStreamingHandler call) because connect.AnyRequest carries an unexported method and cannot be
// stubbed.
//
// The stream variant matters here: StreamOpsPulse is a server-streaming RPC, so it is guarded by
// WrapStreamingHandler rather than WrapUnary, and the same procedure string is what reaches `check`.
func TestOpsPulsePermissionDenied(t *testing.T) {
	const procedure = "/orchicon.api.v1.ExecutionService/StreamOpsPulse"

	if got := rbac.EntitlementFor(procedure); got != "execution:read" {
		t.Fatalf("EntitlementFor(%q) = %q, want execution:read", procedure, got)
	}

	cases := []struct {
		name         string
		entitlements []string
		isAdmin      bool
		wantDenied   bool
	}{
		{name: "no entitlements", entitlements: nil, wantDenied: true},
		{name: "ops snapshot reader only", entitlements: []string{"workflow:read"}, wantDenied: true},
		{name: "execution:write is not execution:read", entitlements: []string{"execution:write"}, wantDenied: true},
		{name: "execution:read", entitlements: []string{"execution:read"}, wantDenied: false},
		{name: "execution wildcard", entitlements: []string{"execution:*"}, wantDenied: false},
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
				t.Logf("AC1 %s → PermissionDenied (%v)", tc.name, err)
				return
			}
			if err != nil {
				t.Fatalf("%s: want the call to pass, got %v", tc.name, err)
			}
			t.Logf("AC1 %s → allowed", tc.name)
		})
	}

	// An UNAUTHENTICATED call is refused too — the pulse feed is never reachable without an identity, which
	// is what makes the tenant filter in ops_pulse.go trustworthy.
	if err := interceptor.check(context.Background(), procedure); err == nil {
		t.Errorf("want Unauthenticated with no identity in context, got nil")
	} else {
		var ce *connect.Error
		if errors.As(err, &ce) && ce.Code() == connect.CodeUnauthenticated {
			t.Logf("AC1 no identity → Unauthenticated (%v)", err)
		} else {
			t.Errorf("want CodeUnauthenticated without an identity, got %v", err)
		}
	}
}

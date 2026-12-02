package rbac

import "testing"

func TestEntitlementForReadAndWrite(t *testing.T) {
	tests := []struct {
		procedure string
		want      Entitlement
	}{
		{"/orchicon.api.v1.ProjectService/CreateProject", "project:write"},
		{"/orchicon.api.v1.ProjectService/GetProject", "project:read"},
		{"/orchicon.api.v1.ProjectService/ListProjects", "project:read"},
		{"/orchicon.api.v1.ProjectService/ListProjectFiles", "project:read"},
		{"/orchicon.api.v1.ProjectService/ReadProjectFile", "project:read"},
		{"/orchicon.api.v1.WorkerService/PublishWorkerVersion", "worker:publish"},
		{"/orchicon.api.v1.PolicyService/SupersedePolicy", "policy:supersede"},
		{"/orchicon.api.v1.WebhookService/ListSubscriptions", "webhook:read"},
		{"/orchicon.api.v1.AuthService/CreateApiKey", "auth:write"},
		{"/orchicon.api.v1.AuthService/CreateIdentity", "auth:write"},
		{"/orchicon.api.v1.AuthService/UpdateIdentity", "auth:write"},
		{"/orchicon.api.v1.AuthService/SetIdentityStatus", "auth:write"},
		{"/orchicon.api.v1.AuthService/DeleteIdentity", "auth:write"},
	}
	for _, tt := range tests {
		got := EntitlementFor(tt.procedure)
		if got != tt.want {
			t.Errorf("EntitlementFor(%q) = %q, want %q", tt.procedure, got, tt.want)
		}
	}
}

func TestHas(t *testing.T) {
	granted := []string{"project:read", "project:write", "worker:*"}
	if !Has(granted, "project:write") {
		t.Fatal("missing project:write")
	}
	if !Has(granted, "worker:publish") {
		t.Fatal("worker:* should match worker:publish")
	}
	if Has(granted, "policy:supersede") {
		t.Fatal("should not have policy:supersede")
	}
	if !Has([]string{"*"}, "anything:whatever") {
		t.Fatal("wildcard should pass")
	}
}

// TestOpsSnapshotEntitlement pins AC2's first half: the Ops Deck's read RPC must require exactly
// workflow:read. It is NOT a write, and it must not fall through to an empty requirement (an empty
// requirement is granted unconditionally by Has, which would ship the RPC unauthenticated).
func TestOpsSnapshotEntitlement(t *testing.T) {
	const procedure = "/orchicon.api.v1.WorkflowService/GetOpsSnapshot"
	got := EntitlementFor(procedure)
	if got != "workflow:read" {
		t.Fatalf("EntitlementFor(%q) = %q, want %q", procedure, got, "workflow:read")
	}
	if got == "" {
		t.Fatalf("EntitlementFor(%q) is empty — that would be granted unconditionally", procedure)
	}
	// A caller WITHOUT the entitlement must be refused, and one WITH it allowed.
	if Has([]string{"project:read", "worker:write"}, got) {
		t.Errorf("a caller without workflow:read must not be granted %q", got)
	}
	if !Has([]string{"workflow:read"}, got) {
		t.Errorf("a caller with workflow:read must be granted %q", got)
	}
	t.Logf("AC2 RBAC: %s -> %q (denied for project:read+worker:write, allowed for workflow:read)",
		procedure, got)
}

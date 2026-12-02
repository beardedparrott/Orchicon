package rbac

import "testing"

// TestOpsPulseEntitlement is AC1: ExecutionService/StreamOpsPulse resolves to "execution:read" WITHOUT an
// RBAC edit, because it is a Stream-prefixed method on a known service (isRead :76-81 + serviceToResource
// :38-72). That matters beyond tidiness: a new SERVICE would map to resource "" and Has() grants an empty
// entitlement UNCONDITIONALLY (:101-104), so a pulse stream on its own service would be world-readable.
func TestOpsPulseEntitlement(t *testing.T) {
	const procedure = "/orchicon.api.v1.ExecutionService/StreamOpsPulse"
	got := EntitlementFor(procedure)
	if got != "execution:read" {
		t.Fatalf("EntitlementFor(%q) = %q, want %q", procedure, got, "execution:read")
	}
	if got == "" {
		t.Fatalf("EntitlementFor(%q) is empty — that would be granted unconditionally", procedure)
	}
	// A caller WITHOUT the entitlement must be refused, and one WITH it allowed.
	if Has([]string{"project:read", "worker:write", "workflow:read"}, got) {
		t.Errorf("a caller without execution:read must not be granted %q", got)
	}
	if !Has([]string{"execution:read"}, got) {
		t.Errorf("a caller with execution:read must be granted %q", got)
	}
	t.Logf("AC1 RBAC: %s -> %q (denied for project:read+worker:write+workflow:read, allowed for execution:read)",
		procedure, got)
}

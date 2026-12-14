package rbac

import (
	"testing"

	// Blank import registers every generated descriptor in protoregistry.GlobalFiles, which the
	// completeness test below walks.
	_ "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// serviceResourceTable is the COMPLETE service→resource mapping: every Connect service in
// orchicon.api.v1 is either in this table or in unmappedServices below.
var serviceResourceTable = map[string]string{
	"ProviderService":       "provider",
	"MCPService":            "mcp",
	"ProjectService":        "project",
	"WorkItemService":       "workitem",
	"WorkerService":         "worker",
	"WorkflowService":       "workflow",
	"PolicyService":         "policy",
	"RecoveryService":       "recovery",
	"ExecutionService":      "execution",
	"RuntimeAdapterService": "adapter",
	"TelemetryService":      "telemetry",
	"AIGatewayService":      "aigateway",
	"AuthService":           "auth",
	"WebhookService":        "webhook",
	"RuntimeImageService":   "runtimeimage",
	"MessagingService":      "messaging",
	"AskOrchiconService":    "ask",
}

// unmappedServices are the services with NO resource mapping. EntitlementFor returns "" for them,
// and Has("") is true for everyone — they fail open. These are PRE-EXISTING (out of scope for the
// Messaging epic); a NEW service that lands here unclassified fails the completeness test until
// someone maps it or adds it to this list deliberately.
var unmappedServices = map[string]bool{
	"SecretsService":  true,
	"ApprovalService": true,
	"SettingsService": true,
	"CategoryService": true,
	"FileEditService": true,
}

// TestServiceToResourceTable asserts the full table AND that every registered service is
// classified — a new service fails this test until it is mapped or explicitly listed.
func TestServiceToResourceTable(t *testing.T) {
	for svc, want := range serviceResourceTable {
		if got := serviceToResource(svc); got != want {
			t.Errorf("serviceToResource(%q) = %q, want %q", svc, got, want)
		}
	}
	// Completeness walk over the generated descriptors.
	found := map[string]bool{}
	protoregistry.GlobalFiles.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		if fd.Package() != "orchicon.api.v1" {
			return true
		}
		svcs := fd.Services()
		for i := 0; i < svcs.Len(); i++ {
			name := string(svcs.Get(i).Name())
			found[name] = true
			_, inTable := serviceResourceTable[name]
			_, inUnmapped := unmappedServices[name]
			if !inTable && !inUnmapped {
				t.Errorf("service %q is neither mapped in serviceResourceTable nor listed in unmappedServices — classify it", name)
			}
			if inTable && serviceToResource(name) == "" {
				t.Errorf("service %q mapped to an empty resource", name)
			}
			if inUnmapped && serviceToResource(name) != "" {
				t.Errorf("service %q is in unmappedServices but has a mapping %q", name, serviceToResource(name))
			}
		}
		return true
	})
	for name := range unmappedServices {
		if !found[name] {
			t.Errorf("unmappedServices lists %q but no such service is registered", name)
		}
	}
}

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
		{"/orchicon.api.v1.MessagingService/ListConnections", "messaging:read"},
		{"/orchicon.api.v1.MessagingService/CreateConnection", "messaging:write"},
		{"/orchicon.api.v1.MessagingService/UpdateLink", "messaging:write"},
		{"/orchicon.api.v1.MessagingService/CreatePairingCode", "messaging:pair"},
		{"/orchicon.api.v1.MessagingService/GetPairingStatus", "messaging:read"},
		{"/orchicon.api.v1.MessagingService/ValidateCredentials", "messaging:write"},
		{"/orchicon.api.v1.MessagingService/RunSelfTest", "messaging:write"},
		{"/orchicon.api.v1.MessagingService/GetSlackManifest", "messaging:read"},
		{"/orchicon.api.v1.MessagingService/ListConnectorKinds", "messaging:read"},
		{"/orchicon.api.v1.MessagingService/GetMessagingAccess", "messaging:read"},
		{"/orchicon.api.v1.MessagingService/ListDeadLetterDeliveries", "messaging:read"},
		{"/orchicon.api.v1.MessagingService/RetryDelivery", "messaging:write"},
		{"/orchicon.api.v1.MessagingService/ListFullsendGrants", "messaging:read"},
		{"/orchicon.api.v1.AskOrchiconService/CreateConversation", "ask:write"},
		{"/orchicon.api.v1.AskOrchiconService/ListConversations", "ask:read"},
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
	if EntitlementChannelFullsend != "channel:fullsend" {
		t.Errorf("EntitlementChannelFullsend = %q, want channel:fullsend", EntitlementChannelFullsend)
	}
	if !Has([]string{"*"}, EntitlementChannelFullsend) {
		t.Fatal("admin wildcard must grant channel:fullsend")
	}
	if Has([]string{"channel:read"}, EntitlementChannelFullsend) {
		t.Fatal("channel:read must NOT grant channel:fullsend")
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
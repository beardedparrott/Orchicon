// Package rbac implements role-based access control for Orchicon (docs/07 §6.2).
package rbac

import (
	"strings"
)

// Entitlement is a resource:action pair. The wildcard "*" matches any
// resource or action (admin role carries "*").
type Entitlement string

// EntitlementChannelFullsend gates turning FULLSEND on from a chat platform (Messaging epic task 6).
const EntitlementChannelFullsend Entitlement = "channel:fullsend"

// EntitlementFor returns the entitlement required to invoke an RPC procedure.
func EntitlementFor(procedure string) Entitlement {
	// procedure = "/orchicon.api.v1.<Service>/<Method>"
	if !strings.HasPrefix(procedure, "/orchicon.api.v1.") {
		return ""
	}
	rest := strings.TrimPrefix(procedure, "/orchicon.api.v1.")
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) != 2 {
		return ""
	}
	service, method := parts[0], parts[1]
	resource := serviceToResource(service)
	if resource == "" {
		return ""
	}
	if isRead(method) {
		return Entitlement(resource + ":read")
	}
	if action := specificAction(resource, method); action != "" {
		return Entitlement(action)
	}
	return Entitlement(resource + ":write")
}

// serviceToResource maps a Connect service name to the RBAC resource.
func serviceToResource(service string) string {
	switch service {
	case "ProviderService":
		return "provider"
	case "MCPService":
		return "mcp"
	case "ProjectService":
		return "project"
	case "WorkItemService":
		return "workitem"
	case "WorkerService":
		return "worker"
	case "WorkflowService":
		return "workflow"
	case "PolicyService":
		return "policy"
	case "RecoveryService":
		return "recovery"
	case "ExecutionService":
		return "execution"
	case "RuntimeAdapterService":
		return "adapter"
	case "TelemetryService":
		return "telemetry"
	case "AIGatewayService":
		return "aigateway"
	case "AuthService":
		return "auth"
	case "WebhookService":
		return "webhook"
	case "RuntimeImageService":
		return "runtimeimage"
	case "MessagingService":
		return "messaging"
	case "AskOrchiconService":
		return "ask"
	}
	return ""
}

// isRead reports whether a method is a read-only RPC by convention
// (Get/List/Stream/Read prefix).
func isRead(method string) bool {
	return strings.HasPrefix(method, "Get") ||
		strings.HasPrefix(method, "List") ||
		strings.HasPrefix(method, "Stream") ||
		strings.HasPrefix(method, "Read")
}

// specificAction maps a handful of methods to granular entitlements.
// Most mutating RPCs fall through to "<resource>:write".
func specificAction(resource, method string) string {
	switch {
	case resource == "policy" && method == "SupersedePolicy":
		return "policy:supersede"
	case resource == "worker" && method == "PublishWorkerVersion":
		return "worker:publish"
	case resource == "workflow" && method == "PublishWorkflow":
		return "workflow:publish"
	case resource == "policy" && method == "PublishPolicy":
		return "policy:publish"
	case resource == "messaging" && method == "CreatePairingCode":
		return "messaging:pair"
	}
	return ""
}

// Has reports whether the entitlement set grants the required
// entitlement. Admins (granted "*") pass everything.
func Has(granted []string, required Entitlement) bool {
	if required == "" {
		return true
	}
	for _, g := range granted {
		if g == "*" || g == "*:*" {
			return true
		}
		if g == string(required) {
			return true
		}
		// Wildcard action: "resource:*" matches "resource:action".
		if strings.HasSuffix(g, ":*") {
			prefix := strings.TrimSuffix(g, "*")
			if strings.HasPrefix(string(required), prefix) {
				return true
			}
		}
		// Wildcard resource: "*:action"
		if strings.HasPrefix(g, "*:") {
			if strings.HasSuffix(string(required), strings.TrimPrefix(g, "*")) {
				return true
			}
		}
	}
	return false
}
 "*:action"
		if strings.HasPrefix(g, "*:") {
			if strings.HasSuffix(string(required), strings.TrimPrefix(g, "*")) {
				return true
			}
		}
	}
	return false
}

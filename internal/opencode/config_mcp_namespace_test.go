package opencode

import (
	"encoding/json"
	"testing"

	"github.com/beardedparrott/orchicon/internal/mcpclient"
)

func TestBuildConfigContentKeysRunMCPByNamespaceNotUUID(t *testing.T) {
	content := BuildConfigContent(ConfigOptions{
		AgentName:    "a",
		DefaultAgent: "a",
		RunMCP: []mcpclient.ScopedServer{{Spec: mcpclient.ServerSpec{
			ID: "42ffa861-9f5b-455c-8365-c73a6f2bc638", Name: "pixellab", Type: mcpclient.TypeStdio, Command: []string{"/bin/px"},
		}}},
	})
	var cfg map[string]any
	if err := json.Unmarshal([]byte(content), &cfg); err != nil {
		t.Fatal(err)
	}
	mcp, _ := cfg["mcp"].(map[string]any)
	if _, ok := mcp["pixellab"]; !ok {
		t.Fatalf("want key pixellab, got %v", keysOf(mcp))
	}
}

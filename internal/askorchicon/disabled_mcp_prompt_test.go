package askorchicon

import (
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// Work-item drafting guidance tells Ask to check the project's MCP servers and suggest a denylist.
func TestBrainstormPromptSuggestsDisabledMCPServers(t *testing.T) {
	p := brainstormPromptForTest()
	for _, want := range []string{"TRIM THE MCP SURFACE", "list_mcp_servers", "disabled_mcp_servers"} {
		if !strings.Contains(p, want) {
			t.Errorf("Brainstorm prompt missing %q", want)
		}
	}
}

func TestWorkItemToolsExposeDisabledMCPServers(t *testing.T) {
	reg := NewToolRegistry(nil, slog.New(slog.DiscardHandler), nil)
	for _, name := range []string{"create_work_item", "update_work_item"} {
		td, ok := reg.Get(name)
		if !ok {
			t.Fatalf("tool %s not registered", name)
		}
		if ps, ok := td.Properties["disabled_mcp_servers"]; !ok || ps.Type != "array" {
			t.Errorf("%s: disabled_mcp_servers property = %+v", name, ps)
		}
		if !strings.Contains(td.Description, "disabled_mcp_servers") {
			t.Errorf("%s description does not name disabled_mcp_servers", name)
		}
	}
}

// DB-backed: create stores a validated list; update replaces, clears, and leaves unchanged.
func TestCreateAndUpdateWorkItemDisabledMCPServersRoundTrip(t *testing.T) {
	pool := workItemKindTestPool(t)
	ctx := tenant.WithID(context.Background(), workItemKindTestTenant)
	projectID := createProjectForTest(t, ctx, pool)
	create, _ := json.Marshal(map[string]any{
		"project_id": projectID, "title": "mcp deny", "kind": "epic",
		"disabled_mcp_servers": []string{"aseprite", " PixelLab ", "aseprite"},
	})
	out, err := toolCreateWorkItem(ctx, pool, create)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	var item db.WorkItemRow
	if err := json.Unmarshal(out, &item); err != nil {
		t.Fatal(err)
	}
	read := func() []string {
		ttx, err := pool.BeginTenantTx(ctx, workItemKindTestTenant)
		if err != nil {
			t.Fatal(err)
		}
		defer ttx.Rollback(ctx)
		w, err := db.GetWorkItem(ctx, ttx.Tx, workItemKindTestTenant, item.ID)
		if err != nil {
			t.Fatal(err)
		}
		return w.DisabledMCPServerList()
	}
	if got := read(); !reflect.DeepEqual(got, []string{"aseprite", "PixelLab"}) {
		t.Fatalf("after create: %v", got)
	}
	upd := func(m map[string]any) {
		m["id"] = item.ID
		raw, _ := json.Marshal(m)
		if _, err := toolUpdateWorkItem(ctx, pool, raw); err != nil {
			t.Fatalf("update: %v", err)
		}
	}
	upd(map[string]any{"disabled_mcp_servers": []string{"pixellab"}})
	if got := read(); !reflect.DeepEqual(got, []string{"pixellab"}) {
		t.Fatalf("after replace: %v", got)
	}
	upd(map[string]any{"title": "renamed"})
	if got := read(); !reflect.DeepEqual(got, []string{"pixellab"}) {
		t.Fatalf("omitted key changed list: %v", got)
	}
	upd(map[string]any{"disabled_mcp_servers": []string{}})
	if got := read(); got != nil {
		t.Fatalf("after clear: %v", got)
	}
}

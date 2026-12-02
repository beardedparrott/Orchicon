package work

// disabled_mcp_test.go — the work-item forms and detail pane carry disabled_mcp_servers.

import (
	"reflect"
	"strings"
	"testing"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

func TestCreateFormSendsDisabledMCPServers(t *testing.T) {
	m, f, p := openCreateFormP(t)
	if f.Spec("disabled_mcp_servers") == nil {
		t.Fatal("create form has no disabled_mcp_servers field")
	}
	f.Set("title", "code only")
	f.Set("disabled_mcp_servers", "aseprite, pixellab")
	run(t, m, submit(t, m, "auto_start"))
	if len(p.created) != 1 {
		t.Fatalf("expected one create, got %d (SubmitErr=%q)", len(p.created), f.SubmitErr)
	}
	if got := p.created[0].GetDisabledMcpServers(); !reflect.DeepEqual(got, []string{"aseprite", "pixellab"}) {
		t.Fatalf("create sent %v", got)
	}
}

func openMCPEditor(t *testing.T, disabled []string) (*Model, *fakePlane) {
	t.Helper()
	p := newPlane()
	p.seedProject("proj-1", "P")
	p.addItem(&apiv1.WorkItem{
		Id: "wi-1", Title: "Item", Kind: apiv1.WorkItemKind_WORK_ITEM_KIND_TASK,
		ProjectId: "proj-1", Status: apiv1.WorkItemStatus_WORK_ITEM_STATUS_PENDING,
		DisabledMcpServers: disabled,
	})
	m := newModel(t, p)
	m.SelectSource(srcWorkItems)
	load(t, m, srcWorkItems)
	run(t, m, press(t, m, "e"))
	return m, p
}

func TestEditFormSeedsAndClearsDisabledMCPServers(t *testing.T) {
	m, p := openMCPEditor(t, []string{"aseprite", "pixellab"})
	f := m.ActiveForm()
	if f == nil {
		t.Fatal("e must open the editor")
	}
	if got := f.Values["disabled_mcp_servers"]; got != "aseprite,pixellab" {
		t.Fatalf("seeded %q", got)
	}
	f.Set("disabled_mcp_servers", "")
	run(t, m, submit(t, m, "auto_start"))
	if len(p.updated) != 1 {
		t.Fatalf("expected one update, got %d (SubmitErr=%q)", len(p.updated), f.SubmitErr)
	}
	d := p.updated[0].GetDisabledMcpServers()
	if d == nil || len(d.GetNames()) != 0 {
		t.Fatalf("clearing must send an empty MCPServerNames, got %v", d)
	}
}

func TestDetailBodyShowsDisabledMCPServers(t *testing.T) {
	got := detailBody(&apiv1.WorkItem{DisabledMcpServers: []string{"aseprite", "pixellab"}})
	if want := "disabled MCP servers: aseprite, pixellab"; !strings.Contains(got, want) {
		t.Fatalf("detailBody = %q, want it to contain %q", got, want)
	}
	if got := detailBody(&apiv1.WorkItem{}); strings.Contains(got, "disabled MCP") {
		t.Fatalf("empty list rendered a line: %q", got)
	}
}

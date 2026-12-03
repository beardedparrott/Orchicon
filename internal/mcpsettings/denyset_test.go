package mcpsettings

import (
	"reflect"
	"testing"

	"github.com/beardedparrott/orchicon/internal/db"
)

func TestDenySetFilters(t *testing.T) {
	if d := newDenySet([]string{" ", ""}); d != nil {
		t.Fatalf("blank entries should give a nil set, got %v", d)
	}
	d := newDenySet([]string{"Aseprite", " ver-srv "})
	rows := []db.MCPServerRow{{ID: "id1", Name: "aseprite"}, {ID: "id2", Name: "pixellab"}, {ID: "VER-SRV", Name: "x"}}
	kept, ex := d.filterRows(rows)
	if len(kept) != 1 || kept[0].ID != "id2" || !reflect.DeepEqual(ex, []string{"id1", "VER-SRV"}) {
		t.Fatalf("filterRows kept=%v excluded=%v", kept, ex)
	}
	ik, iex := d.filterInline([]db.InlineMCPServer{{ID: "ver-srv"}, {ID: "keep"}})
	if len(ik) != 1 || ik[0].ID != "keep" || !reflect.DeepEqual(iex, []string{"ver-srv"}) {
		t.Fatalf("filterInline kept=%v excluded=%v", ik, iex)
	}
	if k, e := denySet(nil).filterRows(rows); len(k) != 3 || e != nil {
		t.Fatalf("nil set must pass everything")
	}
}

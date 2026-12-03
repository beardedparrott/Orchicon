package mcpsettings

import (
	"testing"

	"github.com/beardedparrott/orchicon/internal/db"
)

func TestSpecFromRowCarriesNameAndPreservesID(t *testing.T) {
	const uuid = "3fbc8f6f-904c-4229-88bd-cba4c674bc24"
	spec := specFromRow(db.MCPServerRow{
		ID:        uuid,
		Name:      "GitHub",
		Transport: TransportStdio,
		Command:   "npx",
		Args:      []string{"-y", "@modelcontextprotocol/server-github"},
	})
	if spec.ID != uuid {
		t.Fatalf("spec.ID = %q, want %q (ID must stay stable for provenance/dedup)", spec.ID, uuid)
	}
	if spec.Name != "GitHub" {
		t.Fatalf("spec.Name = %q, want GitHub", spec.Name)
	}
}

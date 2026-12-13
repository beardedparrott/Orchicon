package askorchicon

import "testing"

// TestChooseModelRef covers the pure precedence rule (AC6): conversation > messaging_link >
// tenant_default.
func TestChooseModelRef(t *testing.T) {
	tests := []struct {
		name      string
		convRef   string
		linkRef   string
		tenantRef string
		wantRef   string
		wantSrc   string
	}{
		{"conversation wins over link and tenant", "conv/model", "link/model", "tenant/model", "conv/model", "conversation"},
		{"link wins over tenant when conversation empty", "", "link/model", "tenant/model", "link/model", "messaging_link"},
		{"tenant default when both empty", "", "", "tenant/model", "tenant/model", "tenant_default"},
		{"nothing configured", "", "", "", "", "tenant_default"},
		{"link ignored when conversation set", "conv/model", "", "tenant/model", "conv/model", "conversation"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotRef, gotSrc := chooseModelRef(tc.convRef, tc.linkRef, tc.tenantRef)
			if gotRef != tc.wantRef || gotSrc != tc.wantSrc {
				t.Errorf("chooseModelRef(%q, %q, %q) = (%q, %q), want (%q, %q)",
					tc.convRef, tc.linkRef, tc.tenantRef, gotRef, gotSrc, tc.wantRef, tc.wantSrc)
			}
		})
	}
}

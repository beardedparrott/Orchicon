package overview

import (
	"testing"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

// The tail shows what the worker last SAID, with the current tool as a short prefix — not "▸ bash" alone.
func TestPulseTail(t *testing.T) {
	cases := []struct {
		name string
		p    *apiv1.OpsPulse
		want string
	}{
		{"legacy pulse: activity only", &apiv1.OpsPulse{Activity: "▸ bash"}, "▸ bash"},
		{"text, no tool", &apiv1.OpsPulse{Activity: "x", RecentText: []string{"a", "b"}}, "b"},
		{"text + tool", &apiv1.OpsPulse{Activity: "▸ bash", RecentText: []string{"reading the hub"}, CurrentTool: "bash"}, "▸ bash · reading the hub"},
	}
	for _, c := range cases {
		if got := pulseTail(c.p); got != c.want {
			t.Errorf("%s: pulseTail = %q, want %q", c.name, got, c.want)
		}
	}
}

package tui

// nav_messaging_test.go — AC1: the Control screen's `messaging` source DERIVES the nav entry and
// the slash command (buildNavEntries / buildSlashRegistry read Sources(); no hand-maintained
// list names messaging anywhere).

import (
	"testing"

	"github.com/beardedparrott/orchicon/internal/tui/screens/screenkit"
)

// The Control tab's menu gains a Messaging entry.
func TestMessagingNavEntryDerived(t *testing.T) {
	app := newTestApp()
	found := false
	for _, e := range buildNavEntries(app) {
		if e.Source == "messaging" {
			found = true
			if e.Label != "Messaging" {
				t.Errorf("nav label = %q, want Messaging", e.Label)
			}
			if e.Tab != TabControl {
				t.Errorf("nav tab = %q, want control", e.Tab)
			}
		}
	}
	if !found {
		t.Error("buildNavEntries produced no entry for the messaging source")
	}
}

// The slash registry gains /messaging routed to the Control screen's messaging pane.
func TestMessagingSlashDerived(t *testing.T) {
	app := newTestApp()
	reg := buildSlashRegistry(app)
	cmd := reg.resolve("/messaging")
	if cmd == nil {
		t.Error("buildSlashRegistry produced no /messaging command")
		return
	}
	if cmd.Name != "/messaging" {
		t.Errorf("command name = %q, want /messaging", cmd.Name)
	}
}

// The Control screen's Sources() actually carries the source (the derivation's input).
func TestControlScreenDeclaresMessagingSource(t *testing.T) {
	app := newTestApp()
	s := app.screenForNav(TabControl)
	sr, ok := s.(interface{ Sources() []screenkit.SourceMeta })
	if !ok {
		t.Fatal("the Control screen has no Sources()")
	}
	for _, src := range sr.Sources() {
		if src.Name == "messaging" {
			return
		}
	}
	t.Error("the Control screen does not declare a messaging source")
}

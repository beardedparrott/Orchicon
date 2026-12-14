package control

// messaging_model_picker_test.go — AC5: the defaults form opens the EXISTING model picker for the
// default model and for each favourite, and the committed ref is written into the field.

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/tui/screens/kit2"
)

// newMessagingPickerModel builds a messaging model with one linked conn AND the faked
// model-picker loads (the same cascade fakes model_picker_test.go uses).
func newMessagingPickerModel(t *testing.T) (*Model, *[]string) {
	t.Helper()
	link := &apiv1.MessagingLink{Id: "link1", ConnectionId: "conn1", PlatformDisplayName: "ada"}
	conn := slackConn()
	m, _, _ := newMessagingModel(t, msgStubs{
		conns: []*apiv1.MessagingConnection{conn},
		links: map[string][]*apiv1.MessagingLink{"conn1": {link}},
	})
	loads := &[]string{}
	m.rpcModelKinds = func(context.Context) ([]string, []string, error) {
		*loads = append(*loads, "kinds")
		return []string{"orchicon"}, []string{"orchicon"}, nil
	}
	m.rpcModelProviders = func(_ context.Context, kind string) ([]kit2.PickerOption, error) {
		*loads = append(*loads, "providers:"+kind)
		return []kit2.PickerOption{{Value: "anthropic", Label: "anthropic"}}, nil
	}
	m.rpcModelModels = func(_ context.Context, kind, provider string) ([]kit2.PickerOption, bool, error) {
		*loads = append(*loads, "models:"+kind+"/"+provider)
		return []kit2.PickerOption{
			{Value: "claude-opus-4", Label: "claude-opus-4", Meta: "200K ctx"},
		}, false, nil
	}
	return m, loads
}

// pickModel focuses a KModel field, opens the picker with enter, and drives the three-tier
// cascade exactly the way model_picker_test.go does: kinds → providers → models → commit. The
// stubs list one adapter, one provider and one model, so each enter selects the only option.
func pickModel(t *testing.T, m *Model, field string) {
	t.Helper()
	if !m.activeForm().FocusName(field) {
		t.Fatalf("no %q field", field)
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("enter on a model field must open the picker and dispatch the first load")
	}
	if m.modelPicker == nil {
		t.Fatal("the model picker did not open")
	}
	// Stage 1: adapter kinds land (the preferred kind is adopted, providers requested).
	cmd = feed(t, m, cmd)
	if cmd == nil {
		t.Fatal("the kinds landing must request the provider tier")
	}
	// Stage 2: providers land.
	cmd = feed(t, m, cmd)
	// Nothing loads until a provider is chosen.
	// Stage 3: choosing the adapter advances to the provider tier (no re-fetch).
	if _, next := m.Update(tea.KeyMsg{Type: tea.KeyEnter}); next != nil {
		t.Fatal("choosing an adapter with its providers loaded must not re-fetch")
	}
	// Stage 4: choosing the provider fires the model load.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("choosing a provider must request its models")
	}
	// Stage 5: models land, then choosing the model commits into the field.
	cmd = feed(t, m, cmd)
	if cmd != nil {
		t.Fatal("models landing must not trigger a further load")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.modelPicker != nil {
		t.Fatalf("the picker did not close after committing (still open at %q)", field)
	}
}

func TestMessagingDefaultsModelPickerCommitsRef(t *testing.T) {
	m, _ := newMessagingPickerModel(t)
	m.openDefaultsForm("conn1", "link1", false)

	// The DEFAULT MODEL field opens the shared picker and the committed ref lands in the field.
	pickModel(t, m, "default_model")
	if got := m.activeForm().Values["default_model"]; got != "orchicon/anthropic/claude-opus-4" {
		t.Fatalf("default_model = %q, want the committed ref", got)
	}

	// FAVOURITE 1 is visible from the start; committing into it makes FAVOURITE 2 appear
	// (the Visible chain), and IT opens the same picker.
	if !contains(m.activeForm().VisibleFieldNames(), "fav_1") {
		t.Fatal("fav_1 must be visible")
	}
	if contains(m.activeForm().VisibleFieldNames(), "fav_2") {
		t.Fatal("fav_2 must be hidden until fav_1 is set")
	}
	pickModel(t, m, "fav_1")
	if got := m.activeForm().Values["fav_1"]; got != "orchicon/anthropic/claude-opus-4" {
		t.Fatalf("fav_1 = %q, want the committed ref", got)
	}
	if !contains(m.activeForm().VisibleFieldNames(), "fav_2") {
		t.Fatal("fav_2 must become visible once fav_1 is set")
	}
}

// The picker renders as a modal over the form (the frame carries its title).
func TestMessagingDefaultsPickerRendersAsModal(t *testing.T) {
	m, _ := newMessagingPickerModel(t)
	m.openDefaultsForm("conn1", "link1", false)
	if !m.activeForm().FocusName("default_model") {
		t.Fatal("no default_model field")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.modelPicker == nil {
		t.Fatal("the picker did not open")
	}
	if v := ansi.Strip(m.View()); !strings.Contains(v, "ADAPTER") {
		t.Fatalf("the picker is not rendered over the screen:\n%s", v)
	}
	if !m.ClaimsKeys() {
		t.Fatal("an open picker must claim the keyboard")
	}
}

// contains reports whether a slice holds the needle.
func contains(hay []string, needle string) bool {
	for _, h := range hay {
		if h == needle {
			return true
		}
	}
	return false
}

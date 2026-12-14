package control

// messaging_clipboard_test.go — AC4: "copy manifest" and "copy create-app link" write the exact
// strings to the clipboard (stubbed) and show a dock notice.

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

const (
	manifestJSON = `{"display_information":{"name":"Orchicon"},"features":{"bot_user":{"display_name":"Orchicon"}}}`
	createAppURL = "https://slack.com/create-url?manifest=x"
)

// newClipboardModel builds a messaging model with a recording clipboard and a manifest stub whose
// exact strings the test controls, then starts the wizard at step 1 (no slack conn ⇒ create app).
func newClipboardModel(t *testing.T) (*Model, *[]string, *fakeDock) {
	t.Helper()
	m, dock := newWriteModel(t)
	copied := &[]string{}
	m.copyClip = func(text string) tea.Cmd {
		*copied = append(*copied, text)
		return nil
	}
	m.rpcMsgManifest = func(context.Context) (*apiv1.GetSlackManifestResponse, error) {
		return &apiv1.GetSlackManifestResponse{ManifestJson: manifestJSON, CreateAppUrl: createAppURL}, nil
	}
	m.SelectSource(messagingSourceName)
	cmd := deliver(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if cmd == nil {
		t.Fatal("`n` on an empty messaging pane must dispatch the manifest fetch")
	}
	// The fetch lands as msgManifestMsg (a READ, not the executor) — feed it back.
	msg := cmd()
	if _, ok := msg.(msgManifestMsg); !ok {
		t.Fatalf("`n` produced %T, want msgManifestMsg", msg)
	}
	deliver(t, m, msg)
	if m.Open == nil || !strings.Contains(m.Open.Title, "Create the app") {
		title := "<none>"
		if m.Open != nil {
			title = m.Open.Title
		}
		t.Fatalf("the create-app dialog is not open (title %q)", title)
	}
	return m, copied, dock
}

// chooseDialog moves the dialog's selection to the named button and presses enter.
func chooseDialog(t *testing.T, m *Model, button string) tea.Cmd {
	t.Helper()
	idx := -1
	for i, b := range m.Open.Buttons {
		if b == button {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatalf("dialog has no %q button (has %v)", button, m.Open.Buttons)
	}
	for m.Open.Sel != idx {
		m.Update(tea.KeyMsg{Type: tea.KeyRight})
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return cmd
}

func TestMessagingCopyCreateAppLink(t *testing.T) {
	m, copied, dock := newClipboardModel(t)
	chooseDialog(t, m, "copy link")
	if len(*copied) != 1 || (*copied)[0] != createAppURL {
		t.Fatalf("clipboard = %v, want exactly [%q]", *copied, createAppURL)
	}
	found := false
	for _, n := range dock.notices {
		if n == "Copied. Open it in your browser" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the copy notice is missing from the dock: %#v", dock.notices)
	}
	// The dialog SURVIVES the copy (the operator can still press next).
	if m.Open == nil || !strings.Contains(m.Open.Title, "Create the app") {
		t.Fatal("copying the link must not close the create-app dialog")
	}
}

func TestMessagingCopyManifest(t *testing.T) {
	m, copied, dock := newClipboardModel(t)
	chooseDialog(t, m, "copy manifest")
	if len(*copied) != 1 || (*copied)[0] != manifestJSON {
		t.Fatalf("clipboard = %v, want exactly the manifest JSON", *copied)
	}
	found := false
	for _, n := range dock.notices {
		if strings.Contains(n, "Copied the manifest") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the manifest-copy notice is missing from the dock: %#v", dock.notices)
	}
	if m.Open == nil || !strings.Contains(m.Open.Title, "Create the app") {
		t.Fatal("copying the manifest must not close the create-app dialog")
	}
}

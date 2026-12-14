package slack

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/channels/commands"
)

func TestManifest(t *testing.T) {
	raw := ManifestJSON()
	if !json.Valid([]byte(raw)) {
		t.Fatalf("ManifestJSON is not valid JSON: %s", raw)
	}
	var m Manifest
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	// Slash commands == CommandSpecs(), in order.
	want := commands.CommandNames()
	if len(m.Features.SlashCommands) != len(want) {
		t.Fatalf("slash commands = %d, want %d", len(m.Features.SlashCommands), len(want))
	}
	for i, name := range want {
		if got := strings.TrimPrefix(m.Features.SlashCommands[i].Command, "/"); got != name {
			t.Errorf("slash command %d = %q, want %q", i, got, name)
		}
	}

	// Bot events exactly [message.im].
	if evs := m.Settings.EventSubscriptions.BotEvents; len(evs) != 1 || evs[0] != "message.im" {
		t.Errorf("bot_events = %v, want [message.im]", evs)
	}

	// Scopes: exactly BotScopes, no channel/group/mpim entries.
	scopes := m.OauthConfig.Scopes.Bot
	if len(scopes) != len(BotScopes) {
		t.Fatalf("bot scopes = %v, want %v", scopes, BotScopes)
	}
	for _, s := range scopes {
		if strings.HasPrefix(s, "channels:") || strings.HasPrefix(s, "groups:") || strings.HasPrefix(s, "mpim:") {
			t.Errorf("forbidden scope %q in manifest", s)
		}
	}
	set := map[string]bool{}
	for _, s := range scopes {
		set[s] = true
	}
	for _, s := range BotScopes {
		if !set[s] {
			t.Errorf("missing scope %q", s)
		}
	}

	// App Home: Messages tab enabled, not read-only.
	if !m.Features.AppHome.MessagesTabEnabled || m.Features.AppHome.MessagesTabReadOnlyEnabled {
		t.Errorf("app_home = %+v, want messages_tab_enabled && !read_only", m.Features.AppHome)
	}
	// Socket Mode on, interactivity on, bot user present.
	if !m.Settings.SocketModeEnabled {
		t.Error("socket_mode_enabled is false")
	}
	if !m.Settings.Interactivity.IsEnabled {
		t.Error("interactivity is not enabled")
	}
	if m.Features.BotUser.DisplayName == "" {
		t.Error("bot_user.display_name is empty")
	}
	if m.DisplayInformation.Name != "Orchicon" {
		t.Errorf("name = %q, want Orchicon", m.DisplayInformation.Name)
	}
}

func TestCreateAppURL(t *testing.T) {
	u := CreateAppURL()
	const prefix = "https://api.slack.com/apps?new_app=1&manifest_json="
	if !strings.HasPrefix(u, prefix) {
		t.Fatalf("CreateAppURL = %q, want prefix %q", u, prefix)
	}
	got, err := url.QueryUnescape(strings.TrimPrefix(u, prefix))
	if err != nil {
		t.Fatalf("unescape: %v", err)
	}
	if got != ManifestJSON() {
		t.Error("decoded manifest != ManifestJSON()")
	}
}

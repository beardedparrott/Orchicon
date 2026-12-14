package slack

import (
	"encoding/json"
	"net/url"
	"strings"

	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/commands"
)

// BotScopes is the exact bot scope set the manifest requests — DM-only, file-capable, no
// channel/group/mpim read or write scopes. Reviewed per task 8 acceptance criteria.
var BotScopes = []string{
	"im:history",
	"im:read",
	"im:write",
	"chat:write",
	"files:read",
	"files:write",
	"commands",
	"users:read",
}

// TestUserScopes are the USER-scope list the optional self-test token needs. They are NOT part
// of the operator's install manifest (the manifest bot scopes above are the only ones requested);
// this list exists so the UI (tasks 9/10) can show what to grant a separate test user.
var TestUserScopes = []string{"im:history", "im:write", "chat:write", "files:write"}

// --- manifest schema -------------------------------------------------------------
//
// Schema: https://docs.slack.dev/reference/app-manifest

// Manifest is the app manifest JSON document.
type Manifest struct {
	DisplayInformation struct {
		Name            string `json:"name"`
		Description     string `json:"description"`
		LongDescription string `json:"long_description,omitempty"`
		BackgroundColor string `json:"background_color,omitempty"`
	} `json:"display_information"`
	Features struct {
		BotUser       BotUser        `json:"bot_user"`
		AppHome       AppHome        `json:"app_home"`
		SlashCommands []SlashCommand `json:"slash_commands"`
	} `json:"features"`
	Settings struct {
		EventSubscriptions   EventSubscriptions `json:"event_subscriptions"`
		Interactivity        Interactivity      `json:"interactivity"`
		OrgDeployEnabled     bool               `json:"org_deploy_enabled"`
		SocketModeEnabled    bool               `json:"socket_mode_enabled"`
		TokenRotationEnabled bool               `json:"token_rotation_enabled"`
	} `json:"settings"`
	OauthConfig struct {
		Scopes Scopes `json:"scopes"`
	} `json:"oauth_config"`
	Metadata struct {
		MajorVersion int `json:"major_version"`
	} `json:"_metadata"`
}

// BotUser is the manifest bot_user feature.
type BotUser struct {
	DisplayName  string `json:"display_name"`
	AlwaysOnline bool   `json:"always_online"`
}

// AppHome is the manifest app_home feature. The Messages tab must be enabled and NOT
// read-only so the bridge can post proactive alerts and replies into App Home.
type AppHome struct {
	HomeTabEnabled             bool `json:"home_tab_enabled"`
	MessagesTabEnabled         bool `json:"messages_tab_enabled"`
	MessagesTabReadOnlyEnabled bool `json:"messages_tab_read_only_enabled"`
}

// SlashCommand is one manifest slash command entry. Under Socket Mode there is no request URL,
// so `url` is deliberately omitted.
type SlashCommand struct {
	Command      string `json:"command"`
	Description  string `json:"description"`
	UsageHint    string `json:"usage_hint,omitempty"`
	ShouldEscape bool   `json:"should_escape"`
}

// EventSubscriptions lists the bot events the app subscribes to.
type EventSubscriptions struct {
	BotEvents []string `json:"bot_events"`
}

// Interactivity is the manifest interactivity settings.
type Interactivity struct {
	IsEnabled bool `json:"is_enabled"`
}

// Scopes is the manifest oauth scope list.
type Scopes struct {
	Bot []string `json:"bot"`
}

// ManifestCommands returns the slash commands the manifest declares. They come from the shared
// command table, so manifest == CommandSpecs() is structural, not coincidental.
func ManifestCommands() []channels.CommandSpec {
	return commands.CommandSpecs()
}

// BuildManifest builds the Orchicon app manifest from the shared command table.
func BuildManifest() Manifest {
	var m Manifest
	m.DisplayInformation.Name = "Orchicon"
	m.DisplayInformation.Description = "Orchicon on Slack: run and monitor your projects from a DM."
	m.Features.BotUser = BotUser{DisplayName: "Orchicon", AlwaysOnline: true}
	m.Features.AppHome = AppHome{
		HomeTabEnabled:             false,
		MessagesTabEnabled:         true,
		MessagesTabReadOnlyEnabled: false,
	}
	for _, spec := range ManifestCommands() {
		m.Features.SlashCommands = append(m.Features.SlashCommands, slashCommandFor(spec))
	}
	m.Settings.EventSubscriptions.BotEvents = []string{"message.im"}
	m.Settings.Interactivity = Interactivity{IsEnabled: true}
	m.Settings.OrgDeployEnabled = false
	m.Settings.SocketModeEnabled = true
	m.Settings.TokenRotationEnabled = false
	m.OauthConfig.Scopes.Bot = append([]string(nil), BotScopes...)
	m.Metadata.MajorVersion = 1
	return m
}

// slashCommandFor maps a CommandSpec to a manifest entry. Slack caps descriptions at 2000 chars
// and usage hints at 1000; the shared table is well below both, but truncate defensively.
func slashCommandFor(spec channels.CommandSpec) SlashCommand {
	sc := SlashCommand{
		Command:      "/" + spec.Name,
		Description:  truncate(spec.Description, 2000),
		ShouldEscape: false,
	}
	if spec.Usage != "" && spec.Usage != "/"+spec.Name {
		sc.UsageHint = truncate(spec.Usage, 1000)
	}
	return sc
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.TrimRight(s[:n], " ")
}

// ManifestJSON renders the manifest as indented JSON. The manifest is built from static
// structures, so marshalling cannot realistically fail; on the impossible error path it
// returns "{}" rather than panicking a control-plane caller.
func ManifestJSON() string {
	b, err := json.MarshalIndent(BuildManifest(), "", "  ")
	if err != nil {
		return "{}"
	}
	return string(b)
}

// CreateAppURL returns the pre-filled "create a new app from this manifest" link.
//
// Format (confirmed against Slack's docs, fetched for this task):
//
//	https://api.slack.com/apps?new_app=1&manifest_json=<URL-encoded JSON manifest>
//
// Source: https://docs.slack.dev/app-manifests/configuring-apps-with-app-manifests
// (section "Sharing manifests" — "you can create an app from a manifest using the following URL
// format").
func CreateAppURL() string {
	return "https://api.slack.com/apps?new_app=1&manifest_json=" + url.QueryEscape(ManifestJSON())
}

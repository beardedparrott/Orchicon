// Package channels is the chat-platform connector abstraction shared by every messaging
// connector (Slack, Discord, Telegram — later epic tasks) and the Messaging bridge.
//
// It is deliberately plane-free: no DB, no proto imports. Connectors import it without dragging
// the control plane in.
package channels

import "time"

// Connection kinds.
const (
	KindSlack    = "slack"
	KindDiscord  = "discord"
	KindTelegram = "telegram"
)

// ValidKind reports whether k is one of the supported connection kinds.
func ValidKind(k string) bool {
	switch k {
	case KindSlack, KindDiscord, KindTelegram:
		return true
	}
	return false
}

// ChatKind classifies the chat an event arrived in. The DM-only rule (dmguard.go) keeps only
// ChatDM.
type ChatKind string

const (
	ChatDM      ChatKind = "dm"
	ChatGroup   ChatKind = "group"
	ChatChannel ChatKind = "channel"
)

// EventKind classifies an inbound platform event.
type EventKind string

const (
	EventMessage EventKind = "message"
	EventCommand EventKind = "command"
	EventButton  EventKind = "button"
	EventFile    EventKind = "file"
)

// FileRef is a platform file handle — opaque to everything except the connector that issued it.
type FileRef struct {
	ID   string
	Name string
	MIME string
	Size int64
}

// PlatformMsgRef identifies a platform message. Opaque to callers; a connector parses it.
type PlatformMsgRef struct {
	ChatRef   string
	ThreadRef string
	MessageID string
}

// InboundEvent is one event delivered by a connector to its Sink.
type InboundEvent struct {
	// ConnectionID is stamped by the Manager, not by the connector.
	ConnectionID string
	Kind         EventKind
	// PlatformUserID is the platform-side sender id.
	PlatformUserID string
	// PlatformUserName is the sender's display name/handle on the platform. Optional —
	// connectors fill it when the platform event carries one; the gatekeeper falls back to
	// PlatformUserID.
	PlatformUserName string
	// ChatRef is the DM chat ref.
	ChatRef string
	// ChatKind MUST be set by the connector; anything but ChatDM is dropped by the shared DM
	// guard (dmguard.go).
	ChatKind ChatKind
	// ThreadRef is optional (threaded replies).
	ThreadRef string
	// MessageID is the platform message id — the dedupe key (messaging_inbound_seen).
	MessageID string
	// Text is the message body.
	Text string
	// Command is the command name without the slash (EventCommand).
	Command string
	// Files are platform file handles (EventFile).
	Files []FileRef
	// ButtonPayload is the button's opaque payload (EventButton).
	ButtonPayload []byte
	ReceivedAt    time.Time
}

// ButtonStyle is the visual weight of a button.
type ButtonStyle string

const (
	ButtonDefault ButtonStyle = "default"
	ButtonPrimary ButtonStyle = "primary"
	ButtonDanger  ButtonStyle = "danger"
)

// MaxButtonPayload is the per-button payload cap (bytes). Payloads are opaque and ≤ this size.
const MaxButtonPayload = 2048

// Button is an interactive button on an outgoing message.
type Button struct {
	ID      string
	Label   string
	Style   ButtonStyle
	Payload []byte
}

// Validate reports whether the button is renderable: non-empty ID/Label and a payload within
// MaxButtonPayload.
func (b Button) Validate() error {
	if b.ID == "" {
		return errEmptyButtonID
	}
	if b.Label == "" {
		return errEmptyButtonLabel
	}
	if len(b.Payload) > MaxButtonPayload {
		return errPayloadTooLarge
	}
	return nil
}

// OutMsg is one outgoing message. Text is neutral Markdown; each connector converts it to its
// platform's dialect (MarkdownConverter) before sending.
type OutMsg struct {
	ChatRef   string
	ThreadRef string
	Text      string // Markdown
	Buttons   []Button
}

// CommandSpec is a slash command a connector registers with its platform.
type CommandSpec struct {
	Name        string
	Description string
	Usage       string
}

// Limits describes a connector's platform constraints.
type Limits struct {
	MaxTextLen       int
	CanEdit          bool
	SupportsThreads  bool
	MaxButtonsPerMsg int
	MaxFileBytes     int64
}

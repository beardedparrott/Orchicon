// Package claude implements the Claude Code CLI adapter bridge: the second
// concrete scheduler.AdapterBridge, proving the dispatcher abstraction.
//
// Transport shape (deliberately different from opencode's `serve`): claude
// runs as ONE long-lived streaming subprocess per conversation, launched in
// non-interactive print mode with stream-json on BOTH sides:
//
//	claude -p --input-format stream-json \
//	    --output-format stream-json --verbose --include-partial-messages \
//	    --model <model> [--resume <session-id>]
//
// stdin carries one JSON user-turn object per turn (kept open across turns);
// stdout carries one JSON event per line. A turn's boundary is the streamed
// "result" message — NOT process exit (the process stays alive for the next
// stdin turn) — so the session id it carries can be resumed.
//
// This file holds the pure stream-json parsers: no I/O, no subprocess, no
// network. They are exercised by canned fixtures (stream_test.go) so the
// core acceptance runs with ZERO real Anthropic spend.
package claude

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// Result message subtypes (the terminal turn marker).
const (
	ResultSuccess        = "success"
	ResultErrorMaxTurns  = "error_max_turns"
	ResultErrorMaxBudget = "error_max_budget_usd"
)

// ToolUse is one tool_use content block from an `assistant` message.
type ToolUse struct {
	ID    string
	Name  string
	Input map[string]any
}

// ToolResult is one tool_result content block from a `user` message.
type ToolResult struct {
	ToolUseID string
	Content   string
	IsError   bool
	// Images are the image blocks (source.type=="base64") that rode the tool_result alongside its text.
	// They are extracted here and carried to the Ask session as SessionEvent.Media; the worker transcript
	// (parse.go) has no attachment sink, so for worker runs they are parsed and dropped (D8/D14).
	Images []scheduler.ChatAttachment
}

// Usage carries the token counts a `result` message reports.
type Usage struct {
	InputTokens         int64
	OutputTokens        int64
	CacheReadTokens     int64
	CacheCreationTokens int64
}

// StreamEvent is the adapter-relevant decode of one stdout JSON line.
//
// Type mirrors the raw `type` field ("system" | "stream_event" |
// "assistant" | "user" | "result"); a few shapes are normalized into
// synthetic kinds the session loop switches on:
//
//	"text_delta"  — one partial text delta (--include-partial-messages)
type StreamEvent struct {
	Type      string
	Subtype   string
	SessionID string

	// Text is the assistant text for this line: the whole text for an `assistant` message (all text
	// blocks concatenated), or one delta for a `stream_event` text delta.
	Text string

	// Reasoning is the assistant's THINKING content for this line — a `thinking_delta`'s text, or an
	// `assistant` message's `thinking` blocks concatenated.
	Reasoning   string
	IsReasoning bool

	// ToolUses / ToolResults are populated for `assistant` / `user` messages.
	ToolUses    []ToolUse
	ToolResults []ToolResult

	// Result fields (Type == "result").
	ResultText   string
	IsError      bool
	TotalCostUSD float64
	NumTurns     int

	// Usage carries the token counts decoded for this line. UsageIsAggregate is true ONLY for the
	// terminal `result` line, whose usage is the authoritative TURN AGGREGATE.
	Usage            Usage
	UsagePresent     bool
	UsageIsAggregate bool
	// MessageID is the Anthropic message a per-message usage sample belongs to (empty when the wire
	// carries none); repeated samples for one message are merged once by the mapper rather than summed.
	MessageID string

	// IsCompactBoundary marks a line reporting a context-compaction boundary (Claude Code's own
	// auto-compact, or the boundary that follows the adapter's compact directive turn).
	IsCompactBoundary bool

	// --- Control protocol (Type == "control_request") ---
	//
	// claude's stdio/SDK transport carries out-of-band control messages on the
	// same stdout stream. The one that matters for Ask is can_use_tool: the
	// permission ask the CLI raises when a tool needs approval and the session
	// runs with an interactive profile. VERIFIED against the installed binary
	// (2.1.261), which documents both halves of the mechanism:
	//
	//	"the interface (stdio/SDK canUseTool), the 'ask' path surfaces via a
	//	 can_use_tool control_request"
	//	"Without one (bare -p / SDK query() with no canUseTool), 'ask'
	//	 decisions are terminal"
	//
	// The second quote is why the WORKER profile is correct as it stands: a
	// worker session installs no canUseTool handler, so an ask is a refusal.
	// The Ask transport installs one, which is what makes the consent cards
	// meaningful.
	//
	// Wire shape (fields mirror `request`):
	//
	//	{"type":"control_request","request_id":"…",
	//	 "request":{"subtype":"can_use_tool","tool_name":"Bash",
	//	  "input":{…},"permission_suggestions":[…],
	//	  "blocked_path":"…","decision_reason":"…"}}
	//
	// ControlRequestID is the correlation id a control_response must echo.
	IsControlRequest      bool
	ControlRequestID      string
	ControlSubtype        string
	ControlToolName       string
	ControlInput          map[string]any
	ControlSuggestions    []any
	ControlBlockedPath    string
	ControlDecisionReason string
	// IsControlCancel marks a control_cancel_request: the CLI settling an in-flight control request (a
	// pending can_use_tool after an interrupted turn, or one another client already answered).
	IsControlCancel bool

	// Raw is the original JSON line, kept for the durable transcript.
	Raw []byte
}

// IsToolPermissionAsk reports whether this event is the CLI asking permission
// for a tool call. It is the Ask transport's consent trigger.
func (e StreamEvent) IsToolPermissionAsk() bool {
	return e.IsControlRequest && strings.EqualFold(e.ControlSubtype, "can_use_tool")
}

// CompactBoundarySubtypes are the system-message subtypes that report a context compaction.
var CompactBoundarySubtypes = []string{"compact_boundary", "compactboundary", "compact"}

// ParseLine decodes one stdout line of the claude stream-json protocol into a StreamEvent.
func ParseLine(line []byte) (StreamEvent, error) {
	var raw map[string]any
	if err := json.Unmarshal(line, &raw); err != nil {
		return StreamEvent{}, err
	}
	ev := StreamEvent{
		Type:      strField(raw, "type"),
		Subtype:   strField(raw, "subtype"),
		SessionID: strField(raw, "session_id"),
		Raw:       append([]byte(nil), line...),
	}
	switch ev.Type {
	case "control_request":
		ev.IsControlRequest = true
		ev.ControlRequestID = strField(raw, "request_id")
		if req, ok := raw["request"].(map[string]any); ok {
			ev.ControlSubtype = strField(req, "subtype")
			ev.ControlToolName = strField(req, "tool_name")
			if in, ok := req["input"].(map[string]any); ok {
				ev.ControlInput = in
			}
			if sug, ok := req["permission_suggestions"].([]any); ok {
				ev.ControlSuggestions = sug
			}
			ev.ControlBlockedPath = strField(req, "blocked_path")
			ev.ControlDecisionReason = strField(req, "decision_reason")
		}
	case "control_cancel_request":
		ev.IsControlCancel = true
		ev.ControlRequestID = strField(raw, "request_id")
	case "system":
		// A compaction boundary is a healthy, forward-progress event (the transcript shrank in place).
		sub := strings.ToLower(ev.Subtype)
		for _, want := range CompactBoundarySubtypes {
			if sub == want {
				ev.IsCompactBoundary = true
				break
			}
		}
	case "stream_event":
		inner, _ := raw["event"].(map[string]any)
		if inner == nil {
			break
		}
		switch strField(inner, "type") {
		case "content_block_delta":
			delta, _ := inner["delta"].(map[string]any)
			if delta == nil {
				break
			}
			switch strField(delta, "type") {
			case "text_delta":
				ev.Type = "text_delta"
				ev.Text = strField(delta, "text")
			case "thinking_delta":
				// ASSISTANT REASONING.
				ev.Type = "thinking_delta"
				ev.Text = strField(delta, "thinking")
				ev.IsReasoning = true
			}
			// `signature_delta` carries the block's cryptographic signature —
			// no displayable content, so it is deliberately not surfaced.
		case "message_start":
			// With --include-partial-messages each API message opens with a message_start carrying the SAME
			// usage object as the eventual assistant message.
			msg, _ := inner["message"].(map[string]any)
			if msg != nil {
				if u, ok := usageMap(msg["usage"]); ok {
					ev.MessageID = strField(msg, "id")
					ev.Usage, ev.UsagePresent = u, true
				}
			}
		}
		// NOTE: message_delta is deliberately NOT decoded into usage.
	case "assistant":
		msg, _ := raw["message"].(map[string]any)
		for _, block := range contentBlocks(msg) {
			switch strField(block, "type") {
			case "text":
				ev.Text += strField(block, "text")
			case "tool_use":
				in, _ := block["input"].(map[string]any)
				ev.ToolUses = append(ev.ToolUses, ToolUse{
					ID:    strField(block, "id"),
					Name:  strField(block, "name"),
					Input: in,
				})
			case "thinking", "redacted_thinking":
				// A whole thinking block (no partial-delta stream, or a resumed session replaying one).
				if t := strField(block, "thinking"); t != "" {
					ev.Reasoning += t
					ev.IsReasoning = true
				}
			}
		}
		// Per-message usage sample (the full message report). Authoritative
		// only as a FALLBACK when the terminal result carries no aggregate.
		if u, ok := usageMap(msg["usage"]); ok {
			ev.MessageID = strField(msg, "id")
			ev.Usage, ev.UsagePresent = u, true
		}
	case "user":
		msg, _ := raw["message"].(map[string]any)
		for _, block := range contentBlocks(msg) {
			if strField(block, "type") != "tool_result" {
				continue
			}
			ev.ToolResults = append(ev.ToolResults, ToolResult{
				ToolUseID: strField(block, "tool_use_id"),
				Content:   flattenContent(block["content"]),
				IsError:   boolField(block, "is_error"),
				Images:    imageBlocks(block["content"]),
			})
		}
	case "result":
		ev.ResultText = strField(raw, "result")
		ev.IsError = boolField(raw, "is_error")
		ev.NumTurns = intField(raw, "num_turns")
		ev.TotalCostUSD = floatField(raw, "total_cost_usd")
		if u, ok := usageMap(raw["usage"]); ok {
			ev.Usage, ev.UsagePresent = u, true
			// The result line's usage is the authoritative TURN AGGREGATE.
			ev.UsageIsAggregate = true
		}
	}
	return ev, nil
}

// usageMap decodes an Anthropic `usage` object into the adapter Usage.
func usageMap(v any) (Usage, bool) {
	u, ok := v.(map[string]any)
	if !ok {
		return Usage{}, false
	}
	return Usage{
		InputTokens:         int64(intField(u, "input_tokens")),
		OutputTokens:        int64(intField(u, "output_tokens")),
		CacheReadTokens:     int64(intField(u, "cache_read_input_tokens")),
		CacheCreationTokens: int64(intField(u, "cache_creation_input_tokens")),
	}, true
}

// TurnSucceeded reports whether a terminal `result` message represents a
// successful turn. Only ResultSuccess counts.
func (e StreamEvent) TurnSucceeded() bool { return e.Subtype == ResultSuccess }

// IsTerminalResult reports whether this line is the turn-boundary `result`
// message (success OR a max-turns/max-budget error result).
func (e StreamEvent) IsTerminalResult() bool {
	if e.Type != "result" {
		return false
	}
	switch e.Subtype {
	case ResultSuccess, ResultErrorMaxTurns, ResultErrorMaxBudget:
		return true
	}
	return false
}

func contentBlocks(msg map[string]any) []map[string]any {
	if msg == nil {
		return nil
	}
	raw, ok := msg["content"].([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		if b, ok := item.(map[string]any); ok {
			out = append(out, b)
		}
	}
	return out
}

// flattenContent renders a tool_result `content` field (which may be a
// string or an array of {type:text,text} blocks) to plain text.
func flattenContent(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		var out string
		for _, item := range t {
			if b, ok := item.(map[string]any); ok {
				out += strField(b, "text")
			}
		}
		return out
	}
	return ""
}

// imageBlocks extracts the IMAGE blocks from a tool_result's content (a string or an array of blocks)
// and returns them as neutral ChatAttachments. Only source.type=="base64" images are accepted — an
// Anthropic tool_result carries its inline images that way, and a URL-sourced image is not something this
// pipeline reads. Each image is named image-<n><ext> from its media type.
//
// This is the CLAUDE-side analogue of mcpclient's image extraction: a tool_result the model drew into
// (a screenshot tool, a chart renderer) must reach SessionEvent.Media rather than be flattened to its
// text alone.
func imageBlocks(v any) []scheduler.ChatAttachment {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	var out []scheduler.ChatAttachment
	n := 0
	for _, item := range arr {
		b, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if strField(b, "type") != "image" {
			continue
		}
		src, ok := b["source"].(map[string]any)
		if !ok {
			continue
		}
		if strField(src, "type") != "base64" {
			continue
		}
		mime := strField(src, "media_type")
		data := strField(src, "data")
		if data == "" {
			continue
		}
		n++
		ext := scheduler.MediaExt(mime)
		att, ok := scheduler.MediaFromBase64(fmt.Sprintf("image-%d%s", n, ext), mime, data)
		if !ok {
			continue
		}
		out = append(out, att)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func strField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func boolField(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	b, _ := m[key].(bool)
	return b
}

func intField(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	switch n := m[key].(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return 0
}

func floatField(m map[string]any, key string) float64 {
	if m == nil {
		return 0
	}
	f, _ := m[key].(float64)
	return f
}

// writtenFilesFromTool extracts the file paths a claude built-in file tool touched, given the tool
// name and its input map.
func writtenFilesFromTool(toolName string, input map[string]any) []string {
	switch toolName {
	case "Write", "Edit", "MultiEdit", "NotebookEdit", "ApplyPatch":
	default:
		return nil
	}
	p := strField(input, "file_path")
	if p == "" {
		p = strField(input, "notebook_path")
	}
	if p == "" {
		return nil
	}
	return []string{p}
}

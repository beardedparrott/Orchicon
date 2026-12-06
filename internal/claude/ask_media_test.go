package claude

// ask_media_test.go — AC2 for the Claude adapter: a `tool_result` whose content is an ARRAY carrying an
// image block (source.type=="base64") must have that image extracted and emitted on
// SessionEvent.Media, while Output stays text.
//
// Why this matters: a Claude tool that renders (a screenshot, a chart, a generated sprite) returns the
// picture as an image block. flattenContent only concatenates `text` fields, so the bytes were dropped on
// the floor — the turn reported "done" and the artifact existed nowhere.

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// claudeMediaPNG is the fake image the tests carry. Nothing decodes it.
var claudeMediaPNG = []byte("\x89PNG\r\n\x1a\nfake-png-bytes")

// claudeMediaB64 is claudeMediaPNG as Anthropic sends it.
var claudeMediaB64 = base64.StdEncoding.EncodeToString(claudeMediaPNG)

// The stream parser must pull base64 image blocks out of a tool_result's content array.
func TestParseLineToolResultExtractsImageBlocks(t *testing.T) {
	line := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu-1","is_error":false,"content":[` +
		`{"type":"text","text":"drew it"},` +
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + claudeMediaB64 + `"}}` +
		`]}]}}`

	ev, err := ParseLine([]byte(line))
	if err != nil {
		t.Fatalf("ParseLine: %v", err)
	}
	if len(ev.ToolResults) != 1 {
		t.Fatalf("tool results = %d, want 1", len(ev.ToolResults))
	}
	tr := ev.ToolResults[0]
	// The TEXT still flattens as before — extraction adds, it does not replace.
	if tr.Content != "drew it" {
		t.Errorf("Content = %q, want the flattened text", tr.Content)
	}
	if len(tr.Images) != 1 {
		t.Fatalf("Images len = %d, want 1", len(tr.Images))
	}
	if tr.Images[0].MimeType != "image/png" {
		t.Errorf("MimeType = %q, want image/png", tr.Images[0].MimeType)
	}
	if string(tr.Images[0].Data) != string(claudeMediaPNG) {
		t.Errorf("Data = %q, want the decoded bytes", tr.Images[0].Data)
	}
	if tr.Images[0].Name == "" {
		t.Errorf("an unnamed image must still get a name, got %q", tr.Images[0].Name)
	}
}

// A non-base64 source (a URL-sourced image) is NOT read: this pipeline does not fetch, and a tool_result
// that references a remote URL carries no bytes here.
func TestImageBlocksIgnoresNonBase64Sources(t *testing.T) {
	v := []any{
		map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "url",
				"url":        "https://example.com/a.png",
				"media_type": "image/png",
			},
		},
	}
	if got := imageBlocks(v); len(got) != 0 {
		t.Errorf("a URL source produced %d images, want 0", len(got))
	}
	// A plain string content (the overwhelmingly common case) yields nothing.
	if got := imageBlocks("just text"); len(got) != 0 {
		t.Errorf("a string content produced %d images, want 0", len(got))
	}
}

// The end-to-end leg: through the Ask transport, the image reaches SessionEvent.Media and Output stays
// text.
func TestAskToolResultImageReachesSessionEventMedia(t *testing.T) {
	h, slot := askHarness(t)
	ctx := context.Background()
	sid, _ := h.b.CreateConversationSession(ctx, "conv-media", "t")
	bus, _ := h.b.Subscribe(ctx, "conv-media")
	defer bus.Close()
	_ = h.b.SendTurnMessage(ctx, "conv-media", sid, "", "claude/anthropic/claude-sonnet-4", "draw a sprite")

	// The assistant's tool_use, so the result has a call to name.
	(*slot).push(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tu-1","name":"Screenshot","input":{"path":"/tmp/a.png"}}]}}`)
	// The tool_result carrying BOTH a text block and an image block.
	(*slot).push(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu-1","is_error":false,"content":[` +
		`{"type":"text","text":"drew it"},` +
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + claudeMediaB64 + `"}}` +
		`]}]}}`)
	// End the turn so the harness leaves the transport in a settled state.
	(*slot).push(`{"type":"result","subtype":"success","result":"done"}`)

	var found scheduler.SessionEvent
	for i := 0; i < 6; i++ {
		ev := nextEvent(t, bus)
		if ev.Kind == "tool_result" {
			found = ev
			break
		}
		if ev.Kind == "idle" {
			break
		}
	}
	if found.Kind != "tool_result" {
		t.Fatal("no tool_result event reached the bus")
	}
	if found.ToolCallID != "tu-1" {
		t.Errorf("ToolCallID = %q, want tu-1", found.ToolCallID)
	}
	if found.Output != "drew it" {
		t.Errorf("Output = %q, want the text only", found.Output)
	}
	if len(found.Media) != 1 {
		t.Fatalf("Media len = %d, want 1", len(found.Media))
	}
	if string(found.Media[0].Data) != string(claudeMediaPNG) {
		t.Errorf("Media[0].Data = %q, want the tool's bytes", found.Media[0].Data)
	}
	if found.Media[0].MimeType != "image/png" {
		t.Errorf("Media[0].MimeType = %q, want image/png", found.Media[0].MimeType)
	}
}

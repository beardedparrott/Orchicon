package orchicon

// ask_media_test.go — AC2 for the native Ask adapter: a tool that produces an IMAGE must get it onto
// SessionEvent.Media (outside Output), keep it on the in-session history so the next round can see it,
// and forward it back to a vision-capable provider.
//
// The regression this pins is the drawing loop: before this change a tool's image was either dropped on
// the floor or json.Marshal'ed into the result TEXT, so the model was told "here is a picture" and never
// shown one — and the transcript lost the artifact entirely.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/scheduler"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// mediaPNG is the fake image every test in this file carries. Nothing decodes it, so literal bytes are
// enough — the assertions are about WHERE the bytes travel, not what they contain.
var mediaPNG = []byte("\x89PNG\r\n\x1a\nfake-png-bytes")

// richAskTools is a drawing tool: it returns text AND an image, which is exactly what an MCP
// aseprite/pixellab server does over the rich path.
type richAskTools struct {
	imgs   []scheduler.ChatAttachment
	text   string
	images bool
	err    error
}

func (r *richAskTools) AskToolDefs(context.Context) []ToolDef { return nil }

func (r *richAskTools) ExecuteAskTool(context.Context, string, string) (string, error) {
	return r.text, r.err
}

func (r *richAskTools) ExecuteAskToolRich(context.Context, string, string) (AskToolOutput, error) {
	if !r.images {
		// A provider that has not implemented the rich path must not suddenly start emitting media.
		return AskToolOutput{Text: r.text}, r.err
	}
	return AskToolOutput{Text: r.text, Images: r.imgs}, r.err
}

// THE CORE PIN: a tool image leaves the loop on SessionEvent.Media, NOT inside Output.
func TestAskToolImagesRideSessionEventMedia(t *testing.T) {
	ctx := tenant.WithID(context.Background(), "tnt_test")
	b := newChatBridge(t, &chatTestProvider{})
	b.SetAskTools(&richAskTools{
		text:   "drew it [image: sprite.png (image/png, 18 bytes)]",
		imgs:   []scheduler.ChatAttachment{{Name: "sprite.png", MimeType: "image/png", Data: mediaPNG}},
		images: true,
	})

	bus := newChatBus()
	defer bus.Close()

	var working []Message
	b.executeToolCalls(ctx, bus, &working, []ToolCall{
		{ToolCallID: "call_1", Name: "mcp__aseprite__draw", ArgsJSON: `{}`},
	}, "conv-1")

	// The bus is buffered and not closed by executeToolCalls, so collect what landed without blocking.
	var events []scheduler.SessionEvent
	for {
		select {
		case evt, ok := <-bus.Events():
			if !ok {
				goto collected
			}
			events = append(events, evt)
		default:
			goto collected
		}
	}
collected:

	var found *scheduler.SessionEvent
	for i := range events {
		if events[i].Kind == "tool_result" {
			found = &events[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("no tool_result event emitted (got %d events)", len(events))
	}
	if found.ToolCallID != "call_1" {
		t.Errorf("event ToolCallID = %q, want call_1", found.ToolCallID)
	}
	if len(found.Media) != 1 {
		t.Fatalf("event Media len = %d, want 1", len(found.Media))
	}
	if found.Media[0].MimeType != "image/png" {
		t.Errorf("event Media[0].MimeType = %q, want image/png", found.Media[0].MimeType)
	}
	if string(found.Media[0].Data) != string(mediaPNG) {
		t.Errorf("event Media[0].Data = %q, want the tool's bytes", found.Media[0].Data)
	}
	// Output stays TEXT: the bytes must not be spliced into the string that gets logged and replayed.
	if strings.Contains(found.Output, base64.StdEncoding.EncodeToString(mediaPNG)) {
		t.Errorf("Output carries base64 image bytes: %q", found.Output)
	}

	// The in-session history keeps the image so the NEXT model round can see what the tool drew.
	if len(working) != 1 || working[0].Content[0].ToolResult == nil {
		t.Fatalf("working history = %#v, want one tool result", working)
	}
	tr := working[0].Content[0].ToolResult
	if len(tr.Images) != 1 || string(tr.Images[0].Data) != string(mediaPNG) {
		t.Errorf("history ToolResult.Images = %+v, want the tool's image", tr.Images)
	}
	if tr.Content == "" {
		t.Errorf("history lost the result text")
	}
}

// A FAILED call carries no images: its text is the error, and re-sending bytes beside it would show the
// model a picture of the failure instead of the words explaining it.
func TestAskToolErrorCarriesNoImages(t *testing.T) {
	ctx := tenant.WithID(context.Background(), "tnt_test")
	b := newChatBridge(t, &chatTestProvider{})
	b.SetAskTools(&richAskTools{
		text:   "drew it",
		imgs:   []scheduler.ChatAttachment{{Name: "sprite.png", MimeType: "image/png", Data: mediaPNG}},
		images: true,
		err:    context.DeadlineExceeded,
	})

	bus := newChatBus()
	defer bus.Close()

	var working []Message
	b.executeToolCalls(ctx, bus, &working, []ToolCall{
		{ToolCallID: "call_1", Name: "mcp__aseprite__draw", ArgsJSON: `{}`},
	}, "conv-1")

	if len(working) != 1 || working[0].Content[0].ToolResult == nil {
		t.Fatalf("working history = %#v, want one tool result", working)
	}
	if got := working[0].Content[0].ToolResult; len(got.Images) != 0 {
		t.Errorf("a failed tool carried %d images, want 0: %+v", len(got.Images), got.Images)
	}

	var found *scheduler.SessionEvent
	for {
		select {
		case evt, ok := <-bus.Events():
			if !ok {
				goto done
			}
			if evt.Kind == "tool_result" {
				found = &evt
			}
		default:
			goto done
		}
	}
done:
	if found != nil && len(found.Media) != 0 {
		t.Errorf("the error event carried %d media items, want 0", len(found.Media))
	}
}

// The Anthropic wire: a tool result WITH images becomes the documented content ARRAY (text block first,
// then one image block per image). A text-only result must keep its bare string form.
func TestAnthropicForwardsToolResultImages(t *testing.T) {
	hist := []Message{
		{Role: RoleUser, Content: []Content{{Text: strPtr("draw a sprite")}}},
		{Role: RoleTool, Content: []Content{{ToolResult: &ContentToolResult{
			ToolCallID: "c1",
			Content:    "drew it",
			Images:     []scheduler.ChatAttachment{{Name: "sprite.png", MimeType: "image/png", Data: mediaPNG}},
		}}}},
	}

	wire := marshalAnthropicHistory(hist)
	b, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(b)

	// The tool_result block must carry an ARRAY content holding both a text and an image block.
	if !strings.Contains(s, `"type":"tool_result"`) {
		t.Fatalf("wire lost the tool_result block: %s", s)
	}
	if !strings.Contains(s, `"content":[{"type":"text","text":"drew it"},{"type":"image"`) {
		t.Errorf("wire did not render the tool_result content array: %s", s)
	}
	if !strings.Contains(s, `"media_type":"image/png"`) {
		t.Errorf("wire lost the image media type: %s", s)
	}
	if !strings.Contains(s, `"data":"`+base64.StdEncoding.EncodeToString(mediaPNG)+`"`) {
		t.Errorf("wire lost the image bytes: %s", s)
	}
	// The source must be NESTED under the image block, not a sibling field on the tool_result.
	if strings.Contains(s, `"tool_use_id":"c1","source"`) {
		t.Errorf("the image source leaked onto the tool_result instead of nesting: %s", s)
	}

	// A text-only tool result keeps the bare-string form (no regression for the common case).
	textOnly := []Message{
		{Role: RoleUser, Content: []Content{{Text: strPtr("read a file")}}},
		{Role: RoleTool, Content: []Content{{ToolResult: &ContentToolResult{
			ToolCallID: "c2", Content: "file contents",
		}}}},
	}
	b2, err := json.Marshal(marshalAnthropicHistory(textOnly))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(b2), `"content":"file contents"`) {
		t.Errorf("a text-only tool result no longer marshals as a bare string: %s", b2)
	}
}

// The OpenAI-compat wire: the `tool` role's content is a bare STRING, so an image cannot ride it — it
// goes in one synthetic user message after the tool results.
func TestOpenAICompatForwardsToolResultImages(t *testing.T) {
	req := TurnRequest{
		Model: "gpt-test",
		Messages: []Message{
			{Role: RoleUser, Content: []Content{{Text: strPtr("draw a sprite")}}},
			{Role: RoleAssistant, Content: []Content{{ToolUse: &ContentToolUse{
				ToolCallID: "c1", Name: "mcp__aseprite__draw", ArgsJSON: `{}`,
			}}}},
			{Role: RoleTool, Content: []Content{{ToolResult: &ContentToolResult{
				ToolCallID: "c1",
				Content:    "drew it",
				Images:     []scheduler.ChatAttachment{{Name: "sprite.png", MimeType: "image/png", Data: mediaPNG}},
			}}}},
		},
	}

	or := buildOpenAIRequest(req, Quirks{SupportsToolCalls: true})
	b, err := json.Marshal(or)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(b)

	// The tool message itself stays a bare string.
	// oaMsg declares Content before ToolCallID, so that is the order they serialize in.
	if !strings.Contains(s, `"role":"tool","content":"drew it","tool_call_id":"c1"`) {
		t.Errorf("the tool message changed shape: %s", s)
	}
	// And the image rides a following user message as an image_url data URL.
	if !strings.Contains(s, `"type":"image_url","image_url":{"url":"data:image/png;base64,`) {
		t.Errorf("no image_url data URL was emitted: %s", s)
	}
	if !strings.Contains(s, base64.StdEncoding.EncodeToString(mediaPNG)) {
		t.Errorf("the image bytes are missing from the request: %s", s)
	}
	// No images, no synthetic message — the common path must not gain a spurious turn.
	plain := TurnRequest{
		Model: "gpt-test",
		Messages: []Message{
			{Role: RoleUser, Content: []Content{{Text: strPtr("read a file")}}},
			{Role: RoleTool, Content: []Content{{ToolResult: &ContentToolResult{
				ToolCallID: "c2", Content: "file contents",
			}}}},
		},
	}
	orPlain := buildOpenAIRequest(plain, Quirks{SupportsToolCalls: true})
	userMsgs := 0
	for _, m := range orPlain.Messages {
		if m.Role == "user" {
			userMsgs++
		}
	}
	if userMsgs != 1 {
		t.Errorf("a text-only tool result produced %d user messages, want 1: %+v", userMsgs, orPlain.Messages)
	}
}

// The storage cap must see tool-result images, not just user-supplied ones — a screenshot-heavy turn is
// what pushed a native Ask history to 25.8MB gzipped, and that history's images were tool results.
func TestTrimAskHistoryImagesClearsToolResultImages(t *testing.T) {
	hist := []Message{
		{Role: RoleUser, Content: []Content{{Image: strPtr("data:image/png;base64," + base64.StdEncoding.EncodeToString(mediaPNG))}}},
		{Role: RoleTool, Content: []Content{{ToolResult: &ContentToolResult{
			ToolCallID: "c1",
			Content:    "drew it",
			Images:     []scheduler.ChatAttachment{{Name: "sprite.png", MimeType: "image/png", Data: mediaPNG}},
		}}}},
	}

	reduced, dropped := trimAskHistoryImages(hist)
	if dropped != 2 {
		t.Errorf("dropped = %d, want 2 (the user image AND the tool-result image)", dropped)
	}
	if len(reduced) != 2 {
		t.Fatalf("reduced history length = %d, want 2", len(reduced))
	}
	tr := reduced[1].Content[0].ToolResult
	if tr == nil {
		t.Fatal("the tool result disappeared from the reduced history")
	}
	if len(tr.Images) != 0 {
		t.Errorf("trim left %d tool-result images, want 0", len(tr.Images))
	}
	// The PLACEHOLDER survives so a later turn still knows a picture existed.
	if tr.Content != "drew it" {
		t.Errorf("trim altered the result text to %q", tr.Content)
	}
	// The original history must be untouched — the caller's copy is what the next round replays.
	if len(hist[1].Content[0].ToolResult.Images) != 1 {
		t.Errorf("trim mutated the caller's history")
	}
}

// Task 4/11: the model-facing path must never receive a non-image media item — a PDF artefact rides
// SessionEvent.Media, but ContentToolResult.Images is images-only.
func TestImagesOnlyFiltersNonImages(t *testing.T) {
	got := imagesOnly([]scheduler.ChatAttachment{
		{Name: "sprite.png", MimeType: "image/png", Data: mediaPNG},
		{Name: "report.pdf", MimeType: "application/pdf", Data: []byte("%PDF")},
		{Name: "app.log", MimeType: "text/plain", Data: []byte("x")},
	})
	if len(got) != 1 || got[0].Name != "sprite.png" {
		t.Fatalf("imagesOnly kept %+v, want only sprite.png", got)
	}
	if imagesOnly(nil) != nil {
		t.Errorf("imagesOnly(nil) must be nil")
	}
}

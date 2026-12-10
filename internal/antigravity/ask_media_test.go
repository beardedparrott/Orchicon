package antigravity

// ask_media_test.go — AC2 for the Antigravity (agy) adapter: a tool call that produced an IMAGE must
// have it on SessionEvent.Media, and ONLY on the terminal update.
//
// agy carries a produced picture as an `image` content block whose `data` is RAW base64 (not a data:
// URL), sometimes nested under a `content` ToolContent and sometimes flattened to its top level. Both
// shapes are handled, and the emit happens on the terminal update alone — an image is not partial
// content, so emitting it on the in-progress stream too would store the same picture several times.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/beardedparrott/orchicon/internal/antigravity/acp"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// agyMediaPNG is the fake image the tests carry. Nothing decodes it.
var agyMediaPNG = []byte("\x89PNG\r\n\x1a\nfake-png-bytes")

// agyMediaB64 is agyMediaPNG as RAW base64 — the form agy puts in a content block's `data`.
var agyMediaB64 = base64.StdEncoding.EncodeToString(agyMediaPNG)

func TestToolMediaReadsNestedImageBlock(t *testing.T) {
	info := acp.ToolCallInfo{
		ToolCallID: "c1",
		Name:       "Render",
		Status:     acp.StatusCompleted,
		Content: []acp.ToolContent{{
			Type: "content",
			Content: &acp.ContentBlock{
				Type:     "image",
				Data:     agyMediaB64,
				MimeType: "image/png",
			},
		}},
	}
	got := toolMedia(info)
	if len(got) != 1 {
		t.Fatalf("nested image produced %d attachments, want 1", len(got))
	}
	if string(got[0].Data) != string(agyMediaPNG) {
		t.Errorf("Data = %q, want the decoded bytes", got[0].Data)
	}
	if got[0].MimeType != "image/png" {
		t.Errorf("MimeType = %q, want image/png", got[0].MimeType)
	}
	if got[0].Name == "" {
		t.Errorf("an unnamed image must still get a name")
	}
}

// agy has been seen to FLATTEN the image block to the top level of the ToolContent instead of nesting
// it; the raw JSON is what recovers it.
func TestToolMediaReadsFlattenedImageBlock(t *testing.T) {
	flat, err := json.Marshal(map[string]any{
		"type":     "image",
		"mimeType": "image/png",
		"data":     agyMediaB64,
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	info := acp.ToolCallInfo{
		ToolCallID: "c1",
		Name:       "Render",
		Status:     acp.StatusCompleted,
		Content: []acp.ToolContent{{
			Type: "image",
			Raw:  flat,
		}},
	}
	got := toolMedia(info)
	if len(got) != 1 {
		t.Fatalf("a flattened image produced %d attachments, want 1", len(got))
	}
	if string(got[0].Data) != string(agyMediaPNG) {
		t.Errorf("Data = %q, want the decoded bytes", got[0].Data)
	}
}

// An image EMBEDDED RESOURCE is decoded too, naming itself from its URI.
func TestToolMediaReadsImageResourceBlob(t *testing.T) {
	info := acp.ToolCallInfo{
		ToolCallID: "c1",
		Name:       "Render",
		Status:     acp.StatusCompleted,
		Content: []acp.ToolContent{{
			Type: "resource",
			Content: &acp.ContentBlock{
				Type: "resource",
				Resource: &acp.EmbeddedResource{
					URI:      "file:///tmp/sprite.png",
					MimeType: "image/png",
					Blob:     agyMediaB64,
				},
			},
		}},
	}
	got := toolMedia(info)
	if len(got) != 1 {
		t.Fatalf("an image resource produced %d attachments, want 1", len(got))
	}
	if got[0].Name != "sprite.png" {
		t.Errorf("Name = %q, want sprite.png (from the URI)", got[0].Name)
	}
	if string(got[0].Data) != string(agyMediaPNG) {
		t.Errorf("Data = %q, want the decoded bytes", got[0].Data)
	}
}

// A non-image payload yields nothing: this is an image path, not a general attachment path.
func TestToolMediaIgnoresNonImages(t *testing.T) {
	text := acp.ToolCallInfo{
		Content: []acp.ToolContent{{Type: "content", Content: &acp.ContentBlock{Type: "text", Text: "hello"}}},
	}
	if got := toolMedia(text); got != nil {
		t.Errorf("a text block produced %+v, want nil", got)
	}
	notImage := acp.ToolCallInfo{
		Content: []acp.ToolContent{{Type: "content", Content: &acp.ContentBlock{
			Type: "image", Data: agyMediaB64, MimeType: "text/plain",
		}}},
	}
	if got := toolMedia(notImage); got != nil {
		t.Errorf("a non-image mime produced %+v, want nil", got)
	}
	if got := toolMedia(acp.ToolCallInfo{}); got != nil {
		t.Errorf("an empty call produced %+v, want nil", got)
	}
}

// The per-event cap keeps a tool that returned many pictures from becoming that many buffers in one event.
func TestToolMediaCapsPerEvent(t *testing.T) {
	var content []acp.ToolContent
	for i := 0; i < scheduler.MaxMediaPerEvent+5; i++ {
		content = append(content, acp.ToolContent{Type: "content", Content: &acp.ContentBlock{
			Type: "image", Data: agyMediaB64, MimeType: "image/png",
		}})
	}
	got := toolMedia(acp.ToolCallInfo{Content: content})
	if len(got) != scheduler.MaxMediaPerEvent {
		t.Errorf("got %d attachments, want the cap of %d", len(got), scheduler.MaxMediaPerEvent)
	}
}

// resourceNameFromURI mirrors the URI→name rule (fragment/query stripped, no separators kept).
func TestResourceNameFromURI(t *testing.T) {
	cases := map[string]string{
		"file:///tmp/sprite.png":     "sprite.png",
		"file:///tmp/sprite.png#f=2": "sprite.png",
		"https://host/a/b.webp?v=1":  "b.webp",
		"sprite.png":                 "sprite.png",
		"":                           "",
		"file:///dir/":               "",
	}
	for in, want := range cases {
		if got := resourceNameFromURI(in); got != want {
			t.Errorf("resourceNameFromURI(%q) = %q, want %q", in, got, want)
		}
	}
}

// The end-to-end leg: a TERMINAL update carries the image on Media with Output staying text.
func TestHandleToolUpdateTerminalCarriesMedia(t *testing.T) {
	b := New(quiet())
	bus := newAskBus()
	m := newAskMapper(b, "conv_media")
	s := &askSession{b: b, convID: "conv_media", bus: bus, mapper: m}

	info := acp.ToolCallInfo{
		ToolCallID: "c1",
		Name:       "Render",
		Kind:       "other",
		Status:     acp.StatusCompleted,
		Content: []acp.ToolContent{{
			Type: "content",
			Content: &acp.ContentBlock{
				Type:     "image",
				Data:     agyMediaB64,
				MimeType: "image/png",
			},
		}},
	}

	m.handleToolUpdate(context.Background(), s, info)

	select {
	case evt := <-bus.Events():
		if evt.Kind != "tool_result" {
			t.Fatalf("event Kind = %q, want tool_result", evt.Kind)
		}
		if len(evt.Media) != 1 {
			t.Fatalf("terminal event Media len = %d, want 1", len(evt.Media))
		}
		if string(evt.Media[0].Data) != string(agyMediaPNG) {
			t.Errorf("Media[0].Data = %q, want the tool's bytes", evt.Media[0].Data)
		}
		// The bytes ride OUTSIDE Output: Output is the text the model reads.
		if evt.Output != "" {
			t.Errorf("Output = %q, want empty (no text block was present)", evt.Output)
		}
	default:
		t.Fatal("the terminal update emitted no event")
	}
}

// The negative half of the rule: an IN-PROGRESS update must NOT carry media, or the same picture is
// persisted several times as the call streams.
func TestHandleToolUpdateInProgressCarriesNoMedia(t *testing.T) {
	b := New(quiet())
	bus := newAskBus()
	m := newAskMapper(b, "conv_media_progress")
	s := &askSession{b: b, convID: "conv_media_progress", bus: bus, mapper: m}

	info := acp.ToolCallInfo{
		ToolCallID: "c1",
		Name:       "Render",
		Kind:       "other",
		Status:     acp.StatusInProgress,
		Content: []acp.ToolContent{{
			Type: "content",
			Content: &acp.ContentBlock{
				Type:     "image",
				Data:     agyMediaB64,
				MimeType: "image/png",
			},
		}},
	}

	m.handleToolUpdate(context.Background(), s, info)

	// The in-progress arm only streams TEXT content, and there is none here, so nothing may be emitted.
	select {
	case evt := <-bus.Events():
		if len(evt.Media) != 0 {
			t.Fatalf("an in-progress update carried %d media items, want 0", len(evt.Media))
		}
	default:
		// No event at all is the expected outcome: an image is not partial content.
	}
}

// A session with a nil bus must not panic — busEmit is a no-op without one.
func TestToolMediaNilBusIsSafe(t *testing.T) {
	b := New(quiet())
	m := newAskMapper(b, "conv_nobus")
	s := &askSession{b: b, convID: "conv_nobus", mapper: m}
	m.handleToolUpdate(context.Background(), s, acp.ToolCallInfo{
		ToolCallID: "c1",
		Name:       "Render",
		Status:     acp.StatusCompleted,
		Content: []acp.ToolContent{{Type: "content", Content: &acp.ContentBlock{
			Type: "image", Data: agyMediaB64, MimeType: "image/png",
		}}},
	})
	var _ scheduler.SessionEvent // the type the emit above carries
}

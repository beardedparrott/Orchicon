package opencode

// chatsession_media_test.go — AC2 for the OpenCode adapter: a tool that produced an IMAGE must have it
// on SessionEvent.Media, on BOTH opencode surfaces.
//
// Why two surfaces: 1.x carried a tool's produced files in `part.state.attachments[]` (a FilePart), while
// 2.x moved them into the tool event's `content`, which v2ToolLegacyEvent copies to `part.state.output`.
// Reading only one meant a tool that rendered an image on the other version produced nothing at all —
// the turn reported success and the artifact existed nowhere.

import (
	"encoding/base64"
	"testing"

	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// ocMediaPNG is the fake image the tests carry. Nothing decodes it.
var ocMediaPNG = []byte("\x89PNG\r\n\x1a\nfake-png-bytes")

// ocMediaDataURL is ocMediaPNG as the `data:` URL opencode puts on a FilePart.
var ocMediaDataURL = "data:image/png;base64," + base64.StdEncoding.EncodeToString(ocMediaPNG)

// The 1.x shape: a resolved tool part whose state carries an attachments[] FilePart.
func TestMediaFromToolPartReadsV1Attachments(t *testing.T) {
	part := map[string]any{
		"type": "tool_use",
		"state": map[string]any{
			"status": "completed",
			"attachments": []any{
				map[string]any{"type": "file", "mime": "image/png", "url": ocMediaDataURL, "filename": "sprite.png"},
			},
		},
	}
	got := mediaFromToolPart(part)
	if len(got) != 1 {
		t.Fatalf("attachments produced %d images, want 1", len(got))
	}
	if got[0].Name != "sprite.png" {
		t.Errorf("Name = %q, want sprite.png", got[0].Name)
	}
	if got[0].MimeType != "image/png" {
		t.Errorf("MimeType = %q, want image/png", got[0].MimeType)
	}
	if string(got[0].Data) != string(ocMediaPNG) {
		t.Errorf("Data = %q, want the decoded bytes", got[0].Data)
	}
}

// The 2.x shape: the tool event's content becomes part.state.output as an array of content blocks.
func TestMediaFromToolPartReadsV2OutputBlocks(t *testing.T) {
	part := map[string]any{
		"type": "tool_use",
		"state": map[string]any{
			"status": "completed",
			"output": []any{
				map[string]any{"type": "text", "text": "drew it"},
				map[string]any{"type": "image", "mimeType": "image/png", "data": ocMediaDataURL, "filename": "chart.png"},
			},
		},
	}
	got := mediaFromToolPart(part)
	if len(got) != 1 {
		t.Fatalf("output blocks produced %d images, want 1", len(got))
	}
	if got[0].Name != "chart.png" {
		t.Errorf("Name = %q, want chart.png", got[0].Name)
	}
	if string(got[0].Data) != string(ocMediaPNG) {
		t.Errorf("Data = %q, want the decoded bytes", got[0].Data)
	}
}

// A bare base64 payload with a mimeType (no data: wrapper) is the shape 2.x image blocks also use.
func TestMediaFromToolPartReadsBareBase64Block(t *testing.T) {
	part := map[string]any{
		"state": map[string]any{
			"output": []any{
				map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(ocMediaPNG)},
			},
		},
	}
	got := mediaFromToolPart(part)
	if len(got) != 1 {
		t.Fatalf("a bare base64 block produced %d images, want 1", len(got))
	}
	if got[0].MimeType != "image/png" {
		t.Errorf("MimeType = %q, want image/png", got[0].MimeType)
	}
}

// SECURITY: a file:// or http URL is IGNORED. This pipeline does not fetch, and reading a host path out
// of a tool's output would be a file-read primitive rather than an attachment.
func TestMediaFromToolPartIgnoresNonDataURLs(t *testing.T) {
	for _, url := range []string{
		"file:///etc/passwd",
		"http://example.com/a.png",
		"/tmp/a.png",
	} {
		part := map[string]any{
			"state": map[string]any{
				"attachments": []any{map[string]any{"type": "file", "mime": "image/png", "url": url}},
			},
		}
		if got := mediaFromToolPart(part); len(got) != 0 {
			t.Errorf("url %q produced %d images, want 0", url, len(got))
		}
	}
}

// A part with no images at all yields nil — the overwhelmingly common case must not allocate.
func TestMediaFromToolPartNoImages(t *testing.T) {
	if got := mediaFromToolPart(nil); got != nil {
		t.Errorf("nil part produced %+v", got)
	}
	if got := mediaFromToolPart(map[string]any{"state": map[string]any{"status": "completed", "output": "just text"}}); got != nil {
		t.Errorf("a string output produced %+v", got)
	}
	if got := mediaFromToolPart(map[string]any{"state": map[string]any{}}); got != nil {
		t.Errorf("an empty state produced %+v", got)
	}
}

// The per-event cap: a tool that returned forty screenshots must not become forty buffers in one event.
func TestMediaFromToolPartCapsPerEvent(t *testing.T) {
	attachments := make([]any, 0, scheduler.MaxMediaPerEvent+10)
	for i := 0; i < scheduler.MaxMediaPerEvent+10; i++ {
		attachments = append(attachments, map[string]any{
			"type": "file", "mime": "image/png", "url": ocMediaDataURL,
		})
	}
	got := mediaFromToolPart(map[string]any{"state": map[string]any{"attachments": attachments}})
	if len(got) != scheduler.MaxMediaPerEvent {
		t.Errorf("got %d images, want the cap of %d", len(got), scheduler.MaxMediaPerEvent)
	}
}

// The legacy mapping must now classify a completed file part at all — before this it fell through the
// v1 switch and classified as NOTHING, so the artifact never reached a consumer.
func TestLegacyEventFromBusClassifiesFilePart(t *testing.T) {
	evt := BusEvent{Type: "message.part.updated", Properties: map[string]any{
		"part": map[string]any{
			"type": "file",
			"id":   "prt_1",
			"mime": "image/png",
			"url":  ocMediaDataURL,
			"time": map[string]any{"end": 12345},
		},
	}}
	legacy, ok := LegacyEventFromBus(evt)
	if !ok {
		t.Fatal("a completed file part classified as nothing")
	}
	if etype, _ := legacy["type"].(string); etype != "file" {
		t.Errorf("legacy type = %q, want file", etype)
	}

	// An IN-FLIGHT part (no time.end) must NOT be emitted, or the same file arrives several times.
	evt.Properties["part"].(map[string]any)["time"] = map[string]any{}
	if _, ok := LegacyEventFromBus(evt); ok {
		t.Error("an in-flight file part was emitted")
	}
}

// The end-to-end leg: a resolved 2.x tool call carrying an image block reaches SessionEvent.Media, with
// the bytes OUTSIDE the part JSON.
func TestClassifyToolPartCarriesMedia(t *testing.T) {
	calls := newToolCallIndex()
	evt := v2Event(t, `{"type":"session.tool.success","data":{"sessionID":"ses_a","assistantMessageID":"msg_1","id":"call_1","content":[`+
		`{"type":"text","text":"drew it"},`+
		`{"type":"image","mimeType":"image/png","data":"`+ocMediaDataURL+`","filename":"sprite.png"}]}}`)

	se := classifyBusEventIndexed(evt, calls)
	if se == nil {
		t.Fatal("the tool event classified as nothing")
	}
	if len(se.Media) != 1 {
		t.Fatalf("Media len = %d, want 1", len(se.Media))
	}
	if string(se.Media[0].Data) != string(ocMediaPNG) {
		t.Errorf("Media[0].Data = %q, want the tool's bytes", se.Media[0].Data)
	}
	// The extraction must not ADD anything to the part: the decoded bytes belong on Media alone.
	// (v2ToolLegacyEvent copies the upstream `content` verbatim into state.output — that is the tool's own
	// output payload the transcript needs, and this change deliberately does not rewrite it.)
	if se.Part != nil {
		if _, added := se.Part["media"]; added {
			t.Error("mediaFromToolPart added a media field to the part; the decoded bytes belong on SessionEvent.Media")
		}
	}
	if se.Output != "" {
		t.Errorf("Output = %q, want the event to carry no text for a tool part", se.Output)
	}
}

// A completed file part reaches SessionEvent as a part carrying the media.
func TestClassifyFilePartCarriesMedia(t *testing.T) {
	calls := newToolCallIndex()
	evt := BusEvent{Type: "message.part.updated", Properties: map[string]any{
		"part": map[string]any{
			"type": "file", "id": "prt_1", "mime": "image/png", "url": ocMediaDataURL,
			"time": map[string]any{"end": 12345},
		},
	}}
	se := classifyBusEventIndexed(evt, calls)
	if se == nil {
		t.Fatal("the file part classified as nothing")
	}
	if se.Type != "file" {
		t.Errorf("Type = %q, want file", se.Type)
	}
	if len(se.Media) != 1 {
		t.Fatalf("Media len = %d, want 1", len(se.Media))
	}
	if string(se.Media[0].Data) != string(ocMediaPNG) {
		t.Errorf("Media[0].Data = %q, want the tool's bytes", se.Media[0].Data)
	}
}

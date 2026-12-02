package antigravity

// ask_attachments_test.go — a screenshot attached to an Ask turn reaches agy as an ACP image block.
//
// THE REGRESSION. An operator pasted a screenshot into an antigravity Ask conversation and the turn was
// refused with "adapter for this conversation does not support attachments to Ask chat": the bridge did not
// implement scheduler.SendTurnMessageWithAttachments, although agy advertises promptCapabilities.image. The
// pins below are on the WIRE (what the child receives), because a mapping that only the converter test sees
// could still lose the image between the bridge and the child.

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/askmode"
	"github.com/beardedparrott/orchicon/internal/scheduler"
)

func TestBridgeImplementsTheAttachmentCapability(t *testing.T) {
	var b any = (*Bridge)(nil)
	if _, ok := b.(scheduler.SendTurnMessageWithAttachments); !ok {
		t.Fatal("antigravity.Bridge does not implement scheduler.SendTurnMessageWithAttachments — an Ask turn with a screenshot is refused at dispatch")
	}
}

func TestAttachmentBlocksMapping(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff}
	blocks, err := attachmentBlocks([]scheduler.ChatAttachment{
		{Name: "shot.png", MimeType: "IMAGE/PNG; charset=binary", Data: png},
		{Name: "notes.md", MimeType: "text/markdown", Data: []byte("# hi")},
		{Name: "empty.txt", MimeType: "text/plain"},
	})
	if err != nil {
		t.Fatalf("attachmentBlocks: %v", err)
	}
	if len(blocks) != 2 {
		t.Fatalf("got %d blocks, want 2 (the empty attachment is skipped): %+v", len(blocks), blocks)
	}
	img := blocks[0]
	if img.Type != "image" || img.MimeType != "image/png" || img.Data != base64.StdEncoding.EncodeToString(png) {
		t.Errorf("image block = %+v, want type=image mimeType=image/png raw base64 data", img)
	}
	if strings.HasPrefix(img.Data, "data:") {
		t.Errorf("image data is a data: URL; ACP wants RAW base64")
	}
	txt := blocks[1]
	if txt.Type != "text" || !strings.Contains(txt.Text, "notes.md") || !strings.Contains(txt.Text, "# hi") {
		t.Errorf("text attachment block = %+v, want a fenced block naming the file and carrying its text", txt)
	}
}

func TestAttachmentBlocksRefusals(t *testing.T) {
	big := make([]byte, agyAskMaxAttachmentBytes+1)
	cases := []struct {
		name string
		in   []scheduler.ChatAttachment
		want string
	}{
		{"too many", make([]scheduler.ChatAttachment, agyAskMaxAttachments+1), "too many attachments"},
		{"too large", []scheduler.ChatAttachment{{Name: "big.png", MimeType: "image/png", Data: big}}, "too large"},
		{"binary document", []scheduler.ChatAttachment{{Name: "a.pdf", MimeType: "application/pdf", Data: []byte{0xff, 0xfe, 0x00}}}, "cannot carry"},
	}
	for _, c := range cases {
		_, err := attachmentBlocks(c.in)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want it to contain %q", c.name, err, c.want)
		}
	}
	// Total cap: three 8MB images exceed 20MB.
	eight := make([]byte, 8*1024*1024)
	_, err := attachmentBlocks([]scheduler.ChatAttachment{
		{Name: "1.png", MimeType: "image/png", Data: eight},
		{Name: "2.png", MimeType: "image/png", Data: eight},
		{Name: "3.png", MimeType: "image/png", Data: eight},
	})
	if err == nil || !strings.Contains(err.Error(), "20MB total") {
		t.Errorf("total cap: err = %v, want the 20MB total refusal", err)
	}
}

// TestAskTurnWithScreenshotReachesTheChildAsAnImageBlock drives the real bridge against the fake agy child.
func TestAskTurnWithScreenshotReachesTheChildAsAnImageBlock(t *testing.T) {
	h := newAskHarness(t, script{})
	ctx := h.turnCtx(askmode.Iteration)
	h.subscribe(ctx)
	sid := h.create(askmode.Iteration)
	drainSince(t, h)

	png := []byte{0x89, 'P', 'N', 'G', 0x00, 0x01}
	done := make(chan error, 1)
	go func() {
		done <- h.b.SendTurnMessageWithAttachments(context.Background(), h.con, sid, "you are the Orchicon assistant",
			"antigravity/google/"+harnessModel, "what is wrong in this screenshot?",
			[]scheduler.ChatAttachment{{Name: "shot.png", MimeType: "image/png", Data: png}})
	}()
	if err := <-done; err != nil {
		t.Fatalf("SendTurnMessageWithAttachments: %v", err)
	}
	waitFor(t, "the prompt to reach the child", func() bool { return len(h.latestProc().promptsSeen()) >= 1 })

	got := h.latestProc().promptsSeen()[0]
	if len(got.Blocks) != 2 {
		t.Fatalf("the child received %d prompt blocks, want 2 (text, image): %+v", len(got.Blocks), got.Blocks)
	}
	if got.Blocks[0].Type != "text" || !strings.Contains(got.Blocks[0].Text, "what is wrong in this screenshot?") {
		t.Errorf("block 0 = %+v, want the user's text", got.Blocks[0])
	}
	img := got.Blocks[1]
	if img.Type != "image" || img.MimeType != "image/png" || img.Data != base64.StdEncoding.EncodeToString(png) {
		t.Errorf("block 1 = %+v, want an image/png block with the raw base64 of the screenshot", img)
	}
}

// TestRefusedAttachmentSpawnsNothing: a refused attachment must not cost a child process or a prompt.
func TestRefusedAttachmentSpawnsNothing(t *testing.T) {
	h := newAskHarness(t, script{})
	ctx := h.turnCtx(askmode.Iteration)
	h.subscribe(ctx)
	sid := h.create(askmode.Iteration)
	drainSince(t, h)

	err := h.b.SendTurnMessageWithAttachments(ctx, h.con, sid, "sys", "antigravity/google/"+harnessModel, "read this",
		[]scheduler.ChatAttachment{{Name: "a.pdf", MimeType: "application/pdf", Data: []byte{0xff, 0xfe, 0x00}}})
	if err == nil {
		t.Fatal("a binary PDF was accepted; the antigravity Ask transport cannot carry it")
	}
	if n := len(h.latestProc().promptsSeen()); n != 0 {
		t.Fatalf("a refused attachment still put %d prompt(s) on the wire", n)
	}
}

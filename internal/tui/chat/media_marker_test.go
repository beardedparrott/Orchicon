package chat

// media_marker_test.go — AC 3: the terminal's MEDIA FALLBACK LINE.
//
// A terminal cannot draw an image, so the TUI does not try to. What it does instead is say what the
// browser is about to draw: the file's name, its MIME type and its size, then where the operator can
// actually see it. These tests pin the FORMAT, because the format is the contract with the browser
// — the GUI tile carries name + MIME + size, so a terminal that prints the same three facts in the
// same order shows the operator the same information about the same file.
//
// Two directions are covered, and both are needed:
//   - MediaMarker / mediaMarkers — the line itself, from a wire attachment;
//   - conversationItems + RenderItems — that the line actually reaches the transcript, which is the
//     part that can regress silently (a marker computed but never drawn renders nothing and fails
//     nothing).

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

// The line the acceptance criteria specify, verbatim:
//
//	[media: <name> (<mime>, <size>) — view in Web/Desktop GUI]
func TestMediaMarkerMatchesTheSpecifiedFormat(t *testing.T) {
	got := MediaMarker("cat.png", "image/png", 12_600)
	want := "[media: cat.png (image/png, 12.6 KB) — view in Web/Desktop GUI]"
	if got != want {
		t.Errorf("MediaMarker = %q\nwant              %q", got, want)
	}

	// The em dash and the single spaces are not decorative: the criteria quote the line exactly, and
	// a re-flowed line is a different line.
	if !strings.Contains(got, " — view in Web/Desktop GUI") {
		t.Errorf("the fallback line does not say where to see the media: %q", got)
	}
}

// The size is the same number the browser shows, in the same unit — not a file manager's KiB/MiB.
func TestMediaSizeUnits(t *testing.T) {
	for _, tc := range []struct {
		n    int64
		want string
	}{
		{0, "?"},       // proto3 cannot tell "unset" from "empty"; a claim either way would be wrong
		{999, "999 B"}, // whole bytes under 1 KB
		{12_600, "12.6 KB"},
		{1_500_000, "1.5 MB"},
	} {
		if got := mediaSize(tc.n); got != tc.want {
			t.Errorf("mediaSize(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}
}

// A name or MIME the server left empty still reads as a sentence, not as a formatting bug.
// (An EMPTY mime is not an image, so since task 4/11 it renders as the file line, not the
// [media: …] line — the image fallback requires an image/* mime to be an image fallback.)
func TestMediaMarkerFillsInMissingMetadata(t *testing.T) {
	got := MediaMarker("", "", 0)
	want := "📎 attachment (?)"
	if got != want {
		t.Errorf("MediaMarker(\"\", \"\", 0) = %q\nwant                    %q", got, want)
	}
	// A named image with no size still keeps the image line's contract.
	got = MediaMarker("cat.png", "image/png", 0)
	if !strings.HasPrefix(got, mediaMarkerPrefix) || !strings.Contains(got, "?") {
		t.Errorf("an unnamed-size image did not keep the media line: %q", got)
	}
}

// Task 4/11 AC5: a NON-IMAGE attachment renders as a self-sufficient file line,
//
//	📎 name (size)
//
// not the [media: …] fallback — the file line is complete on its own.
func TestMediaMarkerRendersNonImageAsFileLine(t *testing.T) {
	cases := []struct {
		name, mime string
		size       int64
		want       string
	}{
		{"app.log", "text/plain", 10_240, "📎 app.log (10.2 KB)"},
		{"report.pdf", "application/pdf", 1_500_000, "📎 report.pdf (1.5 MB)"},
		{"logs.zip", "application/zip", 999, "📎 logs.zip (999 B)"},
		{"", "", 5, "📎 attachment (5 B)"},
	}
	for _, c := range cases {
		if got := MediaMarker(c.name, c.mime, c.size); got != c.want {
			t.Errorf("MediaMarker(%q, %q, %d) = %q, want %q", c.name, c.mime, c.size, got, c.want)
		}
	}
}

// EVERY TYPE gets a line, not only images: an audio note the operator scrolled past is still a file
// they attached, and a silent row gives them no way to know that. Since task 4/11 the line's SHAPE
// depends on the type: images keep the [media: …] line (MIME + GUI hint), every other type renders
// the self-sufficient 📎 name (size) file line.
func TestMediaMarkersCoversEveryAttachmentType(t *testing.T) {
	atts := []*apiv1.Attachment{
		{Name: "cat.png", MimeType: "image/png", Size: 2048},
		{Name: "notes.md", MimeType: "text/markdown", Size: 512},
		{Name: "voice.ogg", MimeType: "audio/ogg", Size: 900_000},
		{Name: "spec.pdf", MimeType: "application/pdf", Size: 1_500_000},
	}
	got := mediaMarkers(atts)
	if len(got) != len(atts) {
		t.Fatalf("mediaMarkers returned %d lines for %d attachments — one was dropped: %+v", len(got), len(atts), got)
	}
	for i, line := range got {
		if strings.HasPrefix(atts[i].GetMimeType(), "image/") {
			if !strings.HasPrefix(line, mediaMarkerPrefix) {
				t.Errorf("attachment %d (%s) did not render as a media line: %q", i, atts[i].GetName(), line)
			}
			if !strings.Contains(line, atts[i].GetMimeType()) {
				t.Errorf("the line for %s does not name its MIME type: %q", atts[i].GetName(), line)
			}
		} else {
			if !strings.HasPrefix(line, fileMarkerPrefix) {
				t.Errorf("attachment %d (%s) did not render as a file line: %q", i, atts[i].GetName(), line)
			}
			if !strings.Contains(line, atts[i].GetName()) {
				t.Errorf("the file line for %s does not name the file: %q", atts[i].GetName(), line)
			}
		}
	}
	// In wire order, so the transcript matches the transcript in the browser.
	if !strings.Contains(got[3], "spec.pdf") {
		t.Errorf("mediaMarkers reordered the attachments: %q", got[3])
	}
}

// No attachments means no markers at all — not a blank line, not an empty element.
func TestMediaMarkersEmpty(t *testing.T) {
	if got := mediaMarkers(nil); got != nil {
		t.Errorf("mediaMarkers(nil) = %+v, want nil", got)
	}
	if got := mediaMarkers([]*apiv1.Attachment{}); got != nil {
		t.Errorf("mediaMarkers([]) = %+v, want nil", got)
	}
	// A nil element in the list (a malformed row) is skipped rather than panicking the render.
	if got := mediaMarkers([]*apiv1.Attachment{nil}); len(got) != 0 {
		t.Errorf("mediaMarkers([nil]) = %+v, want nothing", got)
	}
}

// THE MARKER REACHES THE TRANSCRIPT. conversationItems attaches it to the row, and RenderItems draws
// it — this is the test that fails if the wiring between the two is dropped.
func TestConversationRowCarriesAndDrawsTheMediaLine(t *testing.T) {
	at := timestamppb.New(time.Unix(1_700_000_000, 0))
	msgs := []*apiv1.ChatMessage{
		{Id: "m1", Role: "assistant", Content: "Here is the chart you asked for.", CreatedAt: at,
			Attachments: []*apiv1.Attachment{{Name: "chart.png", MimeType: "image/png", Size: 34_500}}},
	}

	items := conversationItems(msgs)
	if len(items) == 0 {
		t.Fatal("conversationItems produced no items for a message with an attachment")
	}

	var row *ChatItem
	for i := range items {
		if items[i].Key == "m-m1" {
			row = &items[i]
		}
	}
	if row == nil {
		t.Fatalf("no row for message m1: %+v", items)
	}
	if len(row.Attachments) != 1 {
		t.Fatalf("the row carries %d attachment markers, want 1: %+v", len(row.Attachments), row.Attachments)
	}
	want := "[media: chart.png (image/png, 34.5 KB) — view in Web/Desktop GUI]"
	if row.Attachments[0] != want {
		t.Errorf("marker = %q\nwant       %q", row.Attachments[0], want)
	}

	// AND IT IS DRAWN. The transcript is styled and padded, so it is stripped before matching.
	// Wide enough that the band cannot wrap the marker across two lines, which would make the
	// substring match fail on whitespace rather than on content.
	out := ansi.Strip(RenderItems(items, 200))
	if !strings.Contains(out, want) {
		t.Errorf("the rendered transcript does not contain the media line %q:\n%s", want, out)
	}
	// The prose it belongs to is still there — the marker is appended, not substituted.
	if !strings.Contains(out, "Here is the chart you asked for.") {
		t.Errorf("the marker replaced the reply text:\n%s", out)
	}
}

// A row with NO attachments is untouched by any of this: no marker, no stray newline.
func TestRowWithoutAttachmentsIsUnchanged(t *testing.T) {
	at := timestamppb.New(time.Unix(1_700_000_000, 0))
	items := conversationItems([]*apiv1.ChatMessage{
		{Id: "m1", Role: "assistant", Content: "just a reply", CreatedAt: at},
	})
	for i := range items {
		if items[i].Attachments != nil {
			t.Errorf("a row with no attachments grew markers: %+v", items[i].Attachments)
		}
	}
	out := ansi.Strip(RenderItems(items, 80))
	if strings.Contains(out, "[media:") {
		t.Errorf("an ordinary reply drew a media line:\n%s", out)
	}
}

// THE FAILED-TURN PARTIAL CARRIES ITS MEDIA. A turn that attached a screenshot and then died still
// has the attachment on its row, and the partial prose is the only thing left of it — so the marker
// goes on the partial, not on the error row (which is about how the turn ended).
func TestFailedTurnPartialCarriesTheMediaLine(t *testing.T) {
	at := timestamppb.New(time.Unix(1_700_000_000, 0))
	items := conversationItems([]*apiv1.ChatMessage{
		{Id: "m2", Role: "assistant", Content: "Let me attach that.", CreatedAt: at,
			Attachments: []*apiv1.Attachment{{Name: "s.png", MimeType: "image/png", Size: 4096}},
			Metadata:    &apiv1.MessageMetadata{Error: "provider 401", ModelRef: "orchicon/ollama/x"}},
	})

	var partial *ChatItem
	for i := range items {
		if items[i].Key == "m-m2-partial" {
			partial = &items[i]
		}
	}
	if partial == nil {
		t.Fatalf("no partial item for the failed turn: %+v", items)
	}
	if len(partial.Attachments) != 1 || !strings.Contains(partial.Attachments[0], "s.png") {
		t.Errorf("the partial does not carry the turn's media: %+v", partial.Attachments)
	}
	// The ERROR row is about the failure, so it does not double the marker.
	for i := range items {
		if items[i].Kind == KindError && len(items[i].Attachments) != 0 {
			t.Errorf("the error row duplicated the media line: %+v", items[i].Attachments)
		}
	}
}

// The marker is DISPLAY-ONLY: it is appended at render time, never written back into the item's Text,
// because Text is what the server keeps and what dedupe matches on.
func TestMarkerIsNotStoredIntoText(t *testing.T) {
	it := ChatItem{Kind: KindText, Text: "the reply", Attachments: []string{MediaMarker("a.png", "image/png", 10)}}
	got := textWithMarkers(it)
	if it.Text != "the reply" {
		t.Errorf("textWithMarkers mutated the item's durable text: %q", it.Text)
	}
	if !strings.HasPrefix(got, "the reply\n") {
		t.Errorf("the marker did not ride on a new line under the text: %q", got)
	}
	if !strings.Contains(got, "[media: a.png") {
		t.Errorf("the marker is missing from the display text: %q", got)
	}
}

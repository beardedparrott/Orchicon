package mcpclient

// manager_media_test.go — AC1: an MCP tool that returns *mcp.ImageContent (and an embedded image
// resource) must have its images extracted into structured Media, with only a placeholder left in the
// text. The regression this pins is the one that motivated the change: RenderResult used to
// json.Marshal every non-text content, so a PNG became a base64 JSON blob inside model context.

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestExecuteRichExtractsImageContent is the AC1 end-to-end case: a real call over the streamable
// HTTP transport, through the same fixture server the rest of the suite uses.
func TestExecuteRichExtractsImageContent(t *testing.T) {
	m := startManager(t, httpSpec("remote", newHTTPFixture(t)))

	name := ToolName("remote", fixtureToolImage)
	r, err := m.ExecuteRich(context.Background(), name, "{}")
	if err != nil {
		t.Fatalf("ExecuteRich: %v", err)
	}

	// Two images came back: the ImageContent and the embedded image resource.
	if len(r.Media) != 2 {
		t.Fatalf("Media len = %d, want 2 (ImageContent + embedded resource): %+v", len(r.Media), r.Media)
	}
	if r.Media[0].MimeType != "image/png" {
		t.Errorf("Media[0].MimeType = %q, want image/png", r.Media[0].MimeType)
	}
	if !bytes.Equal(r.Media[0].Data, fixturePNG) {
		t.Errorf("Media[0].Data = %q, want the fixture PNG bytes", r.Media[0].Data)
	}
	// The ImageContent has no name of its own, so it gets the deterministic placeholder.
	if r.Media[0].Name != "image-1.png" {
		t.Errorf("Media[0].Name = %q, want image-1.png", r.Media[0].Name)
	}
	// The embedded resource names itself from its URI.
	if r.Media[1].Name != "sprite.png" {
		t.Errorf("Media[1].Name = %q, want sprite.png", r.Media[1].Name)
	}
	if !bytes.Equal(r.Media[1].Data, fixturePNG) {
		t.Errorf("Media[1].Data = %q, want the fixture PNG bytes", r.Media[1].Data)
	}

	// The text keeps the human line AND a placeholder per image.
	if !strings.Contains(r.Text, "drew it") {
		t.Errorf("Text = %q, want it to keep the tool's text line", r.Text)
	}
	if !strings.Contains(r.Text, "[image: ") {
		t.Errorf("Text = %q, want an [image: ...] placeholder", r.Text)
	}
	// THE POINT OF THE CHANGE: no base64 of the image anywhere in the text.
	if strings.Contains(r.Text, base64.StdEncoding.EncodeToString(fixturePNG)) {
		t.Errorf("Text carries base64 image bytes — the regression this change exists to remove: %q", r.Text)
	}
	if strings.Contains(r.Text, `"data":`) {
		t.Errorf("Text carries marshaled image JSON — %q", r.Text)
	}
}

// TestExecuteStillReturnsText proves the compatibility wrapper: existing callers of Execute keep their
// signature and their text, and simply stop receiving base64 blobs.
func TestExecuteStillReturnsText(t *testing.T) {
	m := startManager(t, httpSpec("remote", newHTTPFixture(t)))

	out, err := m.Execute(context.Background(), ToolName("remote", fixtureToolImage), "{}")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(out, "drew it") {
		t.Errorf("Execute = %q, want the text line", out)
	}
	if strings.Contains(out, base64.StdEncoding.EncodeToString(fixturePNG)) {
		t.Errorf("Execute returned base64 image bytes: %q", out)
	}
	if !strings.Contains(out, "image-1.png") {
		t.Errorf("Execute = %q, want the image placeholder", out)
	}
}

// TestRenderResultDoesNotMarshalImages is the pure-function half of AC1: no transport, no server.
func TestRenderResultDoesNotMarshalImages(t *testing.T) {
	res := &mcp.CallToolResult{Content: []mcp.Content{
		&mcp.TextContent{Text: "ok"},
		&mcp.ImageContent{Data: fixturePNG, MIMEType: "image/png"},
	}}
	got := RenderResult(res)
	if !strings.Contains(got, "ok") {
		t.Errorf("RenderResult = %q, want the text", got)
	}
	if strings.Contains(got, base64.StdEncoding.EncodeToString(fixturePNG)) {
		t.Errorf("RenderResult marshaled the image bytes: %q", got)
	}

	rich := RenderRichResult(res)
	if len(rich.Media) != 1 || rich.Media[0].MimeType != "image/png" {
		t.Fatalf("RenderRichResult.Media = %+v, want one image/png", rich.Media)
	}
}

// TestRenderRichResultKeepsNonImageResources covers the boundary of the rule: an embedded resource
// that is NOT an image keeps today's rendering (its Text, else its JSON), so a text resource or a
// resource link is still legible instead of vanishing.
func TestRenderRichResultKeepsNonImageResources(t *testing.T) {
	textRes := &mcp.CallToolResult{Content: []mcp.Content{
		&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///notes.txt", Text: "hello"}},
	}}
	if got := RenderResult(textRes); got != "hello" {
		t.Errorf("a text resource rendered as %q, want hello", got)
	}
	if r := RenderRichResult(textRes); len(r.Media) != 0 {
		t.Errorf("a text resource produced Media %+v, want none", r.Media)
	}

	// A blob on the file allow-list IS media now (task 4/11): a PDF resource is a file artefact.
	pdfRes := &mcp.CallToolResult{Content: []mcp.Content{
		&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{
			URI: "file:///report.pdf", MIMEType: "application/pdf", Blob: []byte("%PDF-1.4 fake"),
		}},
	}}
	richPDF := RenderRichResult(pdfRes)
	if len(richPDF.Media) != 1 || richPDF.Media[0].MimeType != "application/pdf" || richPDF.Media[0].Name != "report.pdf" {
		t.Fatalf("RenderRichResult.Media = %+v, want one named application/pdf", richPDF.Media)
	}
	if got := RenderResult(pdfRes); !strings.Contains(got, "[file: report.pdf (application/pdf,") {
		t.Errorf("RenderResult = %q, want the file placeholder", got)
	}

	// A DISALLOWED blob type is still not media — the old behaviour, kept.
	blobRes := &mcp.CallToolResult{Content: []mcp.Content{
		&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{
			URI: "file:///payload.exe", MIMEType: "application/x-msdownload", Blob: []byte("MZ"),
		}},
	}}
	if r := RenderRichResult(blobRes); len(r.Media) != 0 {
		t.Errorf("a disallowed blob produced Media %+v, want none", r.Media)
	}

	// nil and empty results are safe.
	if got := RenderRichResult(nil); got.Text != "" || len(got.Media) != 0 {
		t.Errorf("RenderRichResult(nil) = %+v, want empty", got)
	}
	if got := RenderResult(nil); got != "" {
		t.Errorf("RenderResult(nil) = %q, want empty", got)
	}
}

// TestRenderRichResultStructuredPlusImages pins the aseprite/pixellab shape: a server that returns
// StructuredContent AND an image must still give up the image (D3: media is extracted even when the
// structured short-circuit supplied the text).
func TestRenderRichResultStructuredPlusImages(t *testing.T) {
	res := &mcp.CallToolResult{
		StructuredContent: map[string]any{"frames": 3},
		Content: []mcp.Content{
			&mcp.ImageContent{Data: fixturePNG, MIMEType: "image/png"},
		},
	}
	r := RenderRichResult(res)
	if len(r.Media) != 1 {
		t.Fatalf("Media len = %d, want 1 alongside StructuredContent", len(r.Media))
	}
	if !strings.Contains(r.Text, `"frames":3`) {
		t.Errorf("Text = %q, want the structured content", r.Text)
	}
	if !strings.Contains(r.Text, "[image: ") {
		t.Errorf("Text = %q, want the image placeholder", r.Text)
	}
}

// TestResourceName covers the URI→file-name rule, including the fragment/query stripping.
func TestResourceName(t *testing.T) {
	cases := map[string]string{
		"file:///tmp/sprite.png":     "sprite.png",
		"file:///tmp/sprite.png#f=2": "sprite.png",
		"https://host/a/b.webp?v=1":  "b.webp",
		`sprite.png`:                 "sprite.png",
		"":                           "",
		"   ":                        "",
		"file:///dir/":               "",
	}
	for in, want := range cases {
		if got := resourceName(in); got != want {
			t.Errorf("resourceName(%q) = %q, want %q", in, got, want)
		}
	}
}

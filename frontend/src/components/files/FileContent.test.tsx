// Rendered-markup contract for the file pane (AC3b/c/d).
//
// No jsdom here: every assertion is a substring of `renderToStaticMarkup`
// output, which is enough to prove WHICH state rendered and how.

import { describe, expect, it } from "vitest";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

// FIRST: the theme store touches `document` at module init (see the shim).
import "@/test/theme-test-dom";

import { HighlightedCode } from "./HighlightedCode";
import { FileContent } from "./FileContent";
import type { FileState } from "./fileViewState";

function render(state: FileState, view?: "auto" | "source" | "preview"): string {
  // HighlightedCode is passed EAGERLY: the production path lazy-loads it, and a
  // synchronous static render only ever sees the Suspense fallback.
  return renderToStaticMarkup(
    createElement(FileContent, { state, codeView: HighlightedCode, ...(view ? { view } : {}) }),
  );
}

function textState(over: Partial<Extract<FileState, { kind: "text" }>> = {}) {
  const base: Extract<FileState, { kind: "text" }> = {
    kind: "text",
    name: "main.go",
    text: "package main\n\nfunc main() {}",
    size: 26,
    returned: 26,
    truncated: false,
    language: "go",
    markdown: false,
  };
  return { ...base, ...over };
}

describe("FileContent — code view (AC3b)", () => {
  it("renders syntax-highlighted spans for a Go file", () => {
    const html = render(textState());
    expect(html).toContain("hljs-keyword");
    expect(html).toContain('data-highlight="go"');
  });

  it("renders highlighted spans for TypeScript and Python", () => {
    const ts = render(textState({ name: "app.ts", text: "const x: number = 1;", language: "typescript" }));
    expect(ts).toContain("hljs-keyword");
    const py = render(textState({ name: "run.py", text: "def f():\n  return 1", language: "python" }));
    expect(py).toContain("hljs-keyword");
  });

  it("falls back to plain text for an unknown extension, without erroring", () => {
    const html = render(textState({ name: "notes.unknownext", text: "raw <b>text</b>", language: null }));
    expect(html).toContain('data-highlight="plain"');
    expect(html).toContain("&lt;b&gt;");
    expect(html).not.toContain("hljs-keyword");
  });
});

describe("FileContent — markdown (AC3c)", () => {
  const md = textState({
    name: "README.md",
    text: "# Title\n\n## Section\n\nSome **bold** prose.",
    language: "markdown",
    markdown: true,
  });

  it("renders parsed markdown, not literal hashes", () => {
    const html = render(md);
    expect(html).toContain("<h1");
    expect(html).toContain("<h2");
    expect(html).toContain("<strong>bold</strong>");
    // The literal marker must be gone from the rendered prose.
    expect(html).not.toContain("# Title");
  });

  it("defaults to Preview and offers a Preview/Source toggle", () => {
    const html = render(md);
    expect(html).toContain('data-md-render="preview"');
    expect(html).toContain('data-md-view="preview"');
    expect(html).toContain('data-md-view="source"');
    // Preview is the active one out of the box.
    expect(/aria-pressed="true"[^>]*data-md-view="preview"|data-md-view="preview"[^>]*aria-pressed="true"/.test(html)).toBe(true);
  });

  it("has no Preview/Source toggle for a non-markdown file", () => {
    const html = render(textState());
    expect(html).not.toContain('data-md-view="preview"');
  });
});

describe("FileContent — pinned panes for the three-pane page (FileView)", () => {
  const md = textState({
    name: "README.md",
    text: "# Title\n\nSome **bold** prose.",
    language: "markdown",
    markdown: true,
  });

  it('view="source" pins the source and drops the toggle', () => {
    const html = render(md, "source");
    // The source is what renders, so the literal marker survives highlighting
    // and the parsed heading does NOT.
    expect(html).toContain('data-md-render="source"');
    expect(html).not.toContain('data-md-render="preview"');
    // One pane cannot offer a toggle it does not own: the toggle would have
    // nowhere to render into.
    expect(html).not.toContain('data-md-view="preview"');
    expect(html).not.toContain('aria-label="Markdown view"');
    expect(html).toContain('data-file-view="source"');
  });

  it('view="preview" pins the rendered markdown', () => {
    const html = render(md, "preview");
    expect(html).toContain('data-md-render="preview"');
    expect(html).toContain("<h1");
    expect(html).toContain("<strong>bold</strong>");
    expect(html).toContain('data-file-view="preview"');
    expect(html).not.toContain('data-md-view="preview"');
  });

  it('view="preview" degrades to ONE muted note, never an alert', () => {
    const cases: FileState[] = [
      textState(), // non-markdown text
      { kind: "binary", name: "logo.png", size: 2048, mediaType: "image/png" },
      { kind: "error", message: "read file failed" },
      { kind: "refused", message: "outside the project directory" },
      { kind: "idle" },
      { kind: "no-project-dir" },
    ];
    for (const state of cases) {
      const html = render(state, "preview");
      expect(html).toContain('data-state="no-preview"');
      expect(html).toContain(`data-preview-of="${state.kind}"`);
      expect(html).toContain('role="status"');
      // The alert belongs to the code pane beside it; repeating it here would
      // announce one failure twice.
      expect(html).not.toContain('role="alert"');
      // ...and no stale file content leaks into the preview pane either.
      expect(html).not.toContain('data-md-render="preview"');
    }
  });

  it("keeps a truncated read announced only in the code pane", () => {
    const truncated = textState({ size: 33_554_432, returned: 2_097_152, truncated: true });
    expect(render(truncated, "source")).toContain('data-state="truncated"');
    expect(render(truncated, "preview")).not.toContain('data-state="truncated"');
  });

  it('defaults to "auto", so both rail hosts keep the toggle', () => {
    const html = render(md);
    expect(html).toContain('data-md-render="preview"');
    expect(html).toContain('data-md-view="source"');
    expect(html).toContain('data-file-view="auto"');
  });
});

describe("FileContent — degraded states (AC3d)", () => {
  it("binary: names the file, size and media type and never renders bytes", () => {
    const html = render({
      kind: "binary",
      name: "logo.png",
      size: 2048,
      mediaType: "image/png",
    });
    expect(html).toContain('data-state="binary"');
    expect(html).toContain("logo.png is a binary file");
    expect(html).toContain("2.0 KiB");
    expect(html).toContain("image/png");
  });

  it("truncated: shows returned vs full on-disk size", () => {
    const html = render(textState({ size: 33_554_432, returned: 2_097_152, truncated: true }));
    expect(html).toContain('data-state="truncated"');
    expect(html).toContain("2.0 MiB");
    expect(html).toContain("32.0 MiB");
  });

  it("no truncated notice when the file was read whole", () => {
    expect(render(textState())).not.toContain('data-state="truncated"');
  });

  it("missing project_dir is its own state, not a generic error", () => {
    const html = render({ kind: "no-project-dir" });
    expect(html).toContain('data-state="no-project-dir"');
    expect(html).toContain("No project directory configured");
    // The remediation is named, which a generic error would not do.
    expect(html).toContain("project directory");
  });

  it("an RPC error renders a role=\"alert\" banner carrying the message", () => {
    const html = render({ kind: "error", message: "read file failed" });
    expect(html).toContain('role="alert"');
    expect(html).toContain('data-state="error"');
    expect(html).toContain("read file failed");
    // ...and it never falls through to an empty pane.
    expect(html).not.toContain("Select a file to view its contents.");
  });

  it("a refusal renders a role=\"alert\" banner naming the containment rule", () => {
    const html = render({ kind: "refused", message: "path is outside the project directory" });
    expect(html).toContain('role="alert"');
    expect(html).toContain("path is outside the project directory");
    expect(html).toContain("limited to this project&#x27;s directory");
  });

  it("a zero-byte file is a visible empty state, not a blank pane", () => {
    const html = render(textState({ text: "", size: 0, returned: 0 }));
    expect(html).toContain('data-state="empty-file"');
    expect(html).toContain("This file is empty.");
    // ...and it is NOT confused with the truncation or error states.
    expect(html).not.toContain('data-state="truncated"');
    expect(html).not.toContain('role="alert"');
  });

  it("idle and loading are announced as states, not as content", () => {
    expect(render({ kind: "idle" })).toContain('data-state="idle"');
    expect(render({ kind: "loading" })).toContain('data-state="loading"');
  });
});

// @vitest-environment jsdom
// Rendered-markup contract for the file pane (AC3b/c/d) + in-file search (AC2).
//
// The original suites assert substrings of `renderToStaticMarkup` output —
// enough to prove WHICH state rendered and how — and run unchanged under
// jsdom. The in-file search suite at the bottom needs a real DOM (focus, key
// events, scrollIntoView) and drives the component through @testing-library/react.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
// ALIASED: this file's original static-markup helper is `function render(state,
// view)` — importing RTL's `render` under the same name would silently shadow it
// and pass FileState objects into RTL's root.
import { cleanup, fireEvent, render as renderInDom, screen } from "@testing-library/react";

// FIRST: the theme store touches `document` at module init (see the shim).
// Under jsdom the shim is a no-op (guarded install); it stays for the
// node-environment siblings that still import it.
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

// ---- in-file search (AC2) ---------------------------------------------------

function findTextState(): Extract<FileState, { kind: "text" }> {
  return textState({
    name: "search.go",
    text: "foo\nbar foo\nfoo",
    size: 16,
    returned: 16,
    language: "go",
  });
}

// jsdom has no scrollIntoView; the pane calls it optionally (D9). Assigning a
// spy lets the AC2 scroll assertions inspect WHICH element was scrolled to
// (mock.contexts) — that is the proof the active mark, not some other node,
// came into view.
const scrollIntoView = vi.fn();

beforeEach(() => {
  scrollIntoView.mockClear();
  (Element.prototype as unknown as { scrollIntoView: unknown }).scrollIntoView = scrollIntoView;
});

afterEach(() => {
  cleanup();
  delete (Element.prototype as unknown as { scrollIntoView?: unknown }).scrollIntoView;
});

function openFindViaKeyboard(): void {
  fireEvent.keyDown(screen.getByTestId("file-content-scroll"), { key: "f", ctrlKey: true });
}

function typeQuery(q: string): void {
  fireEvent.change(screen.getByTestId("find-in-file-input"), { target: { value: q } });
}

function renderFindPane(): HTMLElement {
  const rtl = renderInDom(
    createElement(FileContent, { state: findTextState(), codeView: HighlightedCode }),
  );
  return rtl.container;
}

describe("FileContent — in-file search (AC2)", () => {
  it("shows the Find button for a text state", () => {
    renderFindPane();
    expect(screen.getByTestId("find-in-file-open")).toBeTruthy();
  });

  it("shows no find bar for binary, error or idle states", () => {
    const states: FileState[] = [
      { kind: "binary", name: "logo.png", size: 2048, mediaType: "image/png" },
      { kind: "error", message: "read file failed" },
      { kind: "idle" },
    ];
    for (const state of states) {
      const rtl = renderInDom(
        createElement(FileContent, { state, codeView: HighlightedCode }),
      );
      expect(rtl.queryByTestId("find-in-file-open")).toBeNull();
      expect(rtl.queryByTestId("find-in-file-bar")).toBeNull();
    }
  });

  it('shows no find bar in a pinned "preview" pane', () => {
    const md = textState({
      name: "README.md",
      text: "# Title\n\nfoo",
      language: "markdown",
      markdown: true,
    });
    renderInDom(createElement(FileContent, { state: md, codeView: HighlightedCode, view: "preview" }));
    expect(screen.queryByTestId("find-in-file-open")).toBeNull();
    expect(screen.queryByTestId("find-in-file-bar")).toBeNull();
  });

  it("Ctrl+F opens the bar, typing counts matches and marks them", () => {
    const container = renderFindPane();
    expect(screen.queryByTestId("find-in-file-bar")).toBeNull();
    openFindViaKeyboard();
    expect(screen.getByTestId("find-in-file-bar")).toBeTruthy();
    // The input is focused and selected, so typing replaces any old query.
    expect(document.activeElement).toBe(screen.getByTestId("find-in-file-input"));
    typeQuery("foo");
    expect(screen.getByTestId("find-in-file-count").textContent).toBe("1 / 3");
    // Three marks in the highlighted HTML, exactly one of them active, first.
    expect(container.querySelectorAll("mark[data-find-match]")).toHaveLength(3);
    const active = container.querySelectorAll('[data-find-active="true"]');
    expect(active).toHaveLength(1);
    expect((active[0] as HTMLElement).getAttribute("data-find-match")).toBe("0");
  });

  it("Enter / Shift+Enter cycle the active match with wrap-around and scroll it into view", () => {
    const container = renderFindPane();
    openFindViaKeyboard();
    typeQuery("foo");
    const input = screen.getByTestId("find-in-file-input");
    const activeIndex = (): string | null =>
      container.querySelector('[data-find-active="true"]')?.getAttribute("data-find-match") ?? null;

    fireEvent.keyDown(input, { key: "Enter" });
    expect(activeIndex()).toBe("1");
    expect(screen.getByTestId("find-in-file-count").textContent).toBe("2 / 3");
    fireEvent.keyDown(input, { key: "Enter" });
    expect(activeIndex()).toBe("2");
    // Wrap forward to the first match.
    fireEvent.keyDown(input, { key: "Enter" });
    expect(activeIndex()).toBe("0");
    // Wrap backward.
    fireEvent.keyDown(input, { key: "Enter", shiftKey: true });
    expect(activeIndex()).toBe("2");
    expect(screen.getByTestId("find-in-file-count").textContent).toBe("3 / 3");

    // D9: every navigation scrolled the ACTIVE mark into view — the last call's
    // `this` must be the mark currently marked active, not a stale node.
    expect(scrollIntoView).toHaveBeenCalled();
    const last = scrollIntoView.mock.contexts.at(-1) as HTMLElement | undefined;
    expect(last?.getAttribute("data-find-active")).toBe("true");
    expect(last?.getAttribute("data-find-match")).toBe("2");
  });

  it("opening find from a markdown preview switches the pane to source (D10)", () => {
    const md = textState({
      name: "README.md",
      text: "# Title\n\nfoo\nfoo",
      language: "markdown",
      markdown: true,
    });
    renderInDom(createElement(FileContent, { state: md, codeView: HighlightedCode }));
    expect(document.querySelector('[data-md-render="preview"]')).toBeTruthy();
    openFindViaKeyboard();
    // The pane flipped to source, so the matches are visible.
    expect(document.querySelector('[data-md-render="source"]')).toBeTruthy();
    typeQuery("foo");
    expect(document.querySelectorAll("mark[data-find-match]").length).toBe(2);
    expect(screen.getByTestId("find-in-file-count").textContent).toBe("1 / 2");
  });

  it("Esc closes the bar and removes every mark", () => {
    const container = renderFindPane();
    fireEvent.click(screen.getByTestId("find-in-file-open"));
    typeQuery("foo");
    expect(container.querySelectorAll("mark[data-find-match]").length).toBe(3);
    fireEvent.keyDown(screen.getByTestId("find-in-file-input"), { key: "Escape" });
    expect(container.querySelectorAll("mark").length).toBe(0);
    expect(screen.queryByTestId("find-in-file-bar")).toBeNull();
    expect(screen.getByTestId("find-in-file-open")).toBeTruthy();
  });
});

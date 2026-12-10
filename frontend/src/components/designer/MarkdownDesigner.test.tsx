// @vitest-environment jsdom
// MarkdownDesigner.test.tsx — the split/preview Markdown surface, tested on both halves of its
// contract: the PURE formatter (applyMarkdownFormat, no DOM at all) and the COMPONENT (layout
// toggling, toolbar clicks driving onChange, a live preview, and the empty state).
//
// WHY THE FORMATTER IS TESTED SEPARATELY. Every interesting edge — which line a heading prefixes,
// whether a block insert needs a leading newline, where the caret lands — is decided in a pure
// function, so asserting it there needs no selection semantics and no re-render. The DOM cases
// then only have to prove the wiring: that a click reads the textarea's selection and hands the
// result to onChange.
//
// jsdom DOES implement textarea.setSelectionRange, so the toolbar cases can stage a real
// selection instead of calling the formatter directly — which is what makes them a test of the
// click path rather than of the function again.

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { useState } from "react";

import { applyMarkdownFormat, MarkdownDesigner, MARKDOWN_FORMAT_ACTIONS } from "./MarkdownDesigner";

afterEach(cleanup);

describe("applyMarkdownFormat", () => {
  it("bold wraps the selection and selects the original text", () => {
    const r = applyMarkdownFormat("hello world", 0, 5, "bold");
    expect(r.text).toBe("**hello** world");
    expect(r.selectionStart).toBe(2);
    expect(r.selectionEnd).toBe(7);
  });

  it("italic, inline code and link wrap the selection", () => {
    expect(applyMarkdownFormat("x", 0, 1, "italic")).toMatchObject({
      text: "*x*",
      selectionStart: 1,
      selectionEnd: 2,
    });
    expect(applyMarkdownFormat("x", 0, 1, "inlineCode").text).toBe("`x`");
    const link = applyMarkdownFormat("x", 0, 1, "link");
    expect(link.text).toBe("[x](url)");
    // The caret selects the placeholder URL, so typing next starts on the URL.
    expect(link.text.slice(link.selectionStart, link.selectionEnd)).toBe("url");
  });

  it("inserts a selected placeholder when nothing is selected", () => {
    const r = applyMarkdownFormat("", 0, 0, "bold");
    expect(r.text).toBe("**bold text**");
    expect(r.text.slice(r.selectionStart, r.selectionEnd)).toBe("bold text");
  });

  it("heading prefixes the current line and deepens an existing one", () => {
    // Caret inside the second line: only THAT line is prefixed.
    const r = applyMarkdownFormat("a\nb", 2, 2, "heading");
    expect(r.text).toBe("a\n# b");
    expect(r.selectionStart).toBe(4);

    expect(applyMarkdownFormat("# hello", 2, 7, "heading").text).toBe("## hello");
  });

  it("code block puts a fence on its own lines even mid-line", () => {
    // The caret starts mid-word, so the fence must be pushed onto its own line first.
    const r = applyMarkdownFormat("abcd", 2, 4, "codeBlock");
    expect(r.text).toBe("ab\n```\ncd\n```\n");
    expect(r.text.slice(r.selectionStart, r.selectionEnd)).toBe("cd");
  });

  it("table is inserted after a blank line", () => {
    const r = applyMarkdownFormat("para", 4, 4, "table");
    expect(r.text.startsWith("para\n\n")).toBe(true);
    expect(r.text).toContain("| --- | --- |");
    expect(r.selectionStart).toBe(r.selectionEnd);
  });

  it("exposes the seven toolbar actions in order", () => {
    expect(MARKDOWN_FORMAT_ACTIONS.map((a) => a.label)).toEqual([
      "Heading",
      "Bold",
      "Italic",
      "Link",
      "Inline code",
      "Code block",
      "Table",
    ]);
    expect(MARKDOWN_FORMAT_ACTIONS.map((a) => a.action)).toEqual([
      "heading",
      "bold",
      "italic",
      "link",
      "inlineCode",
      "codeBlock",
      "table",
    ]);
  });
});

/** source — a controlled wrapper: the textarea, the toolbar and the preview all re-render. */
function Harness({ initial, onChange }: { initial: string; onChange: (s: string) => void }) {
  const [source, setSource] = useState(initial);
  return (
    <MarkdownDesigner
      source={source}
      onChange={(next) => {
        onChange(next);
        setSource(next);
      }}
    />
  );
}

function layoutButton(container: HTMLElement, mode: "code" | "split" | "preview") {
  const el = container.querySelector<HTMLButtonElement>(`[data-layout-mode="${mode}"]`);
  if (!el) throw new Error(`no layout button for "${mode}"`);
  return el;
}

function sourceTextarea() {
  const el = screen.getByTestId("designer-markdown-source");
  return el as HTMLTextAreaElement;
}

describe("MarkdownDesigner", () => {
  it("starts in split, and the layout group switches which panes exist", () => {
    const { container } = render(<Harness initial="# hi" onChange={vi.fn()} />);

    // Split: both panes, and only Split is pressed.
    expect(screen.getByTestId("designer-markdown-source")).toBeDefined();
    expect(screen.getByTestId("designer-markdown-preview")).toBeDefined();
    expect(layoutButton(container, "split").getAttribute("aria-pressed")).toBe("true");
    expect(layoutButton(container, "code").getAttribute("aria-pressed")).toBe("false");

    fireEvent.click(layoutButton(container, "code"));
    expect(screen.queryByTestId("designer-markdown-preview")).toBeNull();
    expect(screen.getByTestId("designer-markdown-source")).toBeDefined();

    // Preview: no textarea means no selection to act on, so the toolbar is disabled.
    fireEvent.click(layoutButton(container, "preview"));
    expect(screen.queryByTestId("designer-markdown-source")).toBeNull();
    expect(screen.getByTestId("designer-markdown-preview")).toBeDefined();
    expect(screen.getByTestId("designer-markdown-fmt-bold")).toHaveProperty("disabled", true);

    fireEvent.click(layoutButton(container, "split"));
    expect(screen.getByTestId("designer-markdown-source")).toBeDefined();
    expect(screen.getByTestId("designer-markdown-preview")).toBeDefined();
    expect(screen.getByTestId("designer-markdown-fmt-bold")).toHaveProperty("disabled", false);
  });

  it("a toolbar click wraps the textarea selection and calls onChange", () => {
    const onChange = vi.fn();
    const { container } = render(<Harness initial="hello world" onChange={onChange} />);
    const ta = sourceTextarea();

    ta.setSelectionRange(0, 5);
    fireEvent.click(screen.getByTestId("designer-markdown-fmt-bold"));

    expect(onChange).toHaveBeenCalledWith("**hello** world");
    expect(sourceTextarea().value).toBe("**hello** world");

    // And the caret lands on the text that was bolded, not after the closing `**`.
    fireEvent.click(layoutButton(container, "split"));
    expect(ta.selectionStart).toBe(2);
    expect(ta.selectionEnd).toBe(7);
  });

  it("the Table button inserts a GFM table after the selection", () => {
    const onChange = vi.fn();
    render(<Harness initial="intro" onChange={onChange} />);
    sourceTextarea().setSelectionRange(5, 5);

    fireEvent.click(screen.getByTestId("designer-markdown-fmt-table"));

    expect(onChange).toHaveBeenCalledTimes(1);
    const inserted = onChange.mock.calls[0][0] as string;
    expect(inserted).toContain("| --- | --- |");
    expect(inserted.startsWith("intro\n\n")).toBe(true);
  });

  it("previews live through the shared <Markdown> renderer", () => {
    // BRACES MATTER: a JSX string ATTRIBUTE does not process `\n` escapes, so `initial="a\nb"`
    // would put a literal backslash-n in the source and the preview would render one merged line.
    render(<Harness initial={"# Title\n\nsome **bold**"} onChange={vi.fn()} />);
    const preview = screen.getByTestId("designer-markdown-preview");

    expect(within(preview).getByRole("heading", { level: 1, name: "Title" })).toBeDefined();
    expect(within(preview).getByText("bold").tagName).toBe("STRONG");

    // No debounce: the preview follows the very next change event.
    fireEvent.change(sourceTextarea(), { target: { value: "## Next" } });
    expect(within(screen.getByTestId("designer-markdown-preview")).getByRole("heading", {
      level: 2,
      name: "Next",
    })).toBeDefined();
  });

  it("renders GFM tables in the preview", () => {
    render(
      <Harness
        initial={"| a | b |\n| --- | --- |\n| 1 | 2 |\n"}
        onChange={vi.fn()}
      />,
    );
    const table = within(screen.getByTestId("designer-markdown-preview")).getByRole("table");
    // The header row is `columnheader`, not `cell` — GFM keeps them distinct roles.
    expect(within(table).getAllByRole("columnheader").map((c) => c.textContent)).toEqual([
      "a",
      "b",
    ]);
    expect(within(table).getAllByRole("cell").map((c) => c.textContent)).toEqual(["1", "2"]);
  });

  it("shows an explicit empty state instead of a blank pane", () => {
    const { rerender } = render(<Harness initial="" onChange={vi.fn()} />);
    expect(screen.getByTestId("designer-markdown-empty").textContent).toContain(
      "Empty Markdown file",
    );
    expect(screen.queryByRole("heading")).toBeNull();

    // Whitespace-only counts as empty: it renders as a blank document either way.
    rerender(<Harness initial={"   \n"} onChange={vi.fn()} />);
    expect(screen.getByTestId("designer-markdown-empty").textContent).toContain(
      "Empty Markdown file",
    );
    expect(screen.queryByRole("paragraph")).toBeNull();
  });

  it("shows the empty state in preview layout too, where the source pane is hidden", () => {
    const { container } = render(<Harness initial="  " onChange={vi.fn()} />);
    fireEvent.click(layoutButton(container, "preview"));

    expect(screen.queryByTestId("designer-markdown-source")).toBeNull();
    expect(
      within(screen.getByTestId("designer-markdown-preview")).getByTestId(
        "designer-markdown-empty",
      ).textContent,
    ).toContain("Empty Markdown file");
  });
});

// ---- in-file search (AC3) ---------------------------------------------------

const FIND_SOURCE = "# Title\n\nfoo bar foo\n\nfoo end\n";
// Offsets of the three "foo" occurrences: 9, 17, 22.

describe("MarkdownDesigner — in-file search (AC3)", () => {
  it("Ctrl+F on the pane opens the bar; typing counts matches", () => {
    render(<Harness initial={FIND_SOURCE} onChange={vi.fn()} />);
    fireEvent.keyDown(screen.getByTestId("markdown-designer"), { key: "f", ctrlKey: true });
    expect(screen.getByTestId("find-in-file-bar")).toBeTruthy();
    fireEvent.change(screen.getByTestId("find-in-file-input"), { target: { value: "foo" } });
    expect(screen.getByTestId("find-in-file-count").textContent).toBe("1 / 3");
  });

  it("Enter selects the next match in the textarea; Shift+Enter wraps backward", () => {
    render(<Harness initial={FIND_SOURCE} onChange={vi.fn()} />);
    fireEvent.click(screen.getByTestId("find-in-file-open"));
    fireEvent.change(screen.getByTestId("find-in-file-input"), { target: { value: "foo" } });
    const ta = sourceTextarea();
    // First match (index 0) is active on query landing: "foo" at [9,12).
    expect(ta.selectionStart).toBe(9);
    expect(ta.selectionEnd).toBe(12);
    const input = screen.getByTestId("find-in-file-input");
    // Next -> second match at [17,20), then the third at [22,25).
    fireEvent.keyDown(input, { key: "Enter" });
    expect(ta.selectionStart).toBe(17);
    expect(ta.selectionEnd).toBe(20);
    fireEvent.keyDown(input, { key: "Enter" });
    expect(ta.selectionStart).toBe(22);
    expect(ta.selectionEnd).toBe(25);
    // Wrap forward: Next from the LAST lands on the FIRST.
    fireEvent.keyDown(input, { key: "Enter" });
    expect(ta.selectionStart).toBe(9);
    expect(ta.selectionEnd).toBe(12);
    // Wrap backward: Shift+Enter from the FIRST lands on the LAST.
    fireEvent.keyDown(input, { key: "Enter", shiftKey: true });
    expect(ta.selectionStart).toBe(22);
    // Backward one step at a time: last -> middle -> first.
    fireEvent.keyDown(input, { key: "Enter", shiftKey: true });
    expect(ta.selectionStart).toBe(17);
    fireEvent.keyDown(input, { key: "Enter", shiftKey: true });
    expect(ta.selectionStart).toBe(9);
  });

  it("opening find from the preview layout switches to split (textarea visible)", () => {
    render(<Harness initial={FIND_SOURCE} onChange={vi.fn()} />);
    // Switch to preview-only first.
    fireEvent.click(layoutButton(screen.getByTestId("markdown-designer"), "preview"));
    expect(screen.queryByTestId("designer-markdown-source")).toBeNull();
    fireEvent.click(screen.getByTestId("find-in-file-open"));
    // The pane flipped to split, so the textarea (and its selection) exists.
    expect(sourceTextarea()).toBeTruthy();
  });

  it("Esc closes the bar and the Find button returns", () => {
    render(<Harness initial={FIND_SOURCE} onChange={vi.fn()} />);
    fireEvent.click(screen.getByTestId("find-in-file-open"));
    fireEvent.keyDown(screen.getByTestId("find-in-file-input"), { key: "Escape" });
    expect(screen.queryByTestId("find-in-file-bar")).toBeNull();
    expect(screen.getByTestId("find-in-file-open")).toBeTruthy();
  });
});

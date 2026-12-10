// MarkdownDesigner — live split/preview Markdown editing inside the Designer.
//
// WHY THERE IS NO SANDBOX AND NO DEBOUNCE HERE. HtmlDesigner previews through an
// `<iframe srcdoc>`, so it needs a sandbox (a previewed document must not reach back
// into this one) and a debounce (rebuilding the iframe on every keystroke restarts
// its scripts). This surface previews through the same <Markdown> renderer the chat
// uses, which renders react-markdown with GFM and NO raw-HTML plugin — there is no
// script surface to sandbox, and no per-keystroke teardown to debounce away. "Live"
// therefore means literally live: every keystroke re-renders the preview.
//
// THREE-CLIENT CHECK. The Designer is a web-SPA surface. The desktop app wraps the
// same SPA and inherits this editor unchanged; the TUI has no Designer, so a
// graphical split/preview editor deliberately has no TUI analogue there.
//
// Wiring (DesignerCanvas rendering this component for `kind === "markdown"`) lives
// in a separate task; this file is the surface only.

import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";

import { Markdown } from "@/components/markdown";
import { cn } from "@/lib/utils";

import { FindInFileBar } from "../files/FindInFileBar";
import { findTextMatches, textareaScrollTopFor } from "../files/findInFile";
import { useFindInFile } from "../files/useFindInFile";

export type MarkdownLayout = "code" | "split" | "preview";

/** Every action the formatting toolbar can perform. */
export type MarkdownFormatAction =
  | "heading"
  | "bold"
  | "italic"
  | "link"
  | "inlineCode"
  | "codeBlock"
  | "table";

/** The result of a formatting edit: the new source plus where the caret should land. */
export interface MarkdownFormatResult {
  text: string;
  selectionStart: number;
  selectionEnd: number;
}

/** Toolbar order and labels, so the UI and its tests agree on both. */
export const MARKDOWN_FORMAT_ACTIONS: { action: MarkdownFormatAction; label: string }[] = [
  { action: "heading", label: "Heading" },
  { action: "bold", label: "Bold" },
  { action: "italic", label: "Italic" },
  { action: "link", label: "Link" },
  { action: "inlineCode", label: "Inline code" },
  { action: "codeBlock", label: "Code block" },
  { action: "table", label: "Table" },
];

function clampToSource(text: string, index: number): number {
  if (!Number.isFinite(index)) return 0;
  return Math.min(Math.max(Math.trunc(index), 0), text.length);
}

/**
 * wrapSelection — puts `before`/`after` around the selection.
 *
 * With NO selection it inserts the placeholder and selects it, so the next keystroke
 * types over the placeholder instead of landing after it (a bare `****` the author
 * has to clean up is the failure mode this avoids).
 */
function wrapSelection(
  text: string,
  start: number,
  end: number,
  before: string,
  after: string,
  placeholder: string,
): MarkdownFormatResult {
  const at = clampToSource(text, start);
  const to = clampToSource(text, end);
  if (at === to) {
    const inner = before + placeholder + after;
    const selStart = at + before.length;
    return {
      text: text.slice(0, at) + inner + text.slice(at),
      selectionStart: selStart,
      selectionEnd: selStart + placeholder.length,
    };
  }
  const selected = text.slice(at, to);
  return {
    text: text.slice(0, at) + before + selected + after + text.slice(to),
    selectionStart: at + before.length,
    selectionEnd: at + before.length + selected.length,
  };
}

/** blockLead — the newlines that make a block-level insert start on its own line. */
function blockLead(text: string, at: number): string {
  if (at <= 0) return "";
  if (text.slice(at - 2) === "\n\n") return "";
  if (text[at - 1] === "\n") return "\n";
  return "\n\n";
}

/**
 * applyMarkdownFormat — the pure edit behind every toolbar button.
 *
 * It is exported and DOM-free on purpose: the whole formatting contract is decided
 * here and unit-testable, so the component only has to read a selection and report a
 * new one back. Offsets are clamped to the source, because a caller can hand in a
 * stale selection range from before the last edit.
 */
export function applyMarkdownFormat(
  text: string,
  start: number,
  end: number,
  action: MarkdownFormatAction,
): MarkdownFormatResult {
  const at = clampToSource(text, start);
  const to = clampToSource(text, end);

  switch (action) {
    case "bold":
      return wrapSelection(text, at, to, "**", "**", "bold text");
    case "italic":
      return wrapSelection(text, at, to, "*", "*", "italic text");
    case "inlineCode":
      return wrapSelection(text, at, to, "`", "`", "code");

    case "link": {
      // `[sel](url)` with the `url` itself selected, so typing starts on the URL.
      if (at === to) {
        const prefix = "[link text](";
        const urlAt = at + prefix.length;
        return {
          text: text.slice(0, at) + prefix + "url)" + text.slice(at),
          selectionStart: urlAt,
          selectionEnd: urlAt + "url".length,
        };
      }
      const selected = text.slice(at, to);
      const urlAt = at + 1 + selected.length + 2; // "[" + sel + "]("
      return {
        text: text.slice(0, at) + `[${selected}](url)` + text.slice(to),
        selectionStart: urlAt,
        selectionEnd: urlAt + "url".length,
      };
    }

    case "heading": {
      const lineStart = text.lastIndexOf("\n", at - 1) + 1;
      const lineEnd = (() => {
        const nl = text.indexOf("\n", to);
        return nl === -1 ? text.length : nl;
      })();
      // Nothing on the line and nothing selected: drop a whole heading in.
      if (at === to && text.slice(lineStart, lineEnd).trim() === "") {
        const placeholder = "Heading";
        return {
          text: text.slice(0, at) + "# " + placeholder + text.slice(at),
          selectionStart: at + 2,
          selectionEnd: at + 2 + placeholder.length,
        };
      }
      const marked = /^(#{1,6})[ \t]+/.exec(text.slice(lineStart, lineEnd));
      if (marked) {
        // Already a heading: deepen it, but never past h6.
        if (marked[1].length >= 6) return { text, selectionStart: at, selectionEnd: to };
        return {
          text: text.slice(0, lineStart) + "#" + text.slice(lineStart),
          selectionStart: at + 1,
          selectionEnd: to + 1,
        };
      }
      return {
        text: text.slice(0, lineStart) + "# " + text.slice(lineStart),
        selectionStart: at + 2,
        selectionEnd: to + 2,
      };
    }

    case "codeBlock": {
      const lead = at > 0 && text[at - 1] !== "\n" ? "\n" : "";
      const inner = at === to ? "code" : text.slice(at, to);
      const open = "```\n";
      const block = open + inner + "\n```\n";
      const selStart = at + lead.length + open.length;
      return {
        text: text.slice(0, at) + lead + block + text.slice(to),
        selectionStart: selStart,
        selectionEnd: selStart + inner.length,
      };
    }

    case "table": {
      // The selection is KEPT, not replaced: a table is inserted after it.
      const lead = blockLead(text, to);
      const block = "| Column 1 | Column 2 |\n| --- | --- |\n| Cell | Cell |\n";
      const caret = to + lead.length + block.length;
      return {
        text: text.slice(0, to) + lead + block + text.slice(to),
        selectionStart: caret,
        selectionEnd: caret,
      };
    }
  }
}

export interface MarkdownDesignerProps {
  /** The document's Markdown source. */
  source: string;
  onChange: (source: string) => void;
  className?: string;
}

/**
 * MarkdownDesigner — a `Code | Split | Preview` Markdown editor with a formatting toolbar.
 *
 * The selection is the reason for the refs: a toolbar `<button>` normally takes focus on
 * mousedown, which collapses the textarea's selection before `click` can read it. So the
 * buttons `preventDefault()` their mousedown (focus stays in the textarea) and the edit
 * runs on click, reading `selectionStart/End` from the ref. The new range cannot be applied
 * in the same tick — the textarea is controlled, so it re-renders with the parent's new
 * source first — hence `pendingSelection` + a layout effect keyed on `source`.
 */
export function MarkdownDesigner({ source, onChange, className }: MarkdownDesignerProps) {
  const [layout, setLayout] = useState<MarkdownLayout>("split");
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const pendingSelection = useRef<{ start: number; end: number } | null>(null);

  // In-file search (AC3): match on the raw source, then select + scroll to the
  // active match in the textarea. The bar keeps focus while cycling (Enter /
  // Shift+Enter); closing it hands focus back to the textarea with the last match
  // still selected.
  const search = useCallback((q: string, cs: boolean) => findTextMatches(source, q, cs), [source]);
  const find = useFindInFile(search);

  useEffect(() => {
    // Matches only make sense in the source pane: if only the preview is showing,
    // open the split so the textarea (and its selection) is visible.
    if (find.open && layout === "preview") setLayout("split");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [find.open]);

  useEffect(() => {
    if (!find.open) return;
    const m = find.activeMatch;
    const node = textareaRef.current;
    if (!m || !node) return;
    node.setSelectionRange(m.start, m.end);
    const lineHeight = parseFloat(window.getComputedStyle(node).lineHeight) || 16;
    node.scrollTop = textareaScrollTopFor(source, m.start, lineHeight, node.clientHeight);
  }, [find.open, find.active, find.matches, find.activeMatch, source]);

  useLayoutEffect(() => {
    const pending = pendingSelection.current;
    const node = textareaRef.current;
    if (!pending || !node) return;
    pendingSelection.current = null;
    node.focus();
    node.setSelectionRange(pending.start, pending.end);
  }, [source]);

  const format = (action: MarkdownFormatAction) => {
    const node = textareaRef.current;
    const start = node ? node.selectionStart : source.length;
    const end = node ? node.selectionEnd : source.length;
    const next = applyMarkdownFormat(source, start, end, action);
    if (next.text === source) return;
    pendingSelection.current = { start: next.selectionStart, end: next.selectionEnd };
    onChange(next.text);
  };

  return (
    <div
      data-testid="markdown-designer"
      className={cn("flex h-full min-h-0 flex-col", className)}
      onKeyDown={(e) => {
        find.onPaneKeyDown(e);
      }}
    >
      <div className="flex shrink-0 flex-wrap items-center gap-1 border-b border-border/60 px-2 py-1">
        <div className="flex flex-wrap items-center gap-1" role="toolbar" aria-label="Markdown formatting">
          {MARKDOWN_FORMAT_ACTIONS.map(({ action, label }) => (
            <button
              key={action}
              type="button"
              aria-label={label}
              title={label}
              data-testid={`designer-markdown-fmt-${action}`}
              disabled={layout === "preview"}
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => format(action)}
              className="rounded px-2 py-0.5 text-[10px] text-muted-foreground transition hover:text-foreground disabled:cursor-not-allowed disabled:opacity-40 disabled:hover:text-muted-foreground"
            >
              {label}
            </button>
          ))}
        </div>
        <FindInFileBar find={find} onClose={() => textareaRef.current?.focus()} />
        <div className="ml-auto flex items-center gap-1" role="group" aria-label="Layout">
          {(["code", "split", "preview"] as const).map((l) => (
            <button
              key={l}
              type="button"
              onClick={() => setLayout(l)}
              aria-pressed={layout === l}
              data-layout-mode={l}
              className={cn(
                "rounded px-2 py-0.5 text-[10px] capitalize transition",
                layout === l
                  ? "bg-accent text-accent-foreground"
                  : "text-muted-foreground hover:text-foreground",
              )}
            >
              {l}
            </button>
          ))}
        </div>
      </div>

      <div className="flex min-h-0 flex-1">
        {layout !== "preview" && (
          <div
            className={cn(
              "flex min-h-0 min-w-0 flex-col",
              layout === "split" ? "w-1/2 border-r border-border/60" : "w-full",
            )}
          >
            <textarea
              ref={textareaRef}
              value={source}
              onChange={(e) => onChange(e.target.value)}
              spellCheck={false}
              aria-label="Markdown source"
              data-testid="designer-markdown-source"
              className="min-h-0 w-full flex-1 resize-none bg-background p-2 font-mono text-[11px] leading-relaxed outline-none"
            />
          </div>
        )}
        {layout !== "code" && (
          <div
            data-testid="designer-markdown-preview"
            className="min-h-0 min-w-0 flex-1 overflow-auto bg-muted/30 p-4"
          >
            {source.trim() ? (
              <Markdown>{source}</Markdown>
            ) : (
              <div
                data-testid="designer-markdown-empty"
                className="flex h-full items-center justify-center text-[11px] text-muted-foreground"
              >
                Empty Markdown file
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
}

export default MarkdownDesigner;

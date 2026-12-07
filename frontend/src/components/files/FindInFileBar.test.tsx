// @vitest-environment jsdom
// FindInFileBar (AC1) + the pure core behind it.
//
// TWO LAYERS, ONE FILE:
// - the PURE helpers in ./findInFile (matching, wrap-around, count labels,
//   HTML marking, segment splitting) are unit-tested directly — no DOM;
// - the BAR is driven through a tiny harness pane that wires useFindInFile
//   exactly like the real surfaces do (onKeyDown -> find.onPaneKeyDown), so
//   click-to-open, Ctrl/Cmd+F, Enter/Shift+Enter cycling, the case toggle and
//   Esc-to-close are all exercised the way users hit them.

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { useCallback } from "react";

import { FindInFileBar } from "./FindInFileBar";
import { useFindInFile } from "./useFindInFile";
import {
  cycleIndex,
  findCellMatches,
  findCountLabel,
  findTextMatches,
  markMatchesInHtml,
  splitByMatches,
  textareaScrollTopFor,
} from "./findInFile";

afterEach(cleanup);

// ---- pure core -------------------------------------------------------------

describe("findTextMatches", () => {
  it("finds every literal occurrence, case-insensitively by default", () => {
    const m = findTextMatches("foo Foo foo", "foo", false);
    expect(m).toHaveLength(3);
    expect(m[0]).toEqual({ start: 0, end: 3 });
    expect(m[1]).toEqual({ start: 4, end: 7 });
    expect(m[2]).toEqual({ start: 8, end: 11 });
  });

  it("honours the case-sensitive flag", () => {
    expect(findTextMatches("foo Foo foo", "foo", true)).toHaveLength(2);
    expect(findTextMatches("Foo FOO", "foo", true)).toHaveLength(0);
  });

  it("an empty query matches nothing", () => {
    expect(findTextMatches("anything", "", false)).toEqual([]);
  });

  it("never counts overlapping matches", () => {
    // "aaaa" contains "aa" three times if overlaps counted; two if they do not.
    expect(findTextMatches("aaaa", "aa", false)).toHaveLength(2);
    expect(findTextMatches("aaaa", "aa", false)).toEqual([
      { start: 0, end: 2 },
      { start: 2, end: 4 },
    ]);
  });

  it("caps runaway matches at MAX_FIND_MATCHES", () => {
    const text = "a".repeat(50_000);
    expect(findTextMatches(text, "a", false)).toHaveLength(10_000);
  });
});

describe("cycleIndex", () => {
  it("wraps forward and backward", () => {
    expect(cycleIndex(2, 3, 1)).toBe(0);
    expect(cycleIndex(0, 3, 1)).toBe(1);
    expect(cycleIndex(0, 3, -1)).toBe(2);
    expect(cycleIndex(2, 3, -1)).toBe(1);
  });

  it("has no answer when there is nothing to cycle", () => {
    expect(cycleIndex(-1, 0, 1)).toBe(-1);
    expect(cycleIndex(5, 0, -1)).toBe(-1);
  });

  it("lands on an end match when nothing is active yet", () => {
    expect(cycleIndex(-1, 3, 1)).toBe(0);
    expect(cycleIndex(-1, 3, -1)).toBe(2);
  });
});

describe("findCountLabel", () => {
  it("shows N / M with the active match 1-based", () => {
    expect(findCountLabel(0, 3, "foo")).toBe("1 / 3");
    expect(findCountLabel(2, 3, "foo")).toBe("3 / 3");
  });

  it("shows 0 / 0 for a non-empty query with no matches", () => {
    expect(findCountLabel(-1, 0, "nope")).toBe("0 / 0");
  });

  it("shows nothing while the query is empty", () => {
    expect(findCountLabel(0, 0, "")).toBe("");
  });

  it("flags a capped total", () => {
    expect(findCountLabel(0, 10_000, "a")).toBe("1 / 10000+");
  });
});

describe("splitByMatches", () => {
  it("splits text into plain and matched segments", () => {
    const segs = splitByMatches("foo bar foo", [
      { start: 0, end: 3 },
      { start: 8, end: 11 },
    ]);
    expect(segs).toEqual([
      { text: "foo", match: 0 },
      { text: " bar ", match: null },
      { text: "foo", match: 1 },
    ]);
  });

  it("returns the whole text as one plain segment with no matches", () => {
    expect(splitByMatches("plain", [])).toEqual([{ text: "plain", match: null }]);
  });
});

describe("markMatchesInHtml", () => {
  it("returns the html untouched with no matches", () => {
    const html = '<span class="k">foo</span>';
    expect(markMatchesInHtml(html, [], 0)).toBe(html);
  });

  it("marks a match that spans an entity, and marks the active one", () => {
    // Raw text "foo &foo": hljs renders it as <span class="k">foo</span> &amp;foo
    // (the entity &amp; counts as ONE text character).
    const html = '<span class="k">foo</span> &amp;foo';
    const out = markMatchesInHtml(html, [{ start: 0, end: 3 }, { start: 4, end: 8 }], 1);
    // Well-formed: every mark opened is closed.
    const opens = (out.match(/<mark /g) ?? []).length;
    const closes = (out.match(/<\/mark>/g) ?? []).length;
    expect(opens).toBe(closes);
    expect(opens).toBe(2);
    // First match inside the span, second spanning the entity.
    expect(out).toContain('<span class="k"><mark data-find-match="0"');
    expect(out).toContain(">foo</mark></span>");
    // The active match (index 1) carries data-find-active.
    expect(out).toContain('data-find-match="1" data-find-active="true"');
    expect(out).toContain("&amp;foo</mark>");
  });

  it("splits a match crossing a tag into two marks with the same index", () => {
    // Raw text "abcd" rendered as <span>ab</span>cd.
    const out = markMatchesInHtml("<span>ab</span>cd", [{ start: 0, end: 4 }], 0);
    expect(out).toBe(
      '<span><mark data-find-match="0" data-find-active="true"' +
        ' class="find-match-active rounded-sm bg-orange-400/70 text-inherit">ab</mark></span>' +
        '<mark data-find-match="0" data-find-active="true"' +
        ' class="find-match-active rounded-sm bg-orange-400/70 text-inherit">cd</mark>',
    );
  });

  it("does not emit an empty mark pair when a match ends at a tag", () => {
    // "foo" ends exactly where </span> begins: close, then DON'T reopen.
    const out = markMatchesInHtml("<span>foo</span>!", [{ start: 0, end: 3 }], 0);
    expect(out).toBe('<span><mark data-find-match="0" data-find-active="true"' +
      ' class="find-match-active rounded-sm bg-orange-400/70 text-inherit">foo</mark></span>!');
    expect(out).not.toContain("</mark></mark>");
  });

  it("handles adjacent matches without nesting", () => {
    // {0,3} and {3,6} back to back in plain text.
    const out = markMatchesInHtml("abcdef", [{ start: 0, end: 3 }, { start: 3, end: 6 }], 0);
    expect(out).toContain(">abc</mark><mark data-find-match=\"1\"");
    const opens = (out.match(/<mark /g) ?? []).length;
    const closes = (out.match(/<\/mark>/g) ?? []).length;
    expect(opens).toBe(2);
    expect(closes).toBe(2);
  });
});

describe("findCellMatches", () => {
  const rows = [["a", "b"], ["foo", "x"], ["y", "foo"]];

  it("searches cells in the given display order", () => {
    const m = findCellMatches(rows, [0, 1, 2], 2, "foo", false);
    expect(m).toEqual([
      { r: 1, c: 0 },
      { r: 2, c: 1 },
    ]);
  });

  it("follows a filtered/sorted row order, not the source order", () => {
    const m = findCellMatches(rows, [2, 1], 2, "foo", false);
    expect(m).toEqual([
      { r: 2, c: 1 },
      { r: 1, c: 0 },
    ]);
  });

  it("an empty query matches nothing", () => {
    expect(findCellMatches(rows, [0, 1, 2], 2, "", false)).toEqual([]);
  });
});

describe("textareaScrollTopFor", () => {
  it("centres the match's line and never scrolls negative", () => {
    const text = "l0\nl1\nl2\nl3\nl4";
    // Line 0 (offset 0): 0*16 - 200/2 < 0 -> clamped to 0.
    expect(textareaScrollTopFor(text, 0, 16, 200)).toBe(0);
    // Line 3 starts at offset 9 ("l0\nl1\nl2\n" = 9 chars): 3*16 - 100 = -28 -> 0.
    expect(textareaScrollTopFor(text, 9, 16, 200)).toBe(0);
    // Line 4 starts at offset 12: 4*16 - 100 = -36 -> 0... use a taller pane:
    expect(textareaScrollTopFor(text, 12, 16, 40)).toBe(4 * 16 - 20);
  });
});

// ---- the bar ----------------------------------------------------------------

function Harness({ text }: { text: string }) {
  const search = useCallback((q: string, cs: boolean) => findTextMatches(text, q, cs), [text]);
  const find = useFindInFile(search);
  return (
    <div
      onKeyDown={(e) => {
        find.onPaneKeyDown(e);
      }}
      tabIndex={0}
      data-testid="pane"
    >
      <FindInFileBar find={find} />
    </div>
  );
}

function openBar() {
  fireEvent.click(screen.getByTestId("find-in-file-open"));
}

function typeQuery(q: string) {
  fireEvent.change(screen.getByTestId("find-in-file-input"), { target: { value: q } });
}

function count() {
  return screen.getByTestId("find-in-file-count").textContent;
}

describe("FindInFileBar — opening", () => {
  it("shows a clickable Find button when closed, and the bar on click", () => {
    render(<Harness text="foo bar foo" />);
    expect(screen.queryByTestId("find-in-file-bar")).toBeNull();
    fireEvent.click(screen.getByTestId("find-in-file-open"));
    expect(screen.getByTestId("find-in-file-bar")).toBeTruthy();
  });

  it("focuses the input when the bar opens", () => {
    render(<Harness text="foo" />);
    openBar();
    expect(document.activeElement).toBe(screen.getByTestId("find-in-file-input"));
  });

  it("Ctrl+F on the pane opens the bar", () => {
    render(<Harness text="foo" />);
    fireEvent.keyDown(screen.getByTestId("pane"), { key: "f", ctrlKey: true });
    expect(screen.getByTestId("find-in-file-bar")).toBeTruthy();
    expect(document.activeElement).toBe(screen.getByTestId("find-in-file-input"));
  });

  it("Cmd+F on the pane opens the bar", () => {
    render(<Harness text="foo" />);
    fireEvent.keyDown(screen.getByTestId("pane"), { key: "f", metaKey: true });
    expect(screen.getByTestId("find-in-file-bar")).toBeTruthy();
  });

  it("Ctrl+F on the INPUT of the bar does not re-trigger or break", () => {
    render(<Harness text="foo" />);
    openBar();
    // The bar's handler stops propagation, so the pane handler never sees it.
    fireEvent.keyDown(screen.getByTestId("find-in-file-input"), { key: "f", ctrlKey: true });
    expect(screen.getByTestId("find-in-file-bar")).toBeTruthy();
  });
});

describe("FindInFileBar — counting and cycling", () => {
  const TEXT = "foo bar foo baz foo";

  it("counts matches as the query is typed", () => {
    render(<Harness text={TEXT} />);
    openBar();
    expect(count()).toBe("");
    typeQuery("foo");
    expect(count()).toBe("1 / 3");
  });

  it("Enter cycles Next with wrap-around; Shift+Enter cycles Prev", () => {
    render(<Harness text={TEXT} />);
    openBar();
    typeQuery("foo");
    const input = screen.getByTestId("find-in-file-input");
    fireEvent.keyDown(input, { key: "Enter" });
    expect(count()).toBe("2 / 3");
    fireEvent.keyDown(input, { key: "Enter" });
    expect(count()).toBe("3 / 3");
    // Wrap forward.
    fireEvent.keyDown(input, { key: "Enter" });
    expect(count()).toBe("1 / 3");
    // Wrap backward.
    fireEvent.keyDown(input, { key: "Enter", shiftKey: true });
    expect(count()).toBe("3 / 3");
  });

  it("the Prev/Next BUTTONS cycle the same way", () => {
    render(<Harness text={TEXT} />);
    openBar();
    typeQuery("foo");
    fireEvent.click(screen.getByTestId("find-in-file-next"));
    expect(count()).toBe("2 / 3");
    fireEvent.click(screen.getByTestId("find-in-file-prev"));
    expect(count()).toBe("1 / 3");
    fireEvent.click(screen.getByTestId("find-in-file-prev"));
    expect(count()).toBe("3 / 3");
  });

  it("the case toggle narrows the match set", () => {
    render(<Harness text="Foo foo" />);
    openBar();
    typeQuery("foo");
    expect(count()).toBe("1 / 2");
    fireEvent.click(screen.getByTestId("find-in-file-case"));
    expect(count()).toBe("1 / 1");
    expect(screen.getByTestId("find-in-file-case").getAttribute("aria-pressed")).toBe("true");
    // Toggling back restores the count and resets the active index.
    fireEvent.click(screen.getByTestId("find-in-file-case"));
    expect(count()).toBe("1 / 2");
  });

  it("a query with no matches shows 0 / 0 and disables Prev/Next", () => {
    render(<Harness text="foo bar" />);
    openBar();
    typeQuery("nope");
    expect(count()).toBe("0 / 0");
    expect(screen.getByTestId("find-in-file-next")).toHaveProperty("disabled", true);
    expect(screen.getByTestId("find-in-file-prev")).toHaveProperty("disabled", true);
  });
});

describe("FindInFileBar — closing", () => {
  it("Esc closes the bar and brings the Find button back", () => {
    render(<Harness text="foo bar foo" />);
    openBar();
    typeQuery("foo");
    fireEvent.keyDown(screen.getByTestId("find-in-file-input"), { key: "Escape" });
    expect(screen.queryByTestId("find-in-file-bar")).toBeNull();
    expect(screen.getByTestId("find-in-file-open")).toBeTruthy();
  });

  it("the close button closes the bar too", () => {
    render(<Harness text="foo" />);
    openBar();
    fireEvent.click(screen.getByTestId("find-in-file-close"));
    expect(screen.queryByTestId("find-in-file-bar")).toBeNull();
  });

  it("Esc in the bar never reaches the pane handler", () => {
    const paneSeen = vi.fn();
    function Guard() {
      const search = useCallback((q: string, cs: boolean) => findTextMatches("foo", q, cs), []);
      const find = useFindInFile(search);
      return (
        <div
          data-testid="guard-pane"
          onKeyDown={(e) => {
            paneSeen(e.key);
            find.onPaneKeyDown(e);
          }}
        >
          <FindInFileBar find={find} />
        </div>
      );
    }
    render(<Guard />);
    fireEvent.click(screen.getByTestId("find-in-file-open"));
    fireEvent.keyDown(screen.getByTestId("find-in-file-input"), { key: "Escape" });
    expect(paneSeen).not.toHaveBeenCalled();
  });
});

describe("FindInFileBar — reopening keeps the query", () => {
  it("reopens with the previous query and counts again", () => {
    render(<Harness text="foo bar foo" />);
    openBar();
    typeQuery("foo");
    expect(count()).toBe("1 / 2");
    fireEvent.keyDown(screen.getByTestId("find-in-file-input"), { key: "Escape" });
    openBar();
    expect(screen.getByTestId("find-in-file-input")).toHaveProperty("value", "foo");
    expect(count()).toBe("1 / 2");
  });
});

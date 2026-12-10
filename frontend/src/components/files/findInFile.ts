// findInFile — the pure core of in-file search.
//
// ZERO DEPS: no React, no highlight.js. Every function here is unit-testable in
// isolation and safe to import from FileContent without pulling hljs into the
// main entry chunk (see FileContent.tsx header). The React controller lives in
// ./useFindInFile; the presentational bar lives in ./FindInFileBar.
//
// THREE-CLIENT CHECK (D14). The web SPA implements in-file search; the desktop
// app wraps the same SPA and inherits it unchanged; the TUI has no in-file
// find in this item (deliberate exclusion — AC scope is the React components).

/** A [start, end) offset pair into the raw text. */
export interface TextMatch {
  start: number;
  end: number;
}

/** A cell coordinate in a table grid (source row index + column index). */
export interface CellMatch {
  r: number;
  c: number;
}

/**
 * Cap on matches per search. A huge file with a single-character query would
 * otherwise produce a list long enough to make the bar sluggish; the count
 * label shows `10000+` when the cap is hit (D6).
 */
export const MAX_FIND_MATCHES = 10000;

/** Class strings applied to matched (non-active) marks. Literal so Tailwind sees them. */
export const FIND_MATCH_CLASS = "find-match rounded-sm bg-yellow-300/50 text-inherit";

/** Class strings applied to the currently active match. */
export const FIND_ACTIVE_CLASS = "find-match-active rounded-sm bg-orange-400/70 text-inherit";

/**
 * findTextMatches — literal substring search over `text`.
 *
 * - Empty query returns [] (D6).
 * - Case-insensitive by default; `caseSensitive` makes the comparison exact.
 * - Overlapping matches are NOT counted: the scan advances by needle.length
 *   after each hit, so "aaaa" with "aa" yields 2, not 3.
 * - Stops at MAX_FIND_MATCHES.
 */
export function findTextMatches(
  text: string,
  query: string,
  caseSensitive: boolean,
): TextMatch[] {
  if (query === "") return [];
  const haystack = caseSensitive ? text : text.toLowerCase();
  const needle = caseSensitive ? query : query.toLowerCase();
  const needleLen = needle.length;
  const out: TextMatch[] = [];
  let from = 0;
  while (out.length < MAX_FIND_MATCHES) {
    const at = haystack.indexOf(needle, from);
    if (at === -1) break;
    out.push({ start: at, end: at + needleLen });
    from = at + needleLen;
  }
  return out;
}

/**
 * cycleIndex — wrap-around navigation over [0, total).
 *
 * - total <= 0 ⇒ -1 (no matches).
 * - current < 0 (no active match yet) ⇒ 0 for next, total-1 for prev.
 * - Otherwise the usual modular cycle.
 */
export function cycleIndex(current: number, total: number, dir: 1 | -1): number {
  if (total <= 0) return -1;
  if (current < 0) return dir === 1 ? 0 : total - 1;
  return ((current + dir) % total + total) % total;
}

/**
 * findCountLabel — the `N / M` string shown in the bar (D5).
 *
 * - Empty query ⇒ "" (nothing to count yet).
 * - Non-empty query with zero matches ⇒ "0 / 0".
 * - Capped at MAX_FIND_MATCHES ⇒ the total is shown as "10000+".
 */
export function findCountLabel(active: number, total: number, query: string): string {
  if (query === "") return "";
  if (total === 0) return "0 / 0";
  const totalLabel = total >= MAX_FIND_MATCHES ? `${MAX_FIND_MATCHES}+` : String(total);
  return `${active + 1} / ${totalLabel}`;
}

/** A segment of text: either plain, or a matched run with its index. */
export interface TextSegment {
  text: string;
  /** The match index when this segment IS a match; null for plain text. */
  match: number | null;
}

/**
 * splitByMatches — break `text` into plain/matched segments for React rendering.
 *
 * Used by the plain-text (no-highlighter) code path in FileContent so matches
 * can be rendered as <mark> nodes without injecting HTML.
 */
export function splitByMatches(text: string, matches: TextMatch[]): TextSegment[] {
  if (matches.length === 0) return [{ text, match: null }];
  const out: TextSegment[] = [];
  let cursor = 0;
  for (let i = 0; i < matches.length; i += 1) {
    const m = matches[i];
    if (m.start > cursor) out.push({ text: text.slice(cursor, m.start), match: null });
    out.push({ text: text.slice(m.start, m.end), match: i });
    cursor = m.end;
  }
  if (cursor < text.length) out.push({ text: text.slice(cursor), match: null });
  return out;
}

/**
 * markMatchesInHtml — wrap matches in <mark> tags inside already-escaped HTML.
 *
 * The HTML comes from highlight.js (or escapeHtml), so it contains only text,
 * `<span ...>` / `</span>` tags, and entities like `&amp;`. This walker counts
 * TEXT characters (entities count as 1, tags count as 0) so a match offset in
 * the raw text maps to a position in the rendered HTML.
 *
 * When a tag boundary falls INSIDE a match, the <mark> is closed before the tag
 * and reopened after it, keeping the HTML well-formed. Each reopened <mark>
 * carries the same data-find-match index so callers can still identify the
 * match it belongs to.
 *
 * matches=[] returns html unchanged.
 */
export function markMatchesInHtml(
  html: string,
  matches: TextMatch[],
  active: number,
): string {
  if (matches.length === 0) return html;

  const openTag = (i: number): string =>
    `<mark data-find-match="${i}"${i === active ? ' data-find-active="true"' : ""} class="${
      i === active ? FIND_ACTIVE_CLASS : FIND_MATCH_CLASS
    }">`;

  let out = "";
  let textPos = 0; // current offset into the RAW TEXT (entities count as 1 char)
  let nextOpen = 0; // index of the next match still to be opened
  let openIdx = -1; // index of the currently-open <mark>, or -1

  const closeMark = (): void => {
    if (openIdx >= 0) {
      out += "</mark>";
      openIdx = -1;
    }
  };

  let i = 0;
  while (i < html.length) {
    const ch = html[i];

    if (ch === "<") {
      // A tag occupies NO text position. If a mark is open, close it before
      // the tag and reopen it after — but only when the match actually
      // continues past the tag, so an empty <mark></mark> pair is never
      // emitted at a boundary.
      const close = html.indexOf(">", i);
      const end = close === -1 ? html.length : close + 1;
      if (openIdx >= 0) {
        const was = openIdx;
        out += "</mark>";
        openIdx = -1;
        out += html.slice(i, end);
        if (matches[was].end > textPos) {
          out += openTag(was);
          openIdx = was;
        }
      } else {
        out += html.slice(i, end);
      }
      i = end;
      continue;
    }

    // One text unit: a character, or an entity (which counts as ONE char).
    let unit = ch;
    if (ch === "&") {
      const semi = html.indexOf(";", i);
      const end = semi === -1 ? i + 1 : semi + 1;
      unit = html.slice(i, end);
      i = end;
    } else {
      i += 1;
    }

    // Boundaries at the unit's start position: close a match that ended here,
    // THEN open one that starts here — adjacent matches ({0,3} and {3,6})
    // close before they open, so marks never nest and never leak.
    if (openIdx >= 0 && matches[openIdx].end === textPos) closeMark();
    if (nextOpen < matches.length && matches[nextOpen].start === textPos) {
      out += openTag(nextOpen);
      openIdx = nextOpen;
      nextOpen += 1;
    }
    out += unit;
    textPos += 1;
  }

  // A match ending at the very end of the HTML has no following unit whose
  // boundary check would close it.
  closeMark();
  return out;
}

/**
 * findCellMatches — substring search over the visible cells of a table.
 *
 * `rowOrder` is the display-order list of SOURCE row indices (so a sorted or
 * filtered grid still searches in the order the user sees). Returns CellMatch[]
 * capped at MAX_FIND_MATCHES.
 */
export function findCellMatches(
  rows: readonly string[][],
  rowOrder: readonly number[],
  cols: number,
  query: string,
  caseSensitive: boolean,
): CellMatch[] {
  if (query === "") return [];
  const needle = caseSensitive ? query : query.toLowerCase();
  const out: CellMatch[] = [];
  for (const r of rowOrder) {
    const row = rows[r];
    if (!row) continue;
    for (let c = 0; c < cols; c += 1) {
      const cell = row[c] ?? "";
      const haystack = caseSensitive ? cell : cell.toLowerCase();
      if (haystack.includes(needle)) {
        out.push({ r, c });
        if (out.length >= MAX_FIND_MATCHES) return out;
      }
    }
  }
  return out;
}

/**
 * textareaScrollTopFor — the scrollTop that centres `offset`'s line in a textarea.
 *
 * Soft-wrapped lines are ignored (D11): this is good enough to land the match on
 * screen, and the exact line height of a wrapped line is not knowable without a
 * DOM measurement.
 */
export function textareaScrollTopFor(
  text: string,
  offset: number,
  lineHeight: number,
  clientHeight: number,
): number {
  const before = text.slice(0, offset);
  let line = 0;
  for (let i = 0; i < before.length; i += 1) {
    if (before[i] === "\n") line += 1;
  }
  return Math.max(0, line * lineHeight - clientHeight / 2);
}

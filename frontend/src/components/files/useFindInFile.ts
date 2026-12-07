// useFindInFile — the shared in-file search controller (D2).
//
// ONE state machine for every surface: FileContent, HighlightedCode's host and
// the four designers all drive FindInFileBar through this hook, so the open /
// query / case / active-match semantics (wrap-around cycling, reset on query
// change, clamping when the source shrinks) cannot drift between panes.
//
// The hook owns no knowledge of WHAT is being searched: the caller passes a
// `search` callback (text offsets, table cells, …) wrapped in useCallback over
// its own source, which keeps `matches` memo-stable across unrelated re-renders.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { KeyboardEvent, RefObject } from "react";

import { cycleIndex } from "./findInFile";

export interface FindController<T> {
  /** Whether the bar is open (the Find button shows when closed). */
  open: boolean;
  /** The current query. Kept across close/reopen (D4). */
  query: string;
  /** Case-sensitivity toggle (the `Aa` button). */
  caseSensitive: boolean;
  /** Current matches; empty while the bar is closed or the query is empty. */
  matches: T[];
  /** Index of the active match; -1 when there are no matches. */
  active: number;
  /** The active match itself, or null. */
  activeMatch: T | null;
  /** The bar's input element — focused and selected when the bar opens. */
  inputRef: RefObject<HTMLInputElement>;
  /** Open the bar (and focus the input). */
  openFind(): void;
  /** Close the bar. The query is kept; matches clear while closed. */
  close(): void;
  setQuery(q: string): void;
  toggleCase(): void;
  /** Next match, wrapping (Enter). */
  next(): void;
  /** Previous match, wrapping (Shift+Enter). */
  prev(): void;
  /**
   * Pane-level key handler: Cmd/Ctrl+F opens the bar and returns true (the
   * caller must then NOT run its own shortcut handling). Any other key returns
   * false. Wire it on the pane root's onKeyDown so it only fires when focus is
   * inside the pane (D4) — never a window listener.
   */
  onPaneKeyDown(e: KeyboardEvent): boolean;
}

export function useFindInFile<T>(
  search: (query: string, caseSensitive: boolean) => T[],
): FindController<T> {
  const [open, setOpen] = useState(false);
  const [query, setQueryState] = useState("");
  const [caseSensitive, setCaseSensitive] = useState(false);
  const [active, setActive] = useState(-1);
  const inputRef = useRef<HTMLInputElement>(null);
  // Stable empty list so a closed controller does not hand out a fresh [] each
  // render (callers memo on `matches`).
  const emptyMatches = useRef<T[]>([]).current;

  const matches = useMemo(
    () => (open ? search(query, caseSensitive) : emptyMatches),
    [open, search, query, caseSensitive, emptyMatches],
  );

  // D7: when the search inputs change, the previous active index is
  // meaningless — reset to the first match (or -1 when there are none).
  // Adjusted DURING RENDER (the react.dev "adjust state when props change"
  // pattern) so no frame ever paints a stale index against fresh matches.
  const inputsKey = `${open ? 1 : 0}\u0000${query}\u0000${caseSensitive ? 1 : 0}`;
  const [lastInputsKey, setLastInputsKey] = useState(inputsKey);
  if (lastInputsKey !== inputsKey) {
    setLastInputsKey(inputsKey);
    setActive(matches.length > 0 ? 0 : -1);
  }

  // Clamp when the list shrinks under us (a designer edited the source while
  // the bar was open): the active index must stay valid.
  useEffect(() => {
    setActive((cur) => {
      if (cur < 0) return cur;
      if (matches.length === 0) return -1;
      return cur < matches.length ? cur : matches.length - 1;
    });
  }, [matches.length]);

  // Focus + select the input when the bar opens, so typing replaces the old
  // query and Enter starts cycling immediately.
  useEffect(() => {
    if (!open) return;
    const el = inputRef.current;
    if (el) {
      el.focus();
      el.select();
    }
  }, [open]);

  const openFind = useCallback(() => setOpen(true), []);
  const close = useCallback(() => setOpen(false), []);
  const setQuery = useCallback((q: string) => setQueryState(q), []);
  const toggleCase = useCallback(() => setCaseSensitive((v) => !v), []);

  const total = matches.length;
  const next = useCallback(() => setActive((cur) => cycleIndex(cur, total, 1)), [total]);
  const prev = useCallback(() => setActive((cur) => cycleIndex(cur, total, -1)), [total]);

  const onPaneKeyDown = useCallback(
    (e: KeyboardEvent): boolean => {
      const mod = e.metaKey || e.ctrlKey;
      const key = typeof e.key === "string" ? e.key.toLowerCase() : "";
      if (mod && !e.altKey && key === "f") {
        e.preventDefault();
        openFind();
        return true;
      }
      return false;
    },
    [openFind],
  );

  const activeMatch = active >= 0 && active < matches.length ? matches[active] : null;

  return {
    open,
    query,
    caseSensitive,
    matches,
    active,
    activeMatch,
    inputRef,
    openFind,
    close,
    setQuery,
    toggleCase,
    next,
    prev,
    onPaneKeyDown,
  };
}

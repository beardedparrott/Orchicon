// FindInFileBar — the shared in-file search UI (AC1).
//
// PRESENTATIONAL: all state lives in the useFindInFile controller, so FileContent
// (/files page, FileRail, execution file views) and the four designers render the
// SAME bar with the SAME keyboard contract:
//   Enter        → next match (wraps)
//   Shift+Enter  → previous match (wraps)
//   Esc          → close (the bar unmounts; the Find button returns)
//   Aa           → case-sensitivity toggle
//   Cmd/Ctrl+F   → open, wired by the hosting pane via find.onPaneKeyDown
//
// THREE-CLIENT CHECK (D14): the web SPA ships this bar; the desktop app
// (cmd/orchicon-desktop) wraps the same SPA and inherits it unchanged. The TUI
// deliberately has NO in-file find in this item — the Designer has no TUI
// analogue at all, and a match-cycling bar does not fit the terminal file rail's
// real estate; a TUI find (reusing internal/tui/findbox.go) is a follow-up item,
// not this one.

import { useCallback } from "react";

import { cn } from "@/lib/utils";

import { findCountLabel } from "./findInFile";
import type { FindController } from "./useFindInFile";

export interface FindInFileBarProps {
  /** The controller from useFindInFile — the bar owns no state of its own. */
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  find: FindController<any>;
  /** Called after the bar closes (designers use it to refocus the textarea). */
  onClose?: () => void;
  /** Optional: called after next/prev (unused by default). */
  onNavigate?: () => void;
  className?: string;
}

export function FindInFileBar({ find, onClose, onNavigate, className }: FindInFileBarProps) {
  const total = find.matches.length;

  const handleInputKeyDown = useCallback(
    (e: React.KeyboardEvent<HTMLInputElement>): void => {
      // The bar owns every key while it is open: typing must never reach a pane
      // handler (SvgDesigner's tool shortcuts, TableDesigner's cell editing,
      // MarkdownDesigner's formatting).
      e.stopPropagation();
      if (e.key === "Enter") {
        e.preventDefault();
        if (e.shiftKey) find.prev();
        else find.next();
        onNavigate?.();
      } else if (e.key === "Escape") {
        e.preventDefault();
        find.close();
        onClose?.();
      }
    },
    [find, onClose, onNavigate],
  );

  if (!find.open) {
    return (
      <button
        type="button"
        data-testid="find-in-file-open"
        aria-label="Find in file"
        title="Find (Ctrl/Cmd+F)"
        onClick={() => find.openFind()}
        className={cn(
          "rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:text-foreground",
          className,
        )}
      >
        Find
      </button>
    );
  }

  return (
    <div
      role="search"
      data-testid="find-in-file-bar"
      className={cn("flex shrink-0 items-center gap-1", className)}
    >
      <input
        type="text"
        data-testid="find-in-file-input"
        aria-label="Find in file"
        ref={find.inputRef}
        value={find.query}
        placeholder="Find"
        onChange={(e) => find.setQuery(e.target.value)}
        onKeyDown={handleInputKeyDown}
        className="h-6 w-36 rounded border border-border bg-background px-2 text-[11px] outline-none"
      />
      <span
        data-testid="find-in-file-count"
        aria-live="polite"
        className="w-16 shrink-0 text-center text-[10px] text-muted-foreground"
      >
        {findCountLabel(find.active, total, find.query)}
      </span>
      <button
        type="button"
        data-testid="find-in-file-case"
        aria-pressed={find.caseSensitive}
        aria-label="Match case"
        title="Match case"
        onClick={() => find.toggleCase()}
        // Keep focus in the input so Enter keeps cycling (D11).
        onMouseDown={(e) => e.preventDefault()}
        className={cn(
          "rounded px-1.5 py-0.5 text-[10px] transition",
          find.caseSensitive
            ? "bg-accent text-accent-foreground"
            : "text-muted-foreground hover:text-foreground",
        )}
      >
        Aa
      </button>
      <button
        type="button"
        data-testid="find-in-file-prev"
        aria-label="Previous match"
        title="Previous (Shift+Enter)"
        disabled={total === 0}
        onClick={() => {
          find.prev();
          onNavigate?.();
        }}
        onMouseDown={(e) => e.preventDefault()}
        className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:text-foreground disabled:cursor-not-allowed disabled:opacity-40"
      >
        ↑
      </button>
      <button
        type="button"
        data-testid="find-in-file-next"
        aria-label="Next match"
        title="Next (Enter)"
        disabled={total === 0}
        onClick={() => {
          find.next();
          onNavigate?.();
        }}
        onMouseDown={(e) => e.preventDefault()}
        className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:text-foreground disabled:cursor-not-allowed disabled:opacity-40"
      >
        ↓
      </button>
      <button
        type="button"
        data-testid="find-in-file-close"
        aria-label="Close find"
        title="Close (Esc)"
        onClick={() => {
          find.close();
          onClose?.();
        }}
        className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:text-foreground"
      >
        ×
      </button>
    </div>
  );
}

export default FindInFileBar;

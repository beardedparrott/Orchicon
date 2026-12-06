import { ChevronLeft, ChevronRight, FolderTree, GitCompare, History, MessageSquare, Palette } from "lucide-react";
import type { LucideIcon } from "lucide-react";

import { PANE_IDS, PANE_LABELS, type PaneId, type WorkspaceLayout } from "./workspaceLayout";
import { cn } from "@/lib/utils";

/**
 * ActivityBar — the far-left bar that opens and closes the workspace's panes.
 *
 * WHY A BAR AND NOT A TAB STRIP: a tab strip says "these views are exclusive, you see one at a time".
 * The whole point of this feature is that File View, Diff View, Designer and Chat can all be on screen
 * at once, so the bar is a set of TOGGLES, not a set of tabs — and `aria-pressed` (not
 * `aria-selected`) is the honest state for that.
 *
 * WHY NATIVE HTML5 DND LIVES IN WorkspacePane, NOT HERE: the bar does not participate in reordering.
 * Panes are dragged by their own headers, which is where the operator's eye already is. Keeping drag
 * out of the bar also keeps it clear of the Conversations pane's own DndContext (the list of past
 * conversations is itself drag-reorderable), which a bar-level drag source would collide with.
 *
 * THE TUI IS DELIBERATELY EXCLUDED. `internal/tui/**` keeps its own tab/rail model: a terminal has no
 * drag-and-drop, no pixel widths, and a "pane" there is a full-screen view.
 */

/** PANE_ICONS — one glyph per pane. Chosen to be recognizable at 16px, not to match the tab bar. */
const PANE_ICONS: Record<PaneId, LucideIcon> = {
  files: FolderTree,
  chat: MessageSquare,
  diffs: GitCompare,
  designer: Palette,
  conversations: History,
};

export interface ActivityBarProps {
  layout: WorkspaceLayout;
  /** Below 768px: the bar becomes a horizontal tab strip showing exactly one pane. */
  narrow: boolean;
  /** Wide mode: a click TOGGLES the pane. */
  onToggle: (id: PaneId) => void;
  /** Narrow mode: a click SELECTS the pane (and opens it if it was closed). */
  onSelect: (id: PaneId) => void;
  /** Optional hide/show toggle for the ActivityBar itself on wide screens. */
  collapsed?: boolean;
  onCollapsedChange?: (collapsed: boolean) => void;
}

export function ActivityBar({
  layout,
  narrow,
  onToggle,
  onSelect,
  collapsed = false,
  onCollapsedChange,
}: ActivityBarProps) {
  if (!narrow && collapsed) {
    return (
      <div
        data-testid="activity-bar-collapsed"
        className="relative z-30 flex w-2.5 shrink-0 flex-col border-r border-border bg-background/95"
      >
        {onCollapsedChange && (
          <button
            type="button"
            aria-label="Show sidebar"
            title="Show sidebar"
            data-testid="activity-bar-expand"
            onClick={() => onCollapsedChange(false)}
            className="absolute top-1/2 -right-3 z-30 flex h-12 w-5 -translate-y-1/2 cursor-pointer items-center justify-center rounded-r-md border border-l-0 border-border bg-background/95 text-muted-foreground shadow-sm hover:bg-accent hover:text-foreground"
          >
            <ChevronRight className="size-3.5" aria-hidden />
          </button>
        )}
      </div>
    );
  }

  return (
    <nav
      aria-label="Workspace panes"
      data-testid="activity-bar"
      // The orientation is data, not just class: the wiring test asserts the bar FLIPS to horizontal
      // under 768px, and reading it from the DOM is how a screenshot proves that too.
      data-orientation={narrow ? "horizontal" : "vertical"}
      {...(narrow ? { role: "tablist" } : {})}
      className={cn(
        "relative z-30 shrink-0 border-border bg-background/95 backdrop-blur-sm",
        narrow
          ? "flex w-full flex-row items-stretch overflow-x-auto border-b"
          : "flex w-[88px] flex-col items-stretch gap-1 border-r py-2",
      )}
    >
      {PANE_IDS.map((id) => {
        const Icon = PANE_ICONS[id];
        const label = PANE_LABELS[id];
        const open = layout.open[id];
        const selected = layout.active === id;
        return (
          <button
            key={id}
            type="button"
            data-testid={`activity-${id}`}
            aria-label={label}
            title={label}
            {...(narrow
              ? { role: "tab", "aria-selected": selected }
              : { "aria-pressed": open })}
            onClick={() => (narrow ? onSelect(id) : onToggle(id))}
            className={cn(
              "flex flex-col items-center justify-center gap-0.5 rounded-md text-[10px] transition-colors",
              narrow ? "min-w-16 px-2 py-1.5" : "mx-1 px-1 py-2",
              selected
                ? "bg-accent text-foreground"
                : open
                  ? "text-foreground hover:bg-accent/60"
                  : "text-muted-foreground hover:bg-accent/40 hover:text-foreground",
            )}
          >
            <Icon className="size-4 shrink-0" aria-hidden />
            <span className="w-full whitespace-nowrap text-center leading-tight">{label}</span>
          </button>
        );
      })}
      {!narrow && onCollapsedChange && (
        <button
          type="button"
          aria-label="Hide sidebar"
          title="Hide sidebar"
          data-testid="activity-bar-collapse"
          onClick={() => onCollapsedChange(true)}
          className="absolute top-1/2 -right-3 z-30 flex h-12 w-5 -translate-y-1/2 cursor-pointer items-center justify-center rounded-r-md border border-l-0 border-border bg-background/95 text-muted-foreground shadow-sm hover:bg-accent hover:text-foreground"
        >
          <ChevronLeft className="size-3.5" aria-hidden />
        </button>
      )}
    </nav>
  );
}
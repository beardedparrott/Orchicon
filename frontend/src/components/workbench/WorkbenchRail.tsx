// WorkbenchRail — the unified, dockable side rail: Files | Diffs | Designer.
//
// WHY ONE RAIL: the Ask page had two independent rails, each with its own header,
// its own close button and — worst — TWO LOOKALIKE PanelLeft/PanelRight toggle
// icons in the page header, which told the operator nothing about what they
// controlled. Merging them into one tabbed rail means one toggle, one width, one
// resize handle, and a tab bar that says what is inside.
//
// DOCKING. `side` is owned by the host (the route persists it under
// `ask-orchicon:workbenchSide`), because the rail must render identically on the
// first paint as it will after a reload. The header's toggle flips it and the host
// persists; `railBorder` and `useRailResize({side})` both take the same value, so
// the handle sits on the correct inner edge either way.
//
// MOBILE. Below MOBILE_BREAKPOINT the rail becomes a drawer instead of an inline
// sibling: an inline 480px rail on a 375px screen leaves nothing for the chat. The
// drawer carries the SAME tab bar and panes, so nothing about the content changes.
//
// THE PANES ARE SLOTS. FileRail and DiffSidebar are rendered by the HOST and handed
// over already built (with their `embedded` layout/prop), because the route owns
// every piece of their state — the file tree's project and selection, the diff
// sidebar's conversation owner and live flag. Passing those props THROUGH this rail
// would mean a second copy of each, free to drift from the host's.
//
// ONLY THE ACTIVE PANE IS MOUNTED. Three live panes would mean three data-fetching
// trees, and the Files pane alone polls its root listing every 5 s.

import { useRef } from "react";
import { PanelRightClose, PanelRightOpen, X } from "lucide-react";

import { cn } from "@/lib/utils";
import { useRailResize } from "@/lib/diff/useRailResize";
import { useIsNarrow } from "@/lib/diff/useIsNarrow";
import type { DesignerAsset } from "@/lib/designer/asset";
import { DesignerCanvas } from "@/components/designer/DesignerCanvas";

import {
  WORKBENCH_TABS,
  railBorder,
  sideLabel,
  type WorkbenchSide,
  type WorkbenchTab,
} from "./workbenchState";

export type { WorkbenchSide, WorkbenchTab } from "./workbenchState";

/** Human labels for the tabs. Exported so a test can assert the tab bar's text. */
export const TAB_LABELS: Record<WorkbenchTab, string> = {
  files: "Files",
  diffs: "Diffs",
  designer: "Designer",
};

export interface WorkbenchRailProps {
  /** Whether the rail is on screen at all. */
  open: boolean;
  onClose: () => void;
  tab: WorkbenchTab;
  onTabChange: (tab: WorkbenchTab) => void;
  side: WorkbenchSide;
  onSideChange: (side: WorkbenchSide) => void;

  /** The flex row the rail is a child of; `useRailResize` clamps against it. */
  containerRef: React.RefObject<HTMLElement | null>;
  width: number;
  onWidthChange: (w: number) => void;

  /**
   * The Files and Diffs panes, already built by the host.
   *
   * The route owns both panes' state, so it renders them and hands them over as
   * slots. Both are mounted with `display:none`-free conditional rendering: only
   * the selected one is in the tree (see the note at the top of this file).
   */
  filePane: React.ReactNode;
  diffPane: React.ReactNode;

  // ---- Designer pane (this rail owns its wiring) ----
  projectId: string;
  designerAsset: DesignerAsset | null;
  onDesignerTextChange?: (path: string, text: string) => void;
  onDesignerDocChange?: (path: string, doc: import("@/lib/designer/sprite").SpriteDoc) => void;
  onSendNote?: (text: string) => Promise<boolean>;
  onNotice?: (message: string, kind: "success" | "error" | "info") => void;

  /**
   * Flex `order` for docking. The host mounts the rail in ONE place (after the
   * chat column) and moves it with this: -1 docks LEFT, 0 docks RIGHT.
   *
   * WHY NOT TWO MOUNTS: mounting the rail in two conditional places would remount
   * it on every dock flip, dropping the Files pane's tree and the Designer's
   * unsaved edit. The handle and the aside BOTH carry the order, or the handle
   * would stay behind on the wrong side of the chat.
   */
  order?: number;
}

export function WorkbenchRail({
  open,
  onClose,
  tab,
  onTabChange,
  side,
  onSideChange,
  containerRef,
  width,
  onWidthChange,
  filePane,
  diffPane,
  projectId,
  designerAsset,
  onDesignerTextChange,
  onDesignerDocChange,
  onSendNote,
  onNotice,
  order,
}: WorkbenchRailProps) {
  const railRef = useRef<HTMLElement | null>(null);
  const narrow = useIsNarrow();

  const { effectiveWidth, dragging, handleProps } = useRailResize({
    containerRef,
    railRef,
    width,
    onWidthChange,
    // The SAME value drives the handle's edge and the border, so a left-docked
    // rail never ends up with a right-docked rail's separator.
    side,
    label: "Resize workbench rail",
  });

  if (!open) return null;

  const body = (
    <>
      {/* header: tabs on the left, dock + close on the right */}
      <div className="flex shrink-0 items-center gap-1 border-b border-border/60 px-1.5 py-1">
        <div role="tablist" aria-label="Workbench" className="flex items-center gap-0.5">
          {WORKBENCH_TABS.map((t) => (
            <button
              key={t}
              type="button"
              role="tab"
              aria-selected={tab === t}
              onClick={() => onTabChange(t)}
              data-testid={`workbench-tab-${t}`}
              className={cn(
                "rounded px-2 py-1 text-[11px] font-medium transition",
                tab === t
                  ? "bg-accent text-accent-foreground"
                  : "text-muted-foreground hover:bg-accent/50 hover:text-foreground",
              )}
            >
              {TAB_LABELS[t]}
            </button>
          ))}
        </div>

        <div className="ml-auto flex items-center gap-0.5">
          {/* The dock toggle names the ACTION, not the current state: a button
              labelled "Right" has to be read twice to know what a click does. */}
          <button
            type="button"
            onClick={() => onSideChange(side === "right" ? "left" : "right")}
            aria-label={sideLabel(side)}
            title={sideLabel(side)}
            data-testid="workbench-dock-toggle"
            data-side={side}
            className="rounded p-1 text-muted-foreground hover:bg-accent hover:text-foreground"
          >
            {side === "right" ? (
              <PanelRightClose aria-hidden="true" className="h-3.5 w-3.5" />
            ) : (
              <PanelRightOpen aria-hidden="true" className="h-3.5 w-3.5" />
            )}
          </button>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close workbench"
            data-testid="workbench-close"
            className="rounded p-1 text-muted-foreground hover:bg-accent hover:text-foreground"
          >
            <X aria-hidden="true" className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>

      {/* the active pane */}
      <div
        className="min-h-0 flex-1 overflow-hidden"
        data-testid={`workbench-pane-${tab}`}
        data-active-tab={tab}
      >
        {tab === "files" && <div className="h-full">{filePane}</div>}
        {tab === "diffs" && <div className="h-full">{diffPane}</div>}
        {tab === "designer" && (
          <DesignerCanvas
            asset={designerAsset}
            projectId={projectId}
            onTextChange={onDesignerTextChange}
            onDocChange={onDesignerDocChange}
            onSendNote={onSendNote}
            onNotice={onNotice}
          />
        )}
      </div>
    </>
  );

  // ---- mobile: the rail is a drawer, not an inline sibling ----
  if (narrow) {
    return (
      <>
        {/* A scrim, so a tap outside the drawer closes it. */}
        <div
          className="fixed inset-0 z-30 bg-black/40"
          onClick={onClose}
          aria-hidden="true"
          data-testid="workbench-scrim"
        />
        <aside
          data-testid="workbench-rail"
          data-side={side}
          data-layout="drawer"
          className={cn(
            "fixed inset-y-0 z-40 flex w-[min(100%,26rem)] flex-col overflow-hidden bg-background shadow-xl",
            side === "right" ? "right-0 border-l border-border/60" : "left-0 border-r border-border/60",
          )}
          style={{ order }}
        >
          {body}
        </aside>
      </>
    );
  }

  // ---- inline rail ----
  const handle = (
    <div
      {...handleProps}
      data-testid="workbench-resize-handle"
      className={cn(
        "w-1 shrink-0 cursor-col-resize transition-colors hover:bg-ring/40 focus-visible:bg-ring",
        dragging && "bg-ring",
      )}
      // The handle moves with the rail, or docking left would leave the handle
      // trailing the chat column.
      style={{ order }}
    />
  );

  return (
    <>
      {side === "left" && handle}
      <aside
        ref={railRef as never}
        // `data-resizable-rail` is how useRailResize excludes THIS node from the
        // row's "fixed siblings" total; without it the rail reserves its own width.
        data-resizable-rail=""
        data-testid="workbench-rail"
        data-side={side}
        data-layout="rail"
        // An INLINE width on the rail's own outer node: useRailResize observes this
        // same node, so its measured-width decision re-derives on every drag.
        // No CSS variable, no second source.
        style={{ width: effectiveWidth, order }}
        className={cn(
          "flex h-full min-h-0 flex-col overflow-hidden bg-background/60",
          railBorder(side),
        )}
      >
        {body}
      </aside>
      {side === "right" && handle}
    </>
  );
}

export default WorkbenchRail;
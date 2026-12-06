import { useRef } from "react";
import type { DragEvent, PointerEvent as ReactPointerEvent, ReactNode } from "react";
import { ChevronLeft, ChevronRight, GripVertical, X } from "lucide-react";

import { SEPARATOR_PX, type PaneId } from "./workspaceLayout";

/**
 * WorkspacePane + PaneSeparator — the uniform chrome around every workspace pane.
 *
 * WHY UNIFORM CHROME: five panes with five different headers read as five different features. One
 * header — title, drag grip, move buttons, close — is what makes them a workspace.
 *
 * WHY CSS `order` AND NOT DOM ORDER: all five panes are rendered in a FIXED DOM order and placed with
 * the CSS `order` property. Reordering the DOM instead would UNMOUNT and REMOUNT every pane it passes,
 * which reloads the HtmlDesigner iframe (losing an unsaved preview) and tears down the file tree's
 * loaded state. The same reasoning is why the old rail refused to reorder — see the deleted
 * WorkbenchRail.tsx. `draggable` is false below 768px, where there is one full-width pane and nothing
 * to place.
 *
 * THE TUI IS DELIBERATELY EXCLUDED: `internal/tui/**` has no drag-and-drop and no pixel widths.
 */

/** PANE_DRAG_MIME — the drag payload that marks a drag as "a pane being reordered". */
export const PANE_DRAG_MIME = "application/x-orchicon-pane";

export interface WorkspacePaneProps {
  id: PaneId;
  /** The pane's title, as the header shows it and the close button names it. */
  title: string;
  /** The CSS `order` value. 2× the visible index, so separators (2i-1) land between panes. */
  cssOrder: number;
  /** Fixed width; `undefined` means this is the fill pane and takes the leftover space. */
  width?: number;
  minWidth: number;
  canMoveLeft: boolean;
  canMoveRight: boolean;
  onMove: (dir: -1 | 1) => void;
  onClose: () => void;
  /** Another pane was dropped on this one's header. */
  onDropPane: (draggedId: PaneId) => void;
  /** False on a narrow screen, where drag-to-reorder and the move buttons are both hidden. */
  draggable: boolean;
  children: ReactNode;
}

export function WorkspacePane({
  id,
  title,
  cssOrder,
  width,
  minWidth,
  canMoveLeft,
  canMoveRight,
  onMove,
  onClose,
  onDropPane,
  draggable,
  children,
}: WorkspacePaneProps) {
  return (
    <section
      data-testid={`workspace-pane-${id}`}
      aria-label={title}
      style={{
        order: cssOrder,
        // A fixed pane is `0 0 auto` so flexbox honours the px width exactly; the fill pane is
        // `1 1 0` so it absorbs whatever the fixed panes leave.
        width,
        minWidth,
        flex: width === undefined ? "1 1 0" : "0 0 auto",
      }}
      className="flex h-full min-h-0 flex-col overflow-hidden border-r border-border/60 last:border-r-0"
      onDragOver={(e) => {
        // Only a pane drag is a drop here — an image dragged out of the file tree must not
        // reorder anything, and calling preventDefault for it would advertise a drop we ignore.
        if (draggable && e.dataTransfer.types.includes(PANE_DRAG_MIME)) e.preventDefault();
      }}
      onDrop={(e) => {
        const dragged = e.dataTransfer.getData(PANE_DRAG_MIME);
        if (!draggable || !dragged) return;
        e.preventDefault();
        onDropPane(dragged as PaneId);
      }}
    >
      <header className="flex shrink-0 items-center gap-1 border-b border-border/60 bg-muted/40 px-2 py-1">
        {draggable && (
          <button
            type="button"
            // A BUTTON, not a bare span: a grip that only responds to a mouse is invisible to a
            // keyboard operator, which is exactly what the move buttons next to it are for.
            aria-label={`Drag ${title}`}
            data-testid={`pane-drag-${id}`}
            draggable
            onDragStart={(e: DragEvent<HTMLButtonElement>) => {
              e.dataTransfer.setData(PANE_DRAG_MIME, id);
              e.dataTransfer.effectAllowed = "move";
            }}
            className="cursor-grab text-muted-foreground hover:text-foreground active:cursor-grabbing"
          >
            <GripVertical className="size-3.5" aria-hidden />
          </button>
        )}
        <h2 className="truncate text-xs font-medium" title={title}>
          {title}
        </h2>
        {draggable && (
          <>
            <button
              type="button"
              aria-label={`Move ${title} left`}
              data-testid={`pane-move-left-${id}`}
              disabled={!canMoveLeft}
              onClick={() => onMove(-1)}
              className="rounded p-0.5 text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-30 disabled:hover:bg-transparent"
            >
              <ChevronLeft className="size-3.5" aria-hidden />
            </button>
            <button
              type="button"
              aria-label={`Move ${title} right`}
              data-testid={`pane-move-right-${id}`}
              disabled={!canMoveRight}
              onClick={() => onMove(1)}
              className="rounded p-0.5 text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-30 disabled:hover:bg-transparent"
            >
              <ChevronRight className="size-3.5" aria-hidden />
            </button>
          </>
        )}
        <button
          type="button"
          aria-label={`Close ${title}`}
          data-testid={`pane-close-${id}`}
          onClick={onClose}
          // `ml-auto` pushes the close button to the top-RIGHT of the pane, which is the position
          // every operator looks for. It is the LAST control in the row for the same reason.
          className="ml-auto rounded p-0.5 text-muted-foreground hover:bg-accent hover:text-foreground"
        >
          <X className="size-3.5" aria-hidden />
        </button>
      </header>
      <div className="min-h-0 flex-1 overflow-hidden">{children}</div>
    </section>
  );
}

export interface PaneSeparatorProps {
  /** 2i-1, so the separator sits immediately before the pane at visible index i. */
  cssOrder: number;
  label: string;
  value: number;
  min: number;
  max: number;
  /** The pane this separator drives, in absolute pixels. The reducer clamps it. */
  onResize: (width: number) => void;
  /** The pane's width when the drag began — deltas are applied to THIS, never incrementally. */
  startWidth: number;
  /** +1 when dragging right grows the pane, -1 when it shrinks it (see resizeTarget). */
  sign: 1 | -1;
}

/** KEY_STEP — one arrow-key press, in pixels. 16 is roughly a text line; fine enough to be useful. */
const KEY_STEP = 16;

export function PaneSeparator({
  cssOrder,
  label,
  value,
  min,
  max,
  onResize,
  startWidth,
  sign,
}: PaneSeparatorProps) {
  const dragRef = useRef<{ x: number } | null>(null);

  const onPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    // Pointer capture is what keeps the drag alive when the pointer crosses ANOTHER pane — without
    // it the move events stop arriving and the separator "sticks".
    e.currentTarget.setPointerCapture(e.pointerId);
    dragRef.current = { x: e.clientX };
  };

  const onPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const start = dragRef.current;
    if (!start) return;
    // Absolute from the START width, not accumulated: accumulating rounding errors over a long drag
    // is how a pane ends up 3px off where the operator let go.
    onResize(startWidth + sign * (e.clientX - start.x));
  };

  const endDrag = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (!dragRef.current) return;
    dragRef.current = null;
    e.currentTarget.releasePointerCapture(e.pointerId);
  };

  const onKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (e.key === "ArrowLeft") {
      e.preventDefault();
      onResize(value + sign * -KEY_STEP);
    } else if (e.key === "ArrowRight") {
      e.preventDefault();
      onResize(value + sign * KEY_STEP);
    } else if (e.key === "Home") {
      e.preventDefault();
      onResize(min);
    } else if (e.key === "End") {
      e.preventDefault();
      onResize(max);
    }
  };

  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label={label}
      // A separator MUST carry its value or it is not a control to a screen reader — it is a line.
      aria-valuenow={Math.round(value)}
      aria-valuemin={min}
      aria-valuemax={Number.isFinite(max) ? Math.round(max) : undefined}
      tabIndex={0}
      data-testid="pane-separator"
      style={{ order: cssOrder, width: SEPARATOR_PX, touchAction: "none" }}
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerUp={endDrag}
      onPointerCancel={endDrag}
      onKeyDown={onKeyDown}
      className="shrink-0 cursor-col-resize bg-transparent hover:bg-ring/40 focus-visible:bg-ring focus:outline-none"
    />
  );
}
// SvgLayers — the collapsible Layers panel beside the interactive SVG canvas.
//
// WHAT IT IS FOR: a document is a flat list of element indices (SvgRef), which is an
// addressing scheme, not something an operator can read. This panel turns that list into
// rows — one per selectable element, in document order — so the operator can pick the
// shape under another shape without hunting for it on the canvas, reorder it, hide it,
// copy it, or delete it.
//
// THE LIST IS THE SAME `listSelectableElements` THE HIT TEST USES, so a row and a click
// on the canvas can never disagree about what is selectable. It is listed against
// `renderSource` (what the canvas draws), while every EDIT is built against the WORKING
// document — the parent's `layerEdit` owns that distinction, so a half-typed source pane
// cannot make the panel list a document the canvas is not showing.
//
// WEB/DESKTOP ONLY. There is no graphical SVG canvas in the TUI, so this component has
// no terminal counterpart; `internal/tui` is deliberately untouched.

import { useMemo } from "react";
import { ArrowDown, ArrowUp, Copy, Eye, EyeOff, Layers as LayersIcon, Plus, Trash2 } from "lucide-react";

import {
  deleteElement,
  duplicateElement,
  insertGroupElement,
  listSelectableElements,
  reorderElement,
  setElementAttrs,
  type SvgRef,
} from "@/lib/designer/svgDoc";
import { cn } from "@/lib/utils";

/**
 * A document edit, expressed as a builder rather than a string.
 *
 * The builder runs against the WORKING document, which the panel cannot see (it lists
 * `renderSource`). Returning a plain string keeps the current selection; returning an
 * object sets it — `ref: null` clears, which is what a delete needs.
 */
export type LayerEditBuild = (src: string) => string | { source: string; ref: SvgRef | null };

export interface SvgLayersProps {
  /** What to LIST: the render the canvas is drawing. */
  source: string;
  selectedRef: SvgRef | null;
  /** True while the document does not parse: listing a broken tree would guess. */
  disabled: boolean;
  open: boolean;
  onToggle: () => void;
  onSelect: (ref: SvgRef) => void;
  onEdit: (build: LayerEditBuild) => void;
}

/** One icon-only row button: an aria-label, a title, and no event leak to the row. */
function RowButton({
  testId,
  label,
  disabled,
  onClick,
  children,
}: {
  testId: string;
  label: string;
  disabled: boolean;
  onClick: () => void;
  children: React.ReactNode;
}) {
  return (
    <button
      type="button"
      data-testid={testId}
      aria-label={label}
      title={label}
      disabled={disabled}
      // The row's own label is a button too; without this the click would also select.
      onClick={(e) => {
        e.stopPropagation();
        onClick();
      }}
      className="rounded p-0.5 text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-40"
    >
      {children}
    </button>
  );
}

export function SvgLayers({ source, selectedRef, disabled, open, onToggle, onSelect, onEdit }: SvgLayersProps) {
  // A document that stopped parsing lists nothing rather than a stale set of rows.
  const items = useMemo(() => {
    try {
      return listSelectableElements(source);
    } catch {
      return [];
    }
  }, [source]);

  return (
    <div
      data-testid="designer-svg-layers"
      data-open={open}
      className={cn(
        // THE PANEL SITS ON THE RIGHT, matching BitmapSurface and PixelEditor, so its
        // divider is on its LEFT where the canvas is. Consistency across the three
        // editing surfaces is worth more than either convention on its own: an operator
        // who learns where the layers are should not have to re-learn it per file type.
        "flex flex-col border-l border-border/60",
        // THE PANELS YIELD, NEVER THE CANVAS. Both side panels used to be `shrink-0`, so in a
        // narrow workbench pane (a 480px Designer pane, or the 239px half `split` gives the SVG
        // surface) Layers + Inspector alone exceeded the row and squeezed the canvas to ZERO
        // width. A 0px canvas still RENDERS its selection handles, but they sit outside the
        // clipped viewport: every pointer lands on the inspector instead, so dragging a handle
        // silently does nothing and the Text tool can never insert. Collapsing the canvas to
        // nothing because an auxiliary panel opened is never the right trade.
        // The open panel shrinks (its own overflow-y-auto keeps it scrollable); the CLOSED rail
        // stays `shrink-0` because 32px is already its floor.
        open ? "w-44 shrink min-w-0" : "w-8 shrink-0",
        disabled && "pointer-events-none opacity-50",
      )}
    >
      <div className="flex items-center border-b border-border/60">
        <button
          type="button"
          data-testid="designer-svg-layers-toggle"
          aria-expanded={open}
          onClick={onToggle}
          title="Layers"
          className="flex min-w-0 flex-1 items-center gap-1 px-1.5 py-1 text-[10px] font-medium uppercase tracking-wide text-muted-foreground hover:text-foreground"
        >
          <LayersIcon size={11} aria-hidden="true" />
          {open ? <span>Layers</span> : null}
        </button>
        {open ? (
          <button
            type="button"
            data-testid="designer-svg-layer-add"
            aria-label="New layer"
            title="New layer"
            disabled={disabled}
            // A layer is an empty <g> appended on top and selected, so the next shape the
            // operator draws or the next inspector edit lands on something they can see.
            onClick={() =>
              onEdit((src) => {
                const out = insertGroupElement(src);
                return { source: out.source, ref: out.ref };
              })
            }
            className="mr-0.5 rounded p-0.5 text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-40"
          >
            <Plus size={12} aria-hidden="true" />
          </button>
        ) : null}
      </div>

      {open ? (
        <div data-testid="designer-svg-layers-list" className="min-h-0 flex-1 overflow-y-auto py-0.5">
          {items.length === 0 ? (
            <div className="px-1.5 py-1 text-[10px] text-muted-foreground">No layers</div>
          ) : (
            items.map((item) => (
              <div
                key={item.ref}
                data-testid={`designer-svg-layer-${item.ref}`}
                data-selected={item.ref === selectedRef}
                data-hidden={item.hidden}
                className={cn(
                  "group flex items-center gap-0.5 pr-0.5 text-[10px]",
                  item.ref === selectedRef ? "bg-accent text-accent-foreground" : "hover:bg-accent/50",
                  item.hidden && "opacity-50",
                )}
                style={{ paddingLeft: 4 + item.depth * 8 }}
              >
                <button
                  type="button"
                  data-testid={`designer-svg-layer-select-${item.ref}`}
                  onClick={() => onSelect(item.ref)}
                  className="min-w-0 flex-1 truncate px-0.5 py-0.5 text-left"
                  title={item.label}
                >
                  {item.label}
                </button>
                {/* Reorder, visibility, duplicate, delete. Each stops its own click from
                    reaching the row's select button (they are siblings, so the row's own
                    handler is not the one that would fire — but the row is also a
                    candidate future target, and stopPropagation keeps it that way). */}
                <RowButton
                  testId={`designer-svg-layer-forward-${item.ref}`}
                  label="Bring forward"
                  disabled={disabled}
                  onClick={() =>
                    onEdit((src) => {
                      const r = reorderElement(src, item.ref, "forward");
                      // Re-select the moved element when it WAS the selection: its ref has
                      // shifted, and leaving the old ref selected would point at whatever
                      // now occupies that index.
                      return { source: r.source, ref: selectedRef === item.ref ? r.ref : null };
                    })
                  }
                >
                  <ArrowUp size={11} aria-hidden="true" />
                </RowButton>
                <RowButton
                  testId={`designer-svg-layer-backward-${item.ref}`}
                  label="Send backward"
                  disabled={disabled}
                  onClick={() =>
                    onEdit((src) => {
                      const r = reorderElement(src, item.ref, "backward");
                      return { source: r.source, ref: selectedRef === item.ref ? r.ref : null };
                    })
                  }
                >
                  <ArrowDown size={11} aria-hidden="true" />
                </RowButton>
                <RowButton
                  testId={`designer-svg-layer-visibility-${item.ref}`}
                  label={item.hidden ? "Show" : "Hide"}
                  disabled={disabled}
                  onClick={() =>
                    // `visibility="hidden"` rather than `display="none"`: a hidden element
                    // keeps a box, so it stays selectable from this panel and can be
                    // brought back without hunting for an invisible row on the canvas.
                    onEdit((src) =>
                      setElementAttrs(src, item.ref, item.hidden ? { visibility: null, display: null } : { visibility: "hidden" }),
                    )
                  }
                >
                  {item.hidden ? <EyeOff size={11} aria-hidden="true" /> : <Eye size={11} aria-hidden="true" />}
                </RowButton>
                <RowButton
                  testId={`designer-svg-layer-duplicate-${item.ref}`}
                  label="Duplicate"
                  disabled={disabled}
                  onClick={() => onEdit((src) => duplicateElement(src, item.ref))}
                >
                  <Copy size={11} aria-hidden="true" />
                </RowButton>
                <RowButton
                  testId={`designer-svg-layer-delete-${item.ref}`}
                  label="Delete"
                  disabled={disabled}
                  onClick={() => onEdit((src) => ({ source: deleteElement(src, item.ref), ref: null }))}
                >
                  <Trash2 size={11} aria-hidden="true" />
                </RowButton>
              </div>
            ))
          )}
        </div>
      ) : null}
    </div>
  );
}

export default SvgLayers;
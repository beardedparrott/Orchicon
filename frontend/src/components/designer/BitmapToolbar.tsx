// BitmapToolbar — the bitmap surface's tool strip.
//
// SEPARATE FROM BitmapSurface ON PURPOSE. The surface owns the document and the
// pointer handling; this owns only "which tool is armed, with what settings". Splitting
// them keeps the surface's render tree readable and makes the toolbar testable without
// a canvas.
//
// BRUSH SIZE AND SOFTNESS ARE PERSISTED PER TOOL, not globally: an operator who likes a
// 2px hard eraser and a 40px soft brush should not have to re-dial them on every
// switch. The values live in this component's state and are reported up per change.

import { cn } from "@/lib/utils";

/** The tools the bitmap surface offers. No healing/brush-engine tricks — these are the
 *  operations an operator editing a screenshot or a landscape actually reaches for. */
export type BitmapTool = "brush" | "eraser" | "fill" | "eyedropper" | "select" | "move";

export interface ToolSettings {
  tool: BitmapTool;
  colour: string;
  size: number;
  softness: number;
}

export const DEFAULT_TOOL: ToolSettings = {
  tool: "brush",
  colour: "#ff004d",
  size: 16,
  softness: 0,
};

const TOOLS: ReadonlyArray<{ id: BitmapTool; label: string; hint: string }> = [
  { id: "brush", label: "Brush", hint: "Paint (B)" },
  { id: "eraser", label: "Eraser", hint: "Erase to transparency (E)" },
  { id: "fill", label: "Fill", hint: "Flood fill (G)" },
  { id: "eyedropper", label: "Pick", hint: "Pick a colour (I)" },
  { id: "select", label: "Select", hint: "Rectangular selection (V)" },
  { id: "move", label: "Move", hint: "Move the selected pixels (M)" },
];

export interface BitmapToolbarProps {
  settings: ToolSettings;
  onChange: (next: ToolSettings) => void;
  onCrop: () => void;
  onResize: () => void;
  onRotate: (degrees: 90 | 180 | 270) => void;
  onFlip: (axis: "h" | "v") => void;
  onUndo: () => void;
  onRedo: () => void;
  canUndo: boolean;
  canRedo: boolean;
  /** A selection exists, so crop/move are meaningful. */
  hasSelection: boolean;
  className?: string;
}

export function BitmapToolbar({
  settings,
  onChange,
  onCrop,
  onResize,
  onRotate,
  onFlip,
  onUndo,
  onRedo,
  canUndo,
  canRedo,
  hasSelection,
  className,
}: BitmapToolbarProps) {
  const set = (patch: Partial<ToolSettings>) => onChange({ ...settings, ...patch });

  return (
    <div
      data-testid="bitmap-toolbar"
      className={cn("flex shrink-0 flex-wrap items-center gap-1 border-b border-border/60 px-2 py-1", className)}
    >
      {TOOLS.map((t) => (
        <button
          key={t.id}
          type="button"
          onClick={() => set({ tool: t.id })}
          aria-pressed={settings.tool === t.id}
          title={`${t.label} — ${t.hint}`}
          data-testid={`bitmap-tool-${t.id}`}
          className={cn(
            "rounded px-2 py-0.5 text-[10px] transition",
            settings.tool === t.id
              ? "bg-accent text-accent-foreground"
              : "text-muted-foreground hover:bg-accent hover:text-foreground",
          )}
        >
          {t.label}
        </button>
      ))}

      <span className="mx-1 h-4 w-px bg-border/60" aria-hidden="true" />

      {/* Colour is only meaningful for the painting tools. */}
      <label className="flex items-center gap-1 text-[10px] text-muted-foreground">
        Colour
        <input
          type="color"
          aria-label="Colour"
          data-testid="bitmap-colour"
          value={settings.colour.slice(0, 7)}
          onChange={(e) => set({ colour: e.target.value })}
          className="h-5 w-6 cursor-pointer border border-border/60 bg-transparent p-0"
        />
      </label>

      {/* Size and softness only apply to brush/eraser. */}
      {(settings.tool === "brush" || settings.tool === "eraser") && (
        <>
          <label className="flex items-center gap-1 text-[10px] text-muted-foreground">
            Size
            <input
              type="range"
              min={1}
              max={200}
              value={settings.size}
              onChange={(e) => set({ size: Number(e.target.value) })}
              aria-label="Brush size"
              data-testid="bitmap-size"
              className="w-20 accent-primary"
            />
            <span className="w-6 text-right tabular-nums">{settings.size}</span>
          </label>
          <label className="flex items-center gap-1 text-[10px] text-muted-foreground">
            Soft
            <input
              type="range"
              min={0}
              max={100}
              value={Math.round(settings.softness * 100)}
              onChange={(e) => set({ softness: Number(e.target.value) / 100 })}
              aria-label="Brush softness"
              data-testid="bitmap-softness"
              className="w-16 accent-primary"
            />
          </label>
        </>
      )}

      <span className="mx-1 h-4 w-px bg-border/60" aria-hidden="true" />

      <button
        type="button"
        onClick={onUndo}
        disabled={!canUndo}
        title="Undo (Ctrl+Z)"
        data-testid="bitmap-undo"
        className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-40"
      >
        Undo
      </button>
      <button
        type="button"
        onClick={onRedo}
        disabled={!canRedo}
        title="Redo (Ctrl+Shift+Z)"
        data-testid="bitmap-redo"
        className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-40"
      >
        Redo
      </button>

      <span className="mx-1 h-4 w-px bg-border/60" aria-hidden="true" />

      <button
        type="button"
        onClick={onCrop}
        disabled={!hasSelection}
        title={hasSelection ? "Crop to the selection" : "Drag a selection first"}
        data-testid="bitmap-crop"
        className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-40"
      >
        Crop
      </button>
      <button
        type="button"
        onClick={onResize}
        title="Resize the whole image"
        data-testid="bitmap-resize"
        className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground"
      >
        Resize
      </button>
      <button
        type="button"
        onClick={() => onRotate(90)}
        title="Rotate 90° clockwise"
        data-testid="bitmap-rotate"
        className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground"
      >
        Rotate
      </button>
      <button
        type="button"
        onClick={() => onFlip("h")}
        title="Flip horizontally"
        data-testid="bitmap-flip-h"
        className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground"
      >
        Flip
      </button>
    </div>
  );
}

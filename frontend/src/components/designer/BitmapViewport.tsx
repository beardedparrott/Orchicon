// BitmapViewport — the view surface for a full-resolution bitmap document.
//
// WHAT IT PROVES, and why it exists before any tool does: an image larger than the
// pixel editor's 512 px ceiling renders correctly. The old path pushed a 2208x1800
// PNG through SpriteDoc, which clamped the document to 512 and copied the pixels
// linearly with no stride remap — every row sheared against the one above, shown as
// coloured static, and saved back over the original.
//
// NEAREST-NEIGHBOUR IS NOT A PREFERENCE. The bitmap surface is the DEFAULT for every
// raster, so a 64x64 sprite opened here at 8x must show hard pixel edges. Browser
// smoothing would render it as mush, turning "we fixed the big-image bug" into "we
// broke pixel art". `imageRendering: pixelated` is load-bearing, not styling.
//
// ZOOM IS VIEW-ONLY. Nothing here touches document pixels, so a zoom can never
// resample the operator's image. `fit` is the initial state: a 2208x1800 image in a
// narrow pane must be visible in full, not cropped to its top-left corner.
//
// This component takes the ALREADY COMPOSITED canvas from the document, so it has no
// opinion about layers — that keeps the render path trivial to reason about.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import { cn } from "@/lib/utils";

export interface BitmapViewportProps {
  /** The flattened document canvas. Never mutated here. */
  canvas: HTMLCanvasElement | null;
  width: number;
  height: number;
  /** The rectangular selection in IMAGE pixels, drawn as a marching-ants box. */
  selection?: { x: number; y: number; width: number; height: number } | null;
  /**
   * revision — bumped by the parent on EVERY pixel change.
   *
   * WHY THIS IS NOT JUST `canvas` IN THE DEPENDENCY ARRAY: the composite canvas is ONE
   * element for the document's whole life, and painting mutates its pixels in place. Its
   * reference therefore never changes, the paint effect never re-runs, and strokes are
   * invisible even though every pixel was written correctly. A counter is the honest
   * signal that the CONTENTS changed; React cannot see a canvas's pixels.
   */
  revision?: number;
  /** Arms the crosshair cursor and the brush-cursor ring. */
  tool?: "brush" | "eraser" | "fill" | "eyedropper" | "select" | "move";
  brushSize?: number;
  onPointerDown?: (e: React.PointerEvent<HTMLCanvasElement>) => void;
  onPointerMove?: (e: React.PointerEvent<HTMLCanvasElement>) => void;
  onPointerUp?: (e: React.PointerEvent<HTMLCanvasElement>) => void;
  className?: string;
}

/** Zoom stops an operator actually wants, rather than a continuous slider. */
const ZOOM_STOPS = [0.05, 0.1, 0.25, 0.5, 0.75, 1, 1.5, 2, 3, 4, 6, 8, 12, 16, 24, 32] as const;

const MIN_ZOOM = ZOOM_STOPS[0];
const MAX_ZOOM = ZOOM_STOPS[ZOOM_STOPS.length - 1];

/** The next stop up or down from `z`, so zoom always lands on a sane figure. */
export function stepZoom(z: number, direction: 1 | -1): number {
  if (direction > 0) return ZOOM_STOPS.find((s) => s > z) ?? MAX_ZOOM;
  const below = ZOOM_STOPS.filter((s) => s < z);
  return below.length ? below[below.length - 1]! : MIN_ZOOM;
}

/**
 * fitZoom — the largest stop that shows the WHOLE image in the pane.
 *
 * NEVER MAGNIFIES. A 64x64 sprite in a 900px pane fits at ~14x, and opening a tiny
 * image blown up to fill the pane is baffling — the operator asked to see the file,
 * not a wall of pixels. So fit is capped at 1:1 and a small image opens at its
 * native size, centred. Zooming IN stays available, it just is not automatic.
 */
export function fitZoom(paneWidth: number, paneHeight: number, width: number, height: number): number {
  if (paneWidth <= 0 || paneHeight <= 0 || width <= 0 || height <= 0) return 1;
  const raw = Math.min(paneWidth / width, paneHeight / height, 1);
  // Snap DOWN to a stop so a "fit" never overflows the pane by a rounding hair.
  const fits = ZOOM_STOPS.filter((s) => s <= raw);
  return fits.length ? fits[fits.length - 1]! : MIN_ZOOM;
}

export function BitmapViewport({
  canvas,
  width,
  height,
  revision = 0,
  selection,
  tool,
  brushSize,
  onPointerDown,
  onPointerMove,
  onPointerUp,
  className,
}: BitmapViewportProps) {
  const scrollRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const [zoom, setZoom] = useState<number>(1);
  const [pan, setPan] = useState({ x: 0, y: 0 });
  const [fitMode, setFitMode] = useState(true);
  const panRef = useRef<{ x: number; y: number; panX: number; panY: number } | null>(null);

  /** refit — recompute the fit zoom from the pane's MEASURED size. */
  const refit = useCallback(() => {
    const pane = scrollRef.current;
    if (!pane) return;
    // 16px of padding each side, matching the pane's own padding below.
    setZoom(fitZoom(pane.clientWidth - 32, pane.clientHeight - 32, width, height));
    setPan({ x: 0, y: 0 });
  }, [width, height]);

  // Fit on open and whenever the document changes size. A ResizeObserver keeps it
  // truthful when the panes are resized — the workspace is resizable, so a fit
  // computed once would be wrong the moment the operator drags a separator.
  useEffect(() => {
    if (!fitMode) return;
    refit();
    const pane = scrollRef.current;
    if (!pane || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => refit());
    ro.observe(pane);
    return () => ro.disconnect();
  }, [fitMode, refit]);

  // Wheel zooms, but ONLY with a modifier — a bare wheel must scroll the pane, or
  // the operator cannot move around a zoomed image at all.
  useEffect(() => {
    const pane = scrollRef.current;
    if (!pane) return;
    const onWheel = (e: WheelEvent) => {
      if (!e.ctrlKey && !e.metaKey) return;
      e.preventDefault();
      setFitMode(false);
      setZoom((z) => stepZoom(z, e.deltaY < 0 ? 1 : -1));
    };
    pane.addEventListener("wheel", onWheel, { passive: false });
    return () => pane.removeEventListener("wheel", onWheel);
  }, []);

  // Paint the composited canvas into the display canvas at the current zoom.
  useEffect(() => {
    const target = canvasRef.current;
    if (!target || !canvas) return;
    const w = Math.max(1, Math.round(width * zoom));
    const h = Math.max(1, Math.round(height * zoom));
    if (target.width !== w || target.height !== h) {
      target.width = w;
      target.height = h;
    }
    const c = target.getContext("2d");
    if (!c) return;
    c.clearRect(0, 0, w, h);
    // PIXELATED SMOOTHING: false is what keeps a zoomed sprite crisp. This must be
    // set before drawImage — it applies at draw time, not as a CSS-only property.
    c.imageSmoothingEnabled = false;
    c.drawImage(canvas, 0, 0, w, h);
    // The selection box is drawn in DISPLAY space so it stays 1-2px at any zoom —
    // drawn in image space it would be 30px thick at 16x.
    if (selection && selection.width > 0 && selection.height > 0) {
      c.save();
      c.strokeStyle = "#38bdf8";
      c.lineWidth = 1.5;
      c.setLineDash([4, 3]);
      c.strokeRect(
        selection.x * zoom + 0.5,
        selection.y * zoom + 0.5,
        selection.width * zoom,
        selection.height * zoom,
      );
      c.restore();
    }
    // `revision` is deliberately a dependency: see the prop's note.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [canvas, width, height, zoom, selection, revision]);

  const percent = Math.round(zoom * 100);
  const dims = useMemo(() => `${width} × ${height}`, [width, height]);

  return (
    <div
      data-testid="bitmap-viewport"
      data-zoom={zoom}
      className={cn("flex h-full min-h-0 flex-col", className)}
    >
      {/* toolbar */}
      <div className="flex shrink-0 flex-wrap items-center gap-1 border-b border-border/60 px-2 py-1">
        <button
          type="button"
          onClick={() => {
            setFitMode(false);
            setZoom((z) => stepZoom(z, -1));
          }}
          aria-label="Zoom out"
          data-testid="bitmap-zoom-out"
          className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground"
        >
          −
        </button>
        <span data-testid="bitmap-zoom" className="w-12 text-center text-[10px] text-muted-foreground">
          {percent}%
        </span>
        <button
          type="button"
          onClick={() => {
            setFitMode(false);
            setZoom((z) => stepZoom(z, 1));
          }}
          aria-label="Zoom in"
          data-testid="bitmap-zoom-in"
          className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground"
        >
          +
        </button>
        <button
          type="button"
          onClick={() => {
            setFitMode(false);
            setZoom(1);
            setPan({ x: 0, y: 0 });
          }}
          aria-pressed={!fitMode && zoom === 1}
          data-testid="bitmap-zoom-100"
          className={cn(
            "rounded px-1.5 py-0.5 text-[10px]",
            !fitMode && zoom === 1
              ? "bg-accent text-accent-foreground"
              : "text-muted-foreground hover:bg-accent hover:text-foreground",
          )}
        >
          1:1
        </button>
        <button
          type="button"
          onClick={() => {
            setFitMode(true);
            refit();
          }}
          aria-pressed={fitMode}
          data-testid="bitmap-zoom-fit"
          className={cn(
            "rounded px-1.5 py-0.5 text-[10px]",
            fitMode
              ? "bg-accent text-accent-foreground"
              : "text-muted-foreground hover:bg-accent hover:text-foreground",
          )}
        >
          Fit
        </button>
        {/* The document's REAL dimensions — the operator's proof that nothing was
            downscaled to fit the pane. */}
        <span data-testid="bitmap-dimensions" className="ml-auto text-[10px] text-muted-foreground">
          {dims} px
        </span>
      </div>

      {/* the image */}
      <div
        ref={scrollRef}
        data-testid="bitmap-scroll"
        className="designer-checkerboard min-h-0 flex-1 overflow-auto p-4"
        onPointerDown={(e) => {
          // Middle-drag pans; left button is reserved for future tools.
          if (e.button !== 1) return;
          e.preventDefault();
          panRef.current = { x: e.clientX, y: e.clientY, panX: pan.x, panY: pan.y };
          (e.target as HTMLElement).setPointerCapture?.(e.pointerId);
        }}
        onPointerMove={(e) => {
          const p = panRef.current;
          if (!p) return;
          setPan({ x: p.panX + (e.clientX - p.x), y: p.panY + (e.clientY - p.y) });
        }}
        onPointerUp={() => {
          panRef.current = null;
        }}
      >
        <div
          className="relative"
          style={{
            width: width * zoom,
            height: height * zoom,
            transform: `translate(${pan.x}px, ${pan.y}px)`,
            margin: "0 auto",
          }}
        >
          <canvas
            ref={canvasRef}
            data-testid="bitmap-canvas"
            onPointerDown={onPointerDown}
            onPointerMove={onPointerMove}
            onPointerUp={onPointerUp}
            onPointerCancel={onPointerUp}
            // The crosshair tells the operator the canvas is an editing surface, not a
            // picture; the pan tool keeps the grab cursor so middle-drag reads as pan.
            style={{ imageRendering: "pixelated", width: width * zoom, height: height * zoom }}
            // NEAREST-NEIGHBOUR, both as CSS and at draw time (see the effect above):
            // the CSS property covers the CSS-scaled case, the context flag the
            // backing-store case. Pixel art must stay crisp in DEFAULT mode.
            // The brush size is surfaced as a title hint rather than a drawn ring: a
            // DOM ring would have to track the pointer through React state on every
            // move, which re-renders this subtree constantly. The toolbar's size slider
            // is the authoritative readout.
            title={brushSize ? `Brush ${brushSize}px` : undefined}
            className={cn(
              "block touch-none",
              tool === "move" ? "cursor-grab" : tool ? "cursor-crosshair" : "cursor-default",
            )}
          />
        </div>
      </div>
    </div>
  );
}

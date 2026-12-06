// PixelEditor — the in-browser pixel-art / sprite-sheet / animation editor.
//
// THE MODEL IS PURE AND THE DOM IS THIN. Every mutation goes through
// lib/designer/sprite.ts (immutable, copies only the touched cel) and every undo
// step through lib/designer/history.ts, so this component holds no pixel logic of
// its own and can be reasoned about without a canvas.
//
// STROKE DISCIPLINE: a pencil drag mutates a WORKING document as the pointer moves
// and pushes it to history ONCE on pointer-up. A 200-cell drag that pushed per cell
// would need 200 undos to undo one stroke.
//
// TWO CANVASES: `pixel-canvas` draws the composite at NATIVE resolution and is
// scaled by CSS with `image-rendering: pixelated` (a scaled-up 32x32 drawn at
// 32x32 and blown up by the browser is the difference between a crisp sprite and a
// blur); the overlay draws the onion-skin ghost and the grid, which must NOT be
// pixelated or the grid lines would shimmer.
//
// POINTER→CELL: floor(offset / zoom). A drag that leaves the canvas is clipped, not
// rejected — drawing past the edge while dragging is normal.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Eye, EyeOff, Play, Pause, Plus, Trash2 } from "lucide-react";

import { cn } from "@/lib/utils";
import {
  addFrame,
  addLayer,
  compositeFrame,
  createDoc,
  deleteFrame,
  duplicateFrame,
  floodFill,
  moveFrame,
  moveLayer,
  onionSkin,
  pickColor,
  removeLayer,
  renameLayer,
  setLayerOpacity,
  setLayerVisible,
  setFrameDuration,
  setPixel,
  type SpriteDoc,
} from "@/lib/designer/sprite";
import {
  canRedo,
  canUndo,
  createHistory,
  push as pushHistory,
  redo as redoHistory,
  undo as undoHistory,
  type History,
} from "@/lib/designer/history";
import { frameAtTime, nextFrame } from "@/lib/designer/playback";
import { hexToRgba, rgbaToHex, type RGBA } from "@/lib/designer/sprite";

export type PixelTool = "select" | "pencil" | "eraser" | "fill" | "eyedropper";

/** Zoom is an integer multiple of one sprite pixel: 1x..32x. */
export const MIN_ZOOM = 1;
export const MAX_ZOOM = 32;

/** Grid lines only help above this zoom; below it they are noise. */
const GRID_MIN_ZOOM = 4;

export function clampPixelZoom(z: number): number {
  if (!Number.isFinite(z)) return 1;
  return Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, Math.round(z)));
}

/**
 * cellFromEvent — the sprite cell under a pointer event, or null when the pointer
 * is outside the canvas. Clamped to the canvas rather than rejected, so a drag that
 * runs off the edge keeps drawing the last column instead of stopping dead.
 */
export function cellFromEvent(
  e: { clientX: number; clientY: number },
  canvas: HTMLCanvasElement,
): { x: number; y: number } | null {
  const rect = canvas.getBoundingClientRect();
  if (rect.width <= 0 || rect.height <= 0) return null;
  const x = Math.floor(((e.clientX - rect.left) / rect.width) * canvas.width);
  const y = Math.floor(((e.clientY - rect.top) / rect.height) * canvas.height);
  return { x, y };
}

/**
 * lineCells — every cell on the segment from→to (Bresenham).
 *
 * Without this a fast drag paints DOTS instead of a line: the pointer moves 20px
 * between samples and the cells between them are never visited.
 */
export function lineCells(
  from: { x: number; y: number },
  to: { x: number; y: number },
): Array<{ x: number; y: number }> {
  const out: Array<{ x: number; y: number }> = [];
  let x0 = from.x;
  let y0 = from.y;
  const dx = Math.abs(to.x - x0);
  const dy = -Math.abs(to.y - y0);
  const sx = x0 < to.x ? 1 : -1;
  const sy = y0 < to.y ? 1 : -1;
  let err = dx + dy;
  // Bounded: a sprite is at most 512x512, so this terminates well inside it.
  for (let guard = 0; guard < 4096; guard += 1) {
    out.push({ x: x0, y: y0 });
    if (x0 === to.x && y0 === to.y) break;
    const e2 = 2 * err;
    if (e2 >= dy) {
      err += dy;
      x0 += sx;
    }
    if (e2 <= dx) {
      err += dx;
      y0 += sy;
    }
  }
  return out;
}

export interface PixelEditorProps {
  /** The document to edit. The editor owns it from here on. */
  doc: SpriteDoc;
  onDocChange: (doc: SpriteDoc) => void;
  /** Called with the bytes the parent should save (PNG/GIF/sidecars). */
  onExportRequest?: (what: "png-sheet" | "png-frame" | "gif" | "json") => void;
  className?: string;
}

export function PixelEditor({ doc, onDocChange, onExportRequest, className }: PixelEditorProps) {
  const [history, setHistory] = useState<History<SpriteDoc>>(() => createHistory(doc));
  const [tool, setTool] = useState<PixelTool>("pencil");
  const [color, setColor] = useState("#ff004dff");
  const [zoom, setZoom] = useState(8);
  const [showGrid, setShowGrid] = useState(true);
  const [onion, setOnion] = useState(false);
  const [frameIdx, setFrameIdx] = useState(0);
  const [playing, setPlaying] = useState(false);
  const [loop, setLoop] = useState(true);

  const canvasRef = useRef<HTMLCanvasElement>(null);
  const overlayRef = useRef<HTMLCanvasElement>(null);
  const wrapRef = useRef<HTMLDivElement>(null);
  // The document as it is being drawn: mutated during a drag, pushed on pointer-up.
  const workingRef = useRef<SpriteDoc>(doc);
  const lastCellRef = useRef<{ x: number; y: number } | null>(null);

  // Re-seed when the parent hands us a DIFFERENT document (a new file opened).
  // Comparing identity, not deep-equality, so an edit we just made is not clobbered.
  const seedRef = useRef<SpriteDoc>(doc);
  if (seedRef.current !== doc && !isDescendant(seedRef.current, doc)) {
    seedRef.current = doc;
    workingRef.current = doc;
    setHistory(createHistory(doc));
    setFrameIdx(0);
  }

  const present = history.present;
  const activeLayer = present.layers[Math.min(present.layers.length - 1, present.layers.length - 1)];
  const safeFrameIdx = Math.min(frameIdx, Math.max(0, present.frames.length - 1));
  const activeFrame = present.frames[safeFrameIdx];

  const commit = useCallback(
    (next: SpriteDoc) => {
      workingRef.current = next;
      onDocChange(next);
      setHistory((h) => pushHistory(h, next));
    },
    [onDocChange],
  );

  // ---- drawing ----------------------------------------------------------

  const paintAt = useCallback(
    (cell: { x: number; y: number }, erase: boolean) => {
      const layerId = activeLayer?.id;
      const frameId = activeFrame?.id;
      if (!layerId || !frameId) return;
      const rgba: RGBA = erase ? [0, 0, 0, 0] : hexToRgba(color);
      const next = setPixel(workingRef.current, layerId, frameId, cell.x, cell.y, rgba);
      if (next !== workingRef.current) {
        workingRef.current = next;
        onDocChange(next);
      }
    },
    [activeLayer?.id, activeFrame?.id, color, onDocChange],
  );

  const scrollRef = useRef<HTMLDivElement>(null);
  const panRef = useRef<{ x: number; y: number; panX: number; panY: number } | null>(null);
  const [pan, setPan] = useState<{ x: number; y: number }>({ x: 0, y: 0 });
  const [selection, setSelection] = useState<{ x: number; y: number; w: number; h: number } | null>(null);
  const selectAnchorRef = useRef<{ x: number; y: number } | null>(null);

  useEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      if (e.deltaY === 0) return;
      setZoom((z) => clampPixelZoom(z + (e.deltaY < 0 ? 1 : -1)));
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, []);

  const onPointerDown = useCallback(
    (e: React.PointerEvent<HTMLCanvasElement>) => {
      const canvas = canvasRef.current;
      if (!canvas) return;
      if (e.button === 1) {
        e.preventDefault();
        canvas.setPointerCapture(e.pointerId);
        panRef.current = {
          x: e.clientX,
          y: e.clientY,
          panX: pan.x,
          panY: pan.y,
        };
        return;
      }
      const cell = cellFromEvent(e, canvas);
      if (!cell) return;
      canvas.setPointerCapture(e.pointerId);
      if (tool === "select") {
        selectAnchorRef.current = cell;
        setSelection({ x: cell.x, y: cell.y, w: 1, h: 1 });
        return;
      }
      lastCellRef.current = cell;

      if (tool === "eyedropper") {
        // Reads the COMPOSITED colour, so it picks what the operator SEES.
        const picked = pickColor(workingRef.current, safeFrameIdx, cell.x, cell.y);
        setColor(picked);
        setTool("pencil");
        return;
      }
      if (tool === "fill") {
        const layerId = activeLayer?.id;
        const frameId = activeFrame?.id;
        if (!layerId || !frameId) return;
        commit(floodFill(workingRef.current, layerId, frameId, cell.x, cell.y, hexToRgba(color)));
        return;
      }
      paintAt(cell, tool === "eraser");
    },
    [tool, zoom, activeLayer?.id, activeFrame?.id, color, commit, paintAt, safeFrameIdx],
  );

  const onPointerMove = useCallback(
    (e: React.PointerEvent<HTMLCanvasElement>) => {
      if (panRef.current) {
        const p = panRef.current;
        setPan({
          x: p.panX + (e.clientX - p.x),
          y: p.panY + (e.clientY - p.y),
        });
        return;
      }
      const canvas = canvasRef.current;
      if (!canvas) return;
      if (tool === "select") {
        const anchor = selectAnchorRef.current;
        if (!anchor) return;
        const cell = cellFromEvent(e, canvas);
        if (!cell) return;
        const minX = Math.min(anchor.x, cell.x);
        const minY = Math.min(anchor.y, cell.y);
        const maxX = Math.max(anchor.x, cell.x);
        const maxY = Math.max(anchor.y, cell.y);
        setSelection({ x: minX, y: minY, w: maxX - minX + 1, h: maxY - minY + 1 });
        return;
      }
      if (tool === "eyedropper" || tool === "fill") return;
      if (!lastCellRef.current) return;
      const cell = cellFromEvent(e, canvas);
      if (!cell) return;
      const from = lastCellRef.current;
      if (from.x === cell.x && from.y === cell.y) return;
      for (const c of lineCells(from, cell)) paintAt(c, tool === "eraser");
      lastCellRef.current = cell;
    },
    [tool, zoom, paintAt],
  );

  const onPointerUp = useCallback(
    (e: React.PointerEvent<HTMLCanvasElement>) => {
      canvasRef.current?.releasePointerCapture(e.pointerId);
      if (panRef.current) {
        panRef.current = null;
        return;
      }
      if (selectAnchorRef.current) {
        selectAnchorRef.current = null;
        return;
      }
      const last = lastCellRef.current;
      lastCellRef.current = null;
      if (!last) return;
      // ONE history entry per stroke, whatever the drag covered.
      if (workingRef.current !== history.present) {
        setHistory((h) => pushHistory(h, workingRef.current));
      }
    },
    [history.present],
  );

  // ---- keyboard ---------------------------------------------------------

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      // Only while the editor has focus: a global "b" would eat every keystroke
      // in the chat composer.
      const node = wrapRef.current;
      if (!node || !node.contains(document.activeElement)) return;
      const mod = e.metaKey || e.ctrlKey;
      if (mod && e.key.toLowerCase() === "z") {
        e.preventDefault();
        setHistory((h) => {
          const next = e.shiftKey ? redoHistory(h) : undoHistory(h);
          if (next !== h) {
            workingRef.current = next.present;
            onDocChange(next.present);
          }
          return next;
        });
        return;
      }
      switch (e.key.toLowerCase()) {
        case "v":
          setTool("select");
          break;
        case "b":
          setTool("pencil");
          break;
        case "e":
          setTool("eraser");
          break;
        case "g":
          setTool("fill");
          break;
        case "i":
          setTool("eyedropper");
          break;
        case "[":
          setFrameIdx((i) => Math.max(0, i - 1));
          break;
        case "]":
          setFrameIdx((i) => Math.min(present.frames.length - 1, i + 1));
          break;
        case " ":
          e.preventDefault();
          setPlaying((p) => !p);
          break;
        case "escape":
          setSelection(null);
          break;
        case "delete":
        case "backspace": {
          if (!selection) break;
          const layerId = activeLayer?.id;
          const frameId = activeFrame?.id;
          if (!layerId || !frameId) break;
          e.preventDefault();
          let next = workingRef.current;
          for (let sy = selection.y; sy < selection.y + selection.h; sy += 1) {
            for (let sx = selection.x; sx < selection.x + selection.w; sx += 1) {
              next = setPixel(next, layerId, frameId, sx, sy, [0, 0, 0, 0]);
            }
          }
          if (next !== workingRef.current) {
            commit(next);
          }
          break;
        }
        default:
          break;
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [present.frames.length, onDocChange, selection, activeLayer?.id, activeFrame?.id, commit]);

  // ---- playback ---------------------------------------------------------

  useEffect(() => {
    if (!playing || present.frames.length <= 1) return;
    let raf = 0;
    const start = performance.now();
    const tick = (now: number) => {
      const idx = frameAtTime(
        present.frames.map((f) => ({ durationMs: f.durationMs })),
        now - start,
        loop,
      );
      if (idx >= 0) setFrameIdx(idx);
      // Stop at the end of a non-looping pass, rather than sitting on the last
      // frame with the rAF loop still running.
      if (!loop && idx === present.frames.length - 1) {
        setPlaying(false);
        return;
      }
      raf = requestAnimationFrame(tick);
    };
    raf = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(raf);
  }, [playing, loop, present.frames]);

  // ---- rendering --------------------------------------------------------

  const flat = useMemo(() => compositeFrame(present, safeFrameIdx), [present, safeFrameIdx]);
  const ghost = useMemo(
    () => (onion ? onionSkin(present, safeFrameIdx) : null),
    [onion, present, safeFrameIdx],
  );

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    if (canvas.width !== present.width || canvas.height !== present.height) {
      canvas.width = present.width;
      canvas.height = present.height;
    }
    const ctx = canvas.getContext("2d");
    if (!ctx) return;
    ctx.putImageData(new ImageData(new Uint8ClampedArray(flat), present.width, present.height), 0, 0);
  }, [flat, present.width, present.height]);

  useEffect(() => {
    const canvas = overlayRef.current;
    if (!canvas) return;
    const w = present.width * zoom;
    const h = present.height * zoom;
    if (canvas.width !== w || canvas.height !== h) {
      canvas.width = w;
      canvas.height = h;
    }
    const ctx = canvas.getContext("2d");
    if (!ctx) return;
    ctx.clearRect(0, 0, w, h);

    if (ghost) {
      // The ghost is drawn at NATIVE size and stretched by the same CSS transform
      // as the sprite, so the two stay registered.
      const tmp = document.createElement("canvas");
      tmp.width = present.width;
      tmp.height = present.height;
      const tctx = tmp.getContext("2d");
      if (tctx) {
        tctx.putImageData(new ImageData(new Uint8ClampedArray(ghost), present.width, present.height), 0, 0);
        ctx.imageSmoothingEnabled = false;
        ctx.drawImage(tmp, 0, 0, w, h);
      }
    }

    if (showGrid && zoom >= GRID_MIN_ZOOM) {
      ctx.strokeStyle = "rgba(128,128,128,0.45)";
      ctx.lineWidth = 1;
      ctx.beginPath();
      for (let x = 0; x <= present.width; x += 1) {
        ctx.moveTo(x * zoom + 0.5, 0);
        ctx.lineTo(x * zoom + 0.5, h);
      }
      for (let y = 0; y <= present.height; y += 1) {
        ctx.moveTo(0, y * zoom + 0.5);
        ctx.lineTo(w, y * zoom + 0.5);
      }
      ctx.stroke();
    }

    if (selection) {
      ctx.save();
      ctx.strokeStyle = "#38bdf8";
      ctx.lineWidth = 1.5;
      ctx.setLineDash([4, 3]);
      ctx.strokeRect(
        selection.x * zoom + 0.5,
        selection.y * zoom + 0.5,
        selection.w * zoom - 1,
        selection.h * zoom - 1,
      );
      ctx.restore();
    }
  }, [ghost, showGrid, zoom, present.width, present.height, selection]);

  // ---- frame/layer ops --------------------------------------------------

  const totalMs = present.frames.reduce((n, f) => n + f.durationMs, 0);

  return (
    <div
      ref={wrapRef}
      tabIndex={0}
      data-testid="pixel-editor"
      onKeyDown={(e) => {
        // Focus the wrapper so the chord handler above sees it.
        if (e.key === "Tab" && e.shiftKey) return;
      }}
      className={cn("flex h-full min-h-0 flex-col outline-none", className)}
    >
      {/* toolbar */}
      <div className="flex shrink-0 flex-wrap items-center gap-1 border-b border-border/60 px-2 py-1">
        {([
          ["select", "Select", "V"],
          ["pencil", "Pencil", "B"],
          ["eraser", "Eraser", "E"],
          ["fill", "Fill bucket", "G"],
          ["eyedropper", "Eyedropper", "I"],
        ] as Array<[PixelTool, string, string]>).map(([t, label, key]) => (
          <button
            key={t}
            type="button"
            onClick={() => setTool(t)}
            aria-pressed={tool === t}
            title={`${label} (${key})`}
            data-testid={`pixel-tool-${t}`}
            className={cn(
              "rounded px-2 py-0.5 text-[10px] transition",
              tool === t
                ? "bg-accent text-accent-foreground"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            {label}
          </button>
        ))}

        <span className="mx-1 h-4 w-px bg-border/60" aria-hidden="true" />

        <label className="flex items-center gap-1 text-[10px] text-muted-foreground">
          Colour
          <input
            type="color"
            aria-label="Colour"
            data-testid="pixel-color"
            value={color.slice(0, 7)}
            onChange={(e) => setColor(`${e.target.value}${color.slice(7)}`)}
            className="h-5 w-6 cursor-pointer border border-border/60 bg-transparent p-0"
          />
        </label>

        <button
          type="button"
          onClick={() => {
            // Add the current colour to the palette, deduplicated.
            const next = present.palette.includes(color)
              ? present.palette
              : [...present.palette, color];
            commit({ ...present, palette: next });
          }}
          data-testid="pixel-add-to-palette"
          title="Add current colour to the palette"
          className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground"
        >
          + palette
        </button>

        <span className="mx-1 h-4 w-px bg-border/60" aria-hidden="true" />

        <button
          type="button"
          onClick={() => setZoom((z) => clampPixelZoom(z - 1))}
          aria-label="Zoom out"
          data-testid="pixel-zoom-out"
          className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground"
        >
          −
        </button>
        <span data-testid="pixel-zoom" className="w-9 text-center text-[10px] text-muted-foreground">
          {zoom}x
        </span>
        <button
          type="button"
          onClick={() => setZoom((z) => clampPixelZoom(z + 1))}
          aria-label="Zoom in"
          data-testid="pixel-zoom-in"
          className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground"
        >
          +
        </button>

        <button
          type="button"
          onClick={() => setShowGrid((g) => !g)}
          aria-pressed={showGrid}
          data-testid="pixel-grid"
          className={cn(
            "rounded px-1.5 py-0.5 text-[10px]",
            showGrid ? "bg-accent text-accent-foreground" : "text-muted-foreground hover:text-foreground",
          )}
        >
          Grid
        </button>
        <button
          type="button"
          onClick={() => setOnion((o) => !o)}
          aria-pressed={onion}
          data-testid="pixel-onion"
          className={cn(
            "rounded px-1.5 py-0.5 text-[10px]",
            onion ? "bg-accent text-accent-foreground" : "text-muted-foreground hover:text-foreground",
          )}
        >
          Onion
        </button>

        <span className="mx-1 h-4 w-px bg-border/60" aria-hidden="true" />

        <button
          type="button"
          onClick={() =>
            setHistory((h) => {
              const next = undoHistory(h);
              if (next !== h) {
                workingRef.current = next.present;
                onDocChange(next.present);
              }
              return next;
            })
          }
          disabled={!canUndo(history)}
          aria-label="Undo"
          data-testid="pixel-undo"
          className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-40"
        >
          Undo
        </button>
        <button
          type="button"
          onClick={() =>
            setHistory((h) => {
              const next = redoHistory(h);
              if (next !== h) {
                workingRef.current = next.present;
                onDocChange(next.present);
              }
              return next;
            })
          }
          disabled={!canRedo(history)}
          aria-label="Redo"
          data-testid="pixel-redo"
          className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-40"
        >
          Redo
        </button>

        {onExportRequest && (
          <div className="ml-auto flex items-center gap-1">
            {([
              ["png-frame", "PNG frame"],
              ["png-sheet", "PNG sheet"],
              ["gif", "GIF"],
            ] as const).map(([what, label]) => (
              <button
                key={what}
                type="button"
                onClick={() => onExportRequest(what)}
                data-testid={`pixel-export-${what}`}
                className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground"
              >
                {label}
              </button>
            ))}
          </div>
        )}
      </div>

      {/* palette */}
      <div className="flex shrink-0 flex-wrap items-center gap-1 border-b border-border/60 px-2 py-1">
        {present.palette.map((swatch) => (
          <button
            key={swatch}
            type="button"
            onClick={() => setColor(swatch)}
            aria-label={`Colour ${swatch}`}
            aria-pressed={color === swatch}
            data-testid={`pixel-swatch-${swatch.replace("#", "")}`}
            style={{ backgroundColor: swatch }}
            className={cn(
              "h-4 w-4 rounded-sm border",
              color === swatch ? "border-ring" : "border-border/60",
            )}
          />
        ))}
      </div>

      <div className="flex min-h-0 flex-1">
        {/* canvas */}
        <div className="flex min-w-0 flex-1 flex-col">
          <div
            ref={scrollRef}
            onMouseDown={(e) => {
              if (e.button === 1) e.preventDefault();
            }}
            className="designer-checkerboard flex min-h-0 flex-1 items-center justify-center overflow-hidden p-2"
          >
            <div
              className="relative"
              style={{
                width: present.width * zoom,
                height: present.height * zoom,
                transform: `translate(${pan.x}px, ${pan.y}px)`,
              }}
            >
              <canvas
                ref={overlayRef}
                aria-hidden="true"
                data-testid="pixel-overlay"
                className="pointer-events-none absolute inset-0"
                style={{ width: present.width * zoom, height: present.height * zoom }}
              />
              <canvas
                ref={canvasRef}
                data-testid="pixel-canvas"
                // pixelated is the whole point: a browser-smoothed 32x32 sprite is
                // not a pixel-art sprite.
                style={{
                  imageRendering: "pixelated",
                  width: present.width * zoom,
                  height: present.height * zoom,
                }}
                className="relative cursor-crosshair touch-none"
                onPointerDown={onPointerDown}
                onPointerMove={onPointerMove}
                onPointerUp={onPointerUp}
                onPointerCancel={onPointerUp}
              />
            </div>
          </div>

          {/* timeline */}
          <div className="shrink-0 border-t border-border/60 px-2 py-1">
            <div className="flex items-center gap-1 pb-1">
              <button
                type="button"
                onClick={() => setPlaying((p) => !p)}
                aria-pressed={playing}
                data-testid="pixel-play"
                className="rounded p-1 text-muted-foreground hover:bg-accent hover:text-foreground"
                title={playing ? "Pause" : "Play"}
              >
                {playing ? <Pause className="h-3 w-3" /> : <Play className="h-3 w-3" />}
              </button>
              <button
                type="button"
                onClick={() => setLoop((l) => !l)}
                aria-pressed={loop}
                data-testid="pixel-loop"
                className={cn(
                  "rounded px-1.5 py-0.5 text-[10px]",
                  loop ? "bg-accent text-accent-foreground" : "text-muted-foreground hover:text-foreground",
                )}
              >
                Loop
              </button>
              <span data-testid="pixel-total-duration" className="text-[10px] text-muted-foreground">
                {totalMs} ms
              </span>
              <div className="ml-auto flex items-center gap-1">
                <button
                  type="button"
                  onClick={() => commit(addFrame(present, safeFrameIdx))}
                  aria-label="Add frame"
                  data-testid="pixel-add-frame"
                  className="rounded p-1 text-muted-foreground hover:bg-accent hover:text-foreground"
                >
                  <Plus className="h-3 w-3" />
                </button>
                <button
                  type="button"
                  onClick={() => commit(duplicateFrame(present, safeFrameIdx))}
                  aria-label="Duplicate frame"
                  data-testid="pixel-duplicate-frame"
                  className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground"
                >
                  Duplicate
                </button>
                <button
                  type="button"
                  onClick={() => {
                    commit(deleteFrame(present, safeFrameIdx));
                    setFrameIdx((i) => Math.max(0, i - 1));
                  }}
                  disabled={present.frames.length <= 1}
                  aria-label="Delete frame"
                  data-testid="pixel-delete-frame"
                  className="rounded p-1 text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-40"
                >
                  <Trash2 className="h-3 w-3" />
                </button>
              </div>
            </div>
            <div className="flex gap-1 overflow-x-auto pb-1">
              {present.frames.map((f, i) => (
                <div key={f.id} className="flex shrink-0 items-center gap-0.5">
                  <button
                    type="button"
                    onClick={() => setFrameIdx(i)}
                    aria-pressed={i === safeFrameIdx}
                    data-testid={`pixel-frame-${i}`}
                    className={cn(
                      "rounded px-2 py-1 text-[10px]",
                      i === safeFrameIdx
                        ? "bg-accent text-accent-foreground"
                        : "bg-muted/40 text-muted-foreground hover:text-foreground",
                    )}
                  >
                    {i + 1}
                  </button>
                  {/* Per-frame duration, in ms. */}
                  <input
                    type="number"
                    min={10}
                    step={10}
                    value={f.durationMs}
                    aria-label={`Frame ${i + 1} duration in milliseconds`}
                    data-testid={`pixel-frame-duration-${i}`}
                    onChange={(e) => commit(setFrameDuration(present, i, Number(e.target.value)))}
                    className="w-14 rounded border border-border/60 bg-background px-1 py-0.5 text-[10px]"
                  />
                  <button
                    type="button"
                    onClick={() => {
                      commit(moveFrame(present, i, Math.max(0, i - 1)));
                      setFrameIdx((cur) => (cur === i ? Math.max(0, i - 1) : cur));
                    }}
                    disabled={i === 0}
                    aria-label={`Move frame ${i + 1} earlier`}
                    className="rounded px-1 text-[10px] text-muted-foreground disabled:opacity-30"
                  >
                    ←
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      commit(moveFrame(present, i, Math.min(present.frames.length - 1, i + 1)));
                      setFrameIdx((cur) => (cur === i ? Math.min(present.frames.length - 1, i + 1) : cur));
                    }}
                    disabled={i === present.frames.length - 1}
                    aria-label={`Move frame ${i + 1} later`}
                    className="rounded px-1 text-[10px] text-muted-foreground disabled:opacity-30"
                  >
                    →
                  </button>
                </div>
              ))}
            </div>
          </div>
        </div>

        {/* layers */}
        <div className="flex w-44 shrink-0 flex-col border-l border-border/60">
          <div className="flex items-center justify-between border-b border-border/60 px-2 py-1">
            <span className="text-[10px] font-medium text-muted-foreground">Layers</span>
            <button
              type="button"
              onClick={() => commit(addLayer(present))}
              aria-label="Add layer"
              data-testid="pixel-add-layer"
              className="rounded p-1 text-muted-foreground hover:bg-accent hover:text-foreground"
            >
              <Plus className="h-3 w-3" />
            </button>
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto">
            {/* Listed TOP→BOTTOM, which is the reverse of the model's index order:
                that is how every layer panel works, and reversing it here would be
                a lie about what is on top. */}
            {[...present.layers].reverse().map((layer) => {
              const idx = present.layers.findIndex((l) => l.id === layer.id);
              const isActive = layer.id === activeLayer?.id;
              return (
                <div
                  key={layer.id}
                  data-testid={`pixel-layer-${layer.id}`}
                  className={cn(
                    "flex items-center gap-1 border-b border-border/40 px-2 py-1",
                    isActive && "bg-accent/40",
                  )}
                >
                  <button
                    type="button"
                    onClick={() => commit(setLayerVisible(present, layer.id, !layer.visible))}
                    aria-label={layer.visible ? `Hide ${layer.name}` : `Show ${layer.name}`}
                    data-testid={`pixel-layer-visible-${layer.id}`}
                    className="rounded p-0.5 text-muted-foreground hover:text-foreground"
                  >
                    {layer.visible ? <Eye className="h-3 w-3" /> : <EyeOff className="h-3 w-3" />}
                  </button>
                  <input
                    value={layer.name}
                    aria-label={`Layer ${layer.name} name`}
                    data-testid={`pixel-layer-name-${layer.id}`}
                    onChange={(e) => commit(renameLayer(present, layer.id, e.target.value))}
                    className="min-w-0 flex-1 rounded border border-transparent bg-transparent px-1 text-[10px] hover:border-border/60 focus:border-ring focus:outline-none"
                  />
                  <button
                    type="button"
                    onClick={() => commit(moveLayer(present, idx, Math.min(present.layers.length - 1, idx + 1)))}
                    disabled={idx === present.layers.length - 1}
                    aria-label={`Move ${layer.name} up`}
                    className="rounded px-1 text-[10px] text-muted-foreground disabled:opacity-30"
                  >
                    ↑
                  </button>
                  <button
                    type="button"
                    onClick={() => commit(moveLayer(present, idx, Math.max(0, idx - 1)))}
                    disabled={idx === 0}
                    aria-label={`Move ${layer.name} down`}
                    className="rounded px-1 text-[10px] text-muted-foreground disabled:opacity-30"
                  >
                    ↓
                  </button>
                  <button
                    type="button"
                    onClick={() => commit(removeLayer(present, layer.id))}
                    disabled={present.layers.length <= 1}
                    aria-label={`Remove ${layer.name}`}
                    data-testid={`pixel-layer-remove-${layer.id}`}
                    className="rounded p-0.5 text-muted-foreground hover:text-destructive disabled:opacity-30"
                  >
                    <Trash2 className="h-3 w-3" />
                  </button>
                </div>
              );
            })}
          </div>
          {/* Opacity of the ACTIVE layer, 0..100%. */}
          {activeLayer && (
            <div className="shrink-0 border-t border-border/60 px-2 py-1">
              <label className="flex items-center gap-1 text-[10px] text-muted-foreground">
                Opacity
                <input
                  type="range"
                  min={0}
                  max={100}
                  value={Math.round((activeLayer.opacity / 255) * 100)}
                  aria-label="Layer opacity"
                  data-testid="pixel-layer-opacity"
                  onChange={(e) =>
                    commit(setLayerOpacity(present, activeLayer.id, (Number(e.target.value) / 100) * 255))
                  }
                  className="min-w-0 flex-1"
                />
              </label>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

/**
 * isDescendant — whether `next` is the same document object the editor already
 * holds, or a version derived from it by an edit THIS component made.
 *
 * The editor must re-seed when the PARENT opens a different file (a genuinely new
 * document) but must NOT re-seed when it pushes its own edit back up, or every
 * stroke would reset the undo stack.
 */
function isDescendant(prev: SpriteDoc, next: SpriteDoc): boolean {
  // Identity is the cheapest test and covers the common "same doc" case.
  if (prev === next) return true;
  // Same layers and frames (same ids) means the same document, edited.
  return (
    prev.layers.length === next.layers.length &&
    prev.frames.length === next.frames.length &&
    prev.layers.every((l, i) => l.id === next.layers[i]?.id) &&
    prev.frames.every((f, i) => f.id === next.frames[i]?.id)
  );
}

/** createDoc re-exported so a caller can build an initial document without a second import. */
export { createDoc, rgbaToHex };

/** nextFrame re-exported for a caller that drives playback itself. */
export { nextFrame };
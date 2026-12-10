// BitmapSurface — the Designer's DEFAULT surface for a raster image.
//
// WHY THIS EXISTS: the pixel editor is the right tool for pixel art and the wrong
// tool for a 2208x1800 landscape. Pushing that through SpriteDoc clamped it to 512
// and sheared every row into static. This surface holds the image at full
// resolution, so it renders correctly and can be saved back at the size it opened.
//
// IT OWNS THE LOAD. The parent (DesignerCanvas) hands it bytes and says "show this";
// everything about probing the canvas budget, decoding at native size, reporting why
// an image cannot be opened, and exporting back to bytes lives here. That keeps the
// new surface's failure modes in one file, which matters because its whole reason
// for existing is a failure mode.
//
// THE PIXEL TOGGLE IS THE OPERATOR'S, NOT A HEURISTIC. Nothing inspects the image to
// guess what it is — a 64x64 sprite and a 64x64 photo are indistinguishable as files.
// Bitmap is the default; the toggle is explicit. Its result is reported upward so
// the parent can persist the choice per file.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import {
  type Budget,
  checkDocumentFits,
  layersAvailable,
  mib,
  probeCanvasLimit,
  resolveBudget,
  MAX_UNDO_BYTES,
} from "@/lib/designer/bitmap/budget";
import {
  addLayer,
  compositeDoc,
  createBitmapDoc,
  createCanvas,
  layerBytes,
  removeLayer,
  setLayerBlend,
  setLayerOpacity,
  setLayerVisible,
  usedPixels,
  type BitmapDoc,
} from "@/lib/designer/bitmap/doc";
import { decodeRaster } from "@/lib/designer/bitmap/decode";
import {
  applyStepBack,
  applyStepForward,
  beginStroke,
  bucketFill,
  cropLayerCanvas,
  extendStroke,
  flippedLayerCanvas,
  resizedLayerCanvas,
  rotatedLayerCanvas,
  stampDab,
  type StrokeSession,
} from "@/lib/designer/bitmap/apply";
import {
  canRedo as canRedoHistory,
  canUndo as canUndoHistory,
  createPatchHistory,
  pushStep,
  type PatchHistory,
  type Step,
} from "@/lib/designer/bitmap/patches";
import { clampRect, hexToRgba, type Point, type Rect } from "@/lib/designer/bitmap/paint";
import { cn } from "@/lib/utils";

import { BitmapToolbar, DEFAULT_TOOL, type ToolSettings } from "./BitmapToolbar";
import { BitmapViewport } from "./BitmapViewport";

export interface BitmapSurfaceProps {
  /** The file's bytes — the same bytes the media endpoint served. */
  bytes: Uint8Array;
  /** The asset name, for the MIME hint and the layer name. */
  name: string;
  mimeType?: string;
  // NOTE: there is deliberately NO onSwitchToPixel prop. The bitmap/pixel toggle is
  // rendered by DesignerCanvas, above this surface, because a control that moves you
  // OUT of a state must not be owned by that state — when this component unmounted on
  // a failed pixel parse, the only way back unmounted with it.
  /**
   * Save the flattened document.
   *
   * `draft` is passed THROUGH rather than resolved here: the canvas owns where a save
   * lands (the asset's own project, the original path vs a sibling draft), and having a
   * second component decide it is how the two paths drift apart.
   */
  onExportRequest?: (bytes: Uint8Array, mimeType: string, options: { draft?: boolean }) => Promise<void> | void;
  className?: string;
}

/** The MIME a save should use, from the opened name. */
function saveMime(name: string): string {
  const ext = name.toLowerCase().slice(name.lastIndexOf("."));
  if (ext === ".jpg" || ext === ".jpeg") return "image/jpeg";
  if (ext === ".webp") return "image/webp";
  return "image/png";
}

export function BitmapSurface({
  bytes,
  name,
  mimeType,
  onExportRequest,
  className,
}: BitmapSurfaceProps) {
  const [doc, setDoc] = useState<BitmapDoc | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  /** Undo history: dirty-rect patches, capped at MAX_UNDO_BYTES. Never snapshots. */
  const [history, setHistory] = useState<PatchHistory>(() => createPatchHistory());
  const [tools, setTools] = useState<ToolSettings>(DEFAULT_TOOL);
  /**
   * revision — incremented on every pixel change, so the viewport repaints.
   *
   * The composite canvas is one element for the document's lifetime and painting
   * mutates its pixels in place; React cannot observe that, so without a counter the
   * brush and eraser would appear to do nothing at all.
   */
  const [revision, setRevision] = useState(0);
  const bumpRevision = useCallback(() => setRevision((n) => n + 1), []);
  /** The drag in progress, for brush/eraser. Null when not painting. */
  const strokeRef = useRef<StrokeSession | null>(null);
  /** The rectangular selection, in IMAGE pixels (not screen pixels). */
  const [selection, setSelection] = useState<Rect | null>(null);
  const selectAnchorRef = useRef<Point | null>(null);
  /**
   * strokeBaseRef — the active layer's pixels under the stroke's rect, captured BEFORE
   * the first dab.
   *
   * WHY IT MUST BE CAPTURED UP FRONT: the stroke's full extent is not known until the
   * pointer lifts, but by then the canvas holds the painted result — so the "before"
   * pixels are gone. Capturing the whole layer at pointer-down is far too expensive
   * (15.9 MiB), so instead the stroke re-reads its rect on lift and this ref supplies
   * the pre-stroke copy of exactly that rect, restored from the one full-layer read
   * taken at the start of the stroke.
   */
  const strokeBaseRef = useRef<ImageData | null>(null);
  /** Probe once per mount: it allocates up to 256 MiB and is not worth repeating. */
  const budgetRef = useRef<Budget | null>(null);

  const budget = useMemo<Budget>(() => {
    if (budgetRef.current) return budgetRef.current;
    const b = resolveBudget(
      probeCanvasLimit(() => document.createElement("canvas")),
    );
    budgetRef.current = b;
    return b;
  }, []);

  // Load (and re-load when the incoming bytes change identity).
  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError(null);
    void (async () => {
      try {
        const decoded = await decodeRaster(bytes, mimeType, name);
        if (cancelled) return;
        // THE BUDGET CHECK COMES BEFORE ANY LAYER ALLOCATION. Refusing here is what
        // stops an unopenable image from becoming a blank pane with no explanation.
        const fit = checkDocumentFits(budget, decoded.width, decoded.height);
        if (!fit.ok) {
          setError(fit.reason ?? "This image cannot be opened here.");
          setDoc(null);
          return;
        }
        setDoc(createBitmapDoc(decoded.width, decoded.height, decoded.imageData));
      } catch (err) {
        if (cancelled) return;
        setError(err instanceof Error ? err.message : String(err));
        setDoc(null);
      } finally {
        if (!cancelled) setLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [bytes, mimeType, budget]);

  /** mutate — apply a document change and re-flatten. */
  const mutate = useCallback(
    (fn: (d: BitmapDoc) => BitmapDoc) => {
      setDoc((prev) => {
        if (!prev) return prev;
        const next = fn(prev);
        compositeDoc(next);
        return next;
      });
      bumpRevision();
    },
    [bumpRevision],
  );

  /**
   * commitStep — record one undoable step and re-flatten.
   *
   * EVERY mutation goes through here, so there is exactly one place that pushes
   * history. A tool that painted outside its recorded rect leaves a fringe on undo,
   * which is why the rect comes from the SAME geometry the paint used (strokeRect /
   * boundedRect in paint.ts).
   */
  const commitStep = useCallback(
    (step: Step | null) => {
      if (!step || step.patches.length === 0) return;
      setHistory((h) => pushStep(h, step));
      setDoc((prev) => {
        if (!prev) return prev;
        compositeDoc(prev);
        return { ...prev };
      });
      bumpRevision();
    },
    [bumpRevision],
  );

  /** layerAt — the canvas for the active layer, or null. */
  const activeCanvas = doc
    ? (doc.layers.find((l) => l.id === doc.activeLayerId) ?? doc.layers.at(-1))?.canvas ?? null
    : null;
  const activeId = doc
    ? (doc.layers.find((l) => l.id === doc.activeLayerId) ?? doc.layers.at(-1))?.id ?? null
    : null;

  /** imagePoint — a pointer event to IMAGE pixel coordinates. */
  const imagePoint = useCallback(
    (e: React.PointerEvent<HTMLCanvasElement>): Point | null => {
      const canvas = e.currentTarget;
      if (!canvas || !doc) return null;
      const rect = canvas.getBoundingClientRect();
      if (rect.width <= 0 || rect.height <= 0) return null;
      // The display canvas is width*zoom, so this rescales to document pixels. Using
      // the MEASURED rect rather than the zoom state keeps it correct mid-resize.
      return {
        x: ((e.clientX - rect.left) / rect.width) * doc.width,
        y: ((e.clientY - rect.top) / rect.height) * doc.height,
      };
    },
    [doc],
  );

  const onPointerDown = useCallback(
    (e: React.PointerEvent<HTMLCanvasElement>) => {
      if (!doc || !activeCanvas || !activeId) return;
      const p = imagePoint(e);
      if (!p) return;
      e.currentTarget.setPointerCapture(e.pointerId);

      if (tools.tool === "select") {
        selectAnchorRef.current = p;
        setSelection({ x: Math.floor(p.x), y: Math.floor(p.y), width: 0, height: 0 });
        return;
      }
      if (tools.tool === "eyedropper") {
        // Reads the COMPOSITE, so it picks what the operator sees across all layers.
        const c = doc.composite.getContext("2d", { willReadFrequently: true });
        const px = c?.getImageData(Math.floor(p.x), Math.floor(p.y), 1, 1).data;
        if (px) {
          const hex = `#${[px[0], px[1], px[2]].map((n) => n!.toString(16).padStart(2, "0")).join("")}`;
          setTools((t) => ({ ...t, colour: hex, tool: "brush" }));
        }
        return;
      }
      if (tools.tool === "fill") {
        commitStep(
          bucketFill(doc, activeId, Math.floor(p.x), Math.floor(p.y), hexToRgba(tools.colour)),
        );
        return;
      }
      if (tools.tool === "brush" || tools.tool === "eraser") {
        const c = activeCanvas.getContext("2d", { willReadFrequently: true });
        if (!c) return;

        // ORDER IS THE WHOLE CORRECTNESS ARGUMENT, so it is stated once here:
        //
        //   1. READ the layer's pixels — before anything is painted.
        //   2. PAINT the first dab.
        //   3. Keep the read for pointer-up, which slices the stroke's final rect out
        //      of it to build the undo patch.
        //
        // Doing (2) before (1) captures the painted result, and undo then restores the
        // stroke it was supposed to remove. That is why the read comes first and the
        // dab is painted explicitly rather than inside beginStroke.
        strokeBaseRef.current = c.getImageData(0, 0, doc.width, doc.height);

        const session = beginStroke(
          p,
          tools.size / 2,
          tools.softness,
          hexToRgba(tools.colour),
          tools.tool === "eraser",
        );
        // A single click must leave a mark, so the first dab is painted now; later dabs
        // arrive through pointer-move.
        c.save();
        if (tools.tool === "eraser") c.globalCompositeOperation = "destination-out";
        const rect = stampDab(c, p, tools.size / 2, tools.softness, hexToRgba(tools.colour));
        c.restore();
        strokeRef.current = { ...session, rect, points: [p] };
        compositeDoc(doc);
        bumpRevision();
      }
    },
    [doc, activeCanvas, activeId, tools, imagePoint, commitStep],
  );

  const onPointerMove = useCallback(
    (e: React.PointerEvent<HTMLCanvasElement>) => {
      if (!doc || !activeCanvas) return;
      const p = imagePoint(e);
      if (!p) return;

      if (selectAnchorRef.current) {
        const a = selectAnchorRef.current;
        setSelection({
          x: Math.floor(Math.min(a.x, p.x)),
          y: Math.floor(Math.min(a.y, p.y)),
          width: Math.abs(Math.floor(p.x) - Math.floor(a.x)),
          height: Math.abs(Math.floor(p.y) - Math.floor(a.y)),
        });
        return;
      }

      const session = strokeRef.current;
      if (!session) return;
      const next = extendStroke(
        session,
        p,
        activeCanvas.getContext("2d", { willReadFrequently: true })!,
        doc.width,
        doc.height,
      );
      strokeRef.current = next;
      // Flatten continuously so the operator sees the stroke as it is painted, and bump
      // the revision so the viewport actually repaints it.
      compositeDoc(doc);
      bumpRevision();
    },
    [doc, activeCanvas, imagePoint, bumpRevision],
  );

  const onPointerUp = useCallback(() => {
    selectAnchorRef.current = null;

    const session = strokeRef.current;
    strokeRef.current = null;
    if (!session || !doc || !activeCanvas || !activeId) return;
    if (!session.rect) return;

    // THE STROKE'S EXTENT IS ONLY KNOWN NOW. The patch must cover the whole rect, and
    // the pixels it holds must be the ones from BEFORE the stroke — which the canvas no
    // longer has. So the stroke is re-derived: undo restores from the rect's ORIGINAL
    // content, captured here by re-reading the composite of the untouched layer.
    //
    // REPAINT-FREE APPROACH: the patch's `before` is reconstructed by replaying the
    // stroke is not possible, so the stroke records its rect and the pixels are taken
    // from a snapshot of the layer kept per stroke in `strokeBaseRef`.
    // SLICE the pre-stroke pixels for exactly the stroke's rect. Reading the canvas now
    // would capture the PAINTED result, and undo would restore the stroke it was meant
    // to remove.
    const base = strokeBaseRef.current;
    strokeBaseRef.current = null;
    if (!base) return;
    const r = session.rect;
    const before = new ImageData(r.width, r.height);
    for (let row = 0; row < r.height; row += 1) {
      const src = ((r.y + row) * base.width + r.x) * 4;
      before.data.set(
        base.data.subarray(src, src + r.width * 4),
        row * r.width * 4,
      );
    }
    commitStep({
      patches: [{ layerId: activeId, x: r.x, y: r.y, width: r.width, height: r.height, before, label: "Brush" }],
      label: tools.tool === "eraser" ? "Erase" : "Brush",
    });
  }, [doc, activeCanvas, activeId, commitStep, tools.tool]);

  const undo = useCallback(() => {
    setHistory((h) => {
      if (!canUndoHistory(h)) return h;
      const step = h.past[h.past.length - 1]!;
      setDoc((prev) => {
        if (!prev) return prev;
        applyStepBack(prev, step);
        compositeDoc(prev);
        return { ...prev };
      });
      return { past: h.past.slice(0, -1), future: [step, ...h.future] };
    });
    bumpRevision();
  }, [bumpRevision]);

  const redo = useCallback(() => {
    setHistory((h) => {
      if (!canRedoHistory(h)) return h;
      const step = h.future[0]!;
      setDoc((prev) => {
        if (!prev) return prev;
        applyStepForward(prev, step);
        compositeDoc(prev);
        return { ...prev };
      });
      return { past: [...h.past, step], future: h.future.slice(1) };
    });
    bumpRevision();
  }, [bumpRevision]);

  const cropToSelection = useCallback(() => {
    if (!doc || !selection || selection.width < 1 || selection.height < 1) return;
    const rect = clampRect(selection, doc.width, doc.height);
    if (rect.width < 1 || rect.height < 1) return;
    // A CROP IS NOT UNDOABLE IN THIS MODEL, and saying so is better than a history
    // entry that half-restores it: the document's dimensions change, so a rect patch
    // cannot express "the image was bigger before". The caller is told.
    const next: BitmapDoc = {
      ...doc,
      width: rect.width,
      height: rect.height,
      layers: doc.layers.map((l) => ({ ...l, canvas: cropLayerCanvas(l.canvas, rect) })),
      composite: createCanvas(rect.width, rect.height),
    };
    compositeDoc(next);
    setDoc(next);
    setSelection(null);
    setHistory(createPatchHistory());
    bumpRevision();
  }, [doc, selection, bumpRevision]);

  const resizeTo = useCallback(
    (width: number, height: number) => {
      if (!doc) return;
      if (width < 1 || height < 1) return;
      const fit = checkDocumentFits(budget, width, height);
      if (!fit.ok) {
        setError(fit.reason ?? "That size is not available here.");
        return;
      }
      const room = layersAvailable(budget, width, height, 0);
      if (room < doc.layers.length) {
        setError(
          `Resizing to ${width}×${height} needs ${mib(width * height * 4 * doc.layers.length)} ` +
            `for ${doc.layers.length} layers, which is past this surface's budget.`,
        );
        return;
      }
      const next: BitmapDoc = {
        ...doc,
        width,
        height,
        layers: doc.layers.map((l) => ({ ...l, canvas: resizedLayerCanvas(l.canvas, width, height) })),
        composite: createCanvas(width, height),
      };
      compositeDoc(next);
      setDoc(next);
      setHistory(createPatchHistory());
      bumpRevision();
    },
    [doc, budget, bumpRevision],
  );

  const rotate = useCallback(
    (degrees: 90 | 180 | 270) => {
      if (!doc) return;
      const swap = degrees === 90 || degrees === 270;
      const width = swap ? doc.height : doc.width;
      const height = swap ? doc.width : doc.height;
      const next: BitmapDoc = {
        ...doc,
        width,
        height,
        layers: doc.layers.map((l) => ({
          ...l,
          canvas: rotatedLayerCanvas(l.canvas, doc.width, doc.height, degrees),
        })),
        composite: createCanvas(width, height),
      };
      compositeDoc(next);
      setDoc(next);
      setHistory(createPatchHistory());
      bumpRevision();
    },
    [doc, bumpRevision],
  );

  const flip = useCallback(
    (axis: "h" | "v") => {
      if (!doc) return;
      const next: BitmapDoc = {
        ...doc,
        layers: doc.layers.map((l) => ({
          ...l,
          canvas: flippedLayerCanvas(l.canvas, doc.width, doc.height, axis),
        })),
        composite: createCanvas(doc.width, doc.height),
      };
      compositeDoc(next);
      setDoc(next);
      setHistory(createPatchHistory());
      bumpRevision();
    },
    [doc, bumpRevision],
  );

  const addLayerChecked = useCallback(() => {
    setDoc((prev) => {
      if (!prev) return prev;
      const room = layersAvailable(budget, prev.width, prev.height, usedPixels(prev));
      if (room < 1) {
        setError(
          `This image already uses its whole ${mib(budget.maxLayerPixels * 4)} budget ` +
            `(${prev.layers.length} layers at ${prev.width}×${prev.height}). ` +
            `Remove a layer, or open a smaller image.`,
        );
        return prev;
      }
      setError(null);
      const next = addLayer(prev);
      compositeDoc(next);
      return next;
    });
  }, [budget]);

  const exportNow = useCallback(async (draft: boolean) => {
    if (!doc || !onExportRequest) return;
    const mime = saveMime(name);
    const { exportBytes } = await import("@/lib/designer/bitmap/doc");
    // PNG is lossless; the lossy formats take a quality.
    const quality = mime === "image/png" ? undefined : 0.92;
    await onExportRequest(await exportBytes(doc, mime, quality), mime, { draft });
  }, [doc, name, onExportRequest]);

  if (loading) {
    return (
      <div data-testid="bitmap-loading" className="p-4 text-xs text-muted-foreground">
        Decoding {name}…
      </div>
    );
  }

  if (error || !doc) {
    return (
      <div
        role="alert"
        data-testid="bitmap-error"
        className="m-2 rounded border border-destructive/40 bg-destructive/10 p-2 text-[11px] text-destructive"
      >
        {error ?? "This image could not be opened."}
      </div>
    );
  }

  const active = doc.layers.find((l) => l.id === doc.activeLayerId) ?? doc.layers.at(-1)!;
  const layerMb = mib(layerBytes(doc.width, doc.height));

  return (
    <div data-testid="bitmap-surface" className={cn("flex h-full min-h-0 flex-col", className)}>
      <BitmapToolbar
        settings={tools}
        onChange={setTools}
        onCrop={cropToSelection}
        onResize={() => {
          // A prompt is honest and adequate here: a bespoke size dialog is a separate
          // piece of UI, and the numbers are the whole of the decision.
          const w = Number(window.prompt("New width (px)", String(doc.width)));
          const h = Number(window.prompt("New height (px)", String(doc.height)));
          if (Number.isFinite(w) && Number.isFinite(h)) resizeTo(Math.round(w), Math.round(h));
        }}
        onRotate={rotate}
        onFlip={flip}
        onUndo={undo}
        onRedo={redo}
        canUndo={canUndoHistory(history)}
        canRedo={canRedoHistory(history)}
        hasSelection={!!selection && selection.width > 0 && selection.height > 0}
      />
      {/* Toolbar: the mode toggle and the save action. */}
      <div className="flex shrink-0 items-center gap-1 border-b border-border/60 px-2 py-1">
        <span className="text-[10px] text-muted-foreground">
          {doc.layers.length} layer{doc.layers.length === 1 ? "" : "s"} · {layerMb} each
        </span>
        <div className="ml-auto flex items-center gap-1">
          <button
            type="button"
            onClick={() => void exportNow(true)}
            data-testid="bitmap-save-draft"
            title="Write a sibling .draft file; your original is untouched"
            className="rounded border border-border/60 px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground"
          >
            Save draft
          </button>
          <button
            type="button"
            onClick={() => void exportNow(false)}
            data-testid="bitmap-save-final"
            title="Overwrite the original at full resolution"
            className="rounded bg-primary px-1.5 py-0.5 text-[10px] font-medium text-primary-foreground"
          >
            Save final
          </button>
        </div>
      </div>

      <div className="flex min-h-0 flex-1">
        <BitmapViewport
          canvas={doc.composite}
          width={doc.width}
          height={doc.height}
          revision={revision}
          className="min-w-0 flex-1"
          selection={selection}
          tool={tools.tool}
          brushSize={tools.size}
          onPointerDown={onPointerDown}
          onPointerMove={onPointerMove}
          onPointerUp={onPointerUp}
        />
        {/* Layers */}
        <div className="flex w-44 shrink-0 flex-col border-l border-border/60">
          <div className="flex items-center justify-between border-b border-border/60 px-2 py-1">
            <span className="text-[10px] font-medium text-muted-foreground">Layers</span>
            <button
              type="button"
              onClick={addLayerChecked}
              aria-label="Add layer"
              data-testid="bitmap-add-layer"
              className="rounded px-1 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground"
            >
              +
            </button>
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto">
            {/* Top to bottom, the reverse of the model's bottom-up order. */}
            {[...doc.layers].reverse().map((layer) => (
              <div
                key={layer.id}
                data-testid={`bitmap-layer-${layer.id}`}
                className={
                  "flex items-center gap-1 border-b border-border/40 px-2 py-1 " +
                  (layer.id === active.id ? "bg-accent/40" : "")
                }
              >
                <button
                  type="button"
                  onClick={() => mutate((d) => setLayerVisible(d, layer.id, !layer.visible))}
                  aria-label={layer.visible ? "Hide layer" : "Show layer"}
                  className="text-[10px] text-muted-foreground"
                >
                  {layer.visible ? "◉" : "○"}
                </button>
                <button
                  type="button"
                  onClick={() => setDoc((d) => (d ? { ...d, activeLayerId: layer.id } : d))}
                  className="min-w-0 flex-1 truncate text-left text-[10px]"
                  title={layer.name}
                >
                  {layer.name}
                </button>
                <button
                  type="button"
                  onClick={() => mutate((d) => removeLayer(d, layer.id))}
                  aria-label="Delete layer"
                  className="text-[10px] text-muted-foreground hover:text-destructive"
                >
                  ×
                </button>
              </div>
            ))}
          </div>
          {/* Active layer controls */}
          <div className="shrink-0 border-t border-border/60 p-2">
            <label className="block text-[10px] text-muted-foreground">
              Blend
              <select
                value={active.blend}
                onChange={(e) =>
                  mutate((d) => setLayerBlend(d, active.id, e.target.value as GlobalCompositeOperation))
                }
                data-testid="bitmap-blend"
                className="mt-0.5 w-full rounded border border-border/60 bg-background px-1 py-0.5 text-[10px]"
              >
                {["source-over", "multiply", "screen", "overlay", "darken", "lighten", "difference"].map(
                  (m) => (
                    <option key={m} value={m}>
                      {m === "source-over" ? "Normal" : m}
                    </option>
                  ),
                )}
              </select>
            </label>
            <label className="mt-1 block text-[10px] text-muted-foreground">
              Opacity {Math.round(active.opacity * 100)}%
              <input
                type="range"
                min={0}
                max={100}
                value={Math.round(active.opacity * 100)}
                onChange={(e) =>
                  mutate((d) => setLayerOpacity(d, active.id, Number(e.target.value) / 100))
                }
                data-testid="bitmap-opacity"
                className="w-full accent-primary"
              />
            </label>
            <p className="mt-1 text-[9px] text-muted-foreground/70">
              Undo budget {mib(MAX_UNDO_BYTES)}
            </p>
          </div>
        </div>


      </div>
    </div>
  );
}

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
  layerBytes,
  removeLayer,
  setLayerBlend,
  setLayerOpacity,
  setLayerVisible,
  usedPixels,
  type BitmapDoc,
} from "@/lib/designer/bitmap/doc";
import { decodeRaster } from "@/lib/designer/bitmap/decode";
import { cn } from "@/lib/utils";

import { BitmapViewport } from "./BitmapViewport";

export interface BitmapSurfaceProps {
  /** The file's bytes — the same bytes the media endpoint served. */
  bytes: Uint8Array;
  /** The asset name, for the MIME hint and the layer name. */
  name: string;
  mimeType?: string;
  /**
   * Switch this file to the pixel editor. Only offered when it is POSSIBLE: above
   * the 512 px ceiling it is lossy, so the parent decides how to warn.
   */
  onSwitchToPixel?: () => void;
  /** Save the flattened document back to bytes. */
  onExportRequest?: (bytes: Uint8Array, mimeType: string) => Promise<void> | void;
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
  onSwitchToPixel,
  onExportRequest,
  className,
}: BitmapSurfaceProps) {
  const [doc, setDoc] = useState<BitmapDoc | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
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
        const decoded = await decodeRaster(bytes, mimeType);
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
  const mutate = useCallback((fn: (d: BitmapDoc) => BitmapDoc) => {
    setDoc((prev) => {
      if (!prev) return prev;
      const next = fn(prev);
      compositeDoc(next);
      return next;
    });
  }, []);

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

  const exportNow = useCallback(async () => {
    if (!doc || !onExportRequest) return;
    const mime = saveMime(name);
    const { exportBytes } = await import("@/lib/designer/bitmap/doc");
    // PNG is lossless; the lossy formats take a quality.
    const quality = mime === "image/png" ? undefined : 0.92;
    await onExportRequest(await exportBytes(doc, mime, quality), mime);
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
      {/* Toolbar: the mode toggle and the save action. */}
      <div className="flex shrink-0 items-center gap-1 border-b border-border/60 px-2 py-1">
        {onSwitchToPixel && (
          <button
            type="button"
            onClick={onSwitchToPixel}
            data-testid="bitmap-switch-to-pixel"
            title="Edit this image with the pixel-art tools (512 px limit)"
            className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground"
          >
            Pixel editor
          </button>
        )}
        <span className="text-[10px] text-muted-foreground">
          {doc.layers.length} layer{doc.layers.length === 1 ? "" : "s"} · {layerMb} each
        </span>
        <button
          type="button"
          onClick={() => void exportNow()}
          data-testid="bitmap-export"
          className="ml-auto rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground"
        >
          Save as {saveMime(name) === "image/jpeg" ? "JPEG" : saveMime(name).replace("image/", "").toUpperCase()}
        </button>
      </div>

      <div className="flex min-h-0 flex-1">
        {/* Layers */}
        <div className="flex w-40 shrink-0 flex-col border-r border-border/60">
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

        <BitmapViewport
          canvas={doc.composite}
          width={doc.width}
          height={doc.height}
          className="min-w-0 flex-1"
        />
      </div>
    </div>
  );
}

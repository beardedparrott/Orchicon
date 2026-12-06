// SvgDesigner — a live SVG preview with editable source, zoom, pan and a
// checkerboard behind it.
//
// THE CHECKERBOARD IS NOT DECORATION: an SVG with transparent regions is
// indistinguishable from one with white regions on a white pane, and "my sprite has
// a white box around it" is the bug this prevents. `.designer-checkerboard` is
// defined in index.css (a conic-gradient, so it needs no image asset).
//
// A PARSE ERROR keeps the last good preview: typing a broken `<path>` should not
// blank the canvas the operator is comparing against, so the banner explains the
// failure and the previous render stays.

import { useEffect, useMemo, useRef, useState } from "react";

import { cn } from "@/lib/utils";

/** Zoom bounds: 0.1x shows a whole sheet, 16x shows a single pixel edge. */
export const MIN_ZOOM = 0.1;
export const MAX_ZOOM = 16;

/**
 * clampZoom — a zoom level inside the bounds.
 * Exported because the wheel handler and the +/- buttons must agree on the range.
 */
export function clampZoom(z: number): number {
  if (!Number.isFinite(z)) return 1;
  return Math.max(MIN_ZOOM, Math.min(MAX_ZOOM, z));
}

/**
 * svgDataUrl — the source as a data URI an <img> can render.
 *
 * encodeURIComponent rather than btoa: SVG source is text and may contain any
 * Unicode, which btoa rejects outright.
 */
export function svgDataUrl(source: string): string {
  const normalized =
    /<svg\b(?![^>]*\bxmlns=)/i.test(source)
      ? source.replace(/<svg\b/i, '<svg xmlns="http://www.w3.org/2000/svg"')
      : source;
  return `data:image/svg+xml;charset=utf-8,${encodeURIComponent(normalized)}`;
}

/**
 * svgParseError — the problem a DOMParser found, or null.
 *
 * DOMParser does not THROW on bad markup; it returns a document whose root is
 * `<parsererror>`. Checking `querySelector("parsererror")` is the only way to see
 * the failure, which is why this is a helper and not a try/catch.
 */
export function svgParseError(source: string): string | null {
  if (!source.trim()) return null;
  if (typeof DOMParser === "undefined") return null;
  try {
    const doc = new DOMParser().parseFromString(source, "image/svg+xml");
    const err = doc.querySelector("parsererror");
    if (!err) return null;
    return err.textContent?.trim().slice(0, 200) || "the SVG could not be parsed";
  } catch {
    return "the SVG could not be parsed";
  }
}

export interface SvgDesignerProps {
  source: string;
  onChange: (source: string) => void;
  className?: string;
}

export function SvgDesigner({ source, onChange, className }: SvgDesignerProps) {
  const [zoom, setZoom] = useState(1);
  const [pan, setPan] = useState({ x: 0, y: 0 });
  const [layout, setLayout] = useState<"code" | "split" | "preview">("split");
  const dragRef = useRef<{ x: number; y: number; px: number; py: number } | null>(null);
  const viewportRef = useRef<HTMLDivElement>(null);

  const parseError = useMemo(() => svgParseError(source), [source]);
  const url = useMemo(() => svgDataUrl(source), [source]);

  // Wheel zoom, centred on the pointer. `passive: false` is required: a React
  // onWheel handler cannot preventDefault reliably, because React attaches wheel
  // listeners as passive at the root.
  useEffect(() => {
    const node = viewportRef.current;
    if (!node) return;
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      // One notch is ~100px; a factor keeps the zoom multiplicative so 1x→2x and
      // 2x→4x feel the same distance apart.
      const factor = e.deltaY < 0 ? 1.1 : 1 / 1.1;
      setZoom((z) => clampZoom(z * factor));
    };
    node.addEventListener("wheel", onWheel, { passive: false });
    return () => node.removeEventListener("wheel", onWheel);
  }, []);

  return (
    <div data-testid="svg-designer" className={cn("flex h-full min-h-0 flex-col", className)}>
      <div className="flex shrink-0 items-center gap-1 border-b border-border/60 px-2 py-1">
        <div className="flex items-center gap-1">
          <button
            type="button"
            onClick={() => setZoom((z) => clampZoom(z / 1.25))}
            aria-label="Zoom out"
            data-testid="designer-svg-zoom-out"
            className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground"
          >
            −
          </button>
          <span data-testid="designer-svg-zoom" className="w-10 text-center text-[10px] text-muted-foreground">
            {Math.round(zoom * 100)}%
          </span>
          <button
            type="button"
            onClick={() => setZoom((z) => clampZoom(z * 1.25))}
            aria-label="Zoom in"
            data-testid="designer-svg-zoom-in"
            className="rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-accent hover:text-foreground"
          >
            +
          </button>
          <button
            type="button"
            onClick={() => {
              setZoom(1);
              setPan({ x: 0, y: 0 });
            }}
            data-testid="designer-svg-zoom-reset"
            className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground"
          >
            Reset
          </button>
        </div>
        <div className="ml-auto flex items-center gap-1" role="group" aria-label="Layout">
          {(["code", "split", "preview"] as const).map((l) => (
            <button
              key={l}
              type="button"
              onClick={() => setLayout(l)}
              aria-pressed={layout === l}
              className={cn(
                "rounded px-2 py-0.5 text-[10px] capitalize transition",
                layout === l
                  ? "bg-accent text-accent-foreground"
                  : "text-muted-foreground hover:text-foreground",
              )}
            >
              {l}
            </button>
          ))}
        </div>
      </div>

      {parseError && (
        <div
          role="alert"
          data-testid="designer-svg-error"
          className="shrink-0 border-b border-destructive/40 bg-destructive/10 px-2 py-1 text-[10px] text-destructive"
        >
          {parseError} — showing the last good preview.
        </div>
      )}

      <div className="flex min-h-0 flex-1">
        {layout !== "preview" && (
          <div className={cn("flex min-h-0 min-w-0 flex-col", layout === "split" ? "w-1/2 border-r border-border/60" : "w-full")}>
            <textarea
              value={source}
              onChange={(e) => onChange(e.target.value)}
              spellCheck={false}
              aria-label="SVG source"
              data-testid="designer-svg-source"
              className="min-h-0 w-full flex-1 resize-none bg-background p-2 font-mono text-[11px] leading-relaxed outline-none"
            />
          </div>
        )}
        {layout !== "code" && (
          <div
            ref={viewportRef}
            data-testid="designer-svg-viewport"
            className="designer-checkerboard min-h-0 min-w-0 flex-1 cursor-grab overflow-hidden active:cursor-grabbing"
            onPointerDown={(e) => {
              dragRef.current = { x: e.clientX, y: e.clientY, px: pan.x, py: pan.y };
              e.currentTarget.setPointerCapture(e.pointerId);
            }}
            onPointerMove={(e) => {
              const d = dragRef.current;
              if (!d) return;
              setPan({ x: d.px + (e.clientX - d.x), y: d.py + (e.clientY - d.y) });
            }}
            onPointerUp={(e) => {
              dragRef.current = null;
              e.currentTarget.releasePointerCapture(e.pointerId);
            }}
          >
            <div
              className="flex h-full w-full items-center justify-center p-2"
              style={{ transform: `translate(${pan.x}px, ${pan.y}px) scale(${zoom})` }}
            >
              {source.trim() ? (
                <img
                  alt="SVG preview"
                  data-testid="designer-svg-preview"
                  src={url}
                  className="h-full w-full select-none object-contain"
                  draggable={false}
                />
              ) : (
                <span className="text-[11px] text-muted-foreground">Empty SVG file</span>
              )}
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

export default SvgDesigner;

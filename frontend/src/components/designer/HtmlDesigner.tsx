// HtmlDesigner — a live HTML page editor.
//
// THE SANDBOX IS THE POINT. The preview is an `<iframe sandbox="allow-scripts">`
// with NO `allow-same-origin`: the two together would let the previewed document
// reach back through `parent.document` and read the operator's session, which is
// exactly what a sandbox must prevent. A page that needs `localStorage` or a
// same-origin fetch will fail inside the preview, and that is correct — it should
// be tested on a real origin, not inside our app.
//
// The source is edited in a textarea and the preview follows on a 300 ms debounce,
// so typing does not re-create the iframe on every keystroke (which would restart
// any script and lose scroll/state mid-word).

import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import { cn } from "@/lib/utils";

import { FindInFileBar } from "../files/FindInFileBar";
import { findTextMatches, textareaScrollTopFor } from "../files/findInFile";
import { useFindInFile } from "../files/useFindInFile";

export type HtmlViewport = "desktop" | "tablet" | "mobile";
export type HtmlLayout = "code" | "split" | "preview";

/** Logical widths for the viewport presets. */
export const VIEWPORT_WIDTHS: Record<HtmlViewport, number> = {
  desktop: 1280,
  tablet: 768,
  mobile: 375,
};

/** How long the source waits before the preview is rebuilt, in ms. */
export const PREVIEW_DEBOUNCE_MS = 300;

export interface HtmlDesignerProps {
  /** The document's source. */
  source: string;
  onChange: (source: string) => void;
  /** Reports the debounced source the preview is actually showing. */
  onPreviewSource?: (source: string) => void;
  className?: string;
}

/**
 * useDebounced — a value that lags `value` by `delay` ms.
 * Extracted so the debounce is testable without mounting the component.
 */
export function useDebounced<T>(value: T, delay: number): T {
  const [debounced, setDebounced] = useState(value);
  useEffect(() => {
    const t = window.setTimeout(() => setDebounced(value), delay);
    return () => window.clearTimeout(t);
  }, [value, delay]);
  return debounced;
}

/**
 * previewScale — the CSS scale that fits a preset width into the pane.
 * Never above 1: a 375px mobile preview inside a wide pane is shown at its real
 * size, not stretched, because stretching a mobile layout is a lie about how it
 * renders.
 */
export function previewScale(paneWidth: number, targetWidth: number): number {
  if (paneWidth <= 0 || targetWidth <= 0) return 1;
  return Math.min(1, paneWidth / targetWidth);
}

export function HtmlDesigner({ source, onChange, onPreviewSource, className }: HtmlDesignerProps) {
  const [viewport, setViewport] = useState<HtmlViewport>("desktop");
  const [layout, setLayout] = useState<HtmlLayout>("split");
  const [paneSize, setPaneSize] = useState({ width: 0, height: 0 });
  const paneRef = useRef<HTMLDivElement>(null);
  const textareaRef = useRef<HTMLTextAreaElement>(null);

  // In-file search (AC3): match on the raw source, then select + scroll to the
  // active match in the textarea (same contract as MarkdownDesigner).
  const search = useCallback((q: string, cs: boolean) => findTextMatches(source, q, cs), [source]);
  const find = useFindInFile(search);

  useEffect(() => {
    // Matches only make sense in the source pane: if only the preview is showing,
    // open the split so the textarea (and its selection) is visible.
    if (find.open && layout === "preview") setLayout("split");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [find.open]);

  useEffect(() => {
    if (!find.open) return;
    const m = find.activeMatch;
    const node = textareaRef.current;
    if (!m || !node) return;
    node.setSelectionRange(m.start, m.end);
    const lineHeight = parseFloat(window.getComputedStyle(node).lineHeight) || 16;
    node.scrollTop = textareaScrollTopFor(source, m.start, lineHeight, node.clientHeight);
  }, [find.open, find.active, find.matches, find.activeMatch, source]);

  const debounced = useDebounced(source, PREVIEW_DEBOUNCE_MS);

  // Report what the preview is showing, so a "Note" can attach the RENDERED source
  // rather than a half-typed edit.
  useEffect(() => {
    onPreviewSource?.(debounced);
  }, [debounced, onPreviewSource]);

  // Measure the preview pane so the preset can be scaled into it.
  useEffect(() => {
    const node = paneRef.current;
    if (!node || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver((entries) => {
      for (const entry of entries) {
        setPaneSize({ width: entry.contentRect.width, height: entry.contentRect.height });
      }
    });
    ro.observe(node);
    return () => ro.disconnect();
  }, [layout]);

  const target = VIEWPORT_WIDTHS[viewport];
  const scale = useMemo(() => previewScale(paneSize.width, target), [paneSize.width, target]);

  return (
    <div
      data-testid="html-designer"
      className={cn("flex h-full min-h-0 flex-col", className)}
      onKeyDown={(e) => {
        find.onPaneKeyDown(e);
      }}
    >
      <div className="flex shrink-0 items-center gap-1 border-b border-border/60 px-2 py-1">
        <div className="flex items-center gap-1" role="group" aria-label="Viewport preset">
          {(["desktop", "tablet", "mobile"] as const).map((v) => (
            <button
              key={v}
              type="button"
              onClick={() => setViewport(v)}
              aria-pressed={viewport === v}
              data-viewport={v}
              data-testid={`designer-html-viewport-${v}`}
              className={cn(
                "rounded px-2 py-0.5 text-[10px] capitalize transition",
                viewport === v
                  ? "bg-accent text-accent-foreground"
                  : "text-muted-foreground hover:text-foreground",
              )}
            >
              {v}
            </button>
          ))}
        </div>
        <FindInFileBar find={find} onClose={() => textareaRef.current?.focus()} />
        <div className="ml-auto flex items-center gap-1" role="group" aria-label="Layout">
          {(["code", "split", "preview"] as const).map((l) => (
            <button
              key={l}
              type="button"
              onClick={() => setLayout(l)}
              aria-pressed={layout === l}
              data-layout-mode={l}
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

      <div className="flex min-h-0 flex-1">
        {layout !== "preview" && (
          <div className={cn("flex min-h-0 min-w-0 flex-col", layout === "split" ? "w-1/2 border-r border-border/60" : "w-full")}>
            <textarea
              ref={textareaRef}
              value={source}
              onChange={(e) => onChange(e.target.value)}
              spellCheck={false}
              aria-label="HTML source"
              data-testid="designer-html-source"
              className="min-h-0 w-full flex-1 resize-none bg-background p-2 font-mono text-[11px] leading-relaxed outline-none"
            />
          </div>
        )}
        {layout !== "code" && (
          <div ref={paneRef} className="flex min-h-0 min-w-0 flex-1 flex-col overflow-auto bg-muted/30">
            {debounced.trim() ? (
              <div
                style={{
                  width: target * scale,
                  height: paneSize.height > 0 ? paneSize.height : "100%",
                }}
                className="mx-auto shrink-0"
              >
                {/* sandbox="allow-scripts" and deliberately NOT allow-same-origin:
                    together they would let the previewed page read this document. */}
                <iframe
                  title="HTML preview"
                  data-testid="designer-html-preview"
                  sandbox="allow-scripts"
                  srcDoc={debounced}
                  style={{
                    width: target,
                    height:
                      paneSize.height > 0
                        ? scale < 1
                          ? Math.round(paneSize.height / scale)
                          : paneSize.height
                        : "100%",
                    border: 0,
                    transform: scale < 1 ? `scale(${scale})` : undefined,
                    transformOrigin: "top left",
                  }}
                />
              </div>
            ) : (
              <div className="flex flex-1 items-center justify-center p-4 text-[11px] text-muted-foreground">
                Empty HTML file
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
}

export default HtmlDesigner;

// media.tsx — the ONE place that decides what counts as renderable media in the Ask chat GUI.
//
// THREE CONSUMERS SHARE THIS MODULE, and that is the point of it being a module rather than three
// copies of a URL check:
//   1. `markdown.tsx`'s `img` component — images the model or the operator put inline in prose;
//   2. `AssistantBubble`'s attachments — `ChatMessage.attachments` on a durable row;
//   3. `ToolCard` — media a TOOL produced (MCP image content, a data: URI in a result blob).
// A safety policy that lives in three files is a policy that drifts out of three files, so the
// allow-list, the image-kind test and the zoom/lightbox interaction all live here once.
//
// WHY NOT <object>/<iframe>/inline <svg>: SEE isSafeMediaSrc. Everything image-shaped is rendered
// through <img src> and NOTHING ELSE. That is the entire XSS story and it is worth stating plainly,
// because it looks like a limitation and is in fact the mitigation: a browser does not execute
// script inside an SVG that was loaded as an IMAGE, so `<img src="data:image/svg+xml,…">` is inert,
// while inlining the same bytes with dangerouslySetInnerHTML would hand the transcript a live
// document. The transcript carries text a model wrote, so anything that can be inlined is hostile.

import { useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";

import { defaultUrlTransform } from "react-markdown";

import type { Attachment } from "@/api/gen/orchicon/api/v1/ask_orchicon_pb";
import { cn } from "@/lib/utils";
import {
  isInlineImagePath,
  projectMediaUrl,
  resolveProjectLink,
} from "@/lib/projectLinks";

// ----------------------------------------------------------------------------------------------
// 1. WHAT IS SAFE TO FETCH, AND WHAT COUNTS AS AN IMAGE
// ----------------------------------------------------------------------------------------------

/**
 * The image MIME types this client will draw. `svg+xml` is here BECAUSE it goes through <img> only —
 * see the file header. `image/jpg` is not a real type; it is normalised to `image/jpeg` below.
 */
export const SAFE_IMAGE_MIMES: readonly string[] = [
  "image/png",
  "image/jpeg",
  "image/webp",
  "image/gif",
  "image/svg+xml",
];

/**
 * A raster data URI: `data:image/<mime>;base64,…` or `data:image/<mime>,<urlencoded>`. The trailing
 * `[;,]` is what separates the MIME from the payload, so a string that only SAYS "data:image" fails.
 */
const SAFE_DATA_RASTER_RE = /^data:image\/(png|jpeg|jpg|webp|gif)[;,]/i;
/**
 * An SVG data URI, and it MUST be base64.
 *
 * SVG is the one type on this list that is a document rather than a bitmap: it can carry script,
 * external references and its own styling. Loaded through <img> a browser does not run that script
 * (see the file header), but there is no reason to hand the transcript a URL whose payload is raw
 * markup when base64 is one encoding away and is what every real producer emits. Requiring
 * `;base64,` also makes the payload opaque to a regex-based reader downstream, which matters for
 * redactMediaPayload.
 */
const SAFE_DATA_SVG_RE = /^data:image\/svg\+xml;base64,/i;

/**
 * isSafeMediaSrc is the URL allow-list.
 *
 * ALLOWED, and only these three shapes:
 *   - `/api/v1/…` — the control plane's own blob/media routes, resolved against the origin the SPA
 *     was served from (which is also what makes it work in the desktop shell);
 *   - `https://…` — a real external image, fetched by the browser with its own CORS rules;
 *   - `data:image/<png|jpeg|jpg|webp|gif>[;,]…` — a raster image already in the payload;
 *   - `data:image/svg+xml;base64,…` — an SVG, base64 ONLY (see SAFE_DATA_SVG_RE).
 *
 * EVERYTHING ELSE IS REJECTED, and the rejection list is the interesting half:
 *   - `http://` — mixed content on an https plane, silently broken for the operator;
 *   - `javascript:` / `vbscript:` — a URL is not a place to run script;
 *   - `data:text/html`, `data:image/svg+xml` delivered some other way — see the header;
 *   - `//evil.example/x.png` — a protocol-relative URL that would follow the page's scheme;
 *   - `foo.png`, `../x.png` — a RELATIVE path resolves against whatever route the operator is on,
 *     so `/ask/thing` + `foo.png` is a 404 at best and another tenant's asset at worst;
 *   - `file:///etc/passwd` — the desktop shell must not become a file browser.
 *
 * The test is a PREFIX/SHAPE test, not a parse: `new URL()` would happily resolve `foo.png`
 * against the document and hand back an https URL that then passes, which is the whole class of
 * bug this function exists to prevent.
 */
export function isSafeMediaSrc(src: unknown): src is string {
  if (typeof src !== "string") return false;
  const s = src.trim();
  if (s === "") return false;
  // /api/v1/ is a PLANE-RELATIVE path, so it must start with exactly one slash: "//api/v1/x" is
  // protocol-relative and would be fetched from the host the operator did not choose.
  if (s.startsWith("/api/v1/") && !s.startsWith("//")) return true;
  if (/^https:\/\//i.test(s)) return true;
  return SAFE_DATA_RASTER_RE.test(s) || SAFE_DATA_SVG_RE.test(s);
}

/**
 * mediaUrlTransform is react-markdown's `urlTransform` hook, widened to let a `data:image/` src
 * through.
 *
 * WHY IT IS NEEDED AT ALL: react-markdown 10 sanitises EVERY URL before a component sees it, and
 * its default drops anything that is not http(s)/mailto/tel — `data:` included. Without this hook an
 * inline `![chart](data:image/png;base64,…)` never reaches the `img` renderer, so the data-URI half
 * of the allow-list above would be dead code no matter how carefully it was written. For every key
 * EXCEPT `src` the default transform is delegated to untouched, so links, `href` and the rest keep
 * exactly today's behaviour.
 *
 * A rejected src becomes "" rather than the original: an empty src draws a broken-image box and
 * fetches nothing, which is the honest rendering of "we refused this". (The markdown `img`
 * component does not rely on this — it checks isSafeMediaSrc itself and renders text instead — so
 * the two checks are belt and braces, not a chain.)
 */
export function mediaUrlTransform(url: string, key: string): string {
  if (key === "src") return isSafeMediaSrc(url) ? url : "";
  // react-markdown's own transform takes the URL alone; it decides from the URL's shape, not the
  // attribute, so there is nothing else to hand it.
  return defaultUrlTransform(url);
}

/**
 * makeMediaUrlTransform — mediaUrlTransform, widened for a page that has a project bound.
 *
 * WHY A FACTORY: the plain `mediaUrlTransform` is stateless and right for every page that has no
 * project. The Ask page needs one more rule — a path the model wrote (`foo.png`, `./src/a.ts`,
 * `file:///proj/art/hero.png`) is not "unsafe", it is simply UNRESOLVED, and resolving it needs the
 * project's id and directory. Rather than teach the shared hook about projects, the page supplies them
 * here and everything else keeps the stateless hook byte-for-byte.
 *
 * TWO KEYS ARE HANDLED:
 *   - `src` of an INLINE IMAGE extension resolves to `/api/v1/projects/{id}/media?path=…`, which
 *     isSafeMediaSrc already allows, so the image renders inline instead of as
 *     `[image not rendered: …]`. A non-image or unresolvable src is left to mediaUrlTransform, which
 *     refuses it.
 *   - `href` of a RESOLVABLE project link (or any `file:` URL) is returned RAW rather than passed to
 *     defaultUrlTransform, which would blank it to "" and turn the link into a dead anchor pointing
 *     at the current route. The `a` renderer in markdown.tsx is what turns it into an in-app button —
 *     it never emits `href={file:…}`, so nothing here can put a `file://` link on screen.
 */
export function makeMediaUrlTransform(
  ctx: { projectId: string; projectDir: string } | null,
): (url: string, key: string) => string {
  const id = ctx?.projectId?.trim() ?? "";
  const dir = ctx?.projectDir ?? "";
  return (url: string, key: string): string => {
    if (id === "") return mediaUrlTransform(url, key);
    if (key === "src") {
      const link = resolveProjectLink(url, dir);
      if (link && isInlineImagePath(link.path)) return projectMediaUrl(id, link.path);
      return mediaUrlTransform(url, key);
    }
    if (key === "href") {
      // A `file:` URL or a resolvable project path is for the in-app renderer. Returning it raw is
      // safe precisely because the renderer replaces the anchor with a button.
      if (/^file:/i.test(url.trim()) || resolveProjectLink(url, dir)) return url;
      return defaultUrlTransform(url);
    }
    return mediaUrlTransform(url, key);
  };
}

/** normaliseMime lower-cases a MIME type and folds the `image/jpg` misspelling onto jpeg. */
export function normaliseMime(mime: string): string {
  const m = (mime ?? "").trim().toLowerCase();
  if (m === "image/jpg") return "image/jpeg";
  return m;
}

/** isImageMime reports whether a MIME type is one this client will draw. */
export function isImageMime(mime: string): boolean {
  return SAFE_IMAGE_MIMES.includes(normaliseMime(mime));
}

/**
 * isImageAttachment is the GUI's counterpart to the `attachment_type` discriminator on the wire:
 * an attachment is an image when the server SAID so (`attachmentType === "image"`), or when its
 * MIME type is an image even though the discriminator says "file". Both, because the server's
 * classifier and its MIME sniff are two different code paths and an operator who attached a
 * `.webp` should not have it demoted to a chip because a field was left empty.
 */
export function isImageAttachment(a: Attachment): boolean {
  if (!a) return false;
  if (a.attachmentType === "image") return true;
  return isImageMime(a.mimeType);
}

// ----------------------------------------------------------------------------------------------
// 2. HUMAN SIZES
// ----------------------------------------------------------------------------------------------

/**
 * formatBytes renders a byte count the way the TUI does (B / KB / MB, one decimal above 1 KB), so a
 * transcript read in the browser and the same transcript read in the terminal quote the same size.
 * A negative or NaN size renders "?" rather than a confidently wrong number.
 */
export function formatBytes(n: number): string {
  if (!Number.isFinite(n) || n < 0) return "?";
  if (n < 1000) return `${Math.round(n)} B`;
  if (n < 1_000_000) return `${(n / 1000).toFixed(1)} KB`;
  return `${(n / 1_000_000).toFixed(1)} MB`;
}

// ----------------------------------------------------------------------------------------------
// 3. THE "OPEN IN DESIGNER" SEAM (Task 2.2)
// ----------------------------------------------------------------------------------------------

/**
 * OPEN_IN_DESIGNER_EVENT is the window event a media tile fires when the operator asks to edit it.
 *
 * IT HAS A LISTENER: `useDesignerAutoOpen` (components/designer/useDesignerAutoOpen.ts) watches for
 * it and hands the media to the Designer as a URL asset. Firing a named CustomEvent is why a media
 * tile can be rendered by any component — a chat bubble, a tool card, an inline markdown image —
 * without any of them knowing where the Designer lives or which pane it sits in.
 *
 * WHAT THIS IS NOT: a prop drilled down from the page. A tile deep inside a transcript would need
 * the rail's open state and tab through four component signatures, and every new host of a tile
 * would have to thread them again.
 */
export const OPEN_IN_DESIGNER_EVENT = "orchicon:open-in-designer";

/** DesignerMedia is the payload of OPEN_IN_DESIGNER_EVENT. */
export type DesignerMedia = {
  src: string;
  name?: string;
  mimeType?: string;
};

/** openInDesigner dispatches OPEN_IN_DESIGNER_EVENT on window. */
export function openInDesigner(media: DesignerMedia): void {
  if (typeof window === "undefined") return;
  window.dispatchEvent(new CustomEvent<DesignerMedia>(OPEN_IN_DESIGNER_EVENT, { detail: media }));
}
// ----------------------------------------------------------------------------------------------
// 4. THE LIGHTBOX
// ----------------------------------------------------------------------------------------------

/**
 * MediaLightbox is the click-to-zoom overlay.
 *
 * IT RENDERS THROUGH A PORTAL, and that is not cosmetic. A transcript bubble is a stack of
 * `overflow-hidden` rounded shells (AssistantBubble and ToolCard both are), so an
 * absolutely-positioned child would be CLIPPED to the bubble instead of filling the screen. The
 * portal puts the overlay on document.body, where the only thing above it is the z-index.
 *
 * Closing is by backdrop click, by Escape, and by the Close button, because an overlay that answers
 * one of those three but not the others is an overlay people get stuck behind. Escape is a
 * window-level listener while open (not on the img) so it works no matter where focus has drifted.
 */
export function MediaLightbox({
  src,
  name,
  mimeType,
  pixelated = false,
  onOpenInDesigner,
  onClose,
}: {
  src: string;
  name?: string;
  mimeType?: string;
  pixelated?: boolean;
  onOpenInDesigner?: (m: DesignerMedia) => void;
  onClose: () => void;
}) {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  const open = onOpenInDesigner ?? openInDesigner;
  const media: DesignerMedia = { src, name, mimeType };

  if (typeof document === "undefined") return null;
  return createPortal(
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/80 p-6"
      data-testid="media-lightbox"
      role="dialog"
      aria-modal="true"
      aria-label="Image preview"
      onClick={onClose}
    >
      <div className="flex max-h-full max-w-full flex-col items-center gap-2" onClick={(e) => e.stopPropagation()}>
        <img
          src={src}
          alt={name ?? "Image preview"}
          className={cn(
            "max-h-[85vh] max-w-[90vw] rounded object-contain",
            pixelated && "[image-rendering:pixelated]",
          )}
        />
        <div className="flex items-center gap-2 text-xs text-white/80">
          {name && <span className="truncate font-mono">{name}</span>}
          <button
            type="button"
            data-testid="open-in-designer"
            onClick={() => open(media)}
            className="rounded bg-white/10 px-2 py-1 font-medium text-white hover:bg-white/20"
          >
            Open in Designer
          </button>
          <button
            type="button"
            data-testid="media-lightbox-close"
            onClick={onClose}
            className="rounded bg-white/10 px-2 py-1 font-medium text-white hover:bg-white/20"
          >
            Close
          </button>
        </div>
      </div>
    </div>,
    document.body,
  );
}

// ----------------------------------------------------------------------------------------------
// 5. THE THUMBNAIL
// ----------------------------------------------------------------------------------------------

/** PIXEL_ART_MAX is the largest natural dimension still considered pixel art. */
const PIXEL_ART_MAX = 128;
/** PIXEL_ART_UPSCALE is the thumbnail's natural-pixel multiplier for pixel art. */
const PIXEL_ART_UPSCALE = 4;
/** PIXEL_ART_CAP keeps an upscaled thumbnail from becoming a wall. */
const PIXEL_ART_CAP = 320;

/**
 * MediaImage is ONE image tile: a lazy thumbnail that opens MediaLightbox on click, plus an
 * "Open in Designer" button in the lightbox.
 *
 * IT RENDERS A <span> ROOT, NOT A <div>. Markdown images sit inside a <p> (CommonMark puts an image
 * in a paragraph), and a <div> inside a <p> is invalid HTML that React will hoist and the browser
 * will re-parent, which silently breaks surrounding markup. The lightbox escapes through a portal,
 * so a span root costs nothing.
 *
 * PIXEL ART IS UPSCALED, ON PURPOSE. A 32x32 sprite drawn at 32 CSS pixels on a 2x display is a
 * blur of interpolated greys; `image-rendering: pixelated` plus a 4x upscale shows the artist's
 * actual pixels. The threshold is the natural size, not the file size, because that is what the
 * image IS.
 */
export function MediaImage({
  src,
  alt = "",
  name,
  mimeType,
  pixelated,
  onOpenInDesigner,
  className,
}: {
  src: string;
  alt?: string;
  name?: string;
  mimeType?: string;
  /** Force pixel-art rendering for a known sprite. Off by default (measured from natural size). */
  pixelated?: boolean;
  onOpenInDesigner?: (m: DesignerMedia) => void;
  className?: string;
}) {
  const [zoomed, setZoomed] = useState(false);
  const [dims, setDims] = useState<{ w: number; h: number } | null>(null);
  const imgRef = useRef<HTMLImageElement | null>(null);

  // A rejected src draws NOTHING, not a broken-image icon: the point of the allow-list is that the
  // transcript never tries to fetch what it refused.
  if (!isSafeMediaSrc(src)) return null;

  const isPixel = pixelated === true || (!!dims && dims.w > 0 && dims.w <= PIXEL_ART_MAX && dims.h <= PIXEL_ART_MAX);
  // Upscaled size for pixel art only; every other image keeps its natural size and is capped by
  // max-h-80 in the class list.
  const style = isPixel && dims
    ? { width: Math.min(dims.w * PIXEL_ART_UPSCALE, PIXEL_ART_CAP) }
    : undefined;

  return (
    <span className={cn("inline-block align-middle", className)}>
      <img
        ref={imgRef}
        src={src}
        alt={alt || name || "image"}
        title={name ?? undefined}
        loading="lazy"
        decoding="async"
        style={style}
        onClick={() => setZoomed(true)}
        onLoad={(e) => {
          const el = e.currentTarget;
          if (el.naturalWidth && el.naturalHeight) setDims({ w: el.naturalWidth, h: el.naturalHeight });
        }}
        className={cn(
          "max-h-80 max-w-full cursor-zoom-in rounded border border-border/60 object-contain",
          isPixel && "[image-rendering:pixelated]",
        )}
      />
      {zoomed && (
        <MediaLightbox
          src={src}
          name={name ?? alt}
          mimeType={mimeType}
          pixelated={isPixel}
          onOpenInDesigner={onOpenInDesigner}
          onClose={() => setZoomed(false)}
        />
      )}
    </span>
  );
}

// ----------------------------------------------------------------------------------------------
// 6. ATTACHMENTS ON A MESSAGE
// ----------------------------------------------------------------------------------------------

/**
 * AttachmentList draws `ChatMessage.attachments` under the assistant's prose: images as MediaImage
 * tiles, everything else as a metadata chip.
 *
 * EVERY attachment gets a line of some kind, and that is the rule. An audio or PDF attachment with
 * no player is not "nothing to show" — it is a fact the operator needs (they attached a spec and it
 * is there). The chip carries name + MIME + size and links only when the URL passes the allow-list,
 * so the same honesty the TUI's `[media: …]` fallback line delivers is delivered here.
 */
export function AttachmentList({
  attachments,
  onOpenInDesigner,
  className,
}: {
  attachments: Attachment[];
  onOpenInDesigner?: (m: DesignerMedia) => void;
  className?: string;
}) {
  const images = useMemo(
    () => attachments.filter((a) => isImageAttachment(a) && isSafeMediaSrc(a.url)),
    [attachments],
  );
  const rest = useMemo(() => attachments.filter((a) => !images.includes(a)), [attachments, images]);
  if (images.length === 0 && rest.length === 0) return null;

  return (
    <div className={cn("mt-2 space-y-2", className)} data-testid="attachment-list">
      {images.length > 0 && (
        <div className="flex flex-wrap gap-2">
          {images.map((a, i) => (
            <MediaImage
              key={`${a.name}-${i}`}
              src={a.url}
              alt={a.name}
              name={a.name}
              mimeType={a.mimeType}
              onOpenInDesigner={onOpenInDesigner}
            />
          ))}
        </div>
      )}
      {rest.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {rest.map((a, i) => {
            const label = `${a.name || "attachment"} (${a.mimeType || "unknown"}, ${formatBytes(Number(a.size))})`;
            return isSafeMediaSrc(a.url) ? (
              <a
                key={`${a.name}-${i}`}
                href={a.url}
                target="_blank"
                rel="noopener noreferrer"
                // Task 4/11: a non-image attachment is a DOWNLOAD, not a document to render — the
                // blob route already answers with Content-Disposition: attachment; the attribute
                // makes the click a save in every webview the desktop app wraps.
                download={a.name || undefined}
                className="truncate rounded border border-border/60 bg-muted/40 px-1.5 py-0.5 text-xs text-muted-foreground hover:text-foreground"
              >
                📎 {label}
              </a>
            ) : (
              <span
                key={`${a.name}-${i}`}
                className="truncate rounded border border-border/60 bg-muted/40 px-1.5 py-0.5 text-xs text-muted-foreground"
              >
                📎 {label}
              </span>
            );
          })}
        </div>
      )}
    </div>
  );
}

// ----------------------------------------------------------------------------------------------
// 7. MEDIA A TOOL PRODUCED
// ----------------------------------------------------------------------------------------------

/** ToolMedia is one image found inside a tool result. */
export type ToolMedia = {
  src: string;
  mimeType: string;
  /** Decoded byte count, for the redaction label. */
  bytes: number;
};

/** MAX_TOOL_MEDIA caps the tiles a single tool row draws. */
const MAX_TOOL_MEDIA = 8;

/** DATA_URI_RE finds a base64 data: image URI inside an arbitrary JSON string. */
const DATA_URI_RE = /data:image\/(png|jpeg|jpg|webp|gif|svg\+xml);base64,[A-Za-z0-9+/=]+/g;

/** base64Bytes is the decoded size of a base64 payload (4 chars → 3 bytes, less padding). */
function base64Bytes(b64: string): number {
  const clean = b64.replace(/=+$/, "");
  return Math.max(0, Math.floor((clean.length * 3) / 4));
}

function pushMedia(out: ToolMedia[], src: string, mime: string) {
  const m = normaliseMime(mime);
  if (!isImageMime(m) || !isSafeMediaSrc(src)) return;
  if (out.some((x) => x.src === src)) return;
  out.push({ src, mimeType: m, bytes: src.startsWith("data:") ? base64Bytes(src.split("base64,")[1] ?? "") : 0 });
}

/**
 * extractToolMedia finds the images inside a tool result.
 *
 * IT HAS TO BE TOLERANT, because a tool result is whatever the tool returned: an MCP image content
 * block, a JSON object with a URL, or a base64 blob pasted into a plain string by some adapter. Three
 * shapes are recognised, and a result that matches none yields [] so the row draws exactly what it
 * drew before this feature existed.
 *
 *  1. MCP image content — `{type:"image", data, mimeType}`, alone, in an array, or under `.content`;
 *  2. a URL object — `{url|src|uri, mimeType|mime_type}` whose URL passes the allow-list;
 *  3. a `data:image/…;base64,…` string anywhere in the raw text.
 *
 * JSON.parse failure is NOT an error: the raw string is scanned for data URIs instead, which is the
 * shape a non-JSON tool result actually takes.
 */
export function extractToolMedia(output: string): ToolMedia[] {
  if (!output) return [];
  const out: ToolMedia[] = [];
  const walk = (node: unknown, depth: number) => {
    if (out.length >= MAX_TOOL_MEDIA || depth > 6 || node == null) return;
    if (typeof node === "string") {
      for (const m of node.matchAll(DATA_URI_RE)) pushMedia(out, m[0], `image/${m[1]}`);
      return;
    }
    if (Array.isArray(node)) {
      for (const child of node) walk(child, depth + 1);
      return;
    }
    if (typeof node !== "object") return;
    const o = node as Record<string, unknown>;
    // Shape 1: MCP image content block.
    if (o.type === "image" && typeof o.data === "string" && o.data.length > 0) {
      const mime = typeof o.mimeType === "string" ? o.mimeType : typeof o.mime_type === "string" ? o.mime_type : "image/png";
      pushMedia(out, `data:${normaliseMime(mime)};base64,${o.data}`, mime);
    }
    // Shape 2: a URL to an image.
    const url = typeof o.url === "string" ? o.url : typeof o.src === "string" ? o.src : typeof o.uri === "string" ? o.uri : "";
    const mime = typeof o.mimeType === "string" ? o.mimeType : typeof o.mime_type === "string" ? o.mime_type : "";
    if (url) pushMedia(out, url, mime || "image/png");
    for (const v of Object.values(o)) walk(v, depth + 1);
  };

  let parsed: unknown = output;
  try {
    parsed = JSON.parse(output);
  } catch {
    // Not JSON — fall through to the raw scan, which handles shape 3 on its own.
  }
  walk(parsed, 0);
  return out.slice(0, MAX_TOOL_MEDIA);
}

/**
 * redactMediaPayload replaces every base64 blob in a tool result with a short label, so the `<pre>`
 * output view shows `<image/png, 12.3 KB>` instead of forty thousand characters of base64 that the
 * operator cannot read and would scroll past.
 *
 * THE ORIGINAL IS STILL COPIABLE — ToolCard's copy button copies `tool.output`, not this. Redaction
 * is a DISPLAY concern only, and keeping it that way means an operator who wants the raw payload can
 * still have it.
 */
const LONG_B64_RE = /[A-Za-z0-9+/_-]{200,}={0,2}/;
const MCP_DATA_FIELD_RE = /("data"\s*:\s*")([A-Za-z0-9+/=_-]{200,})(")/g;
const FIRST_MIME_RE = /"m(?:imeType|ime_type)"\s*:\s*"([^"]+)"/;

/**
 * redactMediaPayload replaces every base64 blob in a tool result with a short label, so the `<pre>`
 * output view shows `<image/png, 12.3 KB>` instead of forty thousand characters of base64 that the
 * operator cannot read and would scroll past.
 *
 * TWO SHAPES ARE REDACTED, because a result carries its pixels either way: a `data:image/…` URI
 * (anywhere in the text, JSON or not) and an MCP image content block, where the bytes live in a
 * sibling `"data"` field of a long base64 string.
 *
 * THE ORIGINAL IS STILL COPIABLE — ToolCard's copy button copies `tool.output`, not this. Redaction
 * is a DISPLAY concern only, and keeping it that way means an operator who wants the raw payload can
 * still have it.
 */
export function redactMediaPayload(output: string): string {
  if (!output) return output;
  const withDataURIs = output.replace(DATA_URI_RE, (m) => {
    const mime = normaliseMime(m.slice("data:image/".length).split(/[;,]/)[0]);
    return `<${mime}, ${formatBytes(base64Bytes(m.split("base64,")[1] ?? ""))}>`;
  });
  // An MCP block's own bytes: the MIME is taken from the block's sibling field when the result
  // carries one, and from nothing when it does not — a label is a hint, not a claim.
  const mimeMatch = withDataURIs.match(FIRST_MIME_RE);
  const mime = mimeMatch ? normaliseMime(mimeMatch[1]) : "image/png";
  return withDataURIs.replace(MCP_DATA_FIELD_RE, (_m, pre: string, b64: string, post: string) => {
    if (!LONG_B64_RE.test(b64)) return _m;
    return `${pre}<${mime}, ${formatBytes(base64Bytes(b64))}>${post}`;
  });
}

// budget — the bitmap surface's size and memory limits, PROBED not assumed.
//
// WHY PROBED: browser canvas limits are wildly uneven. Desktop Chrome/Edge/Safari
// top out around 268,435,456 px (16,384²), Firefox higher still, and MOBILE SAFARI
// at 16,777,216 px (4,096²) — sixteen times smaller than desktop. A hardcoded
// ceiling is therefore wrong on every phone.
//
// AND AN OVER-LIMIT CANVAS FAILS SILENTLY: assigning dimensions beyond the limit
// does not throw, it just yields a canvas that draws nothing. A user would see a
// blank pane with no error, which is the same failure class as the 512 px clamp
// this surface exists to replace. So a SCRATCH canvas is tested before any real
// one is created, and `context()` returning null (or the size not taking) is read
// as "not supported".
//
// THE OPERATOR-FACING BUDGET (agreed in docs/designer-bitmap-surface.md):
//   - MAX_SIDE 8,192 px, under every desktop canvas limit
//   - 32,000,000 layer-pixels (~128 MiB RGBA) = 8 layers at 2208x1800
//   - 64 MiB of undo patches
// and the effective figure is always the SMALLER of that and what the browser
// actually reports.

/** The per-side ceiling we will ever ask for, even on a generous browser. */
export const MAX_SIDE = 8192;

/** Total pixels across ALL layers (~128 MiB of RGBA). 8 layers at 2208x1800. */
export const MAX_LAYER_PIXELS = 32_000_000;

/** Bytes of retained undo patches before the oldest are evicted. */
export const MAX_UNDO_BYTES = 64 * 1024 * 1024;

/** Bytes per pixel in an RGBA backing store. */
export const BYTES_PER_PIXEL = 4;

/**
 * The proven limit of this browser. `maxSide` is the largest square that worked;
 * `maxPixels` is its area and is the number the layer budget is clamped against.
 */
export interface CanvasLimit {
  maxSide: number;
  maxPixels: number;
  /** False when not a single probe succeeded — the surface must refuse to open. */
  ok: boolean;
}

/**
 * probeCanvasLimit — find this browser's largest drawable square.
 *
 * Probes DOWNWARD from MAX_SIDE, so the common desktop case succeeds on the first
 * allocation and only a constrained browser pays for several attempts. Stops at
 * 256 px: below that, an image editor is not worth opening and we would rather
 * report "unsupported" than silently degrade.
 *
 * NEVER THROWS. A browser that rejects the allocation in any way is reported as a
 * smaller limit, which is what the caller can act on.
 */
export function probeCanvasLimit(createCanvas: () => HTMLCanvasElement | null): CanvasLimit {
  let side = MAX_SIDE;
  while (side >= 256) {
    if (canDrawSquare(createCanvas, side)) {
      return { maxSide: side, maxPixels: side * side, ok: true };
    }
    side = Math.floor(side / 2);
  }
  return { maxSide: 0, maxPixels: 0, ok: false };
}

/**
 * canDrawSquare — can a `side`x`side` canvas actually hold pixels?
 *
 * The 2D context is the real test: an over-limit canvas can still report its
 * width, so checking width alone proves nothing. `getImageData` forces the backing
 * store to be realised, which is where an over-limit canvas fails.
 */
function canDrawSquare(createCanvas: () => HTMLCanvasElement | null, side: number): boolean {
  try {
    const canvas = createCanvas();
    if (!canvas) return false;
    canvas.width = side;
    canvas.height = side;
    // Some browsers clamp silently rather than failing, so verify the size took.
    if (canvas.width !== side || canvas.height !== side) return false;
    const ctx = canvas.getContext("2d");
    if (!ctx) return false;
    // Realise the backing store, then read one pixel back.
    ctx.getImageData(0, 0, 1, 1);
    // Release immediately: a 8192² probe is 256 MiB and must not linger.
    canvas.width = 0;
    canvas.height = 0;
    return true;
  } catch {
    return false;
  }
}

/** A resolved budget for one document, combining our policy with the browser. */
export interface Budget {
  /** Largest usable per-side dimension. */
  maxSide: number;
  /** Total pixels available across all layers. */
  maxLayerPixels: number;
  /** False when the browser cannot host the surface at all. */
  ok: boolean;
}

/**
 * resolveBudget — our policy clamped by what the browser proved it can do.
 *
 * The browser figure wins whenever it is smaller, so mobile automatically gets a
 * tighter budget instead of a blank canvas.
 */
export function resolveBudget(limit: CanvasLimit): Budget {
  if (!limit.ok) return { maxSide: 0, maxLayerPixels: 0, ok: false };
  return {
    maxSide: Math.min(MAX_SIDE, limit.maxSide),
    maxLayerPixels: Math.min(MAX_LAYER_PIXELS, limit.maxPixels),
    ok: true,
  };
}

/** Why an image cannot be opened, in words an operator can act on. */
export interface FitCheck {
  ok: boolean;
  reason?: string;
}

/**
 * checkDocumentFits — can a document of this size open at all?
 *
 * ONE LAYER is the baseline: an image that cannot hold even one layer is not
 * openable, and saying so up front beats an empty pane. Further layers are
 * refused at ADD time (see canAddLayer below) rather than by shrinking anything —
 * the image is never cut down to fit, because a cut-down image saved back over the
 * original is the exact bug this whole surface replaces.
 */
export function checkDocumentFits(budget: Budget, width: number, height: number): FitCheck {
  if (!budget.ok) {
    return {
      ok: false,
      reason:
        "This browser cannot allocate a canvas large enough to edit images (it failed every size test).",
    };
  }
  if (width > budget.maxSide || height > budget.maxSide) {
    return {
      ok: false,
      reason:
        `This image is ${width}×${height}, but this browser's canvas limit here is ` +
        `${budget.maxSide}×${budget.maxSide}. It is not downscaled, because a downscaled ` +
        `document would be saved back over your full-resolution file.`,
    };
  }
  if (width * height > budget.maxLayerPixels) {
    return {
      ok: false,
      reason:
        `This image is ${width}×${height} (${width * height} pixels), which exceeds the ` +
        `${budget.maxLayerPixels}-pixel budget for even one layer.`,
    };
  }
  return { ok: true };
}

/** How many further layers of this size fit in the remaining budget. */
export function layersAvailable(budget: Budget, width: number, height: number, used: number): number {
  const perLayer = width * height;
  if (!budget.ok || perLayer <= 0) return 0;
  const remaining = Math.max(0, budget.maxLayerPixels - used);
  return Math.floor(remaining / perLayer);
}

/** Human-readable MiB, for notices that quote a budget. */
export function mib(bytes: number): string {
  return `${Math.round(bytes / (1024 * 1024))} MiB`;
}

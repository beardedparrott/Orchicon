// paint — the brush/eraser/fill/eyedropper engine, split into PURE geometry and thin
// canvas application.
//
// WHY THE SPLIT: jsdom has no 2D canvas, so anything that calls ctx.* cannot be tested
// in this repo's test setup. The parts that are easy to get wrong — where does a dab
// land, is a soft edge burned in correctly, does a line between two points leave gaps
// — are therefore PURE functions over a rect and a distance, and the canvas layer is a
// few `fillRect`/`ellipse` calls with no arithmetic of its own.
//
// SOFTNESS IS A RADIAL FALLOFF, computed per pixel inside the dab's bounding box. The
// hard-edged case (softness 0) is the same code with the falloff pinned to 1, so there
// is one path rather than two that can drift.
//
// A LINE IS INTERPOLATED. A fast drag delivers pointer events 20-30 px apart; painting
// only at the reported points leaves a dotted stroke. `linePoints` walks the segment at
// a spacing fine enough that consecutive dabs overlap.

export interface Point {
  x: number;
  y: number;
}

export interface Rect {
  x: number;
  y: number;
  width: number;
  height: number;
}

/**
 * linePoints — every point along a→b at `spacing`.
 *
 * Spacing is derived from the brush radius by the caller (typically radius/4), so
 * consecutive dabs overlap and a stroke reads as continuous rather than beaded. The
 * endpoints are always included.
 */
export function linePoints(from: Point, to: Point, spacing: number): Point[] {
  const dx = to.x - from.x;
  const dy = to.y - from.y;
  const dist = Math.hypot(dx, dy);
  if (dist === 0) return [{ ...to }];
  const step = spacing > 0 ? spacing : 1;
  const count = Math.max(1, Math.ceil(dist / step));
  const out: Point[] = [];
  for (let i = 1; i <= count; i += 1) {
    const t = i / count;
    out.push({ x: from.x + dx * t, y: from.y + dy * t });
  }
  return out;
}

/**
 * strokeRect — the bounding box a run of dabs will touch.
 *
 * The caller records its undo patch over EXACTLY this rect, so it must include the
 * brush RADIUS on every side — a rect over the dab centres would leave the edges of
 * the stroke un-undoable.
 */
export function strokeRect(points: readonly Point[], radius: number, width: number, height: number): Rect {
  if (points.length === 0) return { x: 0, y: 0, width: 0, height: 0 };
  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  for (const p of points) {
    minX = Math.min(minX, p.x - radius);
    minY = Math.min(minY, p.y - radius);
    maxX = Math.max(maxX, p.x + radius);
    maxY = Math.max(maxY, p.y + radius);
  }
  const x = Math.max(0, Math.floor(minX));
  const y = Math.max(0, Math.floor(minY));
  const right = Math.min(width, Math.ceil(maxX));
  const bottom = Math.min(height, Math.ceil(maxY));
  return { x, y, width: Math.max(0, right - x), height: Math.max(0, bottom - y) };
}

/**
 * falloff — the alpha multiplier for a pixel at `dist` from the dab centre.
 *
 * `softness` 0..1: 0 is a hard edge, 1 fades from the centre out. The inner
 * `(1 - softness)` of the radius is fully opaque, so a soft brush still covers its
 * core — a purely linear fade would make every soft stroke feel watery.
 */
export function falloff(dist: number, radius: number, softness: number): number {
  if (radius <= 0) return 0;
  if (dist > radius) return 0;
  const s = Math.max(0, Math.min(1, softness));
  if (s === 0) return 1;
  const core = radius * (1 - s);
  if (dist <= core) return 1;
  const t = (dist - core) / (radius - core);
  // Smoothstep rather than linear: no visible ring at the core boundary.
  return 1 - t * t * (3 - 2 * t);
}

/**
 * dabAlphaAt — the alpha a brush dab contributes at one pixel.
 *
 * Exported for tests, and used by the canvas layer to build the dab's stamp. Distance
 * is measured from the dab CENTRE, which may be fractional (a pointer lands between
 * pixels); comparing integer pixel centres against it is what keeps a slow stroke from
 * stair-stepping.
 */
export function dabAlphaAt(
  px: number,
  py: number,
  centre: Point,
  radius: number,
  softness: number,
): number {
  // Pixel (px,py) covers [px,px+1)x[py,py+1); its centre is at +0.5.
  const d = Math.hypot(px + 0.5 - centre.x, py + 0.5 - centre.y);
  return falloff(d, radius, softness);
}

/** hexToRgba — "#rgb" / "#rrggbb" / "#rrggbbaa" → bytes. Transparent on nonsense. */
export function hexToRgba(hex: string): [number, number, number, number] {
  const m = /^#?([0-9a-f]{3,8})$/i.exec((hex ?? "").trim());
  if (!m) return [0, 0, 0, 0];
  const s = m[1]!;
  const b = (pair: string) => parseInt(pair, 16);
  if (s.length === 3) return [b(s[0]! + s[0]!), b(s[1]! + s[1]!), b(s[2]! + s[2]!), 255];
  if (s.length === 6) return [b(s.slice(0, 2)), b(s.slice(2, 4)), b(s.slice(4, 6)), 255];
  if (s.length === 8) {
    return [b(s.slice(0, 2)), b(s.slice(2, 4)), b(s.slice(4, 6)), b(s.slice(6, 8))];
  }
  return [0, 0, 0, 0];
}

/** rgbaToHex — bytes to "#rrggbbaa". */
export function rgbaToHex(r: number, g: number, b: number, a: number): string {
  const h = (n: number) => Math.max(0, Math.min(255, Math.round(n))).toString(16).padStart(2, "0");
  return `#${h(r)}${h(g)}${h(b)}${h(a)}`;
}

/**
 * sameColour — do two RGBA pixels match exactly?
 *
 * EXACT, not a tolerance: a fill that "nearly" matches leaks across antialiased
 * boundaries and floods the whole image, which is the classic bucket-fill bug.
 */
export function sameColour(
  data: Uint8ClampedArray,
  i: number,
  r: number,
  g: number,
  b: number,
  a: number,
): boolean {
  return data[i] === r && data[i + 1] === g && data[i + 2] === b && data[i + 3] === a;
}

/**
 * floodFillRegion — the set of pixel indices a bucket fill would change.
 *
 * ITERATIVE with an explicit stack: a 2208x1800 canvas is ~4M pixels and a recursive
 * fill would blow the JS stack on the first click. `seen` also serves as the visited
 * set, so the scan cannot revisit a pixel and the result is O(pixels) worst case.
 *
 * Returns INDICES (y*width+x), not a new buffer, so the caller can both paint them and
 * know the exact rect to record for undo.
 */
export function floodFillRegion(
  data: Uint8ClampedArray,
  width: number,
  height: number,
  startX: number,
  startY: number,
  fill: readonly [number, number, number, number],
): number[] {
  if (startX < 0 || startY < 0 || startX >= width || startY >= height) return [];
  const start = startY * width + startX;
  const si = start * 4;
  const tr = data[si]!;
  const tg = data[si + 1]!;
  const tb = data[si + 2]!;
  const ta = data[si + 3]!;
  // Filling with the colour already there would loop forever growing nothing.
  if (tr === fill[0] && tg === fill[1] && tb === fill[2] && ta === fill[3]) return [];

  const out: number[] = [];
  const seen = new Uint8Array(width * height);
  const stack: number[] = [start];
  seen[start] = 1;
  while (stack.length > 0) {
    const cell = stack.pop()!;
    const i = cell * 4;
    if (data[i] !== tr || data[i + 1] !== tg || data[i + 2] !== tb || data[i + 3] !== ta) continue;
    out.push(cell);
    const cx = cell % width;
    const cy = (cell - cx) / width;
    if (cx > 0 && !seen[cell - 1]) {
      seen[cell - 1] = 1;
      stack.push(cell - 1);
    }
    if (cx < width - 1 && !seen[cell + 1]) {
      seen[cell + 1] = 1;
      stack.push(cell + 1);
    }
    if (cy > 0 && !seen[cell - width]) {
      seen[cell - width] = 1;
      stack.push(cell - width);
    }
    if (cy < height - 1 && !seen[cell + width]) {
      seen[cell + width] = 1;
      stack.push(cell + width);
    }
  }
  return out;
}

/** boundedRect — the tight box around a set of pixel indices, clamped to the canvas. */
export function boundedRect(
  indices: readonly number[],
  width: number,
  height: number,
): Rect {
  if (indices.length === 0) return { x: 0, y: 0, width: 0, height: 0 };
  let minX = width;
  let minY = height;
  let maxX = -1;
  let maxY = -1;
  for (const cell of indices) {
    const x = cell % width;
    const y = (cell - x) / width;
    if (x < minX) minX = x;
    if (x > maxX) maxX = x;
    if (y < minY) minY = y;
    if (y > maxY) maxY = y;
  }
  return { x: minX, y: minY, width: maxX - minX + 1, height: maxY - minY + 1 };
}

/** The crop/resize rectangle, clamped to the document's bounds. */
export function clampRect(r: Rect, width: number, height: number): Rect {
  const x = Math.max(0, Math.min(width, Math.floor(r.x)));
  const y = Math.max(0, Math.min(height, Math.floor(r.y)));
  const right = Math.max(x, Math.min(width, Math.ceil(r.x + r.width)));
  const bottom = Math.max(y, Math.min(height, Math.ceil(r.y + r.height)));
  return { x, y, width: right - x, height: bottom - y };
}

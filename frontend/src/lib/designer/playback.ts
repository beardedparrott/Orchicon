// playback — the pure timing maths for the animation timeline.
//
// Separated from PixelEditor because `frameAtTime` is called from a
// requestAnimationFrame loop: a bug here shows up as a stuttering or drifting
// animation, which is miserable to debug through React state but trivial to
// prove in a unit test.

export interface TimedFrame {
  durationMs: number;
}

/** totalDuration — the length of one full pass, in ms. */
export function totalDuration(frames: readonly TimedFrame[]): number {
  let sum = 0;
  for (const f of frames) sum += Math.max(0, Number.isFinite(f.durationMs) ? f.durationMs : 0);
  return sum;
}

/**
 * frameAtTime — which frame is showing at `tMs` elapsed.
 *
 * MIXED durations are the norm (a 100 ms blink, a 900 ms hold), so this walks
 * the cumulative offsets rather than dividing by an average.
 *
 * `loop` FALSE clamps to the LAST frame: a non-looping animation ends on its
 * final pose instead of wrapping to frame 0 (and, for a single-frame doc, the
 * loop flag is the only difference between "plays" and "sits still").
 */
export function frameAtTime(
  frames: readonly TimedFrame[],
  tMs: number,
  loop: boolean,
): number {
  const n = frames.length;
  if (n === 0) return -1;
  if (!Number.isFinite(tMs) || tMs <= 0) return 0;
  const total = totalDuration(frames);
  if (total <= 0) return loop ? 0 : n - 1;
  let t = tMs;
  if (loop) {
    // Wrap with modulo: a long-running rAF clock must not leak past one pass.
    t = tMs % total;
  }
  let acc = 0;
  for (let i = 0; i < n; i += 1) {
    acc += Math.max(0, Number.isFinite(frames[i]!.durationMs) ? frames[i]!.durationMs : 0);
    if (t < acc) return i;
  }
  // Only reachable with a zero-duration tail; clamp rather than return -1.
  return loop ? 0 : n - 1;
}

/**
 * nextFrame — the index to advance to.
 * Returns `idx` unchanged when it cannot advance (last frame, not looping), so
 * the caller can compare and stop the rAF loop.
 */
export function nextFrame(idx: number, n: number, loop: boolean): number {
  if (n <= 0) return -1;
  if (idx >= n - 1) return loop ? 0 : idx;
  return idx + 1;
}

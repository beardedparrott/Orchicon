// playback — the timing maths behind the animation timeline.
// Mixed per-frame durations are the normal case (a 100 ms blink followed by a
// 900 ms hold), which is why frameAtTime walks cumulative offsets.

import { describe, expect, it } from "vitest";

import { frameAtTime, nextFrame, totalDuration } from "./playback";

const MIXED = [{ durationMs: 100 }, { durationMs: 900 }, { durationMs: 50 }];

describe("totalDuration", () => {
  it("sums the frames", () => {
    expect(totalDuration(MIXED)).toBe(1050);
    expect(totalDuration([])).toBe(0);
  });

  it("treats a negative or non-finite duration as zero", () => {
    expect(totalDuration([{ durationMs: -5 }, { durationMs: NaN }])).toBe(0);
  });
});

describe("frameAtTime", () => {
  it("walks the cumulative offsets, not an average", () => {
    expect(frameAtTime(MIXED, 0, true)).toBe(0);
    expect(frameAtTime(MIXED, 99, true)).toBe(0);
    expect(frameAtTime(MIXED, 100, true)).toBe(1);
    expect(frameAtTime(MIXED, 999, true)).toBe(1);
    expect(frameAtTime(MIXED, 1000, true)).toBe(2);
  });

  it("wraps when looping", () => {
    // Total is 1050 ms, so 1050 is the start of the SECOND pass and 1150 is
    // 100 ms into it — inside frame 1.
    expect(frameAtTime(MIXED, 1050, true)).toBe(0);
    expect(frameAtTime(MIXED, 1150, true)).toBe(1);
    expect(frameAtTime(MIXED, 2100, true)).toBe(0); // two passes on
  });

  it("CLAMPS to the last frame when not looping", () => {
    expect(frameAtTime(MIXED, 10_000, false)).toBe(2);
  });

  it("handles a zero-total timeline without dividing by zero", () => {
    const zeros = [{ durationMs: 0 }, { durationMs: 0 }];
    expect(frameAtTime(zeros, 500, true)).toBe(0);
    expect(frameAtTime(zeros, 500, false)).toBe(1);
  });

  it("returns -1 for an empty timeline and 0 for t <= 0", () => {
    expect(frameAtTime([], 0, true)).toBe(-1);
    expect(frameAtTime(MIXED, 0, true)).toBe(0);
    expect(frameAtTime(MIXED, -20, true)).toBe(0);
    expect(frameAtTime(MIXED, NaN, true)).toBe(0);
  });
});

describe("nextFrame", () => {
  it("advances and wraps when looping", () => {
    expect(nextFrame(0, 3, true)).toBe(1);
    expect(nextFrame(2, 3, true)).toBe(0);
  });

  it("stops on the last frame when not looping", () => {
    // Returning the SAME index is how the caller decides to stop the rAF loop.
    expect(nextFrame(2, 3, false)).toBe(2);
  });

  it("handles degenerate frame counts", () => {
    expect(nextFrame(0, 0, true)).toBe(-1);
    expect(nextFrame(0, 1, true)).toBe(0);
    expect(nextFrame(0, 1, false)).toBe(0);
  });
});

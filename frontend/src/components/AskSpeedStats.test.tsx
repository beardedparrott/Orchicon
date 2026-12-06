import { describe, expect, it } from "vitest";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { AskSpeedStats } from "./AskSpeedStats";
import type { SpeedSummary } from "../api/gen/orchicon/api/v1/ai_gateway_service_pb";

/**
 * AskSpeedStats — AC5 (layout) and AC7 (states) for the GUI composer.
 *
 * jsdom has no layout, so what CAN be asserted here is the two things that decide whether the figures
 * fit: the container is a wrapping flex row with no truncation, and each figure is an indivisible
 * segment. The pixel proof (400px / 700px / hero max-w-3xl) is the Playwright screenshots.
 */

const full: SpeedSummary = {
  samples: 5,
  durationSamples: 5,
  decodeSamples: 5,
  prefillSamples: 5,
  avgDurationMs: 6100,
  avgDecodeTps: 42,
  avgPrefillTps: 1800,
} as SpeedSummary;

/** A claude-shaped row: completion time + decode, but no prefill the adapter can observe. */
const partial: SpeedSummary = {
  samples: 4,
  durationSamples: 4,
  decodeSamples: 4,
  prefillSamples: 0,
  avgDurationMs: 9200,
  avgDecodeTps: 87,
} as SpeedSummary;

/** One measured turn: the count that says the figure is indicative, not a measurement. */
const thin: SpeedSummary = {
  samples: 1,
  durationSamples: 1,
  decodeSamples: 1,
  prefillSamples: 0,
  avgDurationMs: 2400,
  avgDecodeTps: 41.5,
} as SpeedSummary;

/** An adapter that has never recorded a timing: the group exists, nothing was measured. */
const unmeasured: SpeedSummary = { samples: 0 } as SpeedSummary;

const html = (el: ReturnType<typeof createElement>) => renderToStaticMarkup(el);

describe("AskSpeedStats — the figures", () => {
  it("renders the full set: decode, completion time, prefill and the sample count last", () => {
    const out = html(createElement(AskSpeedStats, { summary: full }));
    const segs = [...out.matchAll(/data-testid="ask-speed-seg"[^>]*>([^<]*)</g)].map((m) => m[1]);
    expect(segs).toEqual(["~42 tok/s", "avg 6.1s", "prefill 1.8k tok/s", "n=5"]);
  });

  it("drops the prefill segment entirely when the adapter cannot measure it", () => {
    const out = html(createElement(AskSpeedStats, { summary: partial }));
    expect(out).toContain("avg 9.2s");
    expect(out).not.toContain("prefill");
    expect(out).not.toContain("0 tok/s");
  });

  it("marks a one-sample figure as indicative and explains why", () => {
    const out = html(createElement(AskSpeedStats, { summary: thin }));
    expect(out).toContain("fewer than 3 measured turns");
    expect(out).toContain("n=1");
    // Amber is the warning colour; the same string in the default colour would read as a measurement.
    expect(out).toContain("text-amber-600");
  });
});

describe("AskSpeedStats — states", () => {
  it("shows an em dash with nothing measured, and never a zero", () => {
    const out = html(createElement(AskSpeedStats, { summary: unmeasured }));
    expect(out).toContain("speed —");
    expect(out).not.toContain("0 tok/s");
    expect(out).not.toContain("n=0");
  });

  it("shows an em dash for a conversation with no summary at all", () => {
    expect(html(createElement(AskSpeedStats, {}))).toContain("speed —");
  });

  it("shows a loading placeholder while the read is in flight, marked busy", () => {
    const out = html(createElement(AskSpeedStats, { loading: true }));
    expect(out).toContain("speed …");
    expect(out).toContain('aria-busy="true"');
  });

  it("keeps the em dash on error but says why", () => {
    const out = html(createElement(AskSpeedStats, { error: true, errorHint: "gateway unreachable" }));
    expect(out).toContain("speed —");
    expect(out).toContain("speed unavailable: gateway unreachable");
  });
});

describe("AskSpeedStats — the layout rules that make the figures FIT", () => {
  const out = html(createElement(AskSpeedStats, { summary: full }));

  it("wraps rather than truncating", () => {
    expect(out).toContain("flex-wrap");
    for (const banned of ["truncate", "overflow-hidden", "text-ellipsis", "hidden sm:inline"]) {
      expect(out).not.toContain(banned);
    }
  });

  it("keeps every figure indivisible so a wrap happens between segments", () => {
    const segTags = out.match(/<span[^>]*data-testid="ask-speed-seg"[^>]*>/g) ?? [];
    expect(segTags.length).toBe(4);
    for (const tag of segTags) expect(tag).toContain("whitespace-nowrap");
  });

  it("carries an accessible name so the figures are not a wall of glyphs", () => {
    expect(out).toContain('aria-label="Recent speed');
  });
});

import { describe, expect, it } from "vitest";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { SpeedTable, speedRows } from "./speed-table";
import type { SpeedSummary } from "@/api/gen/orchicon/api/v1/ai_gateway_service_pb";

/**
 * speed-table.test.tsx — AC4: the per-worker/model/adapter speed table with sample counts, and unset
 * rendered as an em dash.
 *
 * The pure mapping (speedRows) is what carries the cell rules, so it is asserted directly; the table
 * markup is asserted through renderToStaticMarkup, which needs no query provider.
 */

/** A measured worker row: 5 turns, all three figures. */
const measured: SpeedSummary = {
  workerId: "wrk_1",
  workerName: "Senior Engineer",
  adapterKind: "opencode",
  provider: "anthropic",
  model: "claude-x",
  samples: 5,
  durationSamples: 5,
  ttftSamples: 5,
  decodeSamples: 5,
  prefillSamples: 5,
  avgDurationMs: 6100,
  avgTtftMs: 850,
  avgDecodeTps: 42,
  avgPrefillTps: 1800,
} as SpeedSummary;

/** A partial row: an adapter that measures the decode window but not the prefill. */
const partial: SpeedSummary = {
  workerId: "wrk_2",
  workerName: "QA Engineer",
  adapterKind: "claude",
  provider: "anthropic",
  model: "claude-x",
  samples: 7,
  durationSamples: 7,
  ttftSamples: 7,
  decodeSamples: 7,
  prefillSamples: 0,
  avgDurationMs: 9200,
  avgTtftMs: 2100,
  avgDecodeTps: 87,
} as SpeedSummary;

/**
 * The operator's report: an adapter that can observe a first token but has no honest prefill RATE
 * (antigravity — internal/adapter/timing.go {TTFT:true, Decode:false, PerRequest:false}). It must show
 * its TTFT rather than degrading to a bare completion time, and its two rates must stay em dashes.
 */
const latencyOnly: SpeedSummary = {
  workerId: "wrk_3",
  workerName: "Ask",
  adapterKind: "antigravity",
  provider: "google",
  model: "gemini-x",
  samples: 4,
  durationSamples: 4,
  ttftSamples: 4,
  decodeSamples: 0,
  prefillSamples: 0,
  avgDurationMs: 10000,
  avgTtftMs: 1300,
} as SpeedSummary;

/** An Ask row with nothing measured: the group exists, the timings do not. */
const unmeasured: SpeedSummary = {
  adapterKind: "antigravity",
  provider: "google",
  model: "gemini-x",
  samples: 0,
  durationSamples: 0,
  decodeSamples: 0,
  prefillSamples: 0,
} as SpeedSummary;

const render = (groups: SpeedSummary[]) =>
  renderToStaticMarkup(createElement(SpeedTable, { rows: speedRows(groups) }));

describe("speedRows — the cell rules", () => {
  it("formats a measured row and keeps its sample count", () => {
    const [r] = speedRows([measured]);
    expect(r.worker).toBe("Senior Engineer");
    expect(r.adapter).toBe("opencode");
    expect(r.model).toBe("anthropic/claude-x");
    expect(r.avgCompletion).toBe("6.1s");
    expect(r.decode).toBe("42");
    expect(r.prefill).toBe("1.8k");
    expect(r.samples).toBe(5);
    expect(r.thin).toBe(false);
  });

  it("reads an unset figure as an em dash, never 0", () => {
    const [p] = speedRows([partial]);
    expect(p.prefill).toBe("—");
    expect(p.decode).toBe("87");
    const [u] = speedRows([unmeasured]);
    expect(u.avgCompletion).toBe("—");
    expect(u.decode).toBe("—");
    expect(u.prefill).toBe("—");
    expect(u.samples).toBe(0);
    // Zero samples is not a figure, so the count cell itself reads as unset rather than "0".
    expect(speedRows([unmeasured])[0].samples === 0).toBe(true);
    for (const row of speedRows([partial, unmeasured])) {
      expect(row.decode).not.toContain("0 tok/s");
      expect(row.avgCompletion).not.toBe("0ms");
    }
  });

  it("names a worker-less row instead of leaving it blank", () => {
    const [u] = speedRows([unmeasured]);
    expect(u.worker).toBe("Ask (no worker)");
  });

  it("flags a thin row and explains the per-figure counts", () => {
    const thin = {
      ...measured,
      samples: 1,
      durationSamples: 1,
      ttftSamples: 1,
      decodeSamples: 1,
      prefillSamples: 1,
    };
    const [r] = speedRows([thin as SpeedSummary]);
    expect(r.thin).toBe(true);
    expect(r.counts).toContain("completion 1, decode 1, prefill 1");
    expect(r.counts).toContain("ttft 1");
  });
});

describe("SpeedTable — the rendered states", () => {
  it("renders one row per group with the sample count as a column", () => {
    const out = render([measured, partial, unmeasured]);
    expect((out.match(/data-testid="speed-row"/g) ?? []).length).toBe(3);
    expect(out).toContain(">Samples<");
    expect(out).toContain(">5<");
    expect(out).toContain(">7<");
  });

  it("renders a TTFT column between Avg completion and Decode", () => {
    const rows = speedRows([measured]);
    expect(rows[0].ttft).toBe("850ms");
    const out = render([measured]);
    expect(out).toContain(">TTFT<");
    expect(out).toContain('data-testid="speed-ttft"');
    // Column order is part of the contract: the two latency figures read together, before the rates.
    expect(out.indexOf(">Avg completion<")).toBeLessThan(out.indexOf(">TTFT<"));
    expect(out.indexOf(">TTFT<")).toBeLessThan(out.indexOf(">Decode<"));
  });

  it("keeps a no-rate adapter's TTFT instead of collapsing to a bare completion time", () => {
    const out = render([latencyOnly]);
    expect(out).toContain("1.3s");
    // Both rates stay unset — the figure that arrived is a latency, not an invented rate.
    const rows = speedRows([latencyOnly]);
    expect(rows[0].decode).toBe("—");
    expect(rows[0].prefill).toBe("—");
  });

  it("renders the unmeasured group with em dashes and no zero", () => {
    const out = render([unmeasured]);
    expect(out).toContain("—");
    expect(out).not.toContain("0 tok/s");
    expect(out).not.toContain("0ms");
    expect(out).not.toContain("—tok/s");
  });

  it("marks a thin count amber and says why", () => {
    const thin = { ...measured, samples: 2, durationSamples: 2, decodeSamples: 2, prefillSamples: 0 };
    const out = render([thin as SpeedSummary]);
    expect(out).toContain("text-amber-600");
    expect(out).toContain("fewer than 3 measured turns");
  });

  it("shows the truncation footnote when the window was capped", () => {
    const out = renderToStaticMarkup(
      createElement(SpeedTable, { rows: speedRows([measured]), truncated: true }),
    );
    expect(out).toContain("newest 5,000 turns");
  });

  it("has no row at all when there are no groups", () => {
    const out = render([]);
    expect(out).not.toContain('data-testid="speed-row"');
  });
});

// @vitest-environment jsdom
// ExecutionSpeedCard — AC1: the execution page's per-execution speed and worker/model average, and
// every degraded state the criterion names.
//
// THE POINT OF THIS FILE IS THAT IT ASSERTS *WHICH* SEGMENTS EXIST, never a recomputed number: the
// formatter (src/lib/speed-format.ts) is the shared helper and is tested on its own; what this component
// owns is the SCOPE (two reads, execution + worker), the states, and the em-dash-never-zero rule.
import { beforeEach, describe, expect, it, vi } from "vitest";
import { render } from "@testing-library/react";
import { ExecutionSpeedCard } from "./ExecutionSpeedCard";
import { SPEED_LOADING, SPEED_UNSET } from "@/lib/speed-format";
import type { SpeedSummary } from "@/api/gen/orchicon/api/v1/ai_gateway_service_pb";

// The card reads through the SHARED hook; mocking the hook (not the formatter) keeps the real
// formatter in the loop, which is what AC7's "one helper, one formatter" is about.
const state = vi.hoisted(() => ({
  own: { data: undefined as { groups?: SpeedSummary[] } | undefined, isPending: false },
  worker: { data: undefined as { groups?: SpeedSummary[] } | undefined, isPending: false },
  calls: [] as Array<Record<string, unknown>>,
}));

vi.mock("@/api/aigateway", () => ({
  // Records the `enabled` argument too, because "does not issue a read for a scope that cannot
  // resolve" is part of the contract under test, not an incidental detail.
  useSpeedSummary: (opts: Record<string, unknown>, enabled = true) => {
    state.calls.push({ ...opts, enabled });
    return opts.executionId ? state.own : state.worker;
  },
}));

const full: SpeedSummary = {
  adapterKind: "opencode",
  provider: "anthropic",
  model: "claude-x",
  samples: 5,
  durationSamples: 5,
  decodeSamples: 5,
  prefillSamples: 5,
  avgDurationMs: 6100,
  avgDecodeTps: 42,
  avgPrefillTps: 1800,
} as SpeedSummary;

/** Partial: an adapter that can time a completion but not a rate (the agy shape). */
const partial: SpeedSummary = {
  adapterKind: "agy",
  samples: 4,
  durationSamples: 4,
  avgDurationMs: 9200,
} as SpeedSummary;

beforeEach(() => {
  state.own = { data: undefined, isPending: false };
  state.worker = { data: undefined, isPending: false };
  state.calls = [];
});

// Vitest is not configured with `globals`, so testing-library's automatic cleanup does NOT run
// between tests: `screen.*` would then match every card rendered so far (the "multiple elements"
// failure this hit on the first run). Each test therefore queries its OWN container, which is both
// correct and independent of the runner's cleanup behaviour.
function mount(el: React.ReactElement) {
  const { container } = render(el);
  const q = (id: string) => container.querySelector(`[data-testid="${id}"]`);
  return { container, card: q("execution-speed-card") as HTMLElement, own: q("execution-speed-own"), worker: q("execution-speed-worker") };
}

describe("ExecutionSpeedCard (AC1)", () => {
  it("reads BOTH scopes through the shared helper and shows both figures", () => {
    state.own = { data: { groups: [full] }, isPending: false };
    state.worker = { data: { groups: [full] }, isPending: false };
    const { card, own, worker } = mount(<ExecutionSpeedCard executionId="exec-9" workerId="worker-9" />);

    // ONE helper, TWO scopes — the criterion's "never a second implementation" is about this pair.
    expect(state.calls).toHaveLength(2);
    expect(state.calls[0]).toMatchObject({ executionId: "exec-9" });
    expect(state.calls[1]).toMatchObject({ workerId: "worker-9" });

    expect(own?.textContent).toContain("~42 tok/s");
    expect(own?.textContent).toContain("avg 6.1s");
    expect(worker?.textContent).toContain("~42 tok/s");
    // The scopes are NAMED, so a reader cannot mistake the worker average for this execution's.
    expect(card?.textContent).toContain("this execution");
    expect(card?.textContent).toContain("worker avg");
  });

  it("shows the em dash, never `0 tok/s`, when nothing was measured", () => {
    // Groups come back with zero counts (the server returns the row; the timings are NULL).
    state.own = { data: { groups: [] }, isPending: false };
    const { card } = mount(<ExecutionSpeedCard executionId="exec-9" workerId="worker-9" />);
    expect(card?.textContent).toContain(SPEED_UNSET);
    expect(card?.textContent).not.toContain("0 tok/s");
    expect(card?.textContent).not.toContain("0ms");
  });

  it("shows the completion time only for an adapter that cannot measure a rate", () => {
    state.own = { data: { groups: [partial] }, isPending: false };
    const { own } = mount(<ExecutionSpeedCard executionId="exec-9" />);
    expect(own?.textContent).toContain("avg 9.2s");
    expect(own?.textContent).not.toContain("tok/s");
    expect(own?.textContent).not.toContain("0");
  });

  it("shows the loading placeholder, not the unset dash, while the read is in flight", () => {
    state.own = { data: undefined, isPending: true };
    const { card } = mount(<ExecutionSpeedCard executionId="exec-9" />);
    expect(card?.textContent).toContain(SPEED_LOADING);
    expect(card?.getAttribute("aria-busy")).toBe("true");
  });

  it("omits the worker row entirely when the execution has no worker id", () => {
    state.own = { data: { groups: [full] }, isPending: false };
    const { worker } = mount(<ExecutionSpeedCard executionId="exec-9" />);
    expect(worker).toBeNull();
    // ...and does NOT spend a read on a scope that cannot resolve: the worker read is disabled.
    expect(state.calls.filter((c) => c.enabled !== false)).toHaveLength(1);
  });

  it("flags a thin sample count as indicative", () => {
    state.own = { data: { groups: [{ ...full, samples: 2 } as SpeedSummary] }, isPending: false };
    const { own } = mount(<ExecutionSpeedCard executionId="exec-9" />);
    const segs = own?.querySelectorAll("span[title*='indicative']") ?? [];
    expect(segs.length).toBeGreaterThan(0);
  });
});

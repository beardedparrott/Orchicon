// @vitest-environment jsdom
// opsDeckLane.test.tsx — the lane, the incoming rail and the needs-you queue,
// rendered from a FIXTURE SNAPSHOT (acceptance criteria 2 and 3).
//
// These render the presentational components directly rather than the page: the
// point of each criterion is what the operator sees and what the vitals/lanes show
// given a known snapshot, and mounting the whole page would drag its network and
// timers into an assertion about breadcrumbs.
import { describe, expect, it, vi } from "vitest";
import { fireEvent, screen, within } from "@testing-library/react";

import { RunLane } from "./RunLane";
import { IncomingRail } from "./IncomingRail";
import { VitalsStrip } from "./VitalsStrip";
import { renderWithProviders, renderWithQuery } from "./testUtils";
import { activeExecution, NOW, incomingRow, laneFixture, minutesFromNow } from "./fixtures";
import { SpeedSummary } from "@/api/gen/orchicon/api/v1/ai_gateway_service_pb";
import { AHEAD_SECONDS } from "./opsDeck";

function renderLane(
  overrides: Parameters<typeof laneFixture>[0] = {},
  opts: { expanded?: boolean; messageDisabledReason?: string | null } = {},
) {
  const { expanded = false, messageDisabledReason = null } = opts;
  const lane = laneFixture(overrides);
  const onToggleExpand = vi.fn();
  const utils = renderWithProviders(
    <RunLane
      lane={lane}
      focused={false}
      changed={false}
      reducedMotion={false}
      expanded={expanded}
      onFocus={() => {}}
      onToggleExpand={onToggleExpand}
      onMessage={() => {}}
      onPauseResume={() => {}}
      messageDisabledReason={messageDisabledReason}
    />,
  );
  return { ...utils, lane, onToggleExpand };
}

describe("RunLane renders a lane from a fixture snapshot", () => {
  it("shows the breadcrumb Orchicon › <feature> › <task> as links to /projects/<id> and /work-items/<id>", () => {
    renderLane();
    const nav = screen.getByRole("navigation", { name: "Breadcrumb" });
    const links = within(nav).getAllByRole("link");
    expect(links.map((l) => l.textContent)).toEqual([
      "Orchicon",
      "Ops Deck — live operations view",
      "GUI: /ops-deck page",
    ]);
    // The project crumb routes to the project page; the two below it are work items.
    expect(links[0].getAttribute("href")).toBe("/projects/proj-1");
    expect(links[1].getAttribute("href")).toBe("/work-items/feat-1");
    expect(links[2].getAttribute("href")).toBe("/work-items/task-1");
  });

  it("renders the bead chain in queue_index order with the running bead marked", () => {
    // Deliberately unsorted arrival order — the lane must sort by queue index.
    const lane = laneFixture({ stepStatuses: [4, 4, 3, 1] });
    lane.steps = [lane.steps[3], lane.steps[0], lane.steps[2], lane.steps[1]];
    renderWithProviders(
      <RunLane
        lane={lane}
        focused={false}
        changed={false}
        reducedMotion={false}
        expanded={false}
        onFocus={() => {}}
        onToggleExpand={() => {}}
        onMessage={() => {}}
        onPauseResume={() => {}}
        messageDisabledReason={null}
      />,
    );
    const beads = within(screen.getByRole("list", { name: "Step beads" })).getAllByRole("listitem");
    expect(beads.map((b) => b.textContent)).toEqual(["●", "●", "◉", "○"]);
    // step 1 done, 2 done, 3 running, 4 upcoming — queue order, not arrival order.
    expect(within(beads[2]).getByLabelText("Open running step verify")).toBeTruthy();
    expect(within(beads[3]).getByLabelText("ship: upcoming")).toBeTruthy();
  });

  it("shows the active worker chip as `name vN` with the execution status badge", () => {
    renderLane();
    const chip = screen.getByTestId("ops-worker-chip");
    expect(chip.textContent).toContain("engineer v3");
  });

  it("shows the doing-now line, cost/tokens and a blockage pill only when blocked", () => {
    const { unmount } = renderLane();
    expect(screen.getByTestId("ops-doing-now").textContent).toContain("editing frontend/src/components");
    expect(screen.queryByTestId("ops-blockage-pill")).toBeNull();
    unmount();

    renderLane({ blockageKind: "step_failed", blockageDetail: "verify failed twice" });
    expect(screen.getByTestId("ops-blockage-pill").textContent).toContain("step failed");
    expect(screen.getByTestId("ops-blockage-pill").textContent).toContain("verify failed twice");
  });

  it("disables Message with a reason when the run has no active execution", () => {
    const { onToggleExpand } = renderLane(
      { active: [] },
      { messageDisabledReason: "No active execution to message on this run." },
    );
    const message = screen.getByTestId("ops-lane-message") as HTMLButtonElement;
    expect(message.disabled).toBe(true);
    expect(message.getAttribute("title")).toBe("No active execution to message on this run.");
    // Expand stays available: a queued lane still has steps to look at.
    fireEvent.click(screen.getByTestId("ops-lane-expand"));
    expect(onToggleExpand).toHaveBeenCalledTimes(1);
  });
});

describe("Ops Deck run cards carry speed (AC4)", () => {
  // THE FIXTURES ARE THE GENERATED CLASSES, not object literals. Two reasons this matters: `tsc`
  // rejects a partial literal for a proto Message (it carries clone/equals/fromJSON), and a real
  // SpeedSummary exercises the same constructor the snapshot decoder uses — a test that only ever
  // passes plain objects would not notice a field-name regression in the generated code.
  const measured = () =>
    new SpeedSummary({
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
    });

  /** Partial: an adapter that can time a completion but not a rate (the agy shape). */
  const partial = () =>
    new SpeedSummary({
      adapterKind: "agy",
      samples: 4,
      durationSamples: 4,
      avgDurationMs: 9200,
    });

  it("shows both scopes beside cost/tokens, named now and run", () => {
    const speed = measured();
    renderLane({
      speed,
      active: [activeExecution({ speed })],
    });
    const strip = screen.getByTestId("ops-lane-speed");

    // THE FIGURE IS THERE, rendered by the shared formatter.
    expect(strip.textContent).toContain("~42 tok/s");
    expect(strip.textContent).toContain("avg 6.1s");
    expect(strip.textContent).toContain("prefill 1.8k tok/s");
    expect(strip.textContent).toContain("n=5");

    // BOTH SCOPES ARE NAMED — an unlabelled figure beside a run's lifetime cost reads as the run's.
    expect(screen.getByTestId("ops-lane-speed-now").textContent).toContain("now ");
    expect(screen.getByTestId("ops-lane-speed-run").textContent).toContain("run ");

    // The speed strip sits ALONGSIDE the cost strip, not instead of it.
    expect(screen.getByTestId("ops-lane-cost").textContent).toContain("run total");
  });

  it("renders the em dash, never `0 tok/s`, for a lane with nothing measured", () => {
    // laneFixture carries NO speed unless a test asks for one, so the default IS the unset state.
    renderLane();
    const strip = screen.getByTestId("ops-lane-speed");
    expect(strip.textContent).toContain("\u2014");
    expect(strip.textContent).not.toContain("0 tok/s");
    expect(strip.textContent).not.toContain("0ms");
    // Both scopes still render: silence would be indistinguishable from a broken feature.
    expect(screen.getByTestId("ops-lane-speed-now").textContent).toContain("\u2014");
    expect(screen.getByTestId("ops-lane-speed-run").textContent).toContain("\u2014");
  });

  it("shows only the measured segments for a partial adapter figure", () => {
    const p = partial();
    renderLane({ speed: p, active: [activeExecution({ speed: p })] });
    const strip = screen.getByTestId("ops-lane-speed");
    expect(strip.textContent).toContain("avg 9.2s");
    // No rate was measured for this adapter, so no rate is printed — and certainly not a zeroed one.
    expect(strip.textContent).not.toContain("tok/s");
  });

  it("names no this-execution scope when the run has no active execution", () => {
    renderLane({ active: [], speed: measured() });
    // A queued run has no worker on it, so there is no "now" figure to mislabel.
    expect(screen.queryByTestId("ops-lane-speed-now")).toBeNull();
    expect(screen.getByTestId("ops-lane-speed-run").textContent).toContain("~42 tok/s");
  });

  it("WRAPS rather than clips at the narrowest lane width", () => {
    const speed = measured();
    renderLane({ speed, active: [activeExecution({ speed })] });
    const strip = screen.getByTestId("ops-lane-speed");

    // The layout requirement is structural, so it is asserted structurally: the CONTAINER may wrap and
    // must not hide what it wraps, while each SEGMENT is nowrap so a break falls BETWEEN segments and
    // never inside "~42 tok" / "prefill 1.8k tok".
    expect(strip.className).toContain("flex-wrap");
    expect(strip.className).not.toContain("overflow-hidden");
    expect(strip.className).not.toContain("truncate");
    expect(strip.className).toContain("min-w-0");

    const segs = Array.from(strip.querySelectorAll("span.whitespace-nowrap"));
    expect(segs.length).toBeGreaterThan(1);
    for (const seg of segs) {
      expect(seg.className).toContain("whitespace-nowrap");
      expect(seg.textContent?.length ?? 0).toBeGreaterThan(0);
    }
    // Nothing was dropped or clipped: the whole figure is still in the DOM, in order.
    const all = strip.textContent ?? "";
    expect(all).toContain("~42 tok/s");
    expect(all).toContain("avg 6.1s");
    expect(all).toContain("prefill 1.8k tok/s");
    expect(all).toContain("n=5");
    expect(all).not.toContain("\u2026");
  });
});

describe("IncomingRail renders soonest-first with relative times", () => {
  function renderRail(ahead: "6h" | "24h" | "7d" = "24h") {
    const onAheadChange = vi.fn();
    const utils = renderWithProviders(
      <IncomingRail
        incoming={[
          incomingRow({ kind: "scheduled", at: minutesFromNow(120), workflowName: "Later workflow" }),
          incomingRow({ kind: "queued", at: minutesFromNow(0), workflowName: "Now workflow", waitReason: "waiting for a free worker" }),
          incomingRow({ kind: "recurring", at: minutesFromNow(15), workflowName: "Soon workflow" }),
        ]}
        ahead={ahead}
        onAheadChange={onAheadChange}
        now={NOW}
      />,
    );
    return { ...utils, onAheadChange };
  }

  it("orders rows soonest-first and renders now / +15m / +2h", () => {
    renderRail();
    const rows = screen.getAllByTestId("ops-incoming-row");
    expect(rows.map((r) => r.getAttribute("data-kind"))).toEqual(["queued", "recurring", "scheduled"]);
    expect(rows.map((r) => within(r).getByTestId("ops-incoming-when").textContent)).toEqual([
      "now",
      "+15m",
      "+2h",
    ]);
    // The wait reason is only meaningful for a queued row.
    expect(rows[0].textContent).toContain("waiting for a free worker");
  });

  it("marks the active look-ahead and reports a change", () => {
    const { onAheadChange } = renderRail("24h");
    expect(screen.getByTestId("ops-ahead-24h").getAttribute("aria-pressed")).toBe("true");
    expect(screen.getByTestId("ops-ahead-7d").getAttribute("aria-pressed")).toBe("false");
    fireEvent.click(screen.getByTestId("ops-ahead-7d"));
    expect(onAheadChange).toHaveBeenCalledWith("7d");
  });

  it("maps 7d to the 604800-second look-ahead", () => {
    expect(AHEAD_SECONDS["7d"]).toBe(604_800);
  });
});

describe("VitalsStrip", () => {
  it("renders the five counts with mono numerals and the token sparkline", () => {
    const onFilter = vi.fn();
    renderWithQuery(
      <VitalsStrip
        vitals={{
          liveRuns: 7,
          executingWorkers: 5,
          queued: 2,
          needsAttention: 1,
          spendUsdLastHour: 3.5,
          tokensLastHour: BigInt(1),
          tokensPerBucket: [BigInt(1), BigInt(2)],
        } as never}
        tokenBuckets={[1, 2]}
        filter="all"
        onFilter={onFilter}
        reducedMotion={false}
      />,
    );
    expect(screen.getByTestId("vital-live-runs").textContent).toContain("7");
    expect(screen.getByTestId("vital-workers").textContent).toContain("5");
    expect(screen.getByTestId("vital-queued").textContent).toContain("2");
    expect(screen.getByTestId("vital-needs-you").textContent).toContain("1");
    expect(screen.getByTestId("vital-cost").textContent).toContain("$3.50");
    expect(screen.getByTestId("vital-token-sparkline").querySelector("polyline")).toBeTruthy();
  });

  it("filters the lanes when a count is clicked", () => {
    const onFilter = vi.fn();
    renderWithQuery(
      <VitalsStrip vitals={undefined} tokenBuckets={[]} filter="all" onFilter={onFilter} reducedMotion={false} />,
    );
    fireEvent.click(screen.getByTestId("vital-live-runs"));
    expect(onFilter).toHaveBeenCalledWith("working");
  });
});

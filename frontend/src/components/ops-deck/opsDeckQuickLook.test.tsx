// @vitest-environment jsdom
// opsDeckQuickLook.test.tsx — the four field reports against the Ops Deck lane:
//   1. clicking the worker pill / running bead on a COLLAPSED lane opened nothing;
//   2+3. the live popup was trapped inside the lane (a .glass-panel's backdrop-filter is a
//        containing block for position:fixed), covering Collapse and unscrollable;
//   4. "doing now" only ever read "▸ bash".
// Plus the cost labels: the lane's figure is the RUN total, not the last hour.
import { describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";

// The popup's data hooks hit the plane; stub them so the test is about WHERE the popup
// renders and WHAT opens it, not about the network.
vi.mock("@/api/executions", async (orig) => {
  const real = await orig<typeof import("@/api/executions")>();
  return {
    ...real,
    useGetExecution: () => ({ data: undefined }),
    useStreamExecutionEvents: () => ({ events: [], status: "idle" }),
  };
});
vi.mock("@/api/aigateway", async (orig) => {
  const real = await orig<typeof import("@/api/aigateway")>();
  return { ...real, useGetUsage: () => ({ data: [] }) };
});
vi.mock("@/api/workItems", async (orig) => {
  const real = await orig<typeof import("@/api/workItems")>();
  return { ...real, useGetWorkItem: () => ({ data: undefined }) };
});
vi.mock("@/components/executions/SessionChatPane", () => ({
  SessionChatPane: () => <div data-testid="session-pane-stub" />,
}));
vi.mock("@/components/executions/ExecutionContextSidebar", () => ({
  ExecutionContextSidebar: () => <div />,
}));

import { RunLane } from "./RunLane";
import { renderWithProviders } from "./testUtils";
import { activeExecution, laneFixture } from "./fixtures";
import { doingNow, quickLookOpen, quickLookTile } from "./opsDeck";

function renderCollapsedLane(props: Partial<Parameters<typeof RunLane>[0]> = {}) {
  // Default fixture steps: plan ✓ · implement ✓ · verify (running) · ship.
  const lane = laneFixture({
    active: [activeExecution({ executionId: "exec-live", workerName: "Senior Software Engineer", workerVersion: 1 })],
  });
  const utils = renderWithProviders(
    // The lane sits inside a glass-panel, exactly like the real page — the trap being tested.
    <div className="glass-panel" data-testid="glass-host">
      <ul>
        <RunLane
          lane={lane}
          focused={false}
          changed={false}
          reducedMotion
          expanded={false}
          onFocus={() => {}}
          onToggleExpand={() => {}}
          onMessage={() => {}}
          onPauseResume={() => {}}
          messageDisabledReason={null}
          {...props}
        />
      </ul>
    </div>,
  );
  return { ...utils, lane };
}

describe("the lane's live popup", () => {
  it("opens from the worker pill on a COLLAPSED lane", () => {
    renderCollapsedLane();
    expect(screen.queryByTestId("heads-up-modal")).toBeNull();
    fireEvent.click(screen.getByTestId("ops-worker-chip-open"));
    expect(screen.getByTestId("heads-up-modal")).toBeTruthy();
    expect(screen.getByRole("dialog", { name: "Step verify" })).toBeTruthy();
  });

  it("opens from the running bead on a COLLAPSED lane", () => {
    renderCollapsedLane();
    fireEvent.click(screen.getByRole("button", { name: "Open running step verify" }));
    expect(screen.getByTestId("heads-up-modal")).toBeTruthy();
  });

  it("is portaled to <body>, outside the lane's glass-panel (so it is not clipped or sized to the lane)", () => {
    renderCollapsedLane();
    fireEvent.click(screen.getByTestId("ops-worker-chip-open"));
    const modal = screen.getByTestId("heads-up-modal");
    expect(modal.parentElement).toBe(document.body);
    expect(screen.getByTestId("glass-host").contains(modal)).toBe(false);
    expect(quickLookOpen(document)).toBe(true);
  });

  it("closes from its own Close button, and the lane stays rendered", () => {
    renderCollapsedLane();
    fireEvent.click(screen.getByTestId("ops-worker-chip-open"));
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(screen.queryByTestId("heads-up-modal")).toBeNull();
    expect(quickLookOpen(document)).toBe(false);
    expect(screen.getByTestId("ops-lane")).toBeTruthy();
  });
});

describe("quickLookTile", () => {
  it("builds the popup's tile from the snapshot's active execution and running bead", () => {
    const lane = laneFixture({
      active: [activeExecution({ executionId: "exec-live", workerName: "SSE", workerVersion: 2 })],
    });
    const t = quickLookTile(lane);
    expect(t?.execution?.id).toBe("exec-live");
    expect(t?.execution?.workerName).toBe("SSE");
    expect(t?.stepName).toBe("verify");
  });

  it("is null when the lane has no active execution", () => {
    expect(quickLookTile(laneFixture({ active: [] }))).toBeNull();
  });
});

describe("doing now", () => {
  it("shows the last few text lines with the current tool as a tag, not '▸ bash' alone", () => {
    expect(doingNow(["a", "b", "c", "d"], "bash", "▸ bash", "old")).toEqual({ lines: ["b", "c", "d"], tool: "bash" });
  });
  it("splits a legacy '▸ <tool>' activity into a tag and keeps the snapshot text as the line", () => {
    expect(doingNow([], "", "▸ bash", "snapshot text")).toEqual({ lines: ["snapshot text"], tool: "bash" });
  });
  it("falls back to the pulse activity, then the snapshot", () => {
    expect(doingNow(undefined, undefined, "said this", "old")).toEqual({ lines: ["said this"], tool: "" });
    expect(doingNow(undefined, undefined, "", "old")).toEqual({ lines: ["old"], tool: "" });
  });
  it("renders the lines and the tool tag on the lane", () => {
    renderCollapsedLane({ liveLines: ["reading hub.go", "found the wildcard"], liveTool: "bash" });
    const block = screen.getByTestId("ops-doing-now");
    expect(block.textContent).toContain("reading hub.go");
    expect(block.textContent).toContain("found the wildcard");
    expect(screen.getByTestId("ops-doing-now-tool").textContent).toContain("bash");
  });
});

describe("lane cost labels", () => {
  it("names both scopes: this execution's cost and the run total", () => {
    const live = activeExecution({ executionId: "exec-live" });
    live.costUsd = 0.15;
    const lane = laneFixture({ costUsd: 2.51, active: [live] });
    renderWithProviders(
      <ul>
        <RunLane
          lane={lane}
          focused={false}
          changed={false}
          reducedMotion
          expanded={false}
          onFocus={() => {}}
          onToggleExpand={() => {}}
          onMessage={() => {}}
          onPauseResume={() => {}}
          messageDisabledReason={null}
        />
      </ul>,
    );
    const cost = screen.getByTestId("ops-lane-cost").textContent ?? "";
    expect(cost).toContain("$0.15 now");
    expect(cost).toContain("$2.51 run total");
  });
});

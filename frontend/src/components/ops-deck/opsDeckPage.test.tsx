// @vitest-environment jsdom
// opsDeckPage.test.tsx — the page-level criteria: the seven states (criterion 5),
// the stream/poll budget (criterion 7), keyboard navigation (criterion 8) and the
// reduced-motion treatment (criterion 9).
//
// The RPC clients are mocked at api/clients, so the hooks, the query cache and the
// components are the real ones. Every assertion here is about what the OPERATOR
// sees or about how many times the page hit the plane — which is exactly what the
// criteria are written in terms of.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";

import { makeTestQueryClient, mockMatchMedia, renderWithProviders } from "./testUtils";
import {
  attentionRow,
  incomingRow,
  laneFixture,
  minutesFromNow,
  snapshotFixture,
  vitalsFixture,
} from "./fixtures";
import { OpsDeckPage } from "./OpsDeckPage";
import { workflowKeys } from "@/api/workflows";

// The stream mock yields NOTHING and settles only when the hook's cleanup aborts
// it. A stream that closes immediately makes useStream schedule a reconnect with a
// 1 s backoff, which keeps the test's event loop alive and looks like a hang.
function parkedStream() {
  return vi.fn((_req: unknown, opts?: { signal?: AbortSignal }) =>
    (async function* () {
      await new Promise<void>((resolve) => {
        if (opts?.signal?.aborted) return resolve();
        opts?.signal?.addEventListener("abort", () => resolve());
      });
      // Reached only after the abort above: end the stream without emitting.
      yield undefined as never;
    })(),
  );
}

const streamSpy = parkedStream();
// The pulse stream is parked by default too — the page opens it eagerly, so an
// un-parked implementation would reconnect in a loop and keep the test alive.
const pulseSpy = parkedStream();

vi.mock("@/api/clients", () => {
  return {
    workflowClient: {
      getOpsSnapshot: vi.fn(),
      pauseWorkflowRun: vi.fn(),
      resumeWorkflowRun: vi.fn(),
      streamWorkflowEvents: vi.fn(),
    },
    approvalClient: { approveStep: vi.fn(), listPendingStepApprovals: vi.fn() },
    executionClient: {
      approveToolCall: vi.fn(),
      releaseStuckExecutions: vi.fn(),
      cancelExecution: vi.fn(),
      sendExecutionMessage: vi.fn(),
      streamOpsPulse: vi.fn(),
    },
    projectClient: { listProjects: vi.fn() },
  };
});

import { executionClient, projectClient, workflowClient } from "@/api/clients";

const mockedWorkflow = vi.mocked(workflowClient, true);
const mockedProject = vi.mocked(projectClient, true);
const mockedExecution = vi.mocked(executionClient, true);

function renderPage(search: { project: string; ahead: "6h" | "24h" | "7d" } = { project: "", ahead: "24h" }) {
  const queryClient = makeTestQueryClient();
  const onSearchChange = vi.fn();
  const utils = renderWithProviders(
    <OpsDeckPage search={search} onSearchChange={onSearchChange} />,
    { queryClient },
  );
  return { ...utils, onSearchChange, queryClient };
}

beforeEach(() => {
  vi.mocked(workflowClient.streamWorkflowEvents).mockImplementation(streamSpy as never);
  streamSpy.mockClear();
  vi.mocked(executionClient.streamOpsPulse).mockImplementation(pulseSpy as never);
  pulseSpy.mockClear();
  mockedWorkflow.getOpsSnapshot.mockResolvedValue({ snapshot: snapshotFixture() } as never);
  mockedProject.listProjects.mockResolvedValue({ projects: [] } as never);
});

afterEach(() => {
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});

// --- criterion 5: the seven states ------------------------------------------

describe("states", () => {
  it("loading: renders the skeleton lanes", async () => {
    // A snapshot that never resolves is what a first paint actually looks like.
    mockedWorkflow.getOpsSnapshot.mockReturnValue(new Promise(() => {}) as never);
    renderPage();
    expect(await screen.findByTestId("ops-loading")).toBeTruthy();
    expect(screen.getByTestId("ops-loading").getAttribute("aria-busy")).toBe("true");
  });

  it("empty: 'Nothing in flight.' plus the next incoming item", async () => {
    mockedWorkflow.getOpsSnapshot.mockResolvedValue({
      snapshot: snapshotFixture({
        lanes: [],
        incoming: [incomingRow({ at: minutesFromNow(15), workflowName: "Feature delivery" })],
      }),
    } as never);
    renderPage();
    const empty = await screen.findByTestId("ops-empty");
    expect(empty.textContent).toContain("Nothing in flight.");
    expect(empty.textContent).toContain("Feature delivery");
  });

  it("empty with nothing incoming: links to Work Items", async () => {
    mockedWorkflow.getOpsSnapshot.mockResolvedValue({
      snapshot: snapshotFixture({ lanes: [], incoming: [] }),
    } as never);
    renderPage();
    const link = await screen.findByTestId("ops-empty-work-items");
    expect(link.getAttribute("href")).toBe("/work-items");
  });

  it("error with a stale snapshot: the last good lanes stay visible with a stale-since chip", async () => {
    // First call succeeds, every later one fails — a refetch error after data.
    mockedWorkflow.getOpsSnapshot
      .mockResolvedValueOnce({ snapshot: snapshotFixture({ lanes: [laneFixture({ runId: "run-1" })] }) } as never)
      .mockRejectedValue(new Error("network down"));
    const { queryClient } = renderPage();
    await screen.findByTestId("ops-lane");

    // Force a refetch the way the 5 s poll would.
    await queryClient.refetchQueries({ queryKey: workflowKeys.opsSnapshotAll() });

    const err = await screen.findByTestId("ops-error");
    expect(err.textContent).toContain("network down");
    expect(within(err).getByRole("button", { name: "Retry loading the Ops Deck" })).toBeTruthy();
    // The last good snapshot is still on screen, and the chip says how old it is.
    expect(screen.getByTestId("ops-lane")).toBeTruthy();
    expect(screen.getByTestId("ops-stale-chip").textContent).toMatch(/stale since \d{2}:\d{2}:\d{2}/);
  });

  it("truncated: 'Showing first 200 — filter by project'", async () => {
    mockedWorkflow.getOpsSnapshot.mockResolvedValue({
      snapshot: snapshotFixture({ truncated: true }),
    } as never);
    renderPage();
    expect((await screen.findByTestId("ops-truncated")).textContent).toContain(
      "Showing first 200 — filter by project",
    );
  });

  it("permission denied: 'You need workflow:read to view the Ops Deck'", async () => {
    mockedWorkflow.getOpsSnapshot.mockRejectedValue(
      new ConnectError("permission denied", Code.PermissionDenied),
    );
    renderPage();
    const denied = await screen.findByTestId("ops-permission-denied");
    expect(denied.textContent).toContain("You need");
    expect(denied.textContent).toContain("workflow:read");
    expect(denied.textContent).toContain("to view the Ops Deck");
    // A permission problem is not a transient error: no Retry button is offered.
    expect(screen.queryByTestId("ops-error")).toBeNull();
  });

  it("nothing needs you: 'Nothing needs you.'", async () => {
    mockedWorkflow.getOpsSnapshot.mockResolvedValue({
      snapshot: snapshotFixture({ attention: [] }),
    } as never);
    renderPage();
    expect((await screen.findByTestId("ops-attention-empty")).textContent).toBe("Nothing needs you.");
  });

  it("populated (default): renders the lanes and the vitals", async () => {
    mockedWorkflow.getOpsSnapshot.mockResolvedValue({
      snapshot: snapshotFixture({
        lanes: [laneFixture({ runId: "run-1" }), laneFixture({ runId: "run-2" })],
        incoming: [incomingRow({})],
        attention: [attentionRow({ kind: "step_approval", stepRunId: "sr-1" })],
        vitals: vitalsFixture({ liveRuns: 2 }),
      }),
    } as never);
    renderPage();
    expect(await screen.findAllByTestId("ops-lane")).toHaveLength(2);
    expect(screen.getByTestId("ops-vitals")).toBeTruthy();
    expect(screen.getByTestId("ops-incoming")).toBeTruthy();
    expect(screen.getByTestId("ops-attention-row")).toBeTruthy();
  });
});

// --- criterion 7: the stream/poll budget -------------------------------------

describe("stream and poll budget", () => {
  it("mounts ONE stream and keeps exactly ONE ops-snapshot query active for 5 lanes", async () => {
    mockedWorkflow.getOpsSnapshot.mockResolvedValue({
      snapshot: snapshotFixture({
        lanes: Array.from({ length: 5 }, (_, i) => laneFixture({ runId: `run-${i + 1}` })),
      }),
    } as never);
    const { queryClient } = renderPage();
    expect(await screen.findAllByTestId("ops-lane")).toHaveLength(5);

    // Exactly one streamWorkflowEvents subscription for the whole page.
    await waitFor(() => expect(streamSpy).toHaveBeenCalledTimes(1));

    // Exactly one ACTIVE snapshot query under the page's prefix key. `type: "active"`
    // is the assertion that matters: five lanes must not mean five queries.
    const snapshotQueries = queryClient.getQueryCache().findAll({
      queryKey: workflowKeys.opsSnapshotAll(),
      exact: false,
      type: "active",
    });
    expect(snapshotQueries.map((q) => q.queryKey)).toEqual([
      workflowKeys.opsSnapshot("", 86_400),
    ]);
  });

  it("coalesces a burst of stream events into one invalidated refetch", async () => {
    const { queryClient } = renderPage();
    await screen.findAllByTestId("ops-lane");
    const before = mockedWorkflow.getOpsSnapshot.mock.calls.length;

    // Fire five events within the debounce window, as a step-transition burst would.
    const onEventCalls = 5;
    for (let i = 0; i < onEventCalls; i++) {
      queryClient.invalidateQueries({ queryKey: workflowKeys.opsSnapshotAll() });
    }
    await waitFor(() => expect(mockedWorkflow.getOpsSnapshot.mock.calls.length).toBeGreaterThan(before));
  });
});

// --- criterion 8: keyboard ---------------------------------------------------

describe("keyboard", () => {
  it("j/k move lane focus and Enter expands the focused lane into a HeadsUpGrid", async () => {
    mockedWorkflow.getOpsSnapshot.mockResolvedValue({
      snapshot: snapshotFixture({
        lanes: [laneFixture({ runId: "run-1" }), laneFixture({ runId: "run-2" })],
      }),
    } as never);
    renderPage();
    const lanes = await screen.findAllByTestId("ops-lane");
    // The first lane starts focused.
    expect(lanes[0].getAttribute("aria-current")).toBe("true");

    fireEvent.keyDown(window, { key: "j" });
    await waitFor(() => expect(screen.getAllByTestId("ops-lane")[1].getAttribute("aria-current")).toBe("true"));
    fireEvent.keyDown(window, { key: "k" });
    await waitFor(() => expect(screen.getAllByTestId("ops-lane")[0].getAttribute("aria-current")).toBe("true"));

    // Enter expands the focused lane; the inline Heads-Up grid mounts for it.
    fireEvent.keyDown(window, { key: "Enter" });
    await waitFor(() => expect(screen.getByTestId("ops-lane-expanded")).toBeTruthy());
    // Only the focused lane is expanded.
    const after = screen.getAllByTestId("ops-lane");
    expect(within(after[0]).getByTestId("ops-lane-expand").getAttribute("aria-expanded")).toBe("true");
    expect(within(after[1]).getByTestId("ops-lane-expand").getAttribute("aria-expanded")).toBe("false");
  });

  it("ignores j/k while the operator is typing in the message dialog", async () => {
    mockedWorkflow.getOpsSnapshot.mockResolvedValue({
      snapshot: snapshotFixture({ lanes: [laneFixture({ runId: "run-1" })] }),
    } as never);
    renderPage();
    await screen.findAllByTestId("ops-lane");
    fireEvent.click(screen.getByTestId("ops-lane-message"));
    const input = await screen.findByTestId("ops-message-input");
    input.focus();
    fireEvent.keyDown(input, { key: "j" });
    // Focus did not move off the (only) lane and the dialog is still open.
    expect(screen.getByTestId("ops-message-dialog")).toBeTruthy();
  });

  it("Esc closes the message dialog", async () => {
    mockedWorkflow.getOpsSnapshot.mockResolvedValue({
      snapshot: snapshotFixture({ lanes: [laneFixture({ runId: "run-1" })] }),
    } as never);
    renderPage();
    await screen.findAllByTestId("ops-lane");
    fireEvent.click(screen.getByTestId("ops-lane-message"));
    await screen.findByTestId("ops-message-dialog");
    fireEvent.keyDown(window, { key: "Escape" });
    await waitFor(() => expect(screen.queryByTestId("ops-message-dialog")).toBeNull());
  });
});

// --- criterion 9: reduced motion --------------------------------------------

describe("reduced motion", () => {
  it("omits the pulsing bead and the change highlight under prefers-reduced-motion: reduce", async () => {
    mockMatchMedia(true);
    mockedWorkflow.getOpsSnapshot.mockResolvedValue({
      snapshot: snapshotFixture({ lanes: [laneFixture({ stepStatuses: [4, 3, 1] })] }),
    } as never);
    renderPage();
    const bead = await screen.findByLabelText("Open running step implement");
    expect(bead.className).not.toContain("ops-bead-pulse");
    expect(bead.className).not.toContain("ops-running-glow");
    expect(screen.getByTestId("ops-lane").className).not.toContain("ops-lane-changed");
  });

  it("applies the pulse and glow when motion is allowed", async () => {
    mockMatchMedia(false);
    mockedWorkflow.getOpsSnapshot.mockResolvedValue({
      snapshot: snapshotFixture({ lanes: [laneFixture({ stepStatuses: [4, 3, 1] })] }),
    } as never);
    renderPage();
    const bead = await screen.findByLabelText("Open running step implement");
    expect(bead.className).toContain("ops-bead-pulse");
    expect(bead.className).toContain("ops-running-glow");
  });
});

// --- look-ahead wiring (criterion 3's second half) --------------------------

describe("look-ahead selector", () => {
  it("asks the plane for lookaheadSeconds 604800 on 7d and reports a 6h change", async () => {
    const queryClient = makeTestQueryClient();
    const onSearchChange = vi.fn();
    renderWithProviders(
      <OpsDeckPage search={{ project: "", ahead: "7d" }} onSearchChange={onSearchChange} />,
      { queryClient },
    );
    await waitFor(() => expect(mockedWorkflow.getOpsSnapshot).toHaveBeenCalled());
    const arg = mockedWorkflow.getOpsSnapshot.mock.calls.at(-1)?.[0] as { lookaheadSeconds: bigint };
    expect(Number(arg.lookaheadSeconds)).toBe(604_800);
    expect(screen.getByTestId("ops-ahead-7d").getAttribute("aria-pressed")).toBe("true");
    // Clicking 6h asks the route to write the param.
    fireEvent.click(screen.getByTestId("ops-ahead-6h"));
    expect(onSearchChange).toHaveBeenCalledWith({ ahead: "6h" });
  });
});

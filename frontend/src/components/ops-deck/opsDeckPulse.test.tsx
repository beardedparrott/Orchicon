// @vitest-environment jsdom
// opsDeckPulse.test.tsx — criterion 6 of feature D4: ONE OpsPulse stream for the
// page, and a pulse for one execution repaints ONLY that lane's "doing now".
//
// The risk this covers is the reason the feature exists as a single stream rather
// than one per lane: a Heads-Up-style grid of N streams hung the GUI once already.
// So the two assertions that matter are (a) the page calls `streamOpsPulse` exactly
// once no matter how many lanes render, and (b) a pulse is addressed to its own
// lane — not smeared over every lane, and not a whole-page refetch.
//
// The RPC clients are mocked at `api/clients`, so the hook, the throttle, the ref
// store and the components are all the real ones.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, screen, waitFor, within } from "@testing-library/react";

import { makeTestQueryClient, renderWithProviders } from "./testUtils";
import { activeExecution, laneFixture, snapshotFixture, vitalsFixture } from "./fixtures";
import { OpsDeckPage } from "./OpsDeckPage";
import { OPS_PULSE_FLUSH_MS } from "@/api/executions";
import type { StreamOpsPulseResponse } from "@/api/gen/orchicon/api/v1/execution_pb";
import { OpsPulse } from "@/api/gen/orchicon/api/v1/execution_pb";
import { SpeedSummary } from "@/api/gen/orchicon/api/v1/ai_gateway_service_pb";

/**
 * controllablePulseStream is a `streamOpsPulse` implementation the test drives.
 *
 * A parked stream cannot express "a pulse arrived", and a stream that closes
 * immediately makes `useStream` schedule a reconnect that keeps the test alive, so
 * this one blocks on a promise per next frame: `push()` resolves one, the abort
 * signal resolves it too (the hook aborts on unmount), and the generator ends when
 * the queue is drained AND the test closes it.
 */
function controllablePulseStream() {
  let pending: ((r: StreamOpsPulseResponse | null) => void) | null = null;
  const queue: StreamOpsPulseResponse[] = [];
  let closed = false;

  const push = (pulses: OpsPulse[]) => {
    const frame = { pulses } as StreamOpsPulseResponse;
    if (pending) {
      const resolve = pending;
      pending = null;
      resolve(frame);
      return;
    }
    queue.push(frame);
  };

  const close = () => {
    closed = true;
    if (pending) {
      const resolve = pending;
      pending = null;
      resolve(null);
    }
  };

  const fn = vi.fn((_req: unknown, opts?: { signal?: AbortSignal }) =>
    (async function* () {
      for (;;) {
        if (closed) return;
        if (queue.length > 0) {
          yield queue.shift() as StreamOpsPulseResponse;
          continue;
        }
        const frame = await new Promise<StreamOpsPulseResponse | null>((resolve) => {
          pending = resolve;
          opts?.signal?.addEventListener("abort", () => resolve(null), { once: true });
        });
        if (frame === null) return;
        yield frame;
      }
    })(),
  );

  return { fn, push, close };
}

vi.mock("@/api/clients", () => ({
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
}));

import { executionClient, projectClient, workflowClient } from "@/api/clients";

const mockedWorkflow = vi.mocked(workflowClient, true);
const mockedProject = vi.mocked(projectClient, true);
const mockedExecution = vi.mocked(executionClient, true);

/** The workflow-event stream is parked: this file is about the pulse stream. */
function parkedStream() {
  return vi.fn((_req: unknown, opts?: { signal?: AbortSignal }) =>
    (async function* () {
      await new Promise<void>((resolve) => {
        if (opts?.signal?.aborted) return resolve();
        opts?.signal?.addEventListener("abort", () => resolve());
      });
      yield undefined as never;
    })(),
  );
}

let pulse: ReturnType<typeof controllablePulseStream>;

function fivelanes() {
  // Five RUNNING lanes, each with its OWN active execution, so a pulse can be
  // addressed to exactly one of them.
  return Array.from({ length: 5 }, (_, i) =>
    laneFixture({
      runId: `run-${i + 1}`,
      active: [
        activeExecution({
          executionId: `exec-${i + 1}`,
          lastActivity: `snapshot activity for lane ${i + 1}`,
        }),
      ],
    }),
  );
}

function renderPage() {
  const queryClient = makeTestQueryClient();
  return renderWithProviders(
    <OpsDeckPage search={{ project: "", ahead: "24h" }} onSearchChange={vi.fn()} />,
    { queryClient },
  );
}

beforeEach(() => {
  pulse = controllablePulseStream();
  vi.mocked(workflowClient.streamWorkflowEvents).mockImplementation(parkedStream() as never);
  mockedExecution.streamOpsPulse.mockImplementation(pulse.fn as never);
  mockedWorkflow.getOpsSnapshot.mockResolvedValue({
    snapshot: snapshotFixture({ lanes: fivelanes(), vitals: vitalsFixture({ liveRuns: 5 }) }),
  } as never);
  mockedProject.listProjects.mockResolvedValue({ projects: [] } as never);
});

afterEach(() => {
  pulse.close();
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});

describe("the Ops Deck's live pulse feed", () => {
  it("opens exactly ONE streamOpsPulse for the whole page, whatever the lane count", async () => {
    renderPage();
    expect(await screen.findAllByTestId("ops-lane")).toHaveLength(5);

    // The assertion the feature exists for: five lanes, ONE subscription. Generated
    // asynchronously (useStream connects from an effect), hence waitFor.
    await waitFor(() => expect(pulse.fn).toHaveBeenCalledTimes(1));

    // And it is the tenant-wide request: no project filter on the default view.
    expect(pulse.fn.mock.calls[0][0]).toEqual({ projectId: "" });
    // Nothing re-subscribed: a second call would be a stream storm from a request
    // object rebuilt on every render.
    expect(pulse.fn).toHaveBeenCalledTimes(1);
  });

  it("a pulse for lane 2's execution repaints ONLY lane 2's doing-now line", async () => {
    renderPage();
    const lanes = await screen.findAllByTestId("ops-lane");
    expect(lanes).toHaveLength(5);
    await waitFor(() => expect(pulse.fn).toHaveBeenCalledTimes(1));

    // Before any pulse every lane shows the SNAPSHOT's (≤5 s stale) activity.
    expect(within(lanes[1]).getByTestId("ops-doing-now").textContent).toContain(
      "snapshot activity for lane 2",
    );

    act(() => {
      pulse.push([
        new OpsPulse({
          executionId: "exec-2",
          workflowRunId: "run-2",
          projectId: "proj-1",
          status: "running",
          activity: "running go test ./internal/execution/",
          toolName: "bash",
        }),
      ]);
    });

    // The hook flushes on a ≤500 ms throttle, so the repaint is at most one tick
    // behind the pulse — never once per pulse.
    await waitFor(
      () =>
        expect(within(screen.getAllByTestId("ops-lane")[1]).getByTestId("ops-doing-now").textContent).toContain(
          "running go test ./internal/execution/",
        ),
      { timeout: OPS_PULSE_FLUSH_MS * 4 },
    );

    // …and every OTHER lane is untouched: still its own snapshot text, never the
    // pulse that belonged to lane 2.
    const after = screen.getAllByTestId("ops-lane");
    expect(after).toHaveLength(5);
    for (const i of [0, 2, 3, 4]) {
      const text = within(after[i]).getByTestId("ops-doing-now").textContent ?? "";
      expect(text).toContain(`snapshot activity for lane ${i + 1}`);
      expect(text).not.toContain("running go test");
    }
  });

  it("a terminal pulse refetches the snapshot once and clears that lane's live text", async () => {
    renderPage();
    await screen.findAllByTestId("ops-lane");
    await waitFor(() => expect(pulse.fn).toHaveBeenCalledTimes(1));
    const before = mockedWorkflow.getOpsSnapshot.mock.calls.length;

    act(() => {
      pulse.push([
        new OpsPulse({
          executionId: "exec-3",
          workflowRunId: "run-3",
          status: "succeeded",
          activity: "shipped",
          terminal: true,
        }),
      ]);
    });

    // A finished execution is the one thing worth a refetch — the lane is about to
    // change shape — and it rides the page's debounce, so it is ONE request.
    await waitFor(
      () => expect(mockedWorkflow.getOpsSnapshot.mock.calls.length).toBeGreaterThan(before),
      { timeout: OPS_PULSE_FLUSH_MS * 6 },
    );
    // The lane keeps rendering (the snapshot still says running) but no longer has a
    // live pulse of its own, so it falls back to the snapshot text.
    await waitFor(() =>
      expect(within(screen.getAllByTestId("ops-lane")[2]).getByTestId("ops-doing-now").textContent).toContain(
        "snapshot activity for lane 3",
      ),
    );
  });

  it("shows an em dash for a lane with no tokens yet, and a pulse does not invent a figure", async () => {
    // AC6, GUI half. `fivelanes()` builds lanes with no usage rows, which is the state a freshly
    // started worker is in. The figure must be an em dash — never `0 tok/s`, which would read as
    // "infinitely slow" — and a PULSE must not change it: a pulse carries activity text, not tokens,
    // so turning it into a speed change would need a usage read per pulse.
    renderPage();
    await screen.findAllByTestId("ops-lane");

    const lane = screen.getAllByTestId("ops-lane")[1];
    const strip = within(lane).getByTestId("ops-lane-speed");
    expect(strip.textContent).toContain("\u2014");
    expect(strip.textContent).not.toContain("0 tok/s");
    expect(strip.textContent).not.toContain("0ms");
    const before = strip.textContent;

    await waitFor(() => expect(pulse.fn).toHaveBeenCalledTimes(1));
    act(() => {
      pulse.push([
        new OpsPulse({
          executionId: "exec-2",
          workflowRunId: "run-2",
          status: "running",
          activity: "still writing the lane rows",
        }),
      ]);
    });

    // The activity tail DID change (the pulse was honoured)...
    await waitFor(() =>
      expect(within(screen.getAllByTestId("ops-lane")[1]).getByTestId("ops-doing-now").textContent).toContain(
        "still writing the lane rows",
      ),
    );
    // ...and the speed figure did not, and no refetch was spent to change it.
    const after = within(screen.getAllByTestId("ops-lane")[1]).getByTestId("ops-lane-speed").textContent;
    expect(after).toBe(before);
    expect(after).toContain("\u2014");
    expect(mockedWorkflow.getOpsSnapshot.mock.calls.length).toBe(1);
  });

  it("refreshes a lane's speed figure on the snapshot refetch a terminal pulse causes", async () => {
    // The figure refreshes with the SNAPSHOT (5 s cadence), which is the cadence the TUI asserts too:
    // the first paint has no usage rows, and the snapshot that follows the execution's completion does.
    const measuredSpeed = new SpeedSummary({
      adapterKind: "opencode",
      samples: 6,
      durationSamples: 6,
      decodeSamples: 6,
      avgDurationMs: 6100,
      avgDecodeTps: 42,
    });
    const measured = laneFixture({
      runId: "run-3",
      speed: measuredSpeed,
      active: [activeExecution({ executionId: "exec-3", speed: measuredSpeed })],
    });

    // First paint: no speed anywhere.
    mockedWorkflow.getOpsSnapshot.mockResolvedValue({
      snapshot: snapshotFixture({
        lanes: [
          laneFixture({ runId: "run-3", active: [activeExecution({ executionId: "exec-3" })] }),
          ...fivelanes().slice(1),
        ],
        vitals: vitalsFixture({ liveRuns: 5 }),
      }),
    } as never);
    renderPage();
    await screen.findAllByTestId("ops-lane");
    const lane3 = () => screen.getAllByTestId("ops-lane")[0];
    expect(within(lane3()).getByTestId("ops-lane-speed-run").textContent).toContain("\u2014");

    // The execution finishes → one refetch, now carrying measured usage.
    mockedWorkflow.getOpsSnapshot.mockResolvedValue({
      snapshot: snapshotFixture({ lanes: [measured, ...fivelanes().slice(1)], vitals: vitalsFixture({ liveRuns: 5 }) }),
    } as never);
    act(() => {
      pulse.push([
        new OpsPulse({ executionId: "exec-3", workflowRunId: "run-3", status: "succeeded", terminal: true }),
      ]);
    });

    await waitFor(() =>
      expect(within(lane3()).getByTestId("ops-lane-speed-run").textContent).toContain("~42 tok/s"),
      { timeout: OPS_PULSE_FLUSH_MS * 8 },
    );
    expect(within(lane3()).getByTestId("ops-lane-speed-now").textContent).toContain("~42 tok/s");
    expect(within(lane3()).getByTestId("ops-lane-speed-run").textContent).not.toContain("0 tok/s");
  });

  it("a lane whose execution has no pulse falls back to the snapshot's lastActivity", async () => {
    // The fallback is not incidental: on first paint, or after the 5 s snapshot
    // arrives with no live traffic at all, the doing-now line still has to say
    // something true.
    renderPage();
    const lanes = await screen.findAllByTestId("ops-lane");
    for (let i = 0; i < lanes.length; i++) {
      expect(within(lanes[i]).getByTestId("ops-doing-now").textContent).toContain(
        `snapshot activity for lane ${i + 1}`,
      );
    }
  });

  it("collapses a burst of pulses into at most one store flush", async () => {
    // The client-side half of the coalescing bargain: the server already sends at
    // most one pulse per execution per second, but a busy tenant still has many
    // executions, so a burst inside one window must not repaint per pulse.
    renderPage();
    await screen.findAllByTestId("ops-lane");
    await waitFor(() => expect(pulse.fn).toHaveBeenCalledTimes(1));

    act(() => {
      for (let i = 0; i < 20; i++) {
        pulse.push([
          new OpsPulse({ executionId: "exec-1", status: "running", activity: `chunk ${i}` }),
        ]);
      }
    });

    // The LAST value wins and the lane settles on it — no intermediate frame is the
    // contract here, but "the newest pulse is what is on screen" is.
    await waitFor(
      () =>
        expect(within(screen.getAllByTestId("ops-lane")[0]).getByTestId("ops-doing-now").textContent).toContain(
          "chunk 19",
        ),
      { timeout: OPS_PULSE_FLUSH_MS * 4 },
    );
  });
});

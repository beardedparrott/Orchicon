// @vitest-environment jsdom
// opsDeckAttention.test.tsx — the needs-you band's actions (acceptance criterion 4).
//
// The assertion is on the CLIENT CALL the page makes, not on the row's markup: the
// criterion is "clicking Approve calls ApproveStep with that step_run_id and
// approved: true", and "Release calls ReleaseStuckExecutions with its project id
// only after confirmation". Both are asserted by mounting the real page with a
// mocked RPC client and reading the mock's arguments.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";

import { renderWithProviders, makeTestQueryClient } from "./testUtils";
import { attentionRow, laneFixture, snapshotFixture, vitalsFixture } from "./fixtures";
import { OpsDeckPage } from "./OpsDeckPage";

// The RPC layer is mocked at the CLIENT boundary (api/clients), which is the same
// seam the app uses: everything above it — the hooks, the query cache, the
// components — stays real, so a test that passes proves the wiring, not a stub.
vi.mock("@/api/clients", () => {
  const getOpsSnapshot = vi.fn();
  const approveStep = vi.fn();
  const approveToolCall = vi.fn();
  const pauseWorkflowRun = vi.fn();
  const resumeWorkflowRun = vi.fn();
  const releaseStuckExecutions = vi.fn();
  const cancelExecution = vi.fn();
  const sendExecutionMessage = vi.fn();
  const listProjects = vi.fn();
  return {
    workflowClient: {
      getOpsSnapshot,
      pauseWorkflowRun,
      resumeWorkflowRun,
      // A PARKED stream: it yields nothing and ends only when the hook's cleanup
      // aborts it. A stream that closes immediately would make useStream schedule a
      // reconnect (1 s backoff) and keep the test's event loop alive forever.
      streamWorkflowEvents: vi.fn((_req, opts) =>
        (async function* () {
          await new Promise<void>((resolve) => {
            if (opts?.signal?.aborted) return resolve();
            opts?.signal?.addEventListener("abort", () => resolve());
          });
          // Reached only after the abort above: end the stream without emitting.
          yield undefined as never;
        })(),
      ),
    },
    approvalClient: { approveStep, listPendingStepApprovals: vi.fn() },
    executionClient: {
      approveToolCall,
      releaseStuckExecutions,
      cancelExecution,
      sendExecutionMessage,
    },
    projectClient: { listProjects },
  };
});

import {
  approvalClient,
  executionClient,
  projectClient,
  workflowClient,
} from "@/api/clients";

const mockedWorkflow = vi.mocked(workflowClient, true);
const mockedApproval = vi.mocked(approvalClient, true);
const mockedExecution = vi.mocked(executionClient, true);
const mockedProject = vi.mocked(projectClient, true);

function renderPage() {
  const queryClient = makeTestQueryClient();
  const onSearchChange = vi.fn();
  const utils = renderWithProviders(
    <OpsDeckPage search={{ project: "", ahead: "24h" }} onSearchChange={onSearchChange} />,
    { queryClient },
  );
  return { ...utils, onSearchChange };
}

beforeEach(() => {
  mockedWorkflow.getOpsSnapshot.mockResolvedValue({
    snapshot: snapshotFixture({
      lanes: [laneFixture({ runId: "run-1" })],
      attention: [
        attentionRow({
          kind: "step_approval",
          severity: 3,
          workflowRunId: "run-1",
          stepRunId: "sr-approve-me",
          detail: "verify wants to push",
        }),
      ],
      vitals: vitalsFixture(),
    }),
  } as never);
  mockedProject.listProjects.mockResolvedValue({ projects: [] } as never);
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("needs-you: step approval", () => {
  it("calls ApproveStep with that step_run_id and approved: true after confirming", async () => {
    mockedApproval.approveStep.mockResolvedValue({} as never);
    renderPage();

    const row = await screen.findByTestId("ops-attention-row");
    fireEvent.click(within(row).getByTestId("ops-approve-step"));

    // The confirmation gates the call: nothing is sent until the operator confirms.
    expect(mockedApproval.approveStep).not.toHaveBeenCalled();
    const dialog = await screen.findByRole("dialog", { name: "Approve this step?" });
    fireEvent.click(within(dialog).getByTestId("ops-confirm-confirm"));

    await waitFor(() => expect(mockedApproval.approveStep).toHaveBeenCalledTimes(1));
    const arg = mockedApproval.approveStep.mock.calls[0][0] as {
      stepRunId: string;
      approved: boolean;
    };
    expect(arg.stepRunId).toBe("sr-approve-me");
    expect(arg.approved).toBe(true);
  });

  it("renders 'Nothing needs you.' when the queue is empty", async () => {
    mockedWorkflow.getOpsSnapshot.mockResolvedValue({
      snapshot: snapshotFixture({ lanes: [laneFixture()], attention: [] }),
    } as never);
    renderPage();
    expect(await screen.findByTestId("ops-attention-empty")).toHaveProperty(
      "textContent",
      "Nothing needs you.",
    );
  });
});

describe("needs-you: blocked run -> release stuck executions", () => {
  it("calls ReleaseStuckExecutions with the project id only after confirmation", async () => {
    mockedWorkflow.getOpsSnapshot.mockResolvedValue({
      snapshot: snapshotFixture({
        lanes: [laneFixture({ runId: "run-blocked", blockageKind: "step_failed" })],
        attention: [
          attentionRow({
            kind: "blocked_run",
            severity: 3,
            workflowRunId: "run-blocked",
            projectId: "proj-42",
            detail: "3 stuck executions",
            clearable: true,
          }),
        ],
      }),
    } as never);
    mockedExecution.releaseStuckExecutions.mockResolvedValue({} as never);
    renderPage();

    const row = await screen.findByTestId("ops-attention-row");
    expect(row.getAttribute("data-kind")).toBe("blocked_run");
    fireEvent.click(within(row).getByTestId("ops-release-stuck"));
    expect(mockedExecution.releaseStuckExecutions).not.toHaveBeenCalled();

    const dialog = await screen.findByRole("dialog", { name: "Release stuck executions?" });
    fireEvent.click(within(dialog).getByTestId("ops-confirm-confirm"));

    await waitFor(() => expect(mockedExecution.releaseStuckExecutions).toHaveBeenCalledTimes(1));
    const arg = mockedExecution.releaseStuckExecutions.mock.calls[0][0] as { projectId: string };
    expect(arg.projectId).toBe("proj-42");
  });

  it("does not offer release when the blockage is not clearable", async () => {
    mockedWorkflow.getOpsSnapshot.mockResolvedValue({
      snapshot: snapshotFixture({
        lanes: [],
        attention: [
          attentionRow({ kind: "blocked_run", severity: 3, projectId: "proj-42", clearable: false }),
        ],
      }),
    } as never);
    renderPage();
    const row = await screen.findByTestId("ops-attention-row");
    expect(within(row).queryByTestId("ops-release-stuck")).toBeNull();
    expect(row.textContent).toContain("no automatic release");
  });
});

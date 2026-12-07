// fixtures.ts — protobuf message factories for the Ops Deck tests.
//
// Every test builds its data by CALLING a factory with only the fields that matter
// to it. That keeps a test's intent visible (`laneFixture({ stepStatuses: [4, 3, 1] })`)
// instead of forty lines of `new OpsLane({...})`, and it means a new
// snapshot field does not force every test to change.
//
// These are the real generated message classes, not plain objects: the components
// read protobuf Timestamps and the generated types' defaults, and a hand-rolled
// object would let a bug through that the app would hit.
import { Timestamp } from "@bufbuild/protobuf";

import {
  OpsActiveExecution,
  OpsAttention,
  OpsCrumb,
  OpsIncoming,
  OpsLane,
  OpsSnapshot,
  OpsStepBead,
  OpsVitals,
} from "@/api/gen/orchicon/api/v1/workflow_service_pb";
import type { SpeedSummary } from "@/api/gen/orchicon/api/v1/ai_gateway_service_pb";
import {
  StepRunStatus,
  WorkflowRun,
  WorkflowRunStatus,
} from "@/api/gen/orchicon/api/v1/workflow_pb";

/** A fixed "now" so every relative time in a test is deterministic. */
export const NOW = new Date("2026-01-01T12:00:00Z");

export function minutesFromNow(minutes: number): Timestamp {
  return Timestamp.fromDate(new Date(NOW.getTime() + minutes * 60_000));
}

export function crumb(overrides: Partial<{ id: string; title: string; kind: string }> = {}) {
  return new OpsCrumb({
    id: overrides.id ?? "proj-1",
    title: overrides.title ?? "Orchicon",
    kind: overrides.kind ?? "project",
  });
}

export const DEFAULT_CRUMBS = [
  crumb({ id: "proj-1", title: "Orchicon", kind: "project" }),
  crumb({ id: "feat-1", title: "Ops Deck — live operations view", kind: "work_item" }),
  crumb({ id: "task-1", title: "GUI: /ops-deck page", kind: "work_item" }),
];

export function bead(overrides: Partial<{ stepId: string; name: string; status: number; queueIndex: number }> = {}) {
  return new OpsStepBead({
    stepId: overrides.stepId ?? "step-1",
    name: overrides.name ?? "Step",
    status: (overrides.status ?? StepRunStatus.PENDING) as StepRunStatus,
    queueIndex: overrides.queueIndex ?? 1,
    loopOutcome: "",
  });
}

export function activeExecution(
  overrides: Partial<{
    executionId: string;
    workerName: string;
    workerVersion: number;
    status: string;
    lastActivity: string;
    startedAt: Timestamp | undefined;
    /** Speed of THIS execution. Absent by default: the fixture must not carry a figure a test did not
     *  ask for, or every "unset renders an em dash" assertion passes vacuously. */
    speed?: SpeedSummary | undefined;
  }> = {},
) {
  return new OpsActiveExecution({
    executionId: overrides.executionId ?? "exec-1",
    stepRunId: "sr-1",
    workerId: "worker-1",
    workerName: overrides.workerName ?? "engineer",
    workerVersion: overrides.workerVersion ?? 3,
    status: overrides.status ?? "running",
    startedAt: "startedAt" in overrides ? overrides.startedAt : minutesFromNow(-8),
    lastActivity: overrides.lastActivity ?? "editing frontend/src/components/ops-deck/RunLane.tsx",
    ...(overrides.speed !== undefined ? { speed: overrides.speed } : {}),
  });
}

export function laneFixture(
  overrides: Partial<{
    runId: string;
    workflowId: string;
    projectId: string;
    workflowName: string;
    stepStatuses: number[];
    /** Empty array means "no active execution" — the lane is queued, not working. */
    active: ReturnType<typeof activeExecution>[];
    breadcrumb: ReturnType<typeof crumb>[];
    costUsd: number;
    totalTokens: bigint;
    blockageKind: string;
    blockageDetail: string;
    status: number;
    /** The whole run's figure. Same reasoning as active.speed: absent unless a test asks. */
    speed?: SpeedSummary | undefined;
  }> = {},
) {
  const statuses = overrides.stepStatuses ?? [4, 4, 3, 1];
  const steps = statuses.map((status, i) =>
    bead({
      stepId: `step-${i + 1}`,
      name: ["plan", "implement", "verify", "ship"][i] ?? `step ${i + 1}`,
      status,
      // Deliberately NOT in ascending order of stepId when a test passes shuffled
      // indexes — the component must sort by queue index, not trust arrival order.
      queueIndex: i + 1,
    }),
  );
  return new OpsLane({
    run: new WorkflowRun({
      id: overrides.runId ?? "run-1",
      workflowId: overrides.workflowId ?? "wf-1",
      status: (overrides.status ?? WorkflowRunStatus.RUNNING) as WorkflowRunStatus,
    }),
    workflowName: overrides.workflowName ?? "Feature delivery",
    projectId: overrides.projectId ?? "proj-1",
    projectName: "Orchicon",
    breadcrumb: overrides.breadcrumb ?? DEFAULT_CRUMBS,
    steps,
    active: overrides.active ?? [activeExecution()],
    costUsd: overrides.costUsd ?? 1.23,
    totalTokens: overrides.totalTokens ?? BigInt(45_000),
    blockageKind: overrides.blockageKind ?? "",
    blockageDetail: overrides.blockageDetail ?? "",
    ...(overrides.speed !== undefined ? { speed: overrides.speed } : {}),
  });
}

export function incomingRow(
  overrides: Partial<{
    kind: string;
    workItemId: string;
    breadcrumb: ReturnType<typeof crumb>[];
    workflowName: string;
    at: Timestamp | undefined;
    waitReason: string;
  }> = {},
) {
  return new OpsIncoming({
    kind: overrides.kind ?? "queued",
    workItemId: overrides.workItemId ?? "task-1",
    breadcrumb: overrides.breadcrumb ?? DEFAULT_CRUMBS,
    projectId: "proj-1",
    workflowId: "wf-1",
    workflowName: overrides.workflowName ?? "Feature delivery",
    at: "at" in overrides ? overrides.at : minutesFromNow(15),
    waitReason: overrides.waitReason ?? "",
  });
}

export function attentionRow(
  overrides: Partial<{
    kind: string;
    severity: number;
    workflowRunId: string;
    stepRunId: string;
    executionId: string;
    toolApprovalId: string;
    projectId: string;
    detail: string;
    breadcrumb: ReturnType<typeof crumb>[];
    clearable: boolean;
  }> = {},
) {
  return new OpsAttention({
    kind: overrides.kind ?? "step_approval",
    severity: overrides.severity ?? 2,
    workflowRunId: overrides.workflowRunId ?? "run-1",
    stepRunId: overrides.stepRunId ?? "",
    executionId: overrides.executionId ?? "",
    toolApprovalId: overrides.toolApprovalId ?? "",
    projectId: overrides.projectId ?? "proj-1",
    detail: overrides.detail ?? "",
    breadcrumb: overrides.breadcrumb ?? DEFAULT_CRUMBS,
    clearable: overrides.clearable ?? false,
  });
}

export function vitalsFixture(
  overrides: Partial<{
    liveRuns: number;
    executingWorkers: number;
    queued: number;
    needsAttention: number;
    spendUsdLastHour: number;
    tokensPerBucket: bigint[];
  }> = {},
) {
  return new OpsVitals({
    liveRuns: overrides.liveRuns ?? 3,
    executingWorkers: overrides.executingWorkers ?? 2,
    queued: overrides.queued ?? 4,
    needsAttention: overrides.needsAttention ?? 1,
    spendUsdLastHour: overrides.spendUsdLastHour ?? 2.5,
    tokensLastHour: BigInt(90_000),
    tokensPerBucket: overrides.tokensPerBucket ?? [BigInt(10), BigInt(40), BigInt(20), BigInt(80)],
  });
}

export function snapshotFixture(
  overrides: Partial<{
    lanes: ReturnType<typeof laneFixture>[];
    incoming: ReturnType<typeof incomingRow>[];
    attention: ReturnType<typeof attentionRow>[];
    vitals: ReturnType<typeof vitalsFixture>;
    truncated: boolean;
    generatedAt: Timestamp;
    lookaheadSeconds: bigint;
  }> = {},
) {
  return new OpsSnapshot({
    generatedAt: overrides.generatedAt ?? Timestamp.fromDate(NOW),
    vitals: overrides.vitals ?? vitalsFixture(),
    lanes: overrides.lanes ?? [laneFixture()],
    incoming: overrides.incoming ?? [],
    attention: overrides.attention ?? [],
    lookaheadSeconds: overrides.lookaheadSeconds ?? BigInt(86_400),
    truncated: overrides.truncated ?? false,
  });
}

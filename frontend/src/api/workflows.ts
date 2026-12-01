// Workflow query and mutation hooks (TanStack Query + Connect-ES).
//
// Per docs/10_Frontend_Architecture.md §6, server state lives in the
// TanStack Query cache. Mutations invalidate the relevant queries so the
// catalog/editor/run views refetch server-confirmed state (no optimistic
// status transitions — invariant #3).
//
// The workflow editor's draft canvas state (unsaved steps) lives in a
// Zustand store (docs/10 §6); save = explicit commit via the publish
// mutation. The steps JSON is the source of truth for the DAG and is
// stored in workflow_versions.steps.

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

import { workflowClient } from "@/api/clients";
import type { Workflow } from "@/api/gen/orchicon/api/v1/workflow_pb";
import type { WorkflowVersion } from "@/api/gen/orchicon/api/v1/workflow_pb";
import type { WorkflowRun } from "@/api/gen/orchicon/api/v1/workflow_pb";
import type { WorkflowStepRun } from "@/api/gen/orchicon/api/v1/workflow_pb";
import type { WorkflowStatus } from "@/api/gen/orchicon/api/v1/workflow_pb";
import type { WorkflowRunStatus } from "@/api/gen/orchicon/api/v1/workflow_pb";
import type { CreateWorkflowRequest, CreateWorkflowVersionRequest,
  OpsSnapshot,
  RunDiagnosis,
} from "@/api/gen/orchicon/api/v1/workflow_service_pb";
import type { UpdateWorkflowRequest, UpdateWorkflowVersionRequest } from "@/api/gen/orchicon/api/v1/workflow_service_pb";
import type { PartialMessage } from "@bufbuild/protobuf";

// Query keys are centralized so invalidation is type-safe.
export const workflowKeys = {
  all: ["workflows"] as const,
  list: (projectId?: string, status?: WorkflowStatus, templatesOnly?: boolean) =>
    [...workflowKeys.all, "list", projectId, status, templatesOnly] as const,
  detail: (id: string) => [...workflowKeys.all, "detail", id] as const,
  versions: (id: string) => [...workflowKeys.all, "versions", id] as const,
  editLock: (id: string) => [...workflowKeys.all, "edit-lock", id] as const,
  runs: (workflowId: string, status?: WorkflowRunStatus) =>
    [...workflowKeys.all, "runs", workflowId, status] as const,
  runsList: (opts: {
    workflowId?: string;
    projectId?: string;
    workItemId?: string;
    status?: WorkflowRunStatus;
    sortBy?: string;
    sortOrder?: string;
    pageSize?: number;
  }) => [...workflowKeys.all, "runs-list", opts] as const,
  run: (id: string) => [...workflowKeys.all, "run", id] as const,
  runDiagnosis: (runId: string) => [...workflowKeys.all, "run-diagnosis", runId] as const,
  stepRuns: (runId: string) => [...workflowKeys.all, "step-runs", runId] as const,
  // The Ops Deck snapshot (feature: Ops Deck, child 2). `opsSnapshotAll` is the
  // PREFIX key: stream-driven invalidation invalidates every project/look-ahead
  // combination at once, and the guard test asserts exactly ONE active query sits
  // under it on the page.
  opsSnapshotAll: () => [...workflowKeys.all, "ops-snapshot"] as const,
  opsSnapshot: (projectId: string, lookaheadSeconds: number) =>
    [...workflowKeys.all, "ops-snapshot", projectId, lookaheadSeconds] as const,
};

// useListWorkflows fetches a page of workflows, optionally scoped to a
// project (empty = all tenant workflows including templates).
export function useListWorkflows(opts?: { projectId?: string; status?: WorkflowStatus; templatesOnly?: boolean; search?: string; sortBy?: string; sortOrder?: string }) {
  return useQuery({
    queryKey: workflowKeys.list(opts?.projectId, opts?.status, opts?.templatesOnly),
    queryFn: async () => {
      const res = await workflowClient.listWorkflows({
        pageSize: 100,
        projectId: opts?.projectId ?? "",
        status: opts?.status ?? undefined,
        type: opts?.templatesOnly ? "template" : "",
        search: opts?.search || "",
        sortBy: opts?.sortBy || "",
        sortOrder: opts?.sortOrder || "",
      });
      return res.workflows as Workflow[];
    },
    refetchInterval: 5_000,
  });
}

// useGetOpsSnapshot fetches the tenant-wide live-operations snapshot for the
// Ops Deck page (feature: Ops Deck, child 2).
//
// THIS IS THE PAGE'S ONLY POLL. Liveness for the whole Ops Deck lives here and in
// one page-level workflow-event stream — the presentational lane/rail/queue/vitals
// components never poll (see components/ops-deck/opsDeckStatic.test.ts, which is the
// guard for that rule). 5 s matches the polling convention in this file.
//
// React Query v5 keeps the last successful `data` when a refetch errors, which is
// exactly the "stale snapshot" the page shows beside a stale-since chip rather than
// blanking a view of live operations on one transient failure.
//
// PermissionDenied is NOT retried: retrying a missing permission just burns the
// operator's request budget and delays the "you need workflow:read" state.
export function useGetOpsSnapshot(opts: { projectId: string; lookaheadSeconds: number }) {
  const { projectId, lookaheadSeconds } = opts;
  return useQuery({
    queryKey: workflowKeys.opsSnapshot(projectId, lookaheadSeconds),
    queryFn: async () => {
      const res = await workflowClient.getOpsSnapshot({
        projectId,
        lookaheadSeconds: BigInt(lookaheadSeconds),
      });
      return res.snapshot as OpsSnapshot;
    },
    refetchInterval: 5_000,
    retry: (failureCount, err) =>
      !(err instanceof ConnectError && err.code === Code.PermissionDenied) && failureCount < 2,
    retryDelay: 500,
  });
}

// useGetWorkflow fetches a single workflow by id, with its latest
// published version (if any).
export function useGetWorkflow(id: string) {
  return useQuery({
    queryKey: workflowKeys.detail(id),
    queryFn: async () => {
      const res = await workflowClient.getWorkflow({ id });
      return {
        workflow: res.workflow as Workflow,
        latestVersion: (res.latestVersion ?? undefined) as WorkflowVersion | undefined,
      };
    },
    enabled: !!id,
  });
}

// useListWorkflowVersions fetches all versions of a workflow, newest first.
export function useListWorkflowVersions(workflowId: string) {
  return useQuery({
    queryKey: workflowKeys.versions(workflowId),
    queryFn: async () => {
      const res = await workflowClient.listWorkflowVersions({ workflowId });
      return res.versions as WorkflowVersion[];
    },
    enabled: !!workflowId,
  });
}

// useCreateWorkflow creates a workflow (draft + first draft version) and
// invalidates the list.
export function useCreateWorkflow() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: PartialMessage<CreateWorkflowRequest>) => {
      const res = await workflowClient.createWorkflow(input);
      return {
        workflow: res.workflow as Workflow,
        version: res.version as WorkflowVersion,
      };
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: workflowKeys.list() });
    },
  });
}

// useCreateWorkflowVersion creates a new draft version from the latest
// published version of a published or deprecated workflow.
export function useCreateWorkflowVersion() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: PartialMessage<CreateWorkflowVersionRequest>) => {
      const res = await workflowClient.createWorkflowVersion(input);
      return {
        workflow: res.workflow as Workflow,
        version: res.version as WorkflowVersion,
      };
    },
    onSuccess: (data) => {
      qc.invalidateQueries({ queryKey: workflowKeys.list() });
      qc.invalidateQueries({ queryKey: workflowKeys.detail(data.workflow.id) });
      qc.invalidateQueries({ queryKey: workflowKeys.versions(data.workflow.id) });
    },
  });
}

// usePublishWorkflow publishes the draft version of a workflow.
export function usePublishWorkflow() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (workflowId: string) => {
      const res = await workflowClient.publishWorkflow({ workflowId });
      return {
        workflow: res.workflow as Workflow,
        version: res.version as WorkflowVersion,
      };
    },
    onSuccess: (data) => {
      qc.invalidateQueries({ queryKey: workflowKeys.list() });
      qc.invalidateQueries({ queryKey: workflowKeys.detail(data.workflow.id) });
      qc.invalidateQueries({ queryKey: workflowKeys.versions(data.workflow.id) });
    },
  });
}

// useDeprecateWorkflow deprecates a published workflow.
export function useDeprecateWorkflow() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (workflowId: string) => {
      const res = await workflowClient.deprecateWorkflow({ workflowId });
      return res.workflow as Workflow;
    },
    onSuccess: (workflow) => {
      qc.invalidateQueries({ queryKey: workflowKeys.list() });
      qc.invalidateQueries({ queryKey: workflowKeys.detail(workflow.id) });
    },
  });
}

// useUpdateWorkflowVersion saves edits to a draft version's steps. This
// is the "save" action in the visual editor (docs/02 §2.4). Only draft
// versions are mutable; published versions are immutable.
export function useUpdateWorkflowVersion() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: PartialMessage<UpdateWorkflowVersionRequest>) => {
      const res = await workflowClient.updateWorkflowVersion(input);
      return res.version as WorkflowVersion;
    },
    onSuccess: (version) => {
      qc.invalidateQueries({ queryKey: workflowKeys.versions(version.workflowId) });
      qc.invalidateQueries({ queryKey: workflowKeys.detail(version.workflowId) });
    },
  });
}

// useUpdateWorkflow updates mutable workflow header fields (e.g. name).
// Unlike useUpdateWorkflowVersion which edits a draft version's steps,
// this updates the workflow itself and is allowed in any lifecycle state.
export function useUpdateWorkflow() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: PartialMessage<UpdateWorkflowRequest>) => {
      const res = await workflowClient.updateWorkflow(input);
      return res.workflow as Workflow;
    },
    onSuccess: (workflow) => {
      qc.invalidateQueries({ queryKey: workflowKeys.detail(workflow.id) });
      qc.invalidateQueries({ queryKey: workflowKeys.list() });
    },
  });
}

// useStartWorkflow creates a WorkflowRun from a published version.
export function useStartWorkflow() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: {
      workflowId: string;
      projectId: string;
      runContext?: string;
    }) => {
      const res = await workflowClient.startWorkflow(input);
      return res.run as WorkflowRun;
    },
    onSuccess: (run) => {
      qc.invalidateQueries({ queryKey: workflowKeys.runs(run.workflowId) });
      qc.invalidateQueries({ queryKey: [...workflowKeys.all, "runs-list"] });
    },
  });
}

// useDeleteWorkflow hard-deletes a workflow and invalidates the list.
export function useDeleteWorkflow() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      await workflowClient.deleteWorkflow({ id });
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: workflowKeys.list() });
    },
  });
}

// useBatchDeleteWorkflows hard-deletes multiple workflows by id.
export function useBatchDeleteWorkflows() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (ids: string[]) => {
      await Promise.all(ids.map((id) => workflowClient.deleteWorkflow({ id })));
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: workflowKeys.all });
    },
  });
}

// useDeleteWorkflowVersion deletes a single draft version and
// invalidates the versions list.
export function useDeleteWorkflowVersion() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: { workflowId: string; versionId: string }) => {
      await workflowClient.deleteWorkflowVersion(input);
    },
    onSuccess: (_data, input) => {
      qc.invalidateQueries({ queryKey: workflowKeys.versions(input.workflowId) });
      qc.invalidateQueries({ queryKey: workflowKeys.detail(input.workflowId) });
    },
  });
}

// useAbortWorkflow aborts a running workflow run.
export function useAbortWorkflow() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: { runId: string; reason?: string }) => {
      const res = await workflowClient.abortWorkflow(input);
      return res.run as WorkflowRun;
    },
    onSuccess: (run) => {
      qc.invalidateQueries({ queryKey: workflowKeys.run(run.id) });
      qc.invalidateQueries({ queryKey: workflowKeys.runs(run.workflowId) });
      qc.invalidateQueries({ queryKey: workflowKeys.stepRuns(run.id) });
      qc.invalidateQueries({ queryKey: [...workflowKeys.all, "runs-list"] });
    },
  });
}

// useDeleteWorkflowRun hard-deletes ONE run and its step runs.
//
// WHY THE SCHEDULES PAGE NEEDS IT. A Schedules history row IS a workflow run, so the row can only disappear when
// the run does — and until now no client hook existed for DeleteWorkflowRun, even though the RPC has been there
// all along. "Remove schedule" cleared the work item's schedule instead, which is a NO-OP on a past run: the
// schedule was already consumed, so nothing changed and the row stayed. Reported as "the delete button does
// nothing", three times.
//
// IRREVERSIBLE, and described as such to the caller: a running run is aborted first (status → aborted, ended_at
// set) and only then removed, so a live reconciler never writes into a deleted row; terminal runs are removed
// directly.
export function useDeleteWorkflowRun() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (runId: string) => {
      await workflowClient.deleteWorkflowRun({ runId });
      return runId;
    },
    onSuccess: () => {
      // Invalidate the RUNS LIST rather than one run's keys: the row is gone, so every listing that could show
      // it must refetch. The schedules page reads the tenant-wide runs list, which is what "runs-list" covers.
      qc.invalidateQueries({ queryKey: [...workflowKeys.all, "runs-list"] });
      qc.invalidateQueries({ queryKey: workflowKeys.all });
    },
  });
}

// useRetryStepRun resets a step run to pending so the reconciler
// re-dispatches it. Clears the execution and result.
export function useRetryStepRun() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: { stepRunId: string; workflowRunId: string }) => {
      await workflowClient.retryStepRun({ stepRunId: input.stepRunId });
      return input.workflowRunId;
    },
    onSuccess: (runId) => {
      qc.invalidateQueries({ queryKey: workflowKeys.stepRuns(runId) });
      qc.invalidateQueries({ queryKey: workflowKeys.run(runId) });
    },
  });
}

// useForceProgressWorkflowRun advances a stuck running run past its current
// in-flight step run(s) regardless of their previous status — a manual escape
// hatch for runs wedged "running" after a reconcile pass errored on a LATER
// step and rolled back an upstream step's terminal mark (e.g. a corrupted
// worker_versions index hid a worker).
export function useForceProgressWorkflowRun() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: { runId: string }) => {
      const res = await workflowClient.forceProgressWorkflowRun({ runId: input.runId });
      return res.run as WorkflowRun;
    },
    onSuccess: (run) => {
      qc.invalidateQueries({ queryKey: workflowKeys.run(run.id) });
      qc.invalidateQueries({ queryKey: workflowKeys.stepRuns(run.id) });
      qc.invalidateQueries({ queryKey: workflowKeys.runs(run.workflowId) });
      qc.invalidateQueries({ queryKey: [...workflowKeys.all, "runs-list"] });
    },
  });
}

// useRetryFailedWorkflowRun resumes a FAILED run in place: the run is reset
// to pending, its failed/skipped/blocked step runs are re-armed for
// re-dispatch, and the reconciler picks it up on its next cycle. Steps that
// already succeeded stay succeeded — the DAG resumes where it left off.
export function useRetryFailedWorkflowRun() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: { runId: string }) => {
      const res = await workflowClient.retryFailedWorkflowRun({ runId: input.runId });
      return res.run as WorkflowRun;
    },
    onSuccess: (run) => {
      qc.invalidateQueries({ queryKey: workflowKeys.run(run.id) });
      qc.invalidateQueries({ queryKey: workflowKeys.stepRuns(run.id) });
      qc.invalidateQueries({ queryKey: workflowKeys.runs(run.workflowId) });
      qc.invalidateQueries({ queryKey: [...workflowKeys.all, "runs-list"] });
    },
  });
}

// usePauseWorkflowRun stops a run at a resumable point.
//
// THE NON-DESTRUCTIVE STOP. Abort was the only stop the run page offered, so "stop this for now"
// and "throw this away" were the same button. This one keeps the worktree, the branch and every
// succeeded step, so resume continues instead of restarting.
export function usePauseWorkflowRun() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: { runId: string; reason?: string }) => {
      const res = await workflowClient.pauseWorkflowRun(input);
      return res.run as WorkflowRun;
    },
    onSuccess: (run) => {
      qc.invalidateQueries({ queryKey: workflowKeys.run(run.id) });
      qc.invalidateQueries({ queryKey: workflowKeys.runs(run.workflowId) });
      qc.invalidateQueries({ queryKey: workflowKeys.stepRuns(run.id) });
      qc.invalidateQueries({ queryKey: [...workflowKeys.all, "runs-list"] });
      qc.invalidateQueries({ queryKey: workflowKeys.opsSnapshotAll() });
    },
  });
}

// useResumeWorkflowRun continues a PAUSED run in place: back to running on the same worktree and
// branch, the DAG resuming from the current step. Nothing is replayed.
export function useResumeWorkflowRun() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: { runId: string }) => {
      const res = await workflowClient.resumeWorkflowRun({ runId: input.runId });
      return res.run as WorkflowRun;
    },
    onSuccess: (run) => {
      qc.invalidateQueries({ queryKey: workflowKeys.run(run.id) });
      qc.invalidateQueries({ queryKey: workflowKeys.runs(run.workflowId) });
      qc.invalidateQueries({ queryKey: workflowKeys.stepRuns(run.id) });
      qc.invalidateQueries({ queryKey: [...workflowKeys.all, "runs-list"] });
      qc.invalidateQueries({ queryKey: workflowKeys.opsSnapshotAll() });
    },
  });
}

// useGetWorkflowRun fetches a single workflow run by id.
export function useGetWorkflowRun(id: string) {
  return useQuery({
    queryKey: workflowKeys.run(id),
    queryFn: async () => {
      const res = await workflowClient.getWorkflowRun({ id });
      return res.run as WorkflowRun;
    },
    enabled: !!id,
  });
}

// useListWorkflowRuns fetches a page of runs scoped by any combination of
// workflow / project / work item (all optional). Sort by the run's real
// started_at when sortBy="started_at" for run-history views; the default id
// sort is preserved for the workflow editor's run list.
export function useListWorkflowRuns(opts?: {
  workflowId?: string;
  projectId?: string;
  workItemId?: string;
  status?: WorkflowRunStatus;
  sortBy?: string;
  sortOrder?: string;
  pageSize?: number;
  refetchInterval?: number;
}) {
  return useQuery({
    queryKey: workflowKeys.runsList({
      workflowId: opts?.workflowId,
      projectId: opts?.projectId,
      workItemId: opts?.workItemId,
      status: opts?.status,
      sortBy: opts?.sortBy,
      sortOrder: opts?.sortOrder,
      pageSize: opts?.pageSize,
    }),
    queryFn: async () => {
      const res = await workflowClient.listWorkflowRuns({
        workflowId: opts?.workflowId ?? "",
        projectId: opts?.projectId ?? "",
        workItemId: opts?.workItemId ?? "",
        pageSize: opts?.pageSize ?? 100,
        status: opts?.status ?? undefined,
        sortBy: opts?.sortBy ?? "",
        sortOrder: opts?.sortOrder ?? "",
      });
      return res.runs as WorkflowRun[];
    },
    enabled: true,
    refetchInterval: opts?.refetchInterval ?? 5_000,
  });
}

// useGetWorkflowStepRuns fetches all step runs for a workflow run. Used
// by the run view to overlay live step transitions on the canvas.
export function useGetWorkflowStepRuns(runId: string, opts?: { pollMs?: number | false }) {
  return useQuery({
    queryKey: workflowKeys.stepRuns(runId),
    queryFn: async () => {
      const res = await workflowClient.getWorkflowStepRuns({ runId });
      return res.stepRuns as WorkflowStepRun[];
    },
    enabled: !!runId,
    // Poll every 2s while live so step transitions refresh even without the stream;
    // callers pass pollMs: false once the run is terminal.
    refetchInterval: opts?.pollMs !== undefined ? opts.pollMs : 2_000,
  });
}

// --- edit locks (docs/07 §3.3) ---

export function useAcquireWorkflowEditLock() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: { workflowId: string; actor: string }) => {
      const res = await workflowClient.acquireEditLock(input);
      return { lock: res.lock, acquired: res.acquired };
    },
    onSuccess: (_, variables) => {
      qc.invalidateQueries({ queryKey: workflowKeys.editLock(variables.workflowId) });
    },
  });
}

export function useReleaseWorkflowEditLock() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: { workflowId: string; actor: string }) => {
      await workflowClient.releaseEditLock(input);
    },
    onSuccess: (_, variables) => {
      qc.invalidateQueries({ queryKey: workflowKeys.editLock(variables.workflowId) });
    },
  });
}

export function useGetWorkflowEditLock(workflowId: string) {
  return useQuery({
    queryKey: workflowKeys.editLock(workflowId),
    queryFn: async () => {
      const res = await workflowClient.getEditLock({ workflowId });
      return res.lock ?? null;
    },
    enabled: !!workflowId,
    // Poll every 10s so other users' lock releases are detected.
    refetchInterval: 10_000,
  });
}

// useGetWorkflowRunDiagnosis answers "why is this run not moving?".
//
// It exists because a run's blockage is usually RUN-EXTERNAL: the project's
// dispatch cap, held by unreaped executions, stops every run in the project —
// and the run view, which loads only this run's step runs and executions, could
// never see it. The card that renders this is how "waiting for dispatch" stops
// being a dead end.
//
// Polled while the run is live, because a blockage clears on its own the moment
// a slot frees; `enabled` keeps it off for terminal runs, which cannot block.
export function useGetWorkflowRunDiagnosis(runId: string, opts?: { pollMs?: number }) {
  return useQuery({
    queryKey: workflowKeys.runDiagnosis(runId),
    queryFn: async () => {
      const res = await workflowClient.getWorkflowRunDiagnosis({ runId });
      return res.diagnosis as RunDiagnosis | undefined;
    },
    enabled: !!runId,
    refetchInterval: opts?.pollMs ?? 10000,
  });
}

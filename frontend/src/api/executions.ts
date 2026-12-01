// Execution + adapter query/mutation hooks (TanStack Query + Connect-ES).
// docs/07 §3.7 (RuntimeAdapterService), §3.8 (ExecutionService).

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { adapterClient, executionClient } from "@/api/clients";
import { useStream } from "@/api/useStream";
import type { CreateFollowUpExecutionResponse } from "@/api/gen/orchicon/api/v1/execution_pb";
import type { RuntimeAdapter } from "@/api/gen/orchicon/api/v1/adapter_pb";
import type { WorkerExecution } from "@/api/gen/orchicon/api/v1/execution_pb";
import type { ExecutionEvent } from "@/api/gen/orchicon/api/v1/execution_pb";
import type { ApprovalRequest } from "@/api/gen/orchicon/api/v1/execution_pb";
import type { StreamExecutionEventsRequest } from "@/api/gen/orchicon/api/v1/execution_pb";
import type { StreamExecutionEventsResponse } from "@/api/gen/orchicon/api/v1/execution_pb";
import type { StreamOpsPulseRequest } from "@/api/gen/orchicon/api/v1/execution_pb";
import type { StreamOpsPulseResponse } from "@/api/gen/orchicon/api/v1/execution_pb";
import type { OpsPulse } from "@/api/gen/orchicon/api/v1/execution_pb";
import type { TodoItem } from "@/api/gen/orchicon/api/v1/execution_pb";

import type { PartialMessage } from "@bufbuild/protobuf";

// --- adapter keys ---

export const adapterKeys = {
  all: ["adapters"] as const,
  list: (kind?: string) => [...adapterKeys.all, "list", kind] as const,
  detail: (id: string) => [...adapterKeys.all, "detail", id] as const,
};

export function useListAdapters(kind?: string) {
  return useQuery({
    queryKey: adapterKeys.list(kind),
    queryFn: async () => {
      const res = await adapterClient.listAdapters({
        pageSize: 100,
        kind: kind ?? undefined,
      });
      return res.adapters as RuntimeAdapter[];
    },
  });
}

export function useGetAdapterCapabilities(id: string) {
  return useQuery({
    queryKey: adapterKeys.detail(id),
    queryFn: async () => {
      const res = await adapterClient.getAdapterCapabilities({ id });
      return res.capabilities;
    },
    enabled: !!id,
  });
}

// --- execution keys ---

export const executionKeys = {
  all: ["executions"] as const,
  list: (projectId?: string, status?: number, sortOrder?: string) =>
    [...executionKeys.all, "list", projectId, status, sortOrder] as const,
  detail: (id: string) => [...executionKeys.all, "detail", id] as const,
  session: (id: string) => [...executionKeys.all, "session", id] as const,
  /** A tile's TAIL of the transcript. A distinct key from `session` on purpose: the two are
   *  different payloads by three orders of magnitude, and a shared key would let the page's
   *  event-burst invalidation re-fetch a tile's tail (and vice versa). */
  sessionTail: (id: string, limit: number) =>
    [...executionKeys.all, "session-tail", id, limit] as const,
  todos: (id: string) => [...executionKeys.all, "todos", id] as const,
  pendingApprovals: (executionId?: string) =>
    [...executionKeys.all, "approvals", executionId] as const,
};

export function useListExecutions(opts?: {
  projectId?: string;
  taskId?: string;
  status?: number;
  workflowRunId?: string;
  search?: string;
  sortBy?: string;
  sortOrder?: string;
  enabled?: boolean;
  refetchInterval?: number | false;
}) {
  return useQuery({
      queryKey: executionKeys.list(opts?.projectId, opts?.status, opts?.sortOrder),
    queryFn: async () => {
      const res = await executionClient.listExecutions({
        pageSize: 200,
        projectId: opts?.projectId ?? undefined,
        taskId: opts?.taskId ?? undefined,
        status: opts?.status ?? undefined,
        workflowRunId: opts?.workflowRunId ?? undefined,
        search: opts?.search ?? "",
        sortBy: opts?.sortBy ?? "created_at",
        sortOrder: opts?.sortOrder ?? "desc",
      });
      return res.executions as WorkerExecution[];
    },
    enabled: opts?.enabled,
    refetchInterval: opts?.refetchInterval !== undefined ? opts.refetchInterval : 3_000,
  });
}

export function useGetExecution(id: string, opts?: { pollMs?: number }) {
  const pollMs = opts?.pollMs ?? 1_000;
  return useQuery({
    queryKey: executionKeys.detail(id),
    queryFn: async () => {
      const res = await executionClient.getExecution({ id });
      return res.execution as WorkerExecution;
    },
    enabled: !!id,
    // Poll while active so the page updates if the event stream drops.
    // Stop automatically once the execution reaches a terminal status (7/8/9/10)
    // so open tabs viewing completed executions do not poll every second forever.
    refetchInterval: (query) => {
      if (pollMs <= 0) return false;
      const st = query.state.data?.status;
      if (st === 7 || st === 8 || st === 9 || st === 10) return false;
      return pollMs;
    },
    refetchIntervalInBackground: pollMs > 0,
  });
}

// useStreamExecutionEvents wraps the generic useStream hook to subscribe
// to the StreamExecutionEvents server-stream RPC (docs/10 §4).
export function useStreamExecutionEvents(opts: {
  executionId: string;
  enabled?: boolean;
  onEvent?: (event: ExecutionEvent) => void;
}) {
  const { executionId, enabled = true, onEvent } = opts;
  const request: PartialMessage<StreamExecutionEventsRequest> = {
    executionId,
  };
  return useStream({
    name: "execution-events",
    stream: (req, opts) => executionClient.streamExecutionEvents(req, opts),
    request,
    getEventId: (resp: StreamExecutionEventsResponse) => {
      const evt = resp.event;
      if (!evt) return "";
      return `${evt.eventType}-${resp.sequence}`;
    },
    getSequence: (resp: StreamExecutionEventsResponse) => resp.sequence,
    filter: (resp: StreamExecutionEventsResponse) => {
      if (!resp.event) return false;
      return resp.event.executionId === executionId;
    },
    onEvent: (resp: StreamExecutionEventsResponse) => {
      if (resp.event) onEvent?.(resp.event);
    },
    enabled,
  });
}

// --- execution mutations ---

export function usePauseExecution() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const res = await executionClient.pauseExecution({ id });
      return res.execution as WorkerExecution;
    },
    onSuccess: (exec) => {
      qc.invalidateQueries({ queryKey: executionKeys.detail(exec.id) });
    },
  });
}

export function useResumeExecution() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const res = await executionClient.resumeExecution({ id });
      return res.execution as WorkerExecution;
    },
    onSuccess: (exec) => {
      qc.invalidateQueries({ queryKey: executionKeys.detail(exec.id) });
    },
  });
}

export function useCancelExecution() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: { id: string; reason?: string }) => {
      const res = await executionClient.cancelExecution(input);
      return res.execution as WorkerExecution;
    },
    onSuccess: (exec) => {
      qc.invalidateQueries({ queryKey: executionKeys.detail(exec.id) });
      qc.invalidateQueries({ queryKey: executionKeys.list() });
    },
  });
}

export function useCheckpointNow() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const res = await executionClient.checkpointNow({ id });
      return res;
    },
    onSuccess: (_, id) => {
      qc.invalidateQueries({ queryKey: executionKeys.detail(id) });
    },
  });
}

export function useDeleteExecution() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      await executionClient.deleteExecution({ id });
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: executionKeys.all });
    },
  });
}

export function useBatchDeleteExecutions() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (ids: string[]) => {
      const res = await executionClient.batchDeleteExecutions({ ids });
      return res;
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: executionKeys.all });
    },
  });
}

// --- Tier 2 approval ---

export function useListPendingApprovals(executionId?: string, opts?: { enabled?: boolean }) {
  return useQuery({
    queryKey: executionKeys.pendingApprovals(executionId),
    queryFn: async () => {
      const res = await executionClient.listPendingApprovals({
        executionId: executionId ?? undefined,
      });
      return res.approvals as ApprovalRequest[];
    },
    enabled: opts?.enabled ?? true,
    refetchInterval: 5_000, // poll every 5s for pending approvals
  });
}

// --- follow-up execution ---

export function useCreateFollowUpExecution() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: { executionId: string; message: string }) => {
      const res = await executionClient.createFollowUpExecution(input);
      return res as CreateFollowUpExecutionResponse;
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: executionKeys.all });
    },
  });
}

export function useApproveToolCall() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: {
      requestId: string;
      approved: boolean;
      reason?: string;
    }) => {
      const res = await executionClient.approveToolCall(input);
      return res.approval as ApprovalRequest;
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: executionKeys.pendingApprovals() });
    },
  });
}

// useSendExecutionMessage injects a mid-run human message into a live
// worker session (Stage 3). Returns a mutation; call .mutate({ executionId,
// message }). The reply streams back through useStreamExecutionEvents.
export function useSendExecutionMessage() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: { executionId: string; message: string }) => {
      await executionClient.sendExecutionMessage(input);
    },
    onSuccess: (_data, vars) => {
      qc.invalidateQueries({ queryKey: executionKeys.detail(vars.executionId) });
    },
  });
}

// useGetExecutionSession fetches the durable session transcript for an
// execution (viewable after completion even when the serve/container is
// gone).
export function useGetExecutionSession(executionId: string, enabled = true) {
  return useQuery({
    queryKey: executionKeys.session(executionId),
    queryFn: async () => {
      // Fetch the LATEST parts: the RPC returns the tail (ordered by seq
      // DESC) when before_seq is set. The session chat renders the whole
      // transcript chronologically, so reverse the tail back to ASC. This
      // ensures the NEWEST parts (a follow-up reply, which has the highest
      // seqs) are always returned — the default 1000-part ASC query dropped
      // them for a long execution, leaving the pane stuck on "responding".
      const res = await executionClient.getExecutionSession({
        executionId,
        beforeSeq: 9223372036854775807n,
        limit: 10000,
      });
      return [...res.parts].reverse();
    },
    enabled: Boolean(executionId) && enabled,
  });
}

// useGetExecutionSessionTail fetches only the NEWEST few parts of an execution's
// transcript — for a caller that wants the last thing the worker SAID and nothing else.
//
// WHY IT EXISTS, and why it is not a tuning of the hook above. The Heads-Up grid renders one
// tile per DAG step, and every tile called useGetExecutionSession to feed
// extractLastTextBlock — which scans BACKWARDS from the end and returns at the first text
// part it finds, usually within a handful. So each tile downloaded limit=10000 parts to read
// a ~34-byte block. Measured on a real run: 175,024 parts exist, 10,000 were returned
// (≈399 kB), and the tile looked at one. With a grid of N tiles and the execution page
// invalidating that shared query key every 500 ms for the length of a live run, the result
// was a sustained ~400 kB × N every half second — which saturated the API and hung the whole
// UI until the run went terminal and the burst stopped.
//
// A SEPARATE HOOK RATHER THAN A `limit` ARGUMENT ON THE SHARED ONE: the two callers want
// opposite things, and one shared query key can only cache one of them. Bumping the
// transcript from the page's event burst would re-fetch a tile's tail too.
//
// The key is distinct, so a tile's tail and the chat pane's full transcript never evict or
// re-trigger each other.
export function useGetExecutionSessionTail(
  executionId: string,
  enabled = true,
  limit = 200,
) {
  return useQuery({
    queryKey: executionKeys.sessionTail(executionId, limit),
    queryFn: async () => {
      const res = await executionClient.getExecutionSession({
        executionId,
        beforeSeq: 9223372036854775807n,
        limit,
      });
      // Same DESC→ASC reversal as the full fetch, so callers can treat the array the
      // same way (extractLastTextBlock scans from the end either way).
      return [...res.parts].reverse();
    },
    enabled: Boolean(executionId) && enabled,
  });
}

// useGetExecutionTodos fetches the worker's most recent todo list for an
// execution, parsed from the session transcript's latest todowrite tool
// call. Polls at pollMs while running (matching the transcript poll cadence);
// pass 0 to disable polling (static once the execution is terminal).
export function useGetExecutionTodos(executionId: string, pollMs = 2000) {
  return useQuery({
    queryKey: executionKeys.todos(executionId),
    queryFn: async () => {
      const res = await executionClient.getExecutionTodos({ executionId });
      return res.todos as TodoItem[];
    },
    enabled: Boolean(executionId),
    refetchInterval: pollMs > 0 ? pollMs : undefined,
    // Keep polling while the tab/window is backgrounded so the todo list
    // stays live across focus changes (global config sets refetchOnWindowFocus
    // false and staleTime 30s, so in-background polling is the only reliable
    // liveness lever here). Inert when refetchInterval is undefined.
    refetchIntervalInBackground: true,
  });
}

// useContinueExecutionSession runs a one-shot follow-up question against a
// worker's session IN PLACE (no new execution/work item) and records the
// reply into the durable transcript.
export function useContinueExecutionSession() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: { executionId: string; message: string }) => {
      const res = await executionClient.continueExecutionSession(input);
      return res.reply;
    },
    onSuccess: (_reply, vars) => {
      // The reply was written to the transcript — refresh the session view.
      qc.invalidateQueries({ queryKey: executionKeys.session(vars.executionId) });
      qc.invalidateQueries({ queryKey: executionKeys.detail(vars.executionId) });
    },
  });
}

// useReleaseStuckExecutions runs the execution-liveness reaper NOW, scoped to
// one project, and reports what it released.
//
// It is the attended counterpart to the background reaper tick: a project
// pinned at its dispatch cap by executions that are DEAD but unreaped cannot
// dispatch anything — for any run — so waiting for the next tick stalls a whole
// project while the operator watches.
//
// The reaper's own liveness probe decides which executions that means. This is
// not "cancel N executions": an execution the probe reports alive is never
// released, and an empty released_ids is a SUCCESS (every slot holder is
// genuinely alive), not a failure.
export function useReleaseStuckExecutions() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: { projectId: string; reason?: string }) => {
      const res = await executionClient.releaseStuckExecutions({
        projectId: input.projectId,
        reason: input.reason ?? "operator released stuck executions from the run view",
      });
      return { releasedIds: res.releasedIds, examined: res.examined };
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: executionKeys.list() });
    },
  });
}

// --- Ops Deck live "doing now" pulse ---------------------------------------

/** The UI-side throttle: at most one store flush per this many ms, never one per pulse. */
export const OPS_PULSE_FLUSH_MS = 500;

/** Keys a pulse store entry by execution id. */
export type OpsPulseMap = ReadonlyMap<string, OpsPulse>;

export interface UseStreamOpsPulseOptions {
  /** Optional project filter; "" streams the whole tenant (the Ops Deck default). */
  projectId?: string;
  enabled?: boolean;
  /**
   * Called at most once per store flush (≲2/s), NEVER per pulse, with the pulses
   * that arrived since the previous flush. This is the hook's whole point: a
   * text-chunk firehose must not turn into a React render.
   */
  onPulses?: (changed: OpsPulse[]) => void;
  /** Called for the pulses that ended an execution, so the page can refetch once. */
  onTerminal?: (pulses: OpsPulse[]) => void;
}

/**
 * useStreamOpsPulse is the Ops Deck's ONE live feed for the whole page.
 *
 * `ExecutionService.StreamOpsPulse` sends a batched, coalesced pulse per live
 * execution per second — never one message per text chunk — and the server has
 * already filtered it to this tenant (and the project, when `projectId` is set).
 *
 * This hook deliberately does NOT return `events` to render from: the batch
 * history would grow without bound and re-render the page on every tick. Instead
 * it keeps the LATEST pulse per execution in a Map held in a ref and hands the
 * caller a callback, throttled to ≤1 flush per 500 ms, so a page can store them
 * without a render per pulse. Terminal pulses are reported separately because
 * the page's response to them is a debounced snapshot refetch, not a render.
 *
 * Built on the generic `useStream`, so it inherits abort-on-unmount, the
 * visibility gate (a hidden tab releases its socket) and reconnect backoff.
 */
export function useStreamOpsPulse(opts: UseStreamOpsPulseOptions = {}) {
  const { projectId = "", enabled = true, onPulses, onTerminal } = opts;

  // The latest pulse per execution, keyed by execution id. A ref, not state:
  // this is a cache the caller reads on ITS next render, not a render trigger.
  const latestRef = useRef<Map<string, OpsPulse>>(new Map());
  // Pulses that arrived since the last flush.
  const pendingRef = useRef<OpsPulse[]>([]);
  const throttleTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const lastFlushAt = useRef(0);
  // Callbacks live in refs so the stream's memoised request/i.d. tuple never
  // changes identity — `useStream` re-subscribes when `request` or `onEvent`
  // changes, and a re-subscribe per render would be a stream storm.
  const onPulsesRef = useRef(onPulses);
  onPulsesRef.current = onPulses;
  const onTerminalRef = useRef(onTerminal);
  onTerminalRef.current = onTerminal;

  // `version` is the ONLY state in this hook, and it exists so a consumer can
  // re-read the ref map on a flush without the map itself being state. Bumping
  // an integer is cheap; replacing a Map that could hold a thousand pulses on
  // every tick is not.
  const [version, setVersion] = useState(0);

  const flush = useCallback(() => {
    if (throttleTimer.current) {
      clearTimeout(throttleTimer.current);
      throttleTimer.current = null;
    }
    lastFlushAt.current = Date.now();
    const changed = pendingRef.current;
    pendingRef.current = [];
    if (changed.length === 0) return;
    setVersion((n) => n + 1);
    onPulsesRef.current?.(changed);
  }, []);

  const absorb = useCallback(
    (pulses: OpsPulse[]) => {
      const terminal: OpsPulse[] = [];
      for (const p of pulses) {
        if (!p.executionId) continue;
        if (p.terminal) {
          // A finished execution leaves the live map: a terminal pulse is the
          // last word on it, and keeping it would show a "doing now" forever.
          latestRef.current.delete(p.executionId);
          terminal.push(p);
        } else {
          latestRef.current.set(p.executionId, p);
        }
        pendingRef.current.push(p);
      }
      if (terminal.length > 0) onTerminalRef.current?.(terminal);

      // THROTTLE (not debounce): at most one flush per 500 ms, but always one.
      // A debounce would starve a page that receives a pulse every tick.
      const since = Date.now() - lastFlushAt.current;
      if (since >= OPS_PULSE_FLUSH_MS) {
        flush();
      } else if (!throttleTimer.current) {
        throttleTimer.current = setTimeout(flush, OPS_PULSE_FLUSH_MS - since);
      }
    },
    [flush],
  );

  // The request object MUST be memoised on the primitive: `{ projectId }` built
  // inline would be a new object every render and re-subscribe every render.
  const request = useMemo<PartialMessage<StreamOpsPulseRequest>>(
    () => ({ projectId }),
    [projectId],
  );
  const streamFn = useCallback(
    (req: PartialMessage<StreamOpsPulseRequest>, o?: { signal?: AbortSignal }) =>
      executionClient.streamOpsPulse(req, o),
    [],
  );
  const onEvent = useCallback(
    (resp: StreamOpsPulseResponse) => absorb(resp.pulses),
    [absorb],
  );

  const stream = useStream({
    name: "ops-pulse",
    stream: streamFn,
    request,
    // The pulse protocol has no sequence: each response is a delta batch, not a
    // numbered event. `useStream` treats an empty id / 0 sequence as "no dedup,
    // no resume", which is right — a resumed pulse feed would replay nothing.
    getEventId: () => "",
    getSequence: () => 0,
    onEvent,
    enabled,
    maxEvents: 1,
  });

  // Release the pending flush on unmount so the last batch is not swallowed.
  useEffect(() => {
    return () => {
      if (throttleTimer.current) {
        clearTimeout(throttleTimer.current);
        throttleTimer.current = null;
      }
    };
  }, []);

  const getLatest = useCallback(
    (executionId: string) => latestRef.current.get(executionId),
    [],
  );

  return {
    status: stream.status,
    /** The latest pulse for an execution, or undefined when it has none/just ended. */
    getLatest,
    /** Bumped at most once per flush: read it in render to pick up `getLatest`. */
    version,
  };
}

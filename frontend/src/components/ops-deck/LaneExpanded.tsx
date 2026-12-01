// LaneExpanded — the inline Heads-Up grid a lane opens when the operator clicks
// Expand.
//
// WHY THIS IS A SEPARATE FILE FROM RunLane: it is the only part of a lane that
// costs queries. `RunLane` renders it ONLY while the lane is expanded, so a
// collapsed lane fetches nothing beyond the page's single snapshot — expanding one
// run is the operator explicitly asking for that run's detail.
//
// It feeds `HeadsUpGrid` with the SAME hooks the run page uses today
// (workflows_.$id_.runs.$runId.tsx): useGetWorkflow for the step definitions,
// useGetWorkflowStepRuns for the step runs, useListExecutions for the executions —
// so a lane's tiles read identically to the run page's, and we fork nothing. As on
// the run page, polling stops once the run is terminal, and the grid itself stays
// static (headsUpStatic.test.ts still guards it); liveness belongs to the page's
// snapshot query and to the modal a bead click opens.
import { useMemo } from "react";

import { useListExecutions } from "@/api/executions";
import { useGetWorkflow, useGetWorkflowStepRuns } from "@/api/workflows";
import { HeadsUpExpandedModal } from "@/components/workflow-runs/HeadsUpExpandedModal";
import { HeadsUpGrid } from "@/components/workflow-runs/HeadsUpGrid";
import { buildHeadsUpTiles } from "@/components/workflow-runs/headsUp";
import type { OpsLane } from "@/api/gen/orchicon/api/v1/workflow_service_pb";

/** A run is terminal once it is completed, failed or aborted — same rule as the run page. */
function runIsTerminal(status: number): boolean {
  return status === 3 || status === 4 || status === 5;
}

export interface LaneExpandedProps {
  lane: OpsLane;
  runId: string;
}

// The grid owns its OWN tile popup (HeadsUpGrid's local state, exactly as on the run
// page). The lane's bead/worker-pill popup is separate and lives on RunLane, because
// it must work while the lane is collapsed — when this component is not mounted.
export function LaneExpanded({ lane, runId }: LaneExpandedProps) {
  const workflowId = lane.run?.workflowId ?? "";
  const terminal = runIsTerminal(lane.run?.status ?? 0);

  const { data: wfData, isLoading: wfLoading } = useGetWorkflow(workflowId);
  const { data: stepRuns } = useGetWorkflowStepRuns(runId, { pollMs: terminal ? false : 2_000 });
  const { data: execs } = useListExecutions({
    workflowRunId: runId,
    sortOrder: "asc",
    refetchInterval: terminal ? false : 3_000,
  });

  const stepsJson = wfData?.latestVersion?.steps;
  const tiles = useMemo(
    () => buildHeadsUpTiles(stepsJson ?? undefined, stepRuns, execs),
    [stepsJson, stepRuns, execs],
  );

  if (!workflowId) {
    return (
      <p className="pt-2 text-xs text-muted-foreground">This run has no workflow version to expand.</p>
    );
  }
  if (wfLoading) {
    return <p className="pt-2 text-xs text-muted-foreground">Loading steps…</p>;
  }
  return (
    <div className="pt-2" data-testid="ops-lane-expanded">
      <HeadsUpGrid tiles={tiles} runId={runId} />
    </div>
  );
}

// Re-exported so RunLane's bead click can ask for the same modal without importing
// the workflow-runs module directly (one import site for the ops-deck folder).
export { HeadsUpExpandedModal };

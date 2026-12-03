// AttentionQueue — "what needs you", with the control inline.
//
// PRESENTATIONAL ONLY (feature D3, guarded by opsDeckStatic.test.ts): no
// `useStream*`, no `setInterval`, no `refetchInterval`. Every action is a callback
// the PAGE wires to an existing RPC hook; this component never calls a client and
// never confirms on its own — the page owns the confirmation dialogs so one dialog
// primitive covers mouse, keyboard and the row buttons alike.
//
// Row kinds come from internal/workflow/ops_attention.go and are stable:
//   step_approval        Approve / Reject  (ApproveStep, one call per decision)
//   tool_approval        Approve / Deny    (ApproveToolCall)
//   stalled_execution    link to the execution + Cancel (confirmed)
//   unhealthy_execution  link to the execution + Cancel (confirmed)
//   blocked_run          detail + Release stuck executions when clearable
import { TriangleAlert } from "lucide-react";
import { Link } from "@tanstack/react-router";

import type { OpsAttention } from "@/api/gen/orchicon/api/v1/workflow_service_pb";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { OpsCrumbs } from "./OpsCrumbs";

export interface AttentionQueueProps {
  attention: OpsAttention[];
  onApproveStep: (row: OpsAttention, approved: boolean) => void;
  onApproveTool: (row: OpsAttention, approved: boolean) => void;
  onCancelExecution: (row: OpsAttention) => void;
  onReleaseStuck: (row: OpsAttention) => void;
  /** Row currently mid-mutation, so its buttons disable instead of double-firing. */
  pendingRowKey?: string;
}

/** rowKey identifies a row for the pending state and for tests. */
export function rowKey(row: OpsAttention): string {
  return `${row.kind}:${row.stepRunId || row.toolApprovalId || row.executionId || row.workflowRunId}`;
}

const KIND_TITLE: Record<string, string> = {
  step_approval: "Step approval",
  tool_approval: "Tool approval",
  stalled_execution: "Stalled execution",
  unhealthy_execution: "Unhealthy execution",
  blocked_run: "Blocked run",
};

export function AttentionQueue({
  attention,
  onApproveStep,
  onApproveTool,
  onCancelExecution,
  onReleaseStuck,
  pendingRowKey,
}: AttentionQueueProps) {
  return (
    <section aria-label="Needs you" className="space-y-2" data-testid="ops-attention">
      <h2 className="text-xs font-semibold uppercase tracking-[0.14em] text-muted-foreground">
        Needs you
      </h2>
      {attention.length === 0 ? (
        <p className="glass-panel rounded-lg border p-3 text-sm text-muted-foreground" data-testid="ops-attention-empty">
          Nothing needs you.
        </p>
      ) : (
        <ul className="space-y-2">
          {attention.map((row) => {
            const key = rowKey(row);
            const busy = pendingRowKey === key;
            const severe = row.severity >= 3;
            return (
              <li
                key={key}
                data-testid="ops-attention-row"
                data-kind={row.kind}
                className={cn(
                  "glass-panel flex flex-wrap items-center gap-2 rounded-lg border p-2.5",
                  severe && "border-rose-500/40",
                )}
              >
                <TriangleAlert
                  className={cn(
                    "size-4 shrink-0",
                    severe ? "text-rose-600 dark:text-rose-400" : "text-amber-600 dark:text-amber-400",
                  )}
                />
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-baseline gap-2">
                    <span className="text-xs font-semibold" data-testid="ops-attention-title">
                      {KIND_TITLE[row.kind] ?? row.kind}
                    </span>
                    <OpsCrumbs crumbs={row.breadcrumb} max={3} />
                  </div>
                  {row.detail ? (
                    <p className="truncate text-[11px] text-muted-foreground" title={row.detail}>
                      {row.detail}
                    </p>
                  ) : null}
                </div>

                <div className="flex shrink-0 flex-wrap items-center gap-1">
                  {row.kind === "step_approval" ? (
                    <>
                      <Button
                        size="sm"
                        variant="default"
                        disabled={busy}
                        onClick={() => onApproveStep(row, true)}
                        aria-label={`Approve step ${row.stepRunId}`}
                        data-testid="ops-approve-step"
                      >
                        Approve
                      </Button>
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={busy}
                        onClick={() => onApproveStep(row, false)}
                        aria-label={`Reject step ${row.stepRunId}`}
                        data-testid="ops-reject-step"
                      >
                        Reject
                      </Button>
                    </>
                  ) : null}

                  {row.kind === "tool_approval" ? (
                    <>
                      <Button
                        size="sm"
                        variant="default"
                        disabled={busy}
                        onClick={() => onApproveTool(row, true)}
                        aria-label={`Approve tool call ${row.toolApprovalId}`}
                        data-testid="ops-approve-tool"
                      >
                        Approve
                      </Button>
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={busy}
                        onClick={() => onApproveTool(row, false)}
                        aria-label={`Deny tool call ${row.toolApprovalId}`}
                        data-testid="ops-deny-tool"
                      >
                        Deny
                      </Button>
                    </>
                  ) : null}

                  {row.kind === "stalled_execution" || row.kind === "unhealthy_execution" ? (
                    <>
                      {row.executionId ? (
                        <Button size="sm" variant="ghost" asChild>
                          <Link
                            to="/executions/$id"
                            params={{ id: row.executionId }}
                            aria-label={`Open execution ${row.executionId}`}
                            data-testid="ops-open-execution"
                          >
                            Open execution
                          </Link>
                        </Button>
                      ) : null}
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={busy || !row.executionId}
                        onClick={() => onCancelExecution(row)}
                        aria-label={`Cancel execution ${row.executionId}`}
                        data-testid="ops-cancel-execution"
                      >
                        Cancel
                      </Button>
                    </>
                  ) : null}

                  {row.kind === "blocked_run" ? (
                    row.clearable ? (
                      <Button
                        size="sm"
                        variant="default"
                        disabled={busy}
                        onClick={() => onReleaseStuck(row)}
                        aria-label={`Release stuck executions in project ${row.projectId}`}
                        data-testid="ops-release-stuck"
                      >
                        Release stuck executions
                      </Button>
                    ) : (
                      <span className="text-[11px] text-muted-foreground">no automatic release</span>
                    )
                  ) : null}
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}

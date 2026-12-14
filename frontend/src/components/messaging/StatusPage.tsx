// StatusPage — the post-setup view for ONE connection (epic 9/11, AC6).
//
// Status pill (GetConnectionStatus, polled every 10 s by the hook), enable/disable switch,
// Rotate tokens (re-enters the wizard at step 2), Delete connection (confirm), the Linked
// accounts table with Revoke (confirm), the fullsend "on until HH:MM" chips, and the
// dead-lettered deliveries with Retry. Read-only users see everything without the controls.
import { useState } from "react";

import {
  retryDelivery,
  useConnectionStatus,
  useDeadLetters,
  useDeleteConnection,
  useFullsendGrants,
  useLinks,
  useRevokeLink,
  useUpdateConnection,
} from "@/api/messaging";
import { ConfirmButton } from "./ConfirmButton";
import { ErrorPanel } from "./ErrorPanel";
import { SelfTestStep } from "./SelfTestStep";
import { StatusPill } from "./StatusPill";

function hhmm(ts: { seconds: bigint; nanos: number } | undefined): string {
  if (!ts) return "";
  const d = new Date(Number(ts.seconds) * 1000);
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
}

/** dateOnly renders the link's creation timestamp as a short date (the "linked" date); empty
 * when the server omitted it. */
function dateOnly(ts: { seconds: bigint; nanos: number } | undefined): string {
  if (!ts) return "";
  return new Date(Number(ts.seconds) * 1000).toLocaleDateString();
}

export function StatusPage({
  connectionId,
  displayName,
  enabled,
  readOnly = false,
  onRotate,
  onEditDefaults,
}: {
  connectionId: string;
  displayName: string;
  enabled: boolean;
  readOnly?: boolean;
  /** Re-enters the wizard at step 2 (rotate tokens). */
  onRotate: () => void;
  /** Opens the defaults form (the same form as wizard step 4). */
  onEditDefaults?: () => void;
}) {
  const status = useConnectionStatus(connectionId);
  const links = useLinks(connectionId, true);
  const dead = useDeadLetters(connectionId);
  const grants = useFullsendGrants(connectionId);
  const updateConn = useUpdateConnection();
  const deleteConn = useDeleteConnection();
  const revokeLink = useRevokeLink();
  const [deleted, setDeleted] = useState(false);

  if (status.isError) {
    return (
      <ErrorPanel
        message={status.error.message}
        onRetry={() => void status.refetch()}
      />
    );
  }

  if (deleted) return null;

  const st = status.data;
  const activeLinks = (links.data ?? []).filter((l) => !l.revokedAt);

  return (
    <div className="space-y-6" data-testid="status-page">
      <section className="space-y-3" aria-label="Connection">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <h2 className="text-lg font-semibold">{displayName}</h2>
            {st ? (
              <StatusPill
                state={st.state}
                lastError={st.lastError}
                lastEventAt={st.lastEventAt ? new Date(Number(st.lastEventAt.seconds) * 1000).toLocaleString() : ""}
              />
            ) : (
              <span className="text-sm text-muted-foreground">…</span>
            )}
          </div>
          {!readOnly ? (
            <label className="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                checked={enabled}
                disabled={updateConn.isPending}
                data-testid="enable-switch"
                onChange={(e) =>
                  void updateConn.mutateAsync({ id: connectionId, enabled: e.target.checked })
                }
              />
              Enabled
            </label>
          ) : null}
        </div>

        {!readOnly ? (
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              className="text-sm underline-offset-4 hover:underline"
              onClick={onRotate}
            >
              Rotate tokens
            </button>
            {onEditDefaults ? (
              <button
                type="button"
                className="text-sm underline-offset-4 hover:underline"
                onClick={onEditDefaults}
              >
                Edit defaults
              </button>
            ) : null}
            <ConfirmButton
              label="Delete connection"
              confirmLabel="Confirm delete"
              onConfirm={() =>
                void deleteConn.mutateAsync(connectionId).then(() => setDeleted(true))
              }
            />
          </div>
        ) : null}
      </section>

      <section aria-label="Linked accounts">
        <h3 className="mb-2 text-sm font-semibold text-muted-foreground">Linked accounts</h3>
        {links.isError ? (
          <p role="alert" className="text-sm text-destructive">{links.error.message}</p>
        ) : activeLinks.length === 0 ? (
          <p className="text-sm text-muted-foreground">No linked accounts yet.</p>
        ) : (
          <table className="w-full text-sm">
            <thead className="text-left text-xs text-muted-foreground">
              <tr>
                <th className="py-1 pr-4 font-medium">Platform</th>
                <th className="py-1 pr-4 font-medium">Orchicon user</th>
                <th className="py-1 pr-4 font-medium">Linked</th>
                <th className="py-1 font-medium" />
              </tr>
            </thead>
            <tbody>
              {activeLinks.map((l) => (
                <tr key={l.id} data-testid={`linked-row-${l.id}`}>
                  <td className="py-1.5 pr-4">{l.platformDisplayName}</td>
                  <td className="py-1.5 pr-4">{l.orchiconUserId}</td>
                  <td className="py-1.5 pr-4 text-muted-foreground" data-testid={`linked-date-${l.id}`}>
                    {dateOnly(l.createdAt) || "—"}
                  </td>
                  <td className="py-1.5 text-right">
                    {!readOnly ? (
                      <ConfirmButton
                        label="Revoke"
                        confirmLabel="Confirm revoke"
                        onConfirm={() => void revokeLink.mutateAsync(l.id)}
                      />
                    ) : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>

      <section aria-label="Fullsend grants">
        <h3 className="mb-2 text-sm font-semibold text-muted-foreground">Fullsend</h3>
        {(grants.data ?? []).length === 0 ? (
          <p className="text-sm text-muted-foreground">No active fullsend grants.</p>
        ) : (
          <ul className="flex flex-wrap gap-2">
            {(grants.data ?? []).map((g) => (
              <li
                key={g.conversationId}
                className="rounded-full border border-border bg-muted px-2.5 py-0.5 text-xs"
                data-testid={`fullsend-chip-${g.conversationId}`}
              >
                {g.conversationId}: on until {hhmm(g.expiresAt)}
              </li>
            ))}
          </ul>
        )}
      </section>

      <section aria-label="Recent delivery failures">
        <h3 className="mb-2 text-sm font-semibold text-muted-foreground">Recent delivery failures</h3>
        {dead.isError ? (
          <p role="alert" className="text-sm text-destructive">{dead.error.message}</p>
        ) : (dead.data ?? []).length === 0 ? (
          <p className="text-sm text-muted-foreground">No delivery failures.</p>
        ) : (
          <ul className="space-y-2">
            {(dead.data ?? []).map((d) => (
              <li key={d.id} className="rounded-xl border border-border p-3 text-sm" data-testid={`dead-letter-${d.id}`}>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span>
                    <span className="font-medium">{d.kind}</span>{" "}
                    <span className="text-muted-foreground">({d.platformDisplayName || d.linkId})</span>
                  </span>
                  <span className="text-xs text-muted-foreground">
                    {d.attempts} attempts — {d.lastError}
                  </span>
                </div>
                {!readOnly ? (
                  <div className="mt-2">
                    <RetryDeliveryButton id={d.id} />
                  </div>
                ) : null}
              </li>
            ))}
          </ul>
        )}
      </section>

      <SelfTestStep connectionId={connectionId} readOnly={readOnly} />
    </div>
  );
}

function RetryDeliveryButton({ id }: { id: string }) {
  const [done, setDone] = useState(false);
  if (done) return <span className="text-xs text-muted-foreground">Requeued — retrying…</span>;
  return (
    <button
      type="button"
      className="text-xs underline-offset-4 hover:underline"
      data-testid={`retry-delivery-${id}`}
      onClick={async () => {
        await retryDelivery(id);
        setDone(true);
      }}
    >
      Retry
    </button>
  );
}
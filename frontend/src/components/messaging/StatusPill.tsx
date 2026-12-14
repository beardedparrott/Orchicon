// StatusPill — the connection status pill on the Messaging status page (epic 9/11, plan D13).
// connected ⇒ green, connecting/reconnecting ⇒ amber, error ⇒ red (+ last error), stopped ⇒ grey.
import { cn } from "@/lib/utils";

const STYLES: Record<string, string> = {
  connected: "bg-emerald-500/15 text-emerald-700 dark:text-emerald-400 border-emerald-500/40",
  connecting: "bg-amber-500/15 text-amber-700 dark:text-amber-400 border-amber-500/40",
  reconnecting: "bg-amber-500/15 text-amber-700 dark:text-amber-400 border-amber-500/40",
  error: "bg-red-500/15 text-red-700 dark:text-red-400 border-red-500/40",
  stopped: "bg-muted text-muted-foreground border-border",
};

const LABELS: Record<string, string> = {
  connected: "Connected",
  connecting: "Connecting…",
  reconnecting: "Reconnecting…",
  error: "Error",
  stopped: "Stopped",
};

export function StatusPill({
  state,
  lastError,
  lastEventAt,
}: {
  state: string;
  lastError?: string;
  lastEventAt?: string; // pre-formatted relative time, or ""
}) {
  const cls = STYLES[state] ?? STYLES.stopped!;
  return (
    <span className="inline-flex flex-col gap-1" data-testid="status-pill" data-state={state}>
      <span
        className={cn(
          "inline-flex w-fit items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium",
          cls,
        )}
        role="status"
      >
        <span
          aria-hidden
          className={cn(
            "h-1.5 w-1.5 rounded-full",
            state === "connected" && "bg-emerald-500",
            (state === "connecting" || state === "reconnecting") && "bg-amber-500",
            state === "error" && "bg-red-500",
            (state === "stopped" || !STYLES[state]) && "bg-muted-foreground",
          )}
        />
        {LABELS[state] ?? state}
      </span>
      {state === "error" && lastError ? (
        <span className="text-xs text-destructive" data-testid="status-last-error">
          {lastError}
        </span>
      ) : null}
      {lastEventAt ? (
        <span className="text-xs text-muted-foreground" data-testid="status-last-event">
          Last event {lastEventAt}
        </span>
      ) : null}
    </span>
  );
}
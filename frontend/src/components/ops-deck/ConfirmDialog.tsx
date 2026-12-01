// ConfirmDialog — the one confirmation primitive the Ops Deck uses.
//
// Pause/resume, cancel and "release stuck executions" are all irreversible enough
// that the operator should say yes once, and all three should ask the SAME way. One
// component means the keyboard path (`p` / `a`) and the mouse path cannot diverge:
// the shortcuts call the page's request functions, which open this dialog, exactly
// as a button click does.
//
// It is a plain overlay, not a portal, for the same reason MessageWorkerDialog is:
// one focus model, one Escape handler, no library.
import { useEffect, useRef } from "react";

import { Button } from "@/components/ui/button";

export interface ConfirmDialogProps {
  open: boolean;
  title: string;
  body?: string;
  confirmLabel?: string;
  /** Destructive confirmations (cancel an execution) render in the danger tone. */
  destructive?: boolean;
  busy?: boolean;
  onConfirm: () => void;
  onCancel: () => void;
  testId?: string;
}

export function ConfirmDialog({
  open,
  title,
  body,
  confirmLabel = "Confirm",
  destructive,
  busy,
  onConfirm,
  onCancel,
  testId = "ops-confirm",
}: ConfirmDialogProps) {
  const confirmRef = useRef<HTMLButtonElement | null>(null);

  useEffect(() => {
    if (open) confirmRef.current?.focus();
  }, [open]);

  if (!open) return null;

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-label={title}
      data-testid={testId}
      className="fixed inset-0 z-50 flex items-center justify-center bg-background/70 p-4"
      onKeyDown={(e) => {
        if (e.key === "Escape") {
          e.stopPropagation();
          onCancel();
        }
      }}
    >
      <div className="glass-panel w-full max-w-sm space-y-3 rounded-lg border p-4 shadow-lg">
        <h3 className="text-sm font-semibold">{title}</h3>
        {body ? <p className="text-xs text-muted-foreground">{body}</p> : null}
        <div className="flex justify-end gap-2">
          <Button size="sm" variant="ghost" onClick={onCancel} disabled={busy} aria-label="Cancel">
            Cancel
          </Button>
          <Button
            ref={confirmRef}
            size="sm"
            variant={destructive ? "destructive" : "default"}
            onClick={onConfirm}
            disabled={busy}
            aria-label={confirmLabel}
            data-testid={`${testId}-confirm`}
          >
            {confirmLabel}
          </Button>
        </div>
      </div>
    </div>
  );
}

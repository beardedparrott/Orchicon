// ConfirmButton — a two-click confirmation control (epic 9/11, plan D10).
//
// There is no dialog primitive in components/ui, and a window.confirm is untestable in jsdom and
// unstyleable. So: the first click flips the control into a destructive "Confirm …" state (with a
// Cancel); only the second click fires onConfirm. Keyboard and tests both work without a portal.
import { useEffect, useRef, useState } from "react";

import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

export function ConfirmButton({
  label,
  confirmLabel,
  onConfirm,
  disabled = false,
  className,
}: {
  label: string;
  confirmLabel?: string;
  onConfirm: () => void;
  disabled?: boolean;
  className?: string;
}) {
  const [armed, setArmed] = useState(false);
  const confirmRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (armed) confirmRef.current?.focus();
  }, [armed]);

  if (!armed) {
    return (
      <Button
        type="button"
        variant="outline"
        size="sm"
        disabled={disabled}
        className={cn(className)}
        onClick={() => setArmed(true)}
      >
        {label}
      </Button>
    );
  }
  return (
    <span className="inline-flex items-center gap-2" data-testid="confirm-armed">
      <Button
        ref={confirmRef}
        type="button"
        variant="destructive"
        size="sm"
        disabled={disabled}
        onClick={() => {
          setArmed(false);
          onConfirm();
        }}
      >
        {confirmLabel ?? `Confirm ${label.toLowerCase()}`}
      </Button>
      <Button type="button" variant="ghost" size="sm" onClick={() => setArmed(false)}>
        Cancel
      </Button>
    </span>
  );
}
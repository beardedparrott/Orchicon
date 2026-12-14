// Stepper — the accessible step bar of the Slack setup wizard (epic 9/11).
//
// Fully keyboard-navigable: the step buttons form a listbox-like pattern — Left/Right arrows move
// focus between REACHABLE steps (steps beyond the derived maximum stay disabled), Enter/Space
// activates. `current` is marked aria-current="step"; steps up to `maxStep` (derived from server
// state) are enabled so the operator can jump back, e.g. Rotate tokens re-enters step 2.
import { useRef } from "react";

import { STEP_TITLES, type SetupStep } from "./setupState";
import { cn } from "@/lib/utils";

const ORDER = [1, 2, 3] as const;

export function Stepper({
  current,
  maxStep,
  onSelect,
}: {
  /** The step being shown ("done" renders no active step). */
  current: SetupStep;
  /** The highest step the server state allows (1..3). */
  maxStep: number;
  onSelect: (step: SetupStep & number) => void;
}) {
  const refs = useRef<(HTMLButtonElement | null)[]>([]);

  const focusStep = (idx: number) => {
    // Move focus to the nearest reachable step around idx.
    for (let d = 0; d < ORDER.length; d++) {
      for (const cand of [idx + d, idx - d]) {
        if (cand < 0 || cand >= ORDER.length) continue;
        const el = refs.current[cand];
        if (el && !el.disabled) {
          el.focus();
          return;
        }
      }
    }
  };

  const onKeyDown = (e: React.KeyboardEvent, idx: number) => {
    if (e.key === "ArrowRight" || e.key === "ArrowDown") {
      e.preventDefault();
      focusStep(idx + 1);
    } else if (e.key === "ArrowLeft" || e.key === "ArrowUp") {
      e.preventDefault();
      focusStep(idx - 1);
    } else if (e.key === "Home") {
      e.preventDefault();
      focusStep(0);
    } else if (e.key === "End") {
      e.preventDefault();
      focusStep(ORDER.length - 1);
    }
  };

  return (
    <ol role="list" aria-label="Setup steps" className="flex flex-wrap items-center gap-2" data-testid="stepper">
      {ORDER.map((step, idx) => {
        const reachable = step <= maxStep;
        const active = current === step;
        return (
          <li key={step} className="flex items-center gap-2">
            <button
              type="button"
              ref={(el) => {
                refs.current[idx] = el;
              }}
              disabled={!reachable}
              aria-current={active ? "step" : undefined}
              onClick={() => reachable && onSelect(step)}
              onKeyDown={(e) => onKeyDown(e, idx)}
              className={cn(
                "inline-flex items-center gap-2 rounded-full border px-3 py-1 text-sm transition-colors",
                "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                active
                  ? "border-primary bg-primary/10 font-medium text-foreground"
                  : reachable
                    ? "border-border text-muted-foreground hover:bg-accent"
                    : "border-border/50 text-muted-foreground/50",
              )}
              data-testid={`stepper-step-${step}`}
            >
              <span
                aria-hidden
                className={cn(
                  "inline-flex h-5 w-5 items-center justify-center rounded-full text-xs",
                  active ? "bg-primary text-primary-foreground" : "bg-muted",
                )}
              >
                {step}
              </span>
              {STEP_TITLES[step]}
            </button>
            {idx < ORDER.length - 1 ? (
              <span aria-hidden className="text-muted-foreground/60">
                →
              </span>
            ) : null}
          </li>
        );
      })}
    </ol>
  );
}
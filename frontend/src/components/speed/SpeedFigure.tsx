// SpeedFigure — ONE scope's speed figure, rendered through the shared formatter.
//
// WHY THIS IS A COMPONENT AND NOT A COPY OF AskSpeedStats' ROW. Three surfaces print a speed figure
// (the Ask composer, the execution page, the Ops Deck run cards) and all three must agree: same
// segment order, same em-dash-for-unset rule, same thin-sample warning. Duplicating the markup is how
// they drift, so the markup lives here once and each surface passes its own scope.
//
// THE LAYOUT RULE IS THE WRAP, NOT THE STYLE. `flex-wrap` with `min-w-0` and NOTHING ELSE: no
// `truncate`, no `overflow-hidden`, no `whitespace-nowrap` on the CONTAINER. Each SEGMENT is
// `whitespace-nowrap` so a wrap happens BETWEEN segments and never inside `~42 tok` / `/s`. At the
// narrowest lane width the figure grows the row downward; a clipped figure is a missing figure.
//
// UNSET IS AN EM DASH, NEVER 0 — and that decision belongs to the formatter (lib/speed-format.ts),
// not to this component: it renders `formatSpeedSegments(summary)` whatever it is given.
import { cn } from "@/lib/utils";
import { formatSpeedSegments, isThinSpeed, LOW_SAMPLE_THRESHOLD } from "@/lib/speed-format";
import type { SpeedSummary } from "@/api/gen/orchicon/api/v1/ai_gateway_service_pb";

/**
 * SpeedFigure renders one scope's figure, optionally labelled.
 *
 * `label` names the scope ("now" / "run" / "this execution") because an unlabelled figure beside a
 * run's lifetime cost reads as the run's figure when it is this execution's, and vice versa. The label
 * rides the FIRST segment so a wrap can never strand it on a line of its own.
 */
export function SpeedFigure({
  summary,
  label,
  className,
  testId,
  title,
}: {
  summary?: SpeedSummary | null;
  label?: string;
  className?: string;
  testId?: string;
  title?: string;
}) {
  const segs = formatSpeedSegments(summary);
  const thin = isThinSpeed(summary);
  return (
    <span
      data-testid={testId}
      title={title}
      className={cn(
        "flex min-w-0 flex-wrap items-center gap-x-1 gap-y-0.5",
        className,
      )}
    >
      {segs.map((seg, i) => {
        const last = i === segs.length - 1;
        const text = i === 0 && label ? `${label} ${seg}` : seg;
        return (
          <span key={`${seg}-${i}`} className="contents">
            {i > 0 && (
              <span aria-hidden="true" className="select-none text-muted-foreground/60">
                {" · "}
              </span>
            )}
            <span
              className="whitespace-nowrap"
              title={
                last && thin
                  ? `fewer than ${LOW_SAMPLE_THRESHOLD} measured turns — indicative only`
                  : undefined
              }
            >
              <span className={cn(last && thin && "text-amber-600 dark:text-amber-400")}>
                {text}
              </span>
            </span>
          </span>
        );
      })}
    </span>
  );
}

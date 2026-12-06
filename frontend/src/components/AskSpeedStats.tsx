// AskSpeedStats — the composer's recent-speed figures (child 2 of speed telemetry).
//
// WHAT IT SHOWS. The conversation's model, on its adapter: `~42 tok/s · avg 6.1s · prefill 1.8k
// tok/s · n=5`, produced by the shared formatter (lib/speed-format.ts) that the TUI's dock uses too —
// so both clients print the same string for the same session.
//
// THE LAYOUT RULES ARE THE WHOLE POINT OF THIS FILE BEING SEPARATE:
//
//   - `flex-wrap` and NOTHING ELSE. No `truncate`, no `overflow-hidden`, no `whitespace-nowrap` on
//     the CONTAINER. At ~400px the four segments cannot sit on one line, so they wrap; truncation
//     would instead hide the sample count, which is the segment that tells the operator whether the
//     figure means anything. The existing stat strip beside it uses `hidden truncate … sm:inline`,
//     and this row deliberately does not copy that: a hidden figure is a missing figure.
//   - The CONTROLS stay on their own row. This sits ABOVE the toolbar (inside the glass composer box,
//   which has no overflow clip), so wrapping grows the box downward and never pushes Send or the mode
//   dropdown off-screen.
//   - Each segment is `whitespace-nowrap` so a wrap happens BETWEEN segments, never mid-number
//     (`~42 tok` / `/s` would be unreadable).
//
// THE SAMPLE COUNT IS LAST and styled when thin: fewer than three measured turns is an indicative
// figure, and a composer that prints one without saying so is the kind of number that gets quoted as
// a benchmark.
//
// STATES. Loading (the read is in flight, no conversation data yet) is `speed …` with aria-busy, NOT
// the unset em dash — a conversation that has simply not been read is not a conversation with nothing
// measured. An error keeps the em dash but says why in the title. An adapter that cannot observe a
// prefill rate gets no prefill segment at all, never a 0.
import { cn } from "@/lib/utils";
import {
  formatSpeedSegments,
  isThinSpeed,
  LOW_SAMPLE_THRESHOLD,
  SPEED_LOADING,
  SPEED_UNSET,
} from "@/lib/speed-format";
import type { SpeedSummary } from "@/api/gen/orchicon/api/v1/ai_gateway_service_pb";

export function AskSpeedStats({
  summary,
  loading = false,
  error = false,
  errorHint,
}: {
  summary?: SpeedSummary | null;
  loading?: boolean;
  error?: boolean;
  errorHint?: string;
}) {
  if (loading && !summary) {
    return (
      <Row ariaBusy label="Recent speed for this conversation's model">
        <Seg title="measuring recent turns…">{SPEED_LOADING}</Seg>
      </Row>
    );
  }

  if (error && !summary) {
    return (
      <Row
        label="Recent speed for this conversation's model"
        title={`speed unavailable${errorHint ? `: ${errorHint}` : ""}`}
      >
        <Seg>{SPEED_UNSET}</Seg>
      </Row>
    );
  }

  const segs = formatSpeedSegments(summary);
  const thin = isThinSpeed(summary);
  return (
    <Row label="Recent speed for this conversation's model">
      {segs.map((seg, i) => {
        const last = i === segs.length - 1;
        return (
          <span key={`${seg}-${i}`} className="contents">
            {i > 0 && (
              <span aria-hidden="true" className="select-none text-muted-foreground/60">
                {" · "}
              </span>
            )}
            <Seg
              title={
                last && thin
                  ? `fewer than ${LOW_SAMPLE_THRESHOLD} measured turns — indicative only`
                  : undefined
              }
              className={cn(last && thin && "text-amber-600 dark:text-amber-400")}
            >
              {seg}
            </Seg>
          </span>
        );
      })}
    </Row>
  );
}

/**
 * Row is the wrapping container. `justify-end` puts the figures on the composer's right, under the
 * toolbar's controls; `gap-y-0.5` keeps a wrapped line tight so the box grows by one line, not three.
 */
function Row({
  children,
  label,
  title,
  ariaBusy,
}: {
  children: React.ReactNode;
  label: string;
  title?: string;
  ariaBusy?: boolean;
}) {
  return (
    <div
      data-testid="ask-composer-speed"
      aria-label={label}
      aria-busy={ariaBusy || undefined}
      title={title}
      className="flex min-w-0 flex-wrap items-center justify-end gap-x-1 gap-y-0.5 px-3 pt-1 font-mono text-[11px] text-muted-foreground"
    >
      {children}
    </div>
  );
}

/** Seg is one figure. nowrap so wrapping happens between segments, never inside a number. */
function Seg({
  children,
  title,
  className,
}: {
  children: React.ReactNode;
  title?: string;
  className?: string;
}) {
  return (
    <span
      data-testid="ask-speed-seg"
      title={title}
      className={cn("whitespace-nowrap", className)}
    >
      {children}
    </span>
  );
}

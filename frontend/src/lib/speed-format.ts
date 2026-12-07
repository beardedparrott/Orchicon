// speed-format.ts — the TypeScript half of THE shared speed formatter (child 2 of speed telemetry).
//
// WHY IT MUST MATCH GO EXACTLY. The TUI renders the same figures through
// internal/tui/screens/overview/speed_format.go, and the acceptance criterion is that both clients
// show the SAME numbers for the same session. Two implementations of "42 tok/s" in two languages is
// two bug reports waiting for a rounding case, so both languages read the same vector file
// (internal/tui/screens/overview/testdata/speed_format_vectors.json) and assert the same strings.
//
// THE TWO TRAPS THAT VECTOR FILE EXISTS TO CATCH:
//   - Go's fmt %.0f rounds half to EVEN (42.5 → "42", 43.5 → "44"); JS Math.round rounds half UP.
//     Both implementations use an explicit floor(x + 0.5) so neither language's default wins.
//   - Unset is an em dash, never 0. A row the adapter could not time is not a model that answered
//     instantly, and `0 tok/s` reads as "infinitely slow".

import type { SpeedSummary } from "../api/gen/orchicon/api/v1/ai_gateway_service_pb";

/** Below this sample count an average is flagged as indicative — one turn is not a speed. */
export const LOW_SAMPLE_THRESHOLD = 3;

/** What a group with nothing measured renders as. */
export const SPEED_UNSET = "speed —";
/** What the composer shows while the request is in flight (distinct from "no data"). */
export const SPEED_LOADING = "speed …";

const SEGMENT_SEP = " · ";

/**
 * formatRate renders a tokens-per-second figure: a whole number below 1000, then one decimal with a
 * `k` suffix ("1.2k"). Half-up rounding, matching Go's floor(x+0.5).
 */
export function formatRate(tps: number | undefined): string {
  if (!isFinitePositive(tps)) return "0";
  if (tps < 1000) return String(Math.floor(tps + 0.5));
  return `${(Math.floor(tps / 100 + 0.5) / 10).toFixed(1)}k`;
}

/**
 * formatAvgDuration renders a completion time: "850ms" under a second, one decimal under ten seconds
 * ("6.1s"), whole seconds under a minute ("42s"), then "2m05s".
 */
export function formatAvgDuration(ms: number | undefined): string {
  if (!isFinitePositive(ms)) return "0ms";
  if (ms < 1000) return `${Math.floor(ms + 0.5)}ms`;
  if (ms < 10000) return `${(Math.floor(ms / 100 + 0.5) / 10).toFixed(1)}s`;
  if (ms < 60000) return `${Math.floor(ms / 1000 + 0.5)}s`;
  const total = Math.floor(ms / 1000);
  const minutes = Math.floor(total / 60);
  const seconds = total % 60;
  return `${minutes}m${String(seconds).padStart(2, "0")}s`;
}

/**
 * formatSpeedSegments renders one summary as its display segments, in the order
 * `~42 tok/s · avg 6.1s · prefill 1.8k tok/s · n=5`. The sample count is ALWAYS LAST so a renderer
 * can style it (the thin-count warning) by index.
 *
 * nil, samples 0, or no measured figure all give exactly one segment: "speed —".
 */
export function formatSpeedSegments(s?: SpeedSummary | null): string[] {
  if (!s || !s.samples) return [SPEED_UNSET];
  const segs: string[] = [];
  // A present-but-non-positive figure is treated as unset: `~0 tok/s` is the misreading this
  // feature exists to prevent, so it is refused whatever the caller passed in.
  if (measured(s.avgDecodeTps)) segs.push(`~${formatRate(s.avgDecodeTps)} tok/s`);
  if (measured(s.avgDurationMs)) segs.push(`avg ${formatAvgDuration(s.avgDurationMs)}`);
  if (measured(s.avgPrefillTps)) segs.push(`prefill ${formatRate(s.avgPrefillTps)} tok/s`);
  // TTFT last of the figures, just before the count — mirrored exactly from speed_format.go.
  // Unlike the two rates it is averaged for EVERY adapter kind, so this is what keeps an adapter
  // that can only measure a first token (antigravity) from degrading to a bare completion time.
  if (measured(s.avgTtftMs)) segs.push(`ttft ${formatAvgDuration(s.avgTtftMs)}`);
  if (!segs.length) return [SPEED_UNSET];
  segs.push(`n=${s.samples}`);
  return segs;
}

/** fmtRate is the cell renderer for a tokens-per-second figure in a table: unset is an em dash. */
export function fmtRate(tps: number | undefined): string {
  return isFinitePositive(tps) ? formatRate(tps) : "\u2014";
}

/** fmtAvgDuration is the cell renderer for a completion time in a table: unset is an em dash. */
export function fmtAvgDuration(ms: number | undefined): string {
  return isFinitePositive(ms) ? formatAvgDuration(ms) : "\u2014";
}

/** fmtCount is the cell renderer for a sample count: zero reads as an em dash, never `0`. */
export function fmtCount(n: number | undefined): string {
  return typeof n === "number" && n > 0 ? String(n) : "\u2014";
}

/** fmtLabel is the cell renderer for an identifier (worker, adapter, model): empty reads as a dash. */
export function fmtLabel(v: string | undefined): string {
  return v && v.length ? v : "\u2014";
}

/** formatSpeed is the single-string form, for callers that render one line. */
export function formatSpeed(s?: SpeedSummary | null): string {
  return formatSpeedSegments(s).join(SEGMENT_SEP);
}

/**
 * isThinSpeed reports whether a summary's count is too small to call a speed. nil and the unset case
 * are NOT thin — they are "no data", which callers render differently.
 */
export function isThinSpeed(s?: SpeedSummary | null): boolean {
  return !!s && s.samples > 0 && s.samples < LOW_SAMPLE_THRESHOLD;
}

/** An absent, zero, NaN or non-finite figure reads as "not measured". */
function measured(v: number | undefined): boolean {
  return isFinitePositive(v);
}

function isFinitePositive(v: number | undefined): v is number {
  return typeof v === "number" && Number.isFinite(v) && v > 0;
}

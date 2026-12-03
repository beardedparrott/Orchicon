// ask-metrics-format.ts — the PURE half of the Ask stat strip: the shape, the
// fold over usage records, and the formatters.
//
// Split out from ask-metrics.ts so it can be tested (and reasoned about)
// without importing the API clients or any React hook, and so the TUI's
// equivalent (internal/tui/models.go) has one obvious counterpart to stay in
// step with.
import type { UsageRecord } from "@/api/gen/orchicon/api/v1/ai_gateway_pb";
import { formatPlanQuotaCost } from "@/lib/plan-quota-cost";

export interface AskMetrics {
  model: string;
  ctxUsed: number;
  ctxWindow: number;
  tokens: number;
  cacheRead: number;
  prompt: number;
  costUsd: number;
  /** false until the first usage read lands (the strip still shows the model). */
  have: boolean;
  /** the session's record count: the denominator that says whether plan-quota covers ALL turns. */
  recordCount: number;
  /** records whose billing is "plan_quota": turns the operator's plan already paid for. */
  planQuotaRecords: number;
}

/**
 * summarizeAskMetrics folds the usage records into the strip's numbers.
 *
 * Context occupancy is the LATEST record's: the adapter's own report
 * (contextTokens) when it gave one, else its input side (prompt + cache reads +
 * cache writes). Records arrive newest-first, and the SUM across turns is not
 * the context size — the newest turn's input is the best available proxy for
 * what is currently in the window. The reported figure wins because an adapter
 * that runs a whole turn behind one record (agy) stores the turn's CUMULATIVE
 * spend in the token columns, which can be many times the window.
 *
 * Billing parity with the cost explorer: the strip counts plan-quota records so the cost
 * segment can say "Included in plan" instead of formatting an honest zero as "$0.0000".
 */
export function summarizeAskMetrics(
  records: UsageRecord[],
  model: string,
  ctxWindow: number,
): AskMetrics {
  const out: AskMetrics = {
    model,
    ctxUsed: 0,
    ctxWindow,
    tokens: 0,
    cacheRead: 0,
    prompt: 0,
    costUsd: 0,
    have: records.length > 0,
    recordCount: 0,
    planQuotaRecords: 0,
  };
  records.forEach((r, i) => {
    out.tokens += Number(r.totalTokens ?? 0);
    out.cacheRead += Number(r.cacheReadTokens ?? 0);
    out.prompt += Number(r.promptTokens ?? 0);
    out.costUsd += Number(r.costUsd ?? 0);
    out.recordCount += 1;
    if (r.billing === "plan_quota") out.planQuotaRecords += 1;
    if (i === 0) {
      // The adapter's OWN occupancy report wins when it gave one (contextTokens > 0). An adapter that
      // runs a whole turn behind one usage row (agy) stores the turn's CUMULATIVE spend in the token
      // columns, so deriving occupancy from them rendered "ctx 6.0M/1.0M". Mirrors foldUsageRecords in
      // internal/tui/models.go — the two must agree.
      const reported = Number(r.contextTokens ?? 0);
      out.ctxUsed =
        reported > 0
          ? reported
          : Number(r.promptTokens ?? 0) + Number(r.cacheReadTokens ?? 0) + Number(r.cacheWriteTokens ?? 0);
    }
  });
  return out;
}

/** fmtTokens mirrors the Go helper exactly (124K, 1.2M) so the two agree. */
export function fmtTokens(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
  if (n >= 1_000) return `${Math.trunc(n / 1_000)}K`;
  return String(n);
}

/**
 * cacheHitRatio is the share of INPUT tokens served from the prompt cache:
 * cache_read / (cache_read + uncached input) — the two halves the recorder
 * stores separately. null when there is no input, so the strip never prints a
 * meaningless "0%".
 */
export function cacheHitRatio(cacheRead: number, prompt: number): string | null {
  const denom = cacheRead + prompt;
  if (denom <= 0) return null;
  return `${Math.round((cacheRead / denom) * 100)}%`;
}

/** fmtCtx shows occupancy against the window, omitting an unknown denominator. */
export function fmtCtx(used: number, window: number): string {
  return window > 0 ? `${fmtTokens(used)}/${fmtTokens(window)}` : fmtTokens(used);
}

/**
 * formatAskMetricsStats renders the NUMERIC half of the strip (context, tokens,
 * cache, cost) with no model — the composer renders the model as a clickable
 * chip and these as plain text beside it. "" when no usage has landed.
 *
 * The cost segment is the cost explorer's figure (same 3 cases): all plan-quota
 * turns render "Included in plan" — never "$0.0000" — mixed sessions render
 * "$X.XXXX + N plan-quota turn(s)", and metered-only sessions the dollars.
 */
export function formatAskMetricsStats(m: AskMetrics): string {
  if (!m.have) return "";
  const segs: string[] = [];
  segs.push(`ctx ${fmtCtx(m.ctxUsed, m.ctxWindow)}`);
  segs.push(`${fmtTokens(m.tokens)} tok`);
  const ratio = cacheHitRatio(m.cacheRead, m.prompt);
  if (ratio) segs.push(`cache ${ratio} (${fmtTokens(m.cacheRead)})`);
  segs.push(formatPlanQuotaCost(m.costUsd, m.planQuotaRecords, m.recordCount));
  return segs.join(" · ");
}

/**
 * formatAskMetricsLine renders the whole strip as one flat string (model · the
 * stats); "" when there is nothing to say. Used for the chip's tooltip.
 */
export function formatAskMetricsLine(m: AskMetrics): string {
  if (!m.model && !m.have) return "";
  const segs: string[] = [];
  if (m.model) segs.push(m.model);
  const stats = formatAskMetricsStats(m);
  if (stats) segs.push(stats);
  return segs.join(" · ");
}

// plan-quota-cost.ts — the ONE rendering of the plan-quota cost figure, shared by the cost
// explorer and the Ask composer stat strip (web).
//
// THREE CASES, and the third is the one a bare `.toFixed(4)` gets wrong:
//   - every record is plan-quota  → "Included in plan" (never "$0.0000")
//   - a mix of plan-quota and metered → "$1.2345 + 2 plan-quota turns"
//   - no plan-quota records → "$1.2345", exactly as before
//
// `planQuotaRecords` is the count of records whose billing is 'plan_quota' and `recordCount` is
// the total, so the two together say whether the group is wholly, partly or not at all
// plan-covered. PlanQuotaLabel mirrors the backend's "zero is not free" language
// (orchicon.BillingDisclaimer, internal/orchicon/catalog_data.go): a plan-quota run costs $0
// because the operator's plan already paid for it, which is a DIFFERENT claim from "free".
export const PlanQuotaLabel = "Included in plan";

export function formatPlanQuotaCost(
  costUsd: number | undefined | null,
  planQuotaRecords: number | bigint | undefined | null,
  recordCount: number | bigint | undefined | null,
): string {
  const planQuota = toPlanQuotaNum(planQuotaRecords);
  const records = toPlanQuotaNum(recordCount);
  const usd = `$${(costUsd ?? 0).toFixed(4)}`;
  if (planQuota <= 0) return usd;
  if (records > 0 && planQuota >= records) return PlanQuotaLabel;
  const turns = planQuota === 1 ? "turn" : "turns";
  return `${usd} + ${planQuota} plan-quota ${turns}`;
}

function toPlanQuotaNum(n: number | bigint | undefined | null): number {
  if (n === undefined || n === null) return 0;
  return typeof n === "bigint" ? Number(n) : n;
}

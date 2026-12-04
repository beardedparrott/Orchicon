-- Update tenant_settings column defaults for newly provisioned tenants to match
-- production-validated defaults:
--   * Budget gates: 300 tool calls, 7200s (2h) wall clock (editable/clearable in Settings;
--     an empty budget JSON `{}` at the engine layer still imposes no hidden ceiling).
--   * Budget warning ladder: 0.50 / 0.75 / 0.90 (raised from 0.25 / 0.50 / 0.75 so early
--     warnings do not interrupt normal work).
--   * Compaction policy: [false, false, true] (compact only at final tier, not escalate).
--   * Context editing: keep the newest 20 tool results verbatim (set 0 or clear to disable).
--   * Execution retention: enabled by default (keeps newest 150 + plain VACUUM).
--
-- Column defaults affect NEW tenant_settings rows only; existing tenants keep their
-- currently stored configuration untouched.

ALTER TABLE tenant_settings
  ALTER COLUMN budget_tool_call_count SET DEFAULT 300,
  ALTER COLUMN budget_wall_clock_seconds SET DEFAULT 7200,
  ALTER COLUMN budget_warn_frac_tokens SET DEFAULT 0.5,
  ALTER COLUMN budget_escalate_frac_tokens SET DEFAULT 0.75,
  ALTER COLUMN budget_final_frac_tokens SET DEFAULT 0.9,
  ALTER COLUMN budget_warn_frac_cost_usd SET DEFAULT 0.5,
  ALTER COLUMN budget_escalate_frac_cost_usd SET DEFAULT 0.75,
  ALTER COLUMN budget_final_frac_cost_usd SET DEFAULT 0.9,
  ALTER COLUMN budget_warn_frac_tool_call_count SET DEFAULT 0.5,
  ALTER COLUMN budget_escalate_frac_tool_call_count SET DEFAULT 0.75,
  ALTER COLUMN budget_final_frac_tool_call_count SET DEFAULT 0.9,
  ALTER COLUMN budget_warn_frac_wall_clock_seconds SET DEFAULT 0.5,
  ALTER COLUMN budget_escalate_frac_wall_clock_seconds SET DEFAULT 0.75,
  ALTER COLUMN budget_final_frac_wall_clock_seconds SET DEFAULT 0.9,
  ALTER COLUMN budget_compact_escalate_tier SET DEFAULT false,
  ALTER COLUMN context_editing_keep_tool_calls SET DEFAULT 20,
  ALTER COLUMN execution_retention_enabled SET DEFAULT true;

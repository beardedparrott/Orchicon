-- USAGE TIMING — the speed columns: how long the request took, how long the first token took to
-- arrive, and how long the model actually spent decoding.
--
-- WHY COLUMNS AND NOT A DERIVED FIELD. Every token and cost column on usage_records is a total: they say
-- what was spent, never how fast. Two runs with identical token counts can differ by an order of
-- magnitude in wall clock, and nothing in the table today can tell them apart. These three columns make
-- speed measurable per row for worker runs and Ask turns alike, which is what the speed UI (and any
-- "model X is faster than model Y" question) needs.
--
-- WHY NULLABLE, AND WHY NULL IS NOT ZERO. Each column is nullable because most adapters cannot observe
-- every window, and the reason is per-adapter (declared in internal/adapter/timing.go):
--
--   duration_ms — request start to last token. Measurable everywhere, including adapters that only
--                 report a final total: the completion instant is always observable.
--   ttft_ms     — request start to FIRST generated token. NULL for a non-streaming call, or a CLI that
--                 only reports final totals. Filling it with 0 would claim "the first token arrived
--                 instantly", which is the opposite of unknown.
--   decode_ms   — the decode window (first→last token, or the summed streaming spans with tool-execution
--                 gaps excluded). NULL when the adapter cannot tell decode apart from tool time.
--
-- The tokens/second figures are deliberately NOT stored: they are a pure function of these three columns
-- plus the token counts already on the row, and internal/speed.Compute owns that math. Storing a rate
-- would create a second source of truth that can disagree with the durations it was derived from.
--
-- NO DEFAULT. Unlike context_tokens (where 0 legitimately means "the adapter reports none"), a default
-- here would have to be a value that means "not measured", and there is none in an integer column.
ALTER TABLE usage_records
  ADD COLUMN IF NOT EXISTS duration_ms bigint,
  ADD COLUMN IF NOT EXISTS ttft_ms bigint,
  ADD COLUMN IF NOT EXISTS decode_ms bigint;

-- WHY AN INDEX. The first question a speed view asks is "the slowest rows in this time range", which is
-- a range scan on occurred_at filtered by a non-NULL duration. A partial index on the measured rows only
-- stays small — unmeasured rows cost nothing to store — and serves that question directly.
CREATE INDEX IF NOT EXISTS idx_usage_records_timing_occurred_at
  ON usage_records (occurred_at DESC)
  WHERE duration_ms IS NOT NULL;

-- Reverse of 20261204000000_usage_timing.sql.
--
-- Dropping the columns loses the measured speed of every row written while they existed; every token and
-- cost column — what budgets and the cost explorer actually read — is untouched. The partial index goes
-- with its columns: an index on a dropped expression is not just useless, it blocks the DROP.
DROP INDEX IF EXISTS idx_usage_records_timing_occurred_at;

ALTER TABLE usage_records
  DROP COLUMN IF EXISTS duration_ms,
  DROP COLUMN IF EXISTS ttft_ms,
  DROP COLUMN IF EXISTS decode_ms;

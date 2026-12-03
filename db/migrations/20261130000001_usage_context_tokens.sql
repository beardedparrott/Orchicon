-- USAGE CONTEXT TOKENS — the adapter's own report of how full the model's context window is.
--
-- WHY A COLUMN. An Ask conversation's stat strip shows "ctx <used>/<window>". For most adapters a
-- usage row is ONE model request, so prompt + cache-read + cache-write is the context at that moment
-- and the strip derives it. Antigravity (agy) runs a whole turn behind a single session/prompt — dozens
-- of tool-calling model requests — and reports ONE usage object for it: the turn's CUMULATIVE spend.
-- Read as occupancy, a 6M-token turn on a 1M-token window renders "ctx 6.0M/1.0M", which is impossible.
-- agy reports the real fill level separately (`usage_update.used`); this column keeps it so clients
-- can show the true figure instead of a sum that only measures spend.
--
-- 0 MEANS "THE ADAPTER REPORTS NONE" and is what every existing row (and every adapter whose rows are
-- already per-request) holds, so clients fall back to the old derivation and nothing changes for them.
ALTER TABLE usage_records
  ADD COLUMN IF NOT EXISTS context_tokens bigint NOT NULL DEFAULT 0;

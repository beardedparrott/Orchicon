-- Reverse of 20261130000001_usage_context_tokens.sql.
--
-- Dropping the column loses only the adapter-reported context gauge; every token and cost column — what
-- budgets and the cost explorer actually read — is untouched. A reverted deployment's strip falls back to
-- the prompt + cache derivation it used before.
ALTER TABLE usage_records
  DROP COLUMN IF EXISTS context_tokens;

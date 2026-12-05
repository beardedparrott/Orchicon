-- Context editing: batch the clearing so provider prefix caches stay warm between clears.
--
-- trigger_tokens       clear only once the prompt reaches this many tokens, then in one batch.
--                      NULL = unset = clear every tool round (the original behaviour); 0 is treated as unset.
-- clear_at_least_tokens skip a clear that would free fewer tokens than this. NULL = unset = no floor.
-- exclude_tools        jsonb array of tool names whose results are never stubbed.
--                      NULL = unset = the memory tools (memory_search, memory_read, memory_list);
--                      '[]' = exclude nothing.
--
-- These are typed columns, not keys in default_budget_overrides: that document is derived from the budget
-- ladder by an allowlist, so a key with no column would be written and then vanish on the next read (the
-- reason context_editing_keep_tool_calls became a column in 20261129000000).
ALTER TABLE tenant_settings ADD COLUMN IF NOT EXISTS context_editing_trigger_tokens bigint;
ALTER TABLE tenant_settings ADD COLUMN IF NOT EXISTS context_editing_clear_at_least_tokens bigint;
ALTER TABLE tenant_settings ADD COLUMN IF NOT EXISTS context_editing_exclude_tools jsonb;

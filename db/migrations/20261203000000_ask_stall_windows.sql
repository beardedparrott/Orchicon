-- Ask Orchicon stall windows that were env-only, now tenant settings.
-- NULL = blank = use the built-in default (no-tool 300s, tool-wedge 120s); 0 = disabled.
ALTER TABLE tenant_settings ADD COLUMN IF NOT EXISTS stall_ask_no_tool_window_seconds BIGINT;
ALTER TABLE tenant_settings ADD COLUMN IF NOT EXISTS stall_ask_tool_wedge_seconds BIGINT;

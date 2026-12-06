-- Per-conversation MCP allowlist: ids of project-disabled MCP servers the operator switched ON for
-- THIS ask conversation only. Resolved by mcpsettings.Resolver.resolveConversation, which promotes them
-- from project-disabled to enabled for this conversation (unless also in disabled_mcp_servers). It never
-- touches the server's own `enabled` column, so every other conversation and work item in the project
-- still sees it disabled.
ALTER TABLE ask_orchicon_conversations ADD COLUMN IF NOT EXISTS enabled_mcp_servers JSONB NOT NULL DEFAULT '[]'::jsonb;

COMMENT ON COLUMN ask_orchicon_conversations.enabled_mcp_servers IS
  'Per-conversation MCP allowlist (server ids) overriding project-level enabled=false for this '
  'conversation only; applied by mcpsettings.Resolver.resolveConversation.';

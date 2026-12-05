-- Per-conversation MCP denylist: ids of MCP servers the operator switched OFF for THIS ask conversation
-- only. Resolved by mcpsettings.Resolver.resolveConversation, which drops them from the conversation scope
-- (project UNION conversation) and reports them in Resolution.Excluded. It never touches the server's own
-- `enabled` column, so every other conversation in the project still sees it.
ALTER TABLE ask_orchicon_conversations ADD COLUMN IF NOT EXISTS disabled_mcp_servers JSONB NOT NULL DEFAULT '[]'::jsonb;

COMMENT ON COLUMN ask_orchicon_conversations.disabled_mcp_servers IS
  'Per-conversation MCP denylist (server ids); applied by mcpsettings.Resolver.resolveConversation and '
  'reported in Resolution.Excluded. Never changes mcp_servers.enabled, so other conversations still see '
  'the server.';

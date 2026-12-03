-- Per-work-item MCP denylist: names/ids of project-owned or worker-inline MCP servers this items
-- executions must NOT get (resolved in mcpsettings.Resolver resolveWorker/resolveRun).
ALTER TABLE work_items ADD COLUMN IF NOT EXISTS disabled_mcp_servers JSONB NOT NULL DEFAULT '[]'::jsonb;

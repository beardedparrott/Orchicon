import { Label } from "@/components/ui/label";
import { useMCPServerList } from "@/api/mcpServers";

// MCPServerDenyPicker edits a work item's disabled_mcp_servers denylist. Checked = DISABLED for this
// item. It stores server NAMES (the resolver also accepts ids), matched case-insensitively.
export function MCPServerDenyPicker({
  projectId,
  value,
  onChange,
}: {
  projectId: string;
  value: string[];
  onChange: (names: string[]) => void;
}) {
  const { data: servers = [], isLoading } = useMCPServerList({ projectId }, { enabled: !!projectId });
  const has = (name: string) => value.some((v) => v.toLowerCase() === name.toLowerCase());
  const toggle = (name: string) => {
    if (has(name)) onChange(value.filter((v) => v.toLowerCase() !== name.toLowerCase()));
    else onChange([...value, name]);
  };
  // Stored entries matching no current server (deleted / renamed / inline): shown so they can be cleared.
  const stale = value.filter(
    (v) => !servers.some((s) => s.name.toLowerCase() === v.toLowerCase() || s.id.toLowerCase() === v.toLowerCase()),
  );
  if (!projectId) return null;
  return (
    <div className="space-y-2" data-testid="mcp-deny-picker">
      <Label>Disabled MCP servers</Label>
      <p className="text-xs text-muted-foreground">
        Checked servers are not started for this item&apos;s executions and their tools are not offered to the model.
      </p>
      {isLoading ? (
        <p className="text-xs text-muted-foreground">Loading MCP servers…</p>
      ) : servers.length === 0 && stale.length === 0 ? (
        <p className="text-xs text-muted-foreground">This project has no MCP servers.</p>
      ) : (
        <div className="rounded-xl border border-border/60 p-2 space-y-1 max-h-48 overflow-auto">
          {servers.map((s) => (
            <label key={s.id} className="flex items-center gap-2 rounded px-2 py-1 hover:bg-accent cursor-pointer">
              <input
                type="checkbox"
                checked={has(s.name) || has(s.id)}
                onChange={() => toggle(s.name)}
                className="h-4 w-4 rounded border-input"
              />
              <span className="font-mono text-xs">{s.name}</span>
              {!s.enabled && <span className="text-xs text-muted-foreground">(disabled in project)</span>}
            </label>
          ))}
          {stale.map((v) => (
            <div key={`stale-${v}`} className="flex items-center gap-2 px-2 py-1">
              <span className="font-mono text-xs">{v}</span>
              <span className="text-xs text-muted-foreground">not in project</span>
              <button
                type="button"
                aria-label={`Remove ${v}`}
                className="text-xs text-destructive"
                onClick={() => onChange(value.filter((x) => x !== v))}
              >
                remove
              </button>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

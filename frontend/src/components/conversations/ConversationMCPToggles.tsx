// @contract Source of the Scope popover's per-conversation MCP on/off toggles.
//
// WHAT THIS IS: the conversation's copy of "which of the project's MCP servers do I want?". Every switch
// edits ONE list — `Conversation.disabled_mcp_servers` — and nothing else. The server's own `enabled` column
// is a project-level decision made on the project page, and this control never writes it: an operator who
// switches a server off here keeps it available to every other conversation in the project.
//
// WHY IT IS ON THE INHERITED ROWS: the Scope popover renders the project's contributed servers through
// MCPServersPanel's `inheritedFrom` prop, and those rows ARE "the project's MCP servers" as seen from this
// conversation. Adding a second list here would show the operator two copies of the same servers under two
// headings. (The project picker, ProjectScopeSelect.tsx, is a DIFFERENT control — the sidebar project
// selector — and is untouched.)
//
// WHY THE SWITCH IS OPTIMISTIC WITH A REVERT: a toggle that waits for the round-trip and then flips reads as
// laggy in exactly the interaction where the operator is checking whether it worked. The switch therefore
// flips immediately, and a failed write takes it back — the list rendered stays the server's list, and the
// failure is said out loud rather than swallowed.
//
// WHY A PROJECT-DISABLED ROW'S SWITCH IS DISABLED: a conversation cannot turn ON a server the project turned
// off — the resolver's project scope does not carry it, and a switch that appeared to work would be lying.
// The row says so instead.

import { useMemo, useState } from "react";

import { useMCPServerList } from "@/api/mcpServers";
import { useGetConversation, useSetConversationDisabledMCPServers } from "@/api/askOrchicon";
import { MCPServerTransport, type MCPServer } from "@/api/gen/orchicon/api/v1/mcp_server_pb";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";

const TRANSPORT_LABEL: Record<number, string> = {
  [MCPServerTransport.MCP_SERVER_TRANSPORT_STDIO]: "stdio",
  [MCPServerTransport.MCP_SERVER_TRANSPORT_STREAMABLE_HTTP]: "streamable HTTP",
};

export interface ConversationMCPTogglesProps {
  conversationId: string;
  /** The conversation's project — empty when none is assigned. */
  projectId: string;
  projectName: string;
}

/**
 * nextDenylist computes the whole list the RPC takes from the current one plus a flip.
 *
 * The RPC REPLACES the list, so the client must send every id the operator wants off — not the one it just
 * touched. Keeping that arithmetic in a pure function is what lets the test assert it without a network.
 */
export function nextDenylist(current: string[], id: string, on: boolean): string[] {
  const rest = current.filter((x) => x !== id);
  return on ? rest : [...rest, id];
}

export function ConversationMCPToggles({
  conversationId,
  projectId,
  projectName,
}: ConversationMCPTogglesProps) {
  const { data: servers, isLoading: serversLoading } = useMCPServerList(
    { projectId },
    { enabled: projectId !== "" },
  );
  const { data: conv, isLoading: convLoading } = useGetConversation(conversationId);
  const setDisabled = useSetConversationDisabledMCPServers(conversationId);

  const disabled = useMemo(() => conv?.disabledMcpServers ?? [], [conv]);

  // The operator's intent for the write in flight, keyed by server id. It exists because a switch that waits
  // for the round-trip to land before moving reads as laggy in exactly the interaction where the operator is
  // checking whether it worked. onSettled DROPS it, so the switch lands on whatever the server says — and a
  // failed save therefore reverts by itself, with no effect needed to undo it. (An effect that cleared the
  // override whenever the mutation was not pending would drop it in the same tick the click set it: the
  // switch would never move at all.)
  const [pending, setPending] = useState<Record<string, boolean>>({});

  const toggle = (s: MCPServer) => {
    const on = disabled.includes(s.id); // currently off for this conversation
    setPending((prev) => ({ ...prev, [s.id]: on }));
    setDisabled.mutate(nextDenylist(disabled, s.id, on), {
      // An explicit no-op keeps the override alive until the mutation state changes; the effect above is
      // what releases it, so both paths land on the server's value.
      onSettled: () => setPending((prev) => {
        const rest = { ...prev };
        delete rest[s.id];
        return rest;
      }),
    });
  };

  if (projectId === "") {
    return (
      <Card>
        <CardHeader>
          <CardTitle>Project MCP servers</CardTitle>
          <CardDescription>On or off for this conversation only.</CardDescription>
        </CardHeader>
        <CardContent>
          <p className="text-xs text-muted-foreground">
            Assign a project to this conversation to choose its MCP servers for it.
          </p>
        </CardContent>
      </Card>
    );
  }

  if (serversLoading || convLoading) {
    return (
      <Card>
        <CardHeader>
          <CardTitle>Project MCP servers</CardTitle>
          <CardDescription>On or off for this conversation only.</CardDescription>
        </CardHeader>
        <CardContent>
          <p role="status" className="text-xs text-muted-foreground">
            Loading MCP servers…
          </p>
        </CardContent>
      </Card>
    );
  }

  const rows = servers ?? [];

  return (
    <Card>
      <CardHeader>
        <CardTitle>Project servers — {projectName}</CardTitle>
        <CardDescription>
          On or off for THIS conversation only — the project&apos;s own setting is unchanged, so every other
          conversation in {projectName} still sees the servers you leave on. A change applies on this
          conversation&apos;s next turn; no restart.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-2">
        {rows.length === 0 && (
          <p className="text-xs text-muted-foreground">
            Project {projectName} defines no MCP servers.
          </p>
        )}
        {rows.map((s) => {
          const off = disabled.includes(s.id);
          const wanted = pending[s.id] ?? !off;
          // A server the PROJECT switched off is not reachable from here at all, so its switch is inert and
          // says why — the conversation cannot turn on what the project turned off.
          const locked = !s.enabled;
          return (
            <div
              key={s.id}
              data-testid="conversation-mcp-row"
              data-server-id={s.id}
              className="flex flex-wrap items-center gap-3 rounded-md border border-white/10 p-3"
            >
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-2">
                  <span className="font-medium">{s.name}</span>
                  <span className="text-xs text-muted-foreground">
                    {TRANSPORT_LABEL[s.transport] ?? "?"}
                  </span>
                </div>
                <div className="flex flex-wrap items-center gap-3 text-xs text-muted-foreground">
                  <span className={s.enabled ? "text-emerald-500" : "text-amber-500"}>
                    {s.enabled ? "enabled on the project" : "disabled on the project"}
                  </span>
                  {s.transport === MCPServerTransport.MCP_SERVER_TRANSPORT_STDIO && s.command && (
                    <span className="truncate font-mono">
                      {s.command} {(s.args ?? []).join(" ")}
                    </span>
                  )}
                  {s.transport === MCPServerTransport.MCP_SERVER_TRANSPORT_STREAMABLE_HTTP && s.url && (
                    <span className="truncate font-mono">{s.url}</span>
                  )}
                </div>
              </div>
              <button
                type="button"
                role="switch"
                aria-checked={wanted}
                aria-label={`${s.name}: ${wanted ? "on" : "off"} for this conversation`}
                aria-disabled={locked || setDisabled.isPending}
                disabled={locked || setDisabled.isPending}
                data-testid="conversation-mcp-toggle"
                onClick={() => toggle(s)}
                className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background disabled:cursor-not-allowed disabled:opacity-50 ${
                  wanted ? "border-transparent bg-primary" : "border-input bg-muted"
                }`}
              >
                <span
                  aria-hidden="true"
                  className={`inline-block h-4 w-4 transform rounded-full bg-background transition-transform ${
                    wanted ? "translate-x-4" : "translate-x-0.5"
                  }`}
                />
                <span className="sr-only">
                  {`${s.name}: ${wanted ? "on" : "off"} for this conversation`}
                </span>
              </button>
            </div>
          );
        })}
        {setDisabled.isError && (
          <p role="alert" className="text-xs text-destructive">
            {`Could not save: ${String(setDisabled.error)}`}
          </p>
        )}
      </CardContent>
    </Card>
  );
}
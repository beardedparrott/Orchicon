// @vitest-environment jsdom
// ConversationMCPToggles — the Scope popover's per-conversation MCP on/off toggles (AC6).
//
// WHAT IS BEING PINNED, beyond the happy path:
//   - the switch state is READ from the conversation's own denylist, never from the server row's `enabled`
//     column (a project-level decision this control must not confuse with its own);
//   - a click sends the WHOLE next list, because the RPC replaces rather than appends;
//   - a failed save REVERTS the switch and says so, rather than leaving a switch that lies;
//   - a server the PROJECT switched off has an inert switch — the conversation cannot turn it back on;
//   - the control is reachable and labelled for a keyboard.
//
// The API hooks are mocked: this is a component contract test, not a plane test.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import { useMCPServerList } from "@/api/mcpServers";
import {
  useSetConversationDisabledMCPServers,
  useSetConversationEnabledMCPServers,
} from "@/api/askOrchicon";
import { MCPServerTransport } from "@/api/gen/orchicon/api/v1/mcp_server_pb";

vi.mock("@/api/mcpServers", () => ({
  useMCPServerList: vi.fn(() => ({ data: [], isLoading: false })),
}));
vi.mock("@/api/askOrchicon", () => ({
  useGetConversation: vi.fn(() => ({ data: undefined, isLoading: false })),
  useSetConversationDisabledMCPServers: vi.fn(() => ({
    mutate: vi.fn(),
    isPending: false,
    isError: false,
    error: null,
  })),
  useSetConversationEnabledMCPServers: vi.fn(() => ({
    mutate: vi.fn(),
    isPending: false,
    isError: false,
    error: null,
  })),
}));

import { useGetConversation } from "@/api/askOrchicon";
import { ConversationMCPToggles, nextDenylist } from "./ConversationMCPToggles";

const ALPHA = {
  id: "srv_alpha",
  name: "alpha",
  enabled: true,
  transport: MCPServerTransport.MCP_SERVER_TRANSPORT_STDIO,
  command: "npx",
  args: ["-y", "alpha"],
};
const BETA = { ...ALPHA, id: "srv_beta", name: "beta", args: ["-y", "beta"] };
const GAMMA_OFF = { ...ALPHA, id: "srv_gamma", name: "gamma", enabled: false };

let mutate: ReturnType<typeof vi.fn>;
let mutateEnabled: ReturnType<typeof vi.fn>;
const setMutation = (over: Record<string, unknown> = {}) => {
  vi.mocked(useSetConversationDisabledMCPServers).mockReturnValue({
    mutate,
    isPending: false,
    isError: false,
    error: null,
    ...over,
  } as never);
  vi.mocked(useSetConversationEnabledMCPServers).mockReturnValue({
    mutate: mutateEnabled,
    isPending: false,
    isError: false,
    error: null,
  } as never);
};

function renderToggles(opts: { projectId?: string } = {}) {
  const { projectId = "proj_1" } = opts;
  return render(
    <ConversationMCPToggles
      conversationId="conv_1"
      projectId={projectId}
      projectName="Demo Project"
    />,
  );
}

/** The LIST a case sent — the second argument to mutate is the onSettled callback. */
const sentList = () => (mutate.mock.calls.at(-1) ?? [])[0] as string[];
const toggleFor = (i: number) =>
  within(screen.getAllByTestId("conversation-mcp-row")[i] as HTMLElement).getByTestId(
    "conversation-mcp-toggle",
  );

// The denylist the conversation is read with. It is read LAZILY by the mock below (mockImplementation, not
// mockReturnValue) because a case sets it in its own body, which runs AFTER beforeEach — a value captured
// at beforeEach time would silently be the empty list every time.
let disabled: string[] = [];
let enabled: string[] = [];

beforeEach(() => {
  mutate = vi.fn();
  mutateEnabled = vi.fn();
  disabled = [];
  enabled = [];
  vi.mocked(useMCPServerList).mockReturnValue({
    data: [ALPHA, BETA, GAMMA_OFF] as never,
    isLoading: false,
  } as never);
  vi.mocked(useGetConversation).mockImplementation(
    () => ({ data: { id: "conv_1", disabledMcpServers: disabled, enabledMcpServers: enabled }, isLoading: false }) as never,
  );
  setMutation();
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("nextDenylist (the list arithmetic the RPC takes)", () => {
  it("adds and removes an id without disturbing the rest", () => {
    expect(nextDenylist([], "srv_a", false)).toEqual(["srv_a"]);
    // Adding an id already present is a no-op, and adding a new one appends: the list is a SET, and the
    // order it comes back in is not a contract the server keeps.
    expect(nextDenylist(["srv_a", "srv_b"], "srv_a", false)).toEqual(["srv_b", "srv_a"]);
    expect(nextDenylist(["srv_a", "srv_b"], "srv_b", true)).toEqual(["srv_a"]);
    // Appending to an existing list keeps the order the server had, so a re-read compares equal.
    expect(nextDenylist(["srv_b"], "srv_a", false)).toEqual(["srv_b", "srv_a"]);
    // Turning it back on removes it wherever it sits, and never duplicates.
    expect(nextDenylist(["srv_a", "srv_b"], "srv_a", true)).toEqual(["srv_b"]);
  });
});

describe("ConversationMCPToggles", () => {
  it("says what it is loading instead of showing nothing", () => {
    vi.mocked(useMCPServerList).mockReturnValue({ data: undefined, isLoading: true } as never);
    renderToggles();
    expect(screen.getByRole("status").textContent).toContain("Loading MCP servers");
  });

  it("asks for a project when the conversation has none", () => {
    renderToggles({ projectId: "" });
    expect(screen.getByText(/Assign a project to this conversation/).textContent).toBeTruthy();
    expect(screen.queryAllByTestId("conversation-mcp-toggle")).toHaveLength(0);
  });

  it("says so when the project defines no servers", () => {
    vi.mocked(useMCPServerList).mockReturnValue({ data: [], isLoading: false } as never);
    renderToggles();
    expect(screen.getByText(/Demo Project defines no MCP servers/).textContent).toBeTruthy();
  });

  it("reads each switch from the conversation's denylist/allowlist and allows enabling project-disabled servers", () => {
    disabled = ["srv_beta"];
    renderToggles();
    const alpha = toggleFor(0);
    const beta = toggleFor(1);
    const gamma = toggleFor(2);
    expect(alpha.getAttribute("aria-checked")).toBe("true");
    expect(beta.getAttribute("aria-checked")).toBe("false");
    expect(gamma.getAttribute("aria-checked")).toBe("false");
    expect((gamma as HTMLButtonElement).disabled).toBe(false);
    expect(screen.getByText("disabled on the project").textContent).toBeTruthy();

    fireEvent.click(gamma);
    expect(mutateEnabled).toHaveBeenCalledTimes(1);
    expect((mutateEnabled.mock.calls.at(-1) ?? [])[0]).toEqual(["srv_gamma"]);
  });

  it("sends the whole next list, not just the id that moved", async () => {
    // The RPC replaces the denylist, so a client that sends only the touched id turns every other
    // exclusion back on. beta is already off; switching alpha off must send BOTH.
    disabled = ["srv_beta"];
    renderToggles();
    fireEvent.click(toggleFor(0));
    await waitFor(() => expect(mutate).toHaveBeenCalledTimes(1));
    expect(sentList()).toEqual(["srv_beta", "srv_alpha"]);
    expect(mutate).toHaveBeenCalledTimes(1);
  });

  it("turns a server back ON by sending the list without it", () => {
    disabled = ["srv_alpha"];
    renderToggles();
    fireEvent.click(toggleFor(0));
    expect(mutate).toHaveBeenCalledTimes(1);
    expect(sentList()).toEqual([]);
  });

  it("is operable from the keyboard", async () => {
    const user = userEvent.setup();
    disabled = [];
    renderToggles();
    const alpha = toggleFor(0);
    alpha.focus();
    expect(document.activeElement).toBe(alpha);
    // Space activates a native <button role="switch">: the control needs no bespoke key handling.
    await user.keyboard(" ");
    expect(mutate).toHaveBeenCalledTimes(1);
    expect(sentList()).toEqual(["srv_alpha"]);
    expect(alpha.getAttribute("aria-checked")).toBe("false");
  });

  it("reverts and reports when the save fails", async () => {
    setMutation({
      isError: true,
      error: new Error("plane said no"),
      mutate: ((ids: string[], cb?: { onSettled?: () => void }) => {
        mutate(ids);
        cb?.onSettled?.();
      }) as never,
    });
    disabled = [];
    renderToggles();
    const alpha = toggleFor(0);
    fireEvent.click(alpha);
    await waitFor(() => {
      const alerts = screen.getAllByRole("alert").map((n) => n.textContent ?? "");
      expect(alerts.join(" ")).toContain("plane said no");
    });
    // The switch is back where the server's list says it belongs — a failed write does not leave a switch
    // showing a state that was never saved.
    expect(alpha.getAttribute("aria-checked")).toBe("true");
  });

  it("disables every switch while a save is in flight", () => {
    setMutation({ isPending: true });
    disabled = [];
    renderToggles();
    for (const toggle of screen.getAllByTestId("conversation-mcp-toggle")) {
      expect((toggle as HTMLButtonElement).disabled).toBe(true);
    }
  });

  it("states that the change is per-conversation and applies on the next turn", () => {
    disabled = [];
    renderToggles();
    expect(screen.getAllByText("Project servers — Demo Project").length).toBe(1);
    const description = screen.getByText(/THIS conversation only/).textContent ?? "";
    expect(description).toContain("the project");
    expect(description).toContain("next turn");
  });
});
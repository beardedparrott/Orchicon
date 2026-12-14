// @vitest-environment jsdom
// MessagingScreen.test.tsx — AC7: loading, empty, error-with-retry, permission-denied
// (read-only) and partial (resumes at step 3) each have a named test.

import { beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";

let mockKinds: { data?: unknown[]; isPending: boolean; error: unknown; refetch: unknown };
let mockAccess: { data?: { canWrite: boolean; canPair: boolean }; isPending: boolean; error: unknown; refetch: unknown };
let mockConnections: { data?: unknown[]; isPending: boolean; error: unknown; refetch: unknown };
let mockLinks: { data?: unknown[] };
const refetchAll = vi.fn();

vi.mock("@/api/messaging", () => ({
  useConnectorKinds: () => mockKinds,
  useMessagingAccess: () => mockAccess,
  useConnections: () => mockConnections,
  useLinks: () => mockLinks,
}));

vi.mock("@/auth/auth", () => ({
  useSession: () => ({ identity_id: "me" }),
}));

// Stub the heavy children: the AC7 states are about WHICH one renders.
vi.mock("./SlackSetup", () => ({
  SlackSetup: (props: { initialStep?: number; connectionId?: string }) => (
    <div data-testid="wizard-stub" data-step={String(props.initialStep ?? "derived")} data-connection={props.connectionId} />
  ),
}));
vi.mock("./StatusPage", () => ({
  StatusPage: (props: { connectionId: string }) => (
    <div data-testid="status-page-stub" data-connection={props.connectionId} />
  ),
}));

import { MessagingScreen } from "./MessagingScreen";

const slackKind = { kind: "slack", display_name: "Slack", available: true };
const soonKind = { kind: "discord", display_name: "Discord", available: false };

function conn(creds: string[]) {
  return {
    id: "conn-1",
    kind: "slack",
    displayName: "Slack",
    enabled: true,
    credentials: creds.map((key) => ({ key, secretId: `sec-${key}` })),
  };
}

beforeEach(() => {
  cleanup();
  vi.clearAllMocks();
  mockKinds = { data: [slackKind, soonKind], isPending: false, error: null, refetch: vi.fn() };
  mockAccess = { data: { canWrite: true, canPair: true }, isPending: false, error: null, refetch: vi.fn() };
  mockConnections = { data: [], isPending: false, error: null, refetch: vi.fn() };
  mockLinks = { data: [] };
});

describe("AC7 — states", () => {
  it("loading shows the skeleton", () => {
    mockKinds = { isPending: true, error: null, refetch: vi.fn() };
    mockAccess = { isPending: true, error: null, refetch: vi.fn() };
    mockConnections = { isPending: true, error: null, refetch: vi.fn() };
    render(<MessagingScreen />);
    expect(screen.getByTestId("messaging-skeleton")).toBeTruthy();
  });

  it("empty shows the platform cards with Coming soon for unregistered kinds", () => {
    render(<MessagingScreen />);
    expect(screen.getByTestId("messaging-empty")).toBeTruthy();
    expect(screen.getByText(/talk to orchicon from slack, discord or telegram dms/i)).toBeTruthy();
    expect(screen.getByText("Coming soon")).toBeTruthy();
  });

  it("an RPC error shows error-with-retry and Retry refetches", async () => {
    const error = { message: "plane unreachable" };
    mockConnections = { isPending: false, error, refetch: refetchAll };
    render(<MessagingScreen />);
    const panel = screen.getByTestId("messaging-error");
    expect(panel.textContent).toContain("plane unreachable");
    screen.getByRole("button", { name: /retry/i }).click();
    await waitFor(() => expect(refetchAll).toHaveBeenCalled());
  });

  it("permission-denied renders the read-only view with an explanation", () => {
    mockAccess = { data: { canWrite: false, canPair: false }, isPending: false, error: null, refetch: vi.fn() };
    mockConnections = { data: [conn(["app_token", "bot_token"])], isPending: false, error: null, refetch: vi.fn() };
    render(<MessagingScreen />);
    const ro = screen.getByTestId("messaging-readonly");
    expect(ro.textContent).toContain("messaging:write");
    // The read-only status page renders (stubbed), not the wizard.
    expect(screen.getByTestId("status-page-stub")).toBeTruthy();
    expect(screen.queryByTestId("wizard-stub")).toBeNull();
  });

  it("partial (tokens saved but not linked) resumes at step 3", () => {
    mockConnections = { data: [conn(["app_token", "bot_token"])], isPending: false, error: null, refetch: vi.fn() };
    mockLinks = { data: [] };
    render(<MessagingScreen />);
    const wizard = screen.getByTestId("wizard-stub");
    expect(wizard.getAttribute("data-step")).toBe("3");
  });

  it("fully linked shows the status page", () => {
    mockConnections = { data: [conn(["app_token", "bot_token"])], isPending: false, error: null, refetch: vi.fn() };
    mockLinks = { data: [{ id: "link-1", orchiconUserId: "me", revokedAt: undefined }] };
    render(<MessagingScreen />);
    expect(screen.getByTestId("status-page-stub")).toBeTruthy();
    expect(screen.queryByTestId("wizard-stub")).toBeNull();
  });
});
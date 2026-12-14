// @vitest-environment jsdom
// MessagingScreen.test.tsx — AC7: loading, empty, error-with-retry, permission-denied
// (read-only) and partial (resumes at step 3) each have a named test. Plus the two
// reviewer-required regressions: StatusPage gets a WORKING onEditDefaults, and the wizard is
// NOT remounted when the first-time setup's connection appears (state like "•••• saved" and
// the team/bot ids must survive).

import { useEffect } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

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

// Stub the heavy children: the AC7 states are about WHICH one renders. The wizard stub counts
// MOUNTS so a remount (which would drop "•••• saved" and the deep-link ids) is detectable.
let wizardMounts = 0;
vi.mock("./SlackSetup", () => ({
  SlackSetup: (props: { initialStep?: number; connectionId?: string }) => {
    useEffect(() => {
      wizardMounts += 1;
    }, []);
    return (
      <div data-testid="wizard-stub" data-step={String(props.initialStep ?? "derived")} data-connection={props.connectionId} />
    );
  },
}));
let lastStatusPageProps: { onEditDefaults?: () => void } = {};
vi.mock("./StatusPage", () => ({
  StatusPage: (props: { connectionId: string; onEditDefaults?: () => void }) => {
    lastStatusPageProps = props;
    return (
      <div data-testid="status-page-stub" data-connection={props.connectionId}>
        <button type="button" onClick={() => props.onEditDefaults?.()}>
          Edit defaults
        </button>
      </div>
    );
  },
}));
vi.mock("./DefaultsForm", () => ({
  DefaultsForm: () => <div data-testid="defaults-form-stub" />,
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
  wizardMounts = 0;
  lastStatusPageProps = {};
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

describe("reviewer fixes", () => {
  it("StatusPage receives a working onEditDefaults that opens the defaults form", async () => {
    const user = userEvent.setup();
    mockConnections = { data: [conn(["app_token", "bot_token"])], isPending: false, error: null, refetch: vi.fn() };
    mockLinks = { data: [{ id: "link-1", orchiconUserId: "me", revokedAt: undefined }] };
    render(<MessagingScreen />);

    expect(screen.getByTestId("status-page-stub")).toBeTruthy();
    // The prop is a function, not undefined (the rejected build passed undefined).
    expect(typeof lastStatusPageProps.onEditDefaults).toBe("function");

    await user.click(screen.getByRole("button", { name: /edit defaults/i }));
    expect(screen.getByTestId("defaults-form-stub")).toBeTruthy();
    expect(screen.queryByTestId("status-page-stub")).toBeNull();
  });

  it("first-time setup does not remount the wizard when the connection is created", async () => {
    const user = userEvent.setup();
    const view = render(<MessagingScreen />);

    // Empty state → pick Slack: the wizard mounts once, with no connection id yet.
    await user.click(screen.getByTestId("pick-slack"));
    expect(screen.getByTestId("wizard-stub")).toBeTruthy();
    expect(screen.getByTestId("wizard-stub").getAttribute("data-connection")).toBe("");
    expect(wizardMounts).toBe(1);

    // "Save & check" creates the connection and the query invalidates: this screen
    // re-renders with slackConn set. The wizard must be UPDATED in place — a remount here is
    // what dropped "•••• saved" and the team/bot ids in the rejected build.
    mockConnections = { data: [conn(["app_token", "bot_token"])], isPending: false, error: null, refetch: vi.fn() };
    view.rerender(<MessagingScreen />);

    expect(screen.getByTestId("wizard-stub")).toBeTruthy();
    expect(wizardMounts).toBe(1); // still one mount — never unmounted/remounted
    expect(screen.getByTestId("wizard-stub").getAttribute("data-connection")).toBe("conn-1");
  });
});
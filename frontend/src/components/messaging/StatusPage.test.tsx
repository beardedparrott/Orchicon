// @vitest-environment jsdom
// StatusPage.test.tsx — AC6: the pill reflects GetConnectionStatus; Revoke and Delete require
// confirmation; a dead-lettered delivery shows Retry.

import { beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

let statusData: { state: string; lastError?: string };
const refetch = vi.fn();
const updateConnection = vi.fn();
const deleteConnection = vi.fn();
const revokeLink = vi.fn();
const retryDelivery = vi.fn();

// Fixed instant: 2026-02-14T12:00:00Z = 1771070400s.
const LINK_CREATED_AT = { seconds: BigInt(1771070400), nanos: 0 };

let linksData: {
  id: string;
  platformDisplayName: string;
  orchiconUserId: string;
  createdAt?: { seconds: bigint; nanos: number };
  revokedAt?: undefined;
}[] = [
  { id: "link-1", platformDisplayName: "alice", orchiconUserId: "me", createdAt: LINK_CREATED_AT },
];

vi.mock("@/api/messaging", () => ({
  useConnectionStatus: () => ({
    data: statusData,
    isError: false,
    error: null,
    refetch,
  }),
  useLinks: () => ({ data: linksData, isError: false, error: null }),
  useDeadLetters: () => ({
    data: [
      {
        id: "dl-1",
        kind: "reply",
        linkId: "link-1",
        platformDisplayName: "alice",
        attempts: 5,
        lastError: "channel_not_found",
      },
    ],
    isError: false,
    error: null,
  }),
  useFullsendGrants: () => ({
    data: [{ conversationId: "D123", linkId: "link-1", platformDisplayName: "alice", expiresAt: { seconds: BigInt(Math.floor(Date.now() / 1000) + 3600), nanos: 0 } }],
    isError: false,
    error: null,
  }),
  useUpdateConnection: () => ({ mutateAsync: updateConnection, isPending: false }),
  useDeleteConnection: () => ({ mutateAsync: deleteConnection, isPending: false }),
  useRevokeLink: () => ({ mutateAsync: revokeLink, isPending: false }),
  retryDelivery: (...args: unknown[]) => retryDelivery(...args),
  useRunSelfTest: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock("./SelfTestStep", () => ({
  SelfTestStep: () => <div data-testid="selftest-stub" />,
}));

import { StatusPage } from "./StatusPage";

beforeEach(() => {
  cleanup();
  vi.clearAllMocks();
  statusData = { state: "connected" };
  linksData = [
    { id: "link-1", platformDisplayName: "alice", orchiconUserId: "me", createdAt: LINK_CREATED_AT },
  ];
  // The component chains .then() on these, so they must resolve.
  deleteConnection.mockResolvedValue(undefined);
  revokeLink.mockResolvedValue(undefined);
});

function renderPage(readOnly = false) {
  return render(
    <StatusPage
      connectionId="conn-1"
      displayName="Slack — Acme"
      enabled
      readOnly={readOnly}
      onRotate={vi.fn()}
    />,
  );
}

describe("AC6 — status page", () => {
  it("the pill reflects GetConnectionStatus", () => {
    renderPage();
    const pill = screen.getByTestId("status-pill");
    expect(pill.getAttribute("data-state")).toBe("connected");
    expect(pill.textContent).toContain("Connected");
  });

  it("an error state shows the pill with the last error", () => {
    statusData = { state: "error", lastError: "token_revoked" };
    renderPage();
    const pill = screen.getByTestId("status-pill");
    expect(pill.getAttribute("data-state")).toBe("error");
    expect(screen.getByTestId("status-last-error").textContent).toContain("token_revoked");
  });

  it("the Linked accounts table shows the linked date column", async () => {
    renderPage();
    const row = await screen.findByTestId("linked-row-link-1");
    expect(row.textContent).toContain("alice");
    expect(row.textContent).toContain("me");
    const dateCell = screen.getByTestId("linked-date-link-1");
    // Compare against the same toLocaleDateString() the component uses so the assertion is
    // locale-independent.
    expect(dateCell.textContent).toBe(new Date(1771070400000).toLocaleDateString());
  });

  it("a link without createdAt shows an em dash in the date column", async () => {
    linksData = [{ id: "link-1", platformDisplayName: "alice", orchiconUserId: "me" }];
    renderPage();
    await screen.findByTestId("linked-row-link-1");
    expect(screen.getByTestId("linked-date-link-1").textContent).toBe("—");
  });

  it("Revoke requires confirmation before the RPC fires", async () => {
    const user = userEvent.setup();
    renderPage();
    expect(await screen.findByTestId("linked-row-link-1")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: /^revoke$/i }));
    // One click only arms the control — no RPC yet.
    expect(revokeLink).not.toHaveBeenCalled();
    expect(screen.getByTestId("confirm-armed")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: /confirm revoke/i }));
    await waitFor(() => expect(revokeLink).toHaveBeenCalledWith("link-1"));
  });

  it("Delete requires confirmation before the RPC fires", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(screen.getByRole("button", { name: /^delete connection$/i }));
    expect(deleteConnection).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: /confirm delete/i }));
    await waitFor(() => expect(deleteConnection).toHaveBeenCalledWith("conn-1"));
  });

  it("a dead-lettered delivery shows Retry and calls it", async () => {
    retryDelivery.mockResolvedValue({ id: "dl-1", status: "pending" });
    const user = userEvent.setup();
    renderPage();
    expect(await screen.findByTestId("dead-letter-dl-1")).toBeTruthy();
    expect(screen.getByTestId("dead-letter-dl-1").textContent).toContain("channel_not_found");

    const retry = screen.getByTestId("retry-delivery-dl-1");
    await user.click(retry);
    await waitFor(() => expect(retryDelivery).toHaveBeenCalledWith("dl-1"));
  });

  it("fullsend chips render with an until-time", async () => {
    renderPage();
    const chip = await screen.findByTestId("fullsend-chip-D123");
    expect(chip.textContent).toMatch(/on until \d{1,2}:\d{2}/);
  });

  it("read-only hides the destructive controls", () => {
    renderPage(true);
    expect(screen.queryByTestId("enable-switch")).toBeNull();
    expect(screen.queryByRole("button", { name: /^delete connection$/i })).toBeNull();
    expect(screen.queryByTestId("retry-delivery-dl-1")).toBeNull();
  });
});
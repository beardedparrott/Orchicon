// @vitest-environment jsdom
// PairingStep.test.tsx — AC3: generate code shows code + countdown; linked state switches to
// "✅ Linked as @name"; an expired code offers Regenerate.

import { beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

let pairingStatus: { data?: { state: string; platformDisplayName?: string } };
const createPairingCode = vi.fn();

vi.mock("@/api/messaging", () => ({
  useCreatePairingCode: () => ({ mutateAsync: createPairingCode, isPending: false }),
  usePairingStatus: (_codeId: string | undefined, _enabled: boolean) => ({ data: pairingStatus.data }),
}));

import { PairingStep } from "./PairingStep";

beforeEach(() => {
  cleanup();
  vi.clearAllMocks();
  pairingStatus = { data: undefined };
});

function pending(expSeconds = 300) {
  return {
    data: { state: "pending", expiresAt: { seconds: BigInt(Math.floor(Date.now() / 1000) + expSeconds), nanos: 0 } },
  };
}

describe("AC3 — pairing", () => {
  it("shows the code, countdown and deep link once generated", async () => {
    createPairingCode.mockResolvedValue({
      codeId: "code-1",
      code: "123456",
      expiresAt: { seconds: BigInt(Math.floor(Date.now() / 1000) + 300), nanos: 0 },
    });
    pairingStatus = pending();
    const user = userEvent.setup();
    render(
      <PairingStep connectionId="conn-1" teamId="T123" botUserId="UBOT" onLinked={vi.fn()} canPair />,
    );
    await user.click(screen.getByTestId("generate-code"));

    const card = await screen.findByTestId("pairing-code");
    expect(card.textContent).toContain("123456");
    // Countdown ticks from expiresAt.
    expect(screen.getByTestId("pairing-countdown").textContent).toMatch(/Expires in \d+:\d{2}/);
    // The deep link uses the team/bot ids from validation.
    const dm = screen.getByRole("link", { name: /open dm in slack/i });
    expect(dm.getAttribute("href")).toContain("team=T123");
    expect(dm.getAttribute("href")).toContain("channel=UBOT");
    // The instruction "Send /link 123456" is present (code is in a <code> element).
    const instruction = screen.getByTestId("pairing-instruction");
    expect(instruction.textContent).toContain("/link");
    expect(instruction.textContent).toContain("123456");
  });

  it("switches to ✅ Linked as @name when the status reports linked", async () => {
    createPairingCode.mockResolvedValue({
      codeId: "code-1",
      code: "654321",
      expiresAt: { seconds: BigInt(Math.floor(Date.now() / 1000) + 300), nanos: 0 },
    });
    pairingStatus = { data: { state: "pending" } };
    const onLinked = vi.fn();
    const user = userEvent.setup();
    const { rerender } = render(
      <PairingStep connectionId="conn-1" teamId="" botUserId="" onLinked={onLinked} canPair />,
    );
    await user.click(screen.getByTestId("generate-code"));
    await screen.findByTestId("pairing-code");

    pairingStatus = { data: { state: "linked", platformDisplayName: "alice" } };
    rerender(
      <PairingStep connectionId="conn-1" teamId="" botUserId="" onLinked={onLinked} canPair />,
    );
    const linked = await screen.findByTestId("pairing-linked");
    expect(linked.textContent).toContain("✅ Linked as @alice");
  });

  it("expired code offers Regenerate", async () => {
    createPairingCode.mockResolvedValue({
      codeId: "code-1",
      code: "111222",
      expiresAt: { seconds: BigInt(Math.floor(Date.now() / 1000) + 300), nanos: 0 },
    });
    pairingStatus = { data: { state: "expired" } };
    const user = userEvent.setup();
    render(
      <PairingStep connectionId="conn-1" teamId="" botUserId="" onLinked={vi.fn()} canPair />,
    );
    await user.click(screen.getByTestId("generate-code"));
    const expired = await screen.findByTestId("pairing-expired");
    expect(expired.textContent).toContain("expired");
    const regen = screen.getByRole("button", { name: /regenerate/i });
    await user.click(regen);
    await waitFor(() => expect(createPairingCode).toHaveBeenCalledTimes(2));
  });

  it("without team ids the Open DM button is hidden", async () => {
    createPairingCode.mockResolvedValue({
      codeId: "code-1",
      code: "333444",
      expiresAt: { seconds: BigInt(Math.floor(Date.now() / 1000) + 300), nanos: 0 },
    });
    pairingStatus = { data: { state: "pending" } };
    const user = userEvent.setup();
    render(
      <PairingStep connectionId="conn-1" teamId="" botUserId="" onLinked={vi.fn()} canPair />,
    );
    await user.click(screen.getByTestId("generate-code"));
    await screen.findByTestId("pairing-code");
    expect(screen.queryByRole("link", { name: /open dm in slack/i })).toBeNull();
  });
});
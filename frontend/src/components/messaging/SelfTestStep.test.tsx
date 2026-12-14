// @vitest-environment jsdom
// SelfTestStep.test.tsx — AC5: "Send test message" calls RunSelfTest with includeUserSteps=false,
// "Run full self-test" with true, and the step checklist renders durations + a failed step's detail.

import { beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

const runSelfTest = vi.fn();
const updateConnection = vi.fn();

vi.mock("@/api/messaging", () => ({
  useRunSelfTest: () => ({ mutateAsync: runSelfTest, isPending: false, isError: false, error: null }),
  useUpdateConnection: () => ({ mutateAsync: updateConnection, isPending: false }),
}));

import { SelfTestStep } from "./SelfTestStep";

function reportWithFailure() {
  return {
    ok: false,
    steps: [
      { step: "list_connections", ok: true, skipped: false, duration: { seconds: 0n, nanos: 1_200_000 } },
      { step: "auth.test", ok: false, skipped: false, detail: "invalid_auth", duration: { seconds: 0n, nanos: 5_000_000 } },
      { step: "post message (real)", ok: false, skipped: true, duration: { seconds: 0n, nanos: 0 } },
    ],
  };
}

beforeEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("AC5 — self-test", () => {
  it("Send test message calls RunSelfTest with includeUserSteps=false", async () => {
    runSelfTest.mockResolvedValue(reportWithFailure());
    const user = userEvent.setup();
    render(<SelfTestStep connectionId="conn-1" />);

    await user.click(screen.getByTestId("send-test-message"));
    await waitFor(() => expect(runSelfTest).toHaveBeenCalledTimes(1));
    expect(runSelfTest).toHaveBeenCalledWith({
      connectionId: "conn-1",
      includeUserSteps: false,
    });
  });

  it("Run full self-test calls RunSelfTest with includeUserSteps=true", async () => {
    runSelfTest.mockResolvedValue(reportWithFailure());
    const user = userEvent.setup();
    render(<SelfTestStep connectionId="conn-1" />);

    // The advanced section is a <details> — open it first.
    await user.click(screen.getByText(/advanced → automated self-test/i));
    await user.click(screen.getByTestId("run-full-self-test"));
    await waitFor(() => expect(runSelfTest).toHaveBeenCalledTimes(1));
    expect(runSelfTest).toHaveBeenCalledWith({
      connectionId: "conn-1",
      includeUserSteps: true,
    });
  });

  it("renders the step checklist with durations and the failed step's detail", async () => {
    runSelfTest.mockResolvedValue(reportWithFailure());
    const user = userEvent.setup();
    render(<SelfTestStep connectionId="conn-1" />);

    await user.click(screen.getByTestId("send-test-message"));
    const list = await screen.findByTestId("selftest-report");
    expect(list.textContent).toContain("list_connections");
    expect(list.textContent).toContain("auth.test");
    expect(list.textContent).toContain("post message (real)");
    // Durations are shown for non-skipped steps.
    expect(list.textContent).toMatch(/list_connections[\s\S]*ms|list_connections[\s\S]*s/);
    // The failed step shows its plain detail.
    expect(screen.getByTestId("selftest-detail-auth.test").textContent).toContain("invalid_auth");
    // The skipped step is marked, not failed.
    expect(screen.getByTestId("selftest-step-post message (real)").textContent).toContain("–");
  });

  it("the user-token field validates the xoxp- prefix inline", async () => {
    const user = userEvent.setup();
    render(<SelfTestStep connectionId="conn-1" />);
    await user.click(screen.getByText(/advanced → automated self-test/i));
    const input = screen.getByLabelText(/test-user token/i);
    await user.type(input, "xoxb-not-a-user-token");
    await waitFor(() => expect(screen.getByTestId("test-user-token-error")).toBeTruthy());
    expect(screen.getByTestId("test-user-token-error").textContent).toContain("user token");
  });
});
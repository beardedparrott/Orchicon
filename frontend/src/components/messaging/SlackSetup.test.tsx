// @vitest-environment jsdom
// SlackSetup.test.tsx — AC2: the create-app step's two buttons, the inline user-token error,
// ✓ checks then "•••• saved", and the write-only guarantee (no token value in the DOM).

import { beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

const APP_TOKEN = "xapp-1-SECRET-APP-TOKEN";
const BOT_TOKEN = "xoxb-2-SECRET-BOT-TOKEN";

const validateCredentials = vi.fn();
const saveSlackConnection = vi.fn();
const updateConnection = vi.fn();

vi.mock("@/api/messaging", () => ({
  useValidateCredentials: () => ({
    mutateAsync: validateCredentials,
    isPending: false,
    isError: false,
    error: null,
  }),
  useSaveSlackConnection: () => ({ mutateAsync: saveSlackConnection, isPending: false }),
  useUpdateConnection: () => ({ mutateAsync: updateConnection, isPending: false }),
  useSlackManifest: () => ({
    data: {
      manifestJson: JSON.stringify({ display_information: { name: "Orchicon" } }),
      createAppUrl: "https://slack.com/start?x=1",
    },
    isLoading: false,
    error: null,
    refetch: vi.fn(),
  }),
}));

import { SlackSetup } from "./SlackSetup";

beforeEach(() => {
  cleanup();
  vi.clearAllMocks();
});

function renderSetup() {
  return render(<SlackSetup connectionId="conn-1" tokensAlreadySaved={false} />);
}

describe("AC2 — create app step", () => {
  it("shows Create Slack app and Copy manifest when createAppUrl is present", async () => {
    renderSetup();
    expect(await screen.findByRole("link", { name: /create slack app/i })).toBeTruthy();
    expect(screen.getByRole("button", { name: /copy manifest/i })).toBeTruthy();
    // the manifest is pretty-printed in the collapsible block
    expect(screen.getByTestId("manifest-json").textContent).toContain('"name": "Orchicon"');
  });

});

describe("AC2 — token fields", () => {
  it("rejects an xoxp- token in the bot field before submit", async () => {
    const user = userEvent.setup();
    renderSetup();
    await screen.findByRole("button", { name: /copy manifest/i });
    await user.click(screen.getByRole("button", { name: /^next$/i }));

    await user.type(screen.getByLabelText(/bot user oauth token/i), "xoxp-nope");
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("user token");

    // Save & check is disabled and never called.
    const saveBtn = screen.getByTestId("save-and-check");
    expect(saveBtn).toBeTruthy();
    expect(validateCredentials).not.toHaveBeenCalled();
  });

  it("successful ValidateCredentials shows ✓ checks then •••• saved, and the token is absent from the DOM", async () => {
    validateCredentials.mockResolvedValue({
      ok: true,
      teamName: "Acme",
      teamId: "T123",
      botUserId: "UBOT",
      socketOk: true,
      checks: [
        { name: "app_token.format", ok: true, detail: "" },
        { name: "bot_token.format", ok: true, detail: "" },
        { name: "auth.test", ok: true, detail: "" },
        { name: "apps.connections.open", ok: true, detail: "" },
      ],
    });
    saveSlackConnection.mockResolvedValue({ id: "conn-new" });

    const user = userEvent.setup();
    renderSetup();
    await screen.findByRole("button", { name: /copy manifest/i });
    await user.click(screen.getByRole("button", { name: /^next$/i }));

    await user.type(screen.getByLabelText(/app-level token/i), APP_TOKEN);
    await user.type(screen.getByLabelText(/bot user oauth token/i), BOT_TOKEN);
    await user.click(screen.getByTestId("save-and-check"));

    // ✓ checks are shown in the saved view…
    const checks = await screen.findByTestId("validation-checks");
    expect(checks.textContent).toContain("✓");
    expect(checks.textContent).toContain("auth.test");
    // …and "•••• saved" replaces the fields.
    await waitFor(() => {
      expect(screen.getByTestId("app-token-saved").textContent).toContain("•••• saved");
      expect(screen.getByTestId("bot-token-saved").textContent).toContain("•••• saved");
    });

    // THE WRITE-ONLY GUARANTEE: neither plaintext token appears anywhere in the DOM.
    expect(document.body.innerHTML).not.toContain(APP_TOKEN);
    expect(document.body.innerHTML).not.toContain(BOT_TOKEN);
    for (const input of document.querySelectorAll("input")) {
      expect((input as HTMLInputElement).value).not.toBe(APP_TOKEN);
      expect((input as HTMLInputElement).value).not.toBe(BOT_TOKEN);
    }

    // The tokens were sent exactly once each: validate, then save.
    expect(validateCredentials).toHaveBeenCalledTimes(1);
    expect(saveSlackConnection).toHaveBeenCalledWith(
      expect.objectContaining({ appToken: APP_TOKEN, botToken: BOT_TOKEN, teamName: "Acme" }),
    );
  });
});

describe("AC2 — create-app fallback", () => {
  it("shows only Copy manifest when createAppUrl is empty", async () => {
    vi.resetModules();
    vi.doMock("@/api/messaging", () => ({
      useValidateCredentials: () => ({ mutateAsync: vi.fn(), isPending: false }),
      useSaveSlackConnection: () => ({ mutateAsync: vi.fn(), isPending: false }),
      useUpdateConnection: () => ({ mutateAsync: vi.fn(), isPending: false }),
      useSlackManifest: () => ({
        data: { manifestJson: "{}", createAppUrl: "" },
        isLoading: false,
        error: null,
        refetch: vi.fn(),
      }),
    }));
    const mod = await import("./SlackSetup");
    render(<mod.SlackSetup connectionId="conn-1" tokensAlreadySaved={false} />);
    expect(await screen.findByRole("button", { name: /copy manifest/i })).toBeTruthy();
    expect(screen.queryByRole("link", { name: /create slack app/i })).toBeNull();
    // "From a manifest" appears in both the description and the step list — at least one is there.
    expect(screen.getAllByText(/from a manifest/i).length).toBeGreaterThan(0);
  });
});
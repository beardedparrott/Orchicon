// @vitest-environment jsdom
// DefaultsForm.test.tsx — AC4: ModelPicker drives default model + favourites; saving calls
// UpdateLink with project, mode, model, favourites, alert prefs, quiet hours (IANA tz) and
// fullsend TTL in ONE request.

import { beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

const updateLink = vi.fn();

vi.mock("@/api/messaging", () => ({
  useUpdateLink: () => ({ mutate: updateLink, isPending: false }),
}));

vi.mock("@/api/projects", () => ({
  useListProjects: () => ({ data: [{ id: "proj-1", name: "My Project", is_active: true }] }),
}));

// ModelPicker itself is exercised by its own suite; here we stub it to the minimal surface the
// form needs (value/onChange) and assert the form CALLS it for both fields (D9: no second
// favourites list).
vi.mock("@/components/ModelPicker", () => ({
  ModelPicker: ({ value, onChange }: { value: string; onChange: (v: string) => void }) => (
    <div>
      <button type="button" data-testid={`modelpicker-${value || "empty"}`} onClick={() => onChange("anthropic/claude-haiku-4-5")}>
        pick
      </button>
    </div>
  ),
}));

import { DefaultsForm } from "./DefaultsForm";
import type { MessagingLink } from "@/api/gen/orchicon/api/v1/messaging_pb";

function link(): MessagingLink {
  return {
    id: "link-1",
    tenantId: "tnt",
    connectionId: "conn-1",
    platformUserId: "U1",
    orchiconUserId: "me",
    platformDisplayName: "alice",
    revokedAt: undefined,
  } as unknown as MessagingLink;
}

beforeEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("AC4 — defaults", () => {
  it("renders ModelPicker for default model and favourites", () => {
    render(<DefaultsForm link={link()} />);
    // At least two ModelPicker instances (default model + favourites picker).
    const pickers = screen.getAllByRole("button", { name: /pick/i });
    expect(pickers.length).toBeGreaterThanOrEqual(2);
  });

  it("saving calls UpdateLink with the full payload", async () => {
    const user = userEvent.setup();
    const onSaved = vi.fn();
    render(<DefaultsForm link={link()} onSaved={onSaved} />);

    // Pick the default model (first picker).
    await user.click(screen.getAllByRole("button", { name: /pick/i })[0]!);
    // Add a favourite (second picker).
    await user.click(screen.getAllByRole("button", { name: /pick/i })[1]!);
    // Mode segmented control.
    await user.click(screen.getByRole("radio", { name: /iteration/i }));
    // Project select.
    const select = screen.getByLabelText(/default project/i) as HTMLSelectElement;
    await user.selectOptions(select, "proj-1");
    // Alert preset: Everything.
    await user.click(screen.getByRole("radio", { name: /everything/i }));
    // Quiet hours: the timezone defaults to the browser IANA zone.
    const tz = screen.getByLabelText(/timezone/i) as HTMLInputElement;
    expect(tz.value).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone);
    // Fullsend TTL select.
    const ttl = screen.getByLabelText(/fullsend time limit/i) as HTMLSelectElement;
    await user.selectOptions(ttl, "14400");

    await user.click(screen.getByTestId("save-defaults"));

    await waitFor(() => expect(updateLink).toHaveBeenCalledTimes(1));
    const payload = updateLink.mock.calls[0]![0];
    expect(payload.id).toBe("link-1");
    expect(payload.defaultProjectId).toBe("proj-1");
    expect(payload.defaultMode).toBe("iteration");
    expect(payload.defaultModelRef).toBe("anthropic/claude-haiku-4-5");
    expect(payload.favouriteModelRefs).toEqual(["anthropic/claude-haiku-4-5"]);
    // Alert prefs are the wire JSON shape.
    const prefs = JSON.parse(payload.alertPrefsJson);
    expect(prefs.preset).toBe("everything");
    expect(prefs).toHaveProperty("classes");
    expect(prefs).toHaveProperty("reply_footer");
    // Quiet hours carry an IANA zone.
    expect(typeof payload.quietHours.tz).toBe("string");
    expect(payload.quietHours.tz.length).toBeGreaterThan(0);
    // Fullsend TTL: 4 hours.
    expect(payload.fullsendTtlSeconds).toBe(14400);
    expect(onSaved).not.toHaveBeenCalled();
  });

  it("read-only mode disables every control", () => {
    render(<DefaultsForm link={link()} readOnly />);
    expect((screen.getByLabelText(/default project/i) as HTMLSelectElement).disabled).toBe(true);
    expect((screen.getByTestId("save-defaults") as HTMLButtonElement).disabled).toBe(true);
  });
});
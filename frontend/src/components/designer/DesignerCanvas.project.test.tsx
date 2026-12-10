// @vitest-environment jsdom
// DesignerCanvas — a save must use the ASSET's project id.
//
// The unit test on planSave proves the guard; this proves the WIRING uses it, which is
// the half that actually broke. The canvas is mounted with an asset from project A while
// the component's projectId prop says project B — exactly the state the file rail
// produces when the operator browses a different project.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";

const writeSpy = vi.fn(async () => ({ path: "x" }) as never);

vi.mock("@/api/projectFiles", () => ({
  useReadProjectFile: () => ({
    isLoading: false,
    error: null,
    data: { path: "a.svg", content: new TextEncoder().encode("<svg/>"), isBinary: false, truncated: false },
  }),
  useWriteProjectFile: () => ({ isPending: false, mutateAsync: writeSpy }),
  fetchProjectMediaBytes: vi.fn(async () => new Uint8Array(0)),
  fetchMediaSrcBytes: vi.fn(async () => new Uint8Array(0)),
}));

import { DesignerCanvas } from "./DesignerCanvas";

beforeEach(() => {
  localStorage.clear();
  writeSpy.mockClear();
});
afterEach(cleanup);

function renderCanvas() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false } },
  });
  return render(
    // The asset is project A; the prop says project B.
    <DesignerCanvas
      asset={{ source: "project", projectId: "project-A", path: "art/hero.svg" }}
      projectId="project-B"
    />,
    {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    },
  );
}

describe("DesignerCanvas — a save targets the asset's project", () => {
  it("writes to the ASSET's project id, not the prop's", async () => {
    renderCanvas();
    await waitFor(() => expect(screen.queryByTestId("designer-canvas")).not.toBeNull());

    fireEvent.change(screen.getByTestId("designer-svg-source"), { target: { value: "<svg/>" } });
    fireEvent.click(screen.getByTestId("designer-save"));

    await waitFor(() => expect(writeSpy).toHaveBeenCalledTimes(1));
    const [input] = writeSpy.mock.calls[0] as unknown as [{ id: string; path: string }];
    // THE ASSERTION THAT MATTERS. `project-B` is what the server refused.
    expect(input.id).toBe("project-A");
    expect(input.path).toBe("art/hero.svg");
  });

  it("writes a draft to the sibling path in the same project", async () => {
    renderCanvas();
    await waitFor(() => expect(screen.queryByTestId("designer-canvas")).not.toBeNull());

    fireEvent.change(screen.getByTestId("designer-svg-source"), { target: { value: "<svg/>" } });
    fireEvent.click(screen.getByTestId("designer-save-draft"));

    await waitFor(() => expect(writeSpy).toHaveBeenCalledTimes(1));
    const [input] = writeSpy.mock.calls[0] as unknown as [{ id: string; path: string }];
    expect(input.id).toBe("project-A");
    // The draft is a SIBLING of the original, never the original itself.
    expect(input.path).toBe("art/hero.draft.svg");
  });

  it("shows both save actions", async () => {
    renderCanvas();
    await waitFor(() => expect(screen.queryByTestId("designer-canvas")).not.toBeNull());
    expect(screen.queryByTestId("designer-save")).not.toBeNull();
    expect(screen.queryByTestId("designer-save-draft")).not.toBeNull();
  });
});

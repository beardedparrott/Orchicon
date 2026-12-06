// @vitest-environment jsdom
// DesignerCanvas.draft.test.tsx — the auto-save contract at the surface.
//
// THE CONTRACT, in the order an operator lives it:
//   1. an edit produces a draft in localStorage and NEVER a WriteProjectFile call;
//   2. reopening the file restores that draft, badged "Draft (unsaved)";
//   3. "Discard Draft" clears storage and shows the file as it is on disk;
//   4. Save is the only action that writes, and it clears the draft afterwards;
//   5. switching files flushes the file you left.
//
// WHY THE API IS MOCKED: `useReadProjectFile`/`useWriteProjectFile` are TanStack mutations over a
// Connect client. Stubbing the module (rather than standing up a server) makes "the file was NOT
// written" an assertion on a spy instead of an assertion on absence of network noise — and the
// negative assertion is the whole point of the feature.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";

vi.mock("@/api/projectFiles", () => ({
  useReadProjectFile: (_id: string, path: string) => ({
    isLoading: false,
    error: null,
    data: {
      path,
      content: new TextEncoder().encode(DISK_SVG),
      isBinary: false,
      truncated: false,
    },
  }),
  useWriteProjectFile: () => ({
    isPending: false,
    mutateAsync: writeSpy,
  }),
  fetchProjectMediaBytes: vi.fn(async () => new Uint8Array(0)),
  // A URL asset arrives as BYTES, so this must actually decode or the canvas stays "loading"
  // and the test below never reaches an editor to edit.
  fetchMediaSrcBytes: vi.fn(async (src: string) => {
    const m = /^data:([^;]+);base64,(.*)$/.exec(src);
    return m ? Uint8Array.from(atob(m[2]!), (c) => c.charCodeAt(0)) : new Uint8Array(0);
  }),
}));

import { DesignerCanvas } from "./DesignerCanvas";
import { draftKey } from "./designerDraft";
import type { DesignerAsset } from "@/lib/designer/asset";

/** writeSpy — the ONLY WriteProjectFile caller; every test asserts on it. */
// Typed loosely on purpose: the canvas only awaits mutateAsync, and the test asserts on the ARGS.
// A typed `vi.fn<(input: WriteInput) => Promise<unknown>>()` would repeat the generated shape here
// and drift from it silently.
const writeSpy = vi.fn(async () => ({ ok: true }) as never);

const DISK_SVG = `<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64"><circle r="8"/></svg>`;
const EDITED_SVG = `<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64"><rect width="64" height="64"/></svg>`;

const svgAsset = (path = "art/hero.svg"): DesignerAsset => ({
  source: "project",
  projectId: "p1",
  path,
});

beforeEach(() => {
  localStorage.clear();
  writeSpy.mockClear();
  vi.useFakeTimers({ shouldAdvanceTime: true });
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

function renderCanvas(asset: DesignerAsset | null) {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: 0, staleTime: 0, refetchOnWindowFocus: false },
      mutations: { retry: false },
    },
  });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
  return render(<DesignerCanvas asset={asset} projectId="p1" />, { wrapper });
}

/** editSvg — type into the source pane the way an operator does. */
function editSvg(value: string) {
  fireEvent.change(screen.getByTestId("designer-svg-source"), {
    target: { value },
  });
}

/** advance — let the 500 ms debounce fire. */
function advance(ms = 600) {
  vi.advanceTimersByTime(ms);
}

describe("DesignerCanvas — an edit auto-saves to a draft, never to the file", () => {
  it("writes the draft to localStorage and NOT to project_dir", async () => {
    renderCanvas(svgAsset());
    await waitFor(() => expect(screen.queryByTestId("designer-canvas")).not.toBeNull());

    editSvg(EDITED_SVG);
    expect(screen.getByTestId("designer-draft-badge").textContent).toBe("Draft (unsaved)");

    // Before the debounce elapses nothing is written — one write per burst, not per keystroke.
    expect(localStorage.getItem(draftKey("p1", "art/hero.svg"))).toBeNull();

    advance();
    const raw = localStorage.getItem(draftKey("p1", "art/hero.svg"));
    expect(raw).not.toBeNull();
    expect(JSON.parse(raw!)).toMatchObject({ v: 1, kind: "text", text: EDITED_SVG });

    // THE ASSERTION THAT DEFINES THE FEATURE: the operator's file is untouched.
    expect(writeSpy).not.toHaveBeenCalled();
  });

  it("restores the draft with the badge when the file is reopened", async () => {
    localStorage.setItem(
      draftKey("p1", "art/hero.svg"),
      JSON.stringify({ v: 1, kind: "text", text: EDITED_SVG, savedAt: 1 }),
    );

    renderCanvas(svgAsset());
    await waitFor(() => expect(screen.queryByTestId("designer-canvas")).not.toBeNull());

    // The DRAFT wins over the bytes on disk — that is the entire point of restoring.
    expect((screen.getByTestId("designer-svg-source") as HTMLTextAreaElement).value).toBe(EDITED_SVG);
    expect(screen.getByTestId("designer-draft-badge").textContent).toBe("Draft (unsaved)");
    expect(screen.getByTestId("designer-discard-draft")).toBeTruthy();
    expect(writeSpy).not.toHaveBeenCalled();
  });

  it("shows no badge for a file with no draft", async () => {
    renderCanvas(svgAsset());
    await waitFor(() => expect(screen.queryByTestId("designer-canvas")).not.toBeNull());
    expect(screen.queryByTestId("designer-draft-badge")).toBeNull();
    expect(screen.queryByTestId("designer-discard-draft")).toBeNull();
  });

  it("Discard Draft clears the draft and shows the file as it is on disk", async () => {
    renderCanvas(svgAsset());
    await waitFor(() => expect(screen.queryByTestId("designer-canvas")).not.toBeNull());
    editSvg(EDITED_SVG);
    advance();
    expect(localStorage.getItem(draftKey("p1", "art/hero.svg"))).not.toBeNull();

    fireEvent.click(screen.getByTestId("designer-discard-draft"));

    expect(localStorage.getItem(draftKey("p1", "art/hero.svg"))).toBeNull();
    expect(screen.queryByTestId("designer-draft-badge")).toBeNull();
    await waitFor(() =>
      expect((screen.getByTestId("designer-svg-source") as HTMLTextAreaElement).value).toBe(DISK_SVG),
    );
    expect(writeSpy).not.toHaveBeenCalled();
  });

  it("Save writes the file once and clears the draft", async () => {
    renderCanvas(svgAsset());
    await waitFor(() => expect(screen.queryByTestId("designer-canvas")).not.toBeNull());
    editSvg(EDITED_SVG);
    advance();

    fireEvent.click(screen.getByTestId("designer-save"));
    await waitFor(() => expect(writeSpy).toHaveBeenCalledTimes(1));

    // The write went to the asset's own path — a draft must never create `hero-1.svg`.
    // The first argument is the WriteProjectFile input; the spy is untyped (see its declaration),
    // so the call tuple reads as `unknown[]` and only the object shape is asserted.
    const [input] = writeSpy.mock.calls[0] as unknown as [
      { id?: string; path?: string },
    ];
    expect(input).toMatchObject({ id: "p1", path: "art/hero.svg" });
    expect(localStorage.getItem(draftKey("p1", "art/hero.svg"))).toBeNull();
    expect(screen.queryByTestId("designer-draft-badge")).toBeNull();
  });

  it("flushes the previous file's edit when the operator switches files", async () => {
    const first = renderCanvas(svgAsset("art/a.svg"));
    await waitFor(() => expect(screen.queryByTestId("designer-canvas")).not.toBeNull());
    editSvg(EDITED_SVG);

    // Switch WITHOUT letting the debounce fire: leaving mid-edit is exactly when a draft is lost.
    const second = { ...svgAsset("art/b.svg") };
    first.unmount();
    // Unmounting the canvas is a "switching away" too.
    await waitFor(() =>
      expect(localStorage.getItem(draftKey("p1", "art/a.svg"))).not.toBeNull(),
    );

    // And the second file opens clean, with no badge of its own.
    renderCanvas(second);
    await waitFor(() => expect(screen.queryByTestId("designer-canvas")).not.toBeNull());
    expect((screen.getByTestId("designer-svg-source") as HTMLTextAreaElement).value).toBe(DISK_SVG);
    expect(screen.queryByTestId("designer-draft-badge")).toBeNull();
  });

  it("flushes the previous file under its own key when switching asset props in place", async () => {
    const view = renderCanvas(svgAsset("art/a.svg"));
    await waitFor(() => expect(screen.queryByTestId("designer-canvas")).not.toBeNull());
    editSvg(EDITED_SVG);

    // Switch asset prop without unmounting: the incoming asset must not inherit an empty draft.
    view.rerender(<DesignerCanvas asset={svgAsset("art/b.svg")} projectId="p1" />);
    await waitFor(() =>
      expect(screen.getByTestId("designer-asset-path").textContent).toBe("art/b.svg"),
    );

    expect(JSON.parse(localStorage.getItem(draftKey("p1", "art/a.svg")) ?? "null")).toMatchObject({
      kind: "text",
      text: EDITED_SVG,
    });
    expect(localStorage.getItem(draftKey("p1", "art/b.svg"))).toBeNull();
    expect(screen.queryByTestId("designer-draft-badge")).toBeNull();
    expect((screen.getByTestId("designer-svg-source") as HTMLTextAreaElement).value).toBe(DISK_SVG);
  });

  it("writes a draft on pagehide, so closing the tab keeps the edit", async () => {
    renderCanvas(svgAsset());
    await waitFor(() => expect(screen.queryByTestId("designer-canvas")).not.toBeNull());
    editSvg(EDITED_SVG);

    fireEvent(window, new Event("pagehide"));
    expect(JSON.parse(localStorage.getItem(draftKey("p1", "art/hero.svg")) ?? "null")).toMatchObject({
      kind: "text",
      text: EDITED_SVG,
    });
    expect(writeSpy).not.toHaveBeenCalled();
  });

  it("keeps a chat attachment (URL asset) free of drafts — it has no path to file under", async () => {
    cleanup();
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    );
    const src = `data:image/svg+xml;base64,${btoa(EDITED_SVG)}`;
    render(
      <DesignerCanvas
        asset={{ source: "url", src, name: "hero.svg", mimeType: "image/svg+xml" }}
        projectId="p1"
      />,
      { wrapper },
    );
    await waitFor(() => expect(screen.queryByTestId("designer-canvas")).not.toBeNull());

    editSvg(EDITED_SVG);
    advance();
    // No project path ⇒ no draft key. The attachment is not the operator's file.
    expect(localStorage.length).toBe(0);
    expect(writeSpy).not.toHaveBeenCalled();
  });
});
// @vitest-environment jsdom
// DesignerCanvas.urlAsset.test.tsx — what the OPERATOR sees when a chat attachment or
// an MCP/tool image block is opened in the Designer.
//
// This is the surface-level companion to useDesignerAsset.test.tsx. The hook test
// proves the bytes become text; this one proves that text reaches the surface QA
// saw empty: the SVG source pane and the sandboxed HTML preview. QA's report was
// "opens blank (empty editor, broken preview)", and only an assertion on the
// RENDERED editor can close that report — `status: ready` cannot.
//
// jsdom has no 2D canvas, so the pixel surface is not asserted here; text assets
// need no canvas, which is why they are exactly the right surface for this file.

import { afterEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";

import { DesignerCanvas } from "./DesignerCanvas";

afterEach(cleanup);
afterEach(() => {
  vi.unstubAllGlobals();
});

const SVG = `<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64"><circle cx="32" cy="32" r="18" fill="#38bdf8"/></svg>`;
const HTML = `<!doctype html><html><body><h1>Hero</h1><p>landing page</p></body></html>`;

function dataUri(mime: string, text: string): string {
  return `data:${mime};base64,${btoa(text)}`;
}

function renderCanvas(ui: ReactNode) {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: 0, staleTime: 0, refetchOnWindowFocus: false },
      mutations: { retry: false },
    },
  });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
  return render(ui, { wrapper });
}

describe("DesignerCanvas — a URL asset opens with its content", () => {
  it("fills the SVG source pane and the preview from a data: attachment", async () => {
    renderCanvas(
      <DesignerCanvas
        asset={{ source: "url", src: dataUri("image/svg+xml", SVG), name: "hero.svg", mimeType: "image/svg+xml" }}
        projectId="p1"
      />,
    );

    await waitFor(() => expect(screen.queryByTestId("designer-canvas")).not.toBeNull());
    expect(screen.getByTestId("designer-canvas").getAttribute("data-kind")).toBe("svg");
    expect(screen.getByTestId("designer-asset-name").textContent).toContain("hero.svg");

    // THE REGRESSION, at the surface: the editor was empty and the preview broken.
    const pane = screen.getByTestId("designer-svg-source") as HTMLTextAreaElement;
    expect(pane.value).toBe(SVG);

    // The preview is an INLINE render, not a data: URL image: interactive editing needs
    // real DOM elements to hit-test and to draw handles on. So the assertion is on the
    // shape actually being in the live document, with its geometry intact.
    const canvas = screen.getByTestId("designer-svg-canvas");
    const circle = canvas.querySelector("circle");
    expect(circle).not.toBeNull();
    expect(circle?.getAttribute("fill")).toBe("#38bdf8");
    expect(circle?.getAttribute("r")).toBe("18");
    // The interactive surface is present too: a canvas you cannot pick a shape from is
    // the read-only preview this replaced.
    expect(screen.getByTestId("designer-svg-tool-select")).toBeTruthy();
  });

  it("fills the HTML editor and previews the page in a sandboxed iframe", async () => {
    renderCanvas(
      <DesignerCanvas
        asset={{ source: "url", src: dataUri("text/html", HTML), name: "index.html", mimeType: "text/html" }}
        projectId="p1"
      />,
    );

    await waitFor(() => expect(screen.queryByTestId("designer-canvas")).not.toBeNull());
    expect(screen.getByTestId("designer-canvas").getAttribute("data-kind")).toBe("html");

    const pane = screen.getByTestId("designer-html-source") as HTMLTextAreaElement;
    expect(pane.value).toBe(HTML);

    // AC2's sandbox contract holds for the URL path too, not just the project path.
    const frame = screen.getByTestId("designer-html-preview") as HTMLIFrameElement;
    expect(frame.getAttribute("sandbox")).toBe("allow-scripts");
    expect(frame.getAttribute("sandbox")).not.toContain("allow-same-origin");
  });

  it("does not feed a text asset to the pixel loader (which would blank the canvas)", async () => {
    // loadDoc throws on SVG source, and the catch fell back to a blank 32x32 sprite.
    // Asserting the surface stayed the SVG one catches that regression directly.
    renderCanvas(
      <DesignerCanvas
        asset={{ source: "url", src: dataUri("image/svg+xml", SVG), name: "hero.svg", mimeType: "image/svg+xml" }}
        projectId="p1"
      />,
    );

    await waitFor(() => expect(screen.getByTestId("designer-canvas")).toBeTruthy());
    expect(screen.queryByTestId("pixel-editor")).toBeNull();
    expect(screen.getByTestId("designer-svg-source")).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("keeps Save-as available so a chat asset still has a project destination", async () => {
    renderCanvas(
      <DesignerCanvas
        asset={{ source: "url", src: dataUri("image/svg+xml", SVG), name: "hero.svg", mimeType: "image/svg+xml" }}
        projectId="p1"
      />,
    );

    await waitFor(() => expect(screen.getByTestId("designer-save-as")).toBeTruthy());
    screen.getByTestId("designer-save-as").click();
    await waitFor(() =>
      expect(screen.getByTestId("designer-save-as-input")).toBeTruthy(),
    );
    // AC3: the note box is reachable from a URL asset too — it is the loop that
    // lets the operator iterate on a chat attachment.
    expect(
      (screen.getByTestId("designer-note-button") as HTMLButtonElement).textContent,
    ).toMatch(/note/i);
  });
});
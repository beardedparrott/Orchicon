// @vitest-environment jsdom
// DesignerCanvas — a LARGE raster must render, not be refused.
//
// THE BUG THIS PINS. The bitmap surface was added and wired, and the operator still
// saw "this image is 2208x1800, larger than the pixel editor's 512x512 limit".
// Because the pixel parse effect (loadDoc) still ran for EVERY pixel-kind asset: for
// an oversized image it rejects with exactly that message, the rejection set
// docError, and docError gates BOTH surfaces. So the canvas drew the error card while
// the bitmap surface — which never needed a SpriteDoc — was never reached.
//
// The lesson is in the assertion, not the prose: a test that only mounts the bitmap
// surface in isolation passes while the real route stays broken. This one mounts the
// real DesignerCanvas with an oversized asset and asserts what an operator sees.

import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";

// A 2208x1800 payload: the operator's real file shape.
const W = 2208;
const H = 1800;

vi.mock("@/api/projectFiles", () => ({
  useReadProjectFile: () => ({ isLoading: false, error: null, data: undefined }),
  useWriteProjectFile: () => ({ isPending: false, mutateAsync: vi.fn() }),
  // The media endpoint hands back the real bytes; a valid PNG header is enough for
  // the mock, because the DECODER is stubbed below.
  fetchProjectMediaBytes: vi.fn(async () => new Uint8Array([0x89, 0x50, 0x4e, 0x47])),
  fetchMediaSrcBytes: vi.fn(async () => new Uint8Array(0)),
}));

// Stub the DOM decoder: jsdom has no <img> decode and no 2D canvas, so the real one
// cannot run here. The point of this test is the ROUTING, not the codec.
vi.mock("@/lib/designer/bitmap/decode", () => ({
  decodeRaster: vi.fn(async () => ({
    width: W,
    height: H,
    imageData: { data: new Uint8ClampedArray(4), width: W, height: H } as ImageData,
  })),
}));

// jsdom has no 2D context; give the surfaces enough to construct without painting.
beforeAll(() => {
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  (HTMLCanvasElement.prototype as any).getContext = function () {
    return {
      canvas: this,
      clearRect: () => {},
      drawImage: () => {},
      putImageData: () => {},
      getImageData: () => ({ data: new Uint8ClampedArray(4) }),
      save: () => {},
      restore: () => {},
      scale: () => {},
      fillRect: () => {},
      set globalAlpha(_v: number) {},
      set globalCompositeOperation(_v: string) {},
      set imageSmoothingEnabled(_v: boolean) {},
    };
  };
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  (HTMLCanvasElement.prototype as any).toBlob = function (cb: (b: unknown) => void) {
    cb(new Blob([new Uint8Array(1)]));
  };
});

afterEach(cleanup);

function renderCanvas(ui: ReactNode) {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: 0, staleTime: 0, refetchOnWindowFocus: false },
      mutations: { retry: false },
    },
  });
  return render(ui, {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    ),
  });
}

// Imported AFTER the mocks so the stubs are in place.
import { DesignerCanvas } from "./DesignerCanvas";

describe("DesignerCanvas — an oversized raster opens in the bitmap surface", () => {
  it("does NOT show the pixel editor's 512px refusal", async () => {
    renderCanvas(
      <DesignerCanvas
        asset={{ source: "project", projectId: "p1", path: "art/landscape_preview.png" }}
        projectId="p1"
      />,
    );

    // THE ASSERTION THE OPERATOR CARES ABOUT: no error card.
    await waitFor(() => expect(screen.queryByTestId("bitmap-surface")).not.toBeNull());
    expect(screen.queryByTestId("designer-doc-error")).toBeNull();
    expect(screen.queryByTestId("designer-error")).toBeNull();
    // And specifically NOT the message they reported.
    expect(document.body.textContent).not.toContain("512×512 limit");
  });

  it("renders the viewport with the document's true dimensions", async () => {
    renderCanvas(
      <DesignerCanvas
        asset={{ source: "project", projectId: "p1", path: "art/landscape_preview.png" }}
        projectId="p1"
      />,
    );
    await waitFor(() => expect(screen.queryByTestId("bitmap-viewport")).not.toBeNull());
    // Proof nothing was downscaled on the way in.
    await waitFor(() =>
      expect(screen.getByTestId("bitmap-dimensions").textContent).toContain(`${W} × ${H}`),
    );
  });

  it("offers the pixel editor as an explicit toggle, not the default", async () => {
    renderCanvas(
      <DesignerCanvas
        asset={{ source: "project", projectId: "p1", path: "art/landscape_preview.png" }}
        projectId="p1"
      />,
    );
    await waitFor(() => expect(screen.queryByTestId("bitmap-surface")).not.toBeNull());
    expect(screen.queryByTestId("bitmap-switch-to-pixel")).not.toBeNull();
    // The pixel editor itself must NOT be mounted on the default route.
    expect(screen.queryByTestId("pixel-editor")).toBeNull();
  });
});

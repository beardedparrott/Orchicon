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

import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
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

// jsdom does not implement ImageData, and PixelEditor constructs one in its paint
// effect. A minimal stand-in is enough: these tests assert ROUTING, not pixels.
beforeAll(() => {
  if (typeof (globalThis as { ImageData?: unknown }).ImageData === "undefined") {
    class FakeImageData {
      data: Uint8ClampedArray;
      width: number;
      height: number;
      constructor(data: Uint8ClampedArray, width: number, height: number) {
        this.data = data;
        this.width = width;
        this.height = height;
      }
    }
    (globalThis as { ImageData?: unknown }).ImageData = FakeImageData;
  }
});

// jsdom has no 2D context; give the surfaces enough to construct without painting.
beforeAll(() => {
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  (HTMLCanvasElement.prototype as any).getContext = function () {
    // A no-op 2D context: enough surface area for PixelEditor and BitmapViewport to
    // mount and run their effects. Nothing is asserted about pixels.
    return {
      canvas: this,
      clearRect: () => {},
      drawImage: () => {},
      putImageData: () => {},
      getImageData: () => ({ data: new Uint8ClampedArray(4), width: 1, height: 1 }),
      save: () => {},
      restore: () => {},
      scale: () => {},
      translate: () => {},
      fillRect: () => {},
      strokeRect: () => {},
      beginPath: () => {},
      moveTo: () => {},
      lineTo: () => {},
      closePath: () => {},
      stroke: () => {},
      fill: () => {},
      arc: () => {},
      setLineDash: () => {},
      measureText: () => ({ width: 0 }),
      fillText: () => {},
      createImageData: (w: number, h: number) => ({ data: new Uint8ClampedArray(w * h * 4), width: w, height: h }),
      set globalAlpha(_v: number) {},
      set globalCompositeOperation(_v: string) {},
      set imageSmoothingEnabled(_v: boolean) {},
      set strokeStyle(_v: string) {},
      set fillStyle(_v: string) {},
      set lineWidth(_v: number) {},
      set font(_v: string) {},
    };
  };
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  (HTMLCanvasElement.prototype as any).toBlob = function (cb: (b: unknown) => void) {
    cb(new Blob([new Uint8Array(1)]));
  };
});

afterEach(cleanup);

// EACH TEST STARTS WITH NO PERSISTED SURFACE CHOICE. The choice is deliberately
// persisted per file, so a test that clicks "Pixel editor" would otherwise hand the
// NEXT test a file already on the pixel surface - which is exactly the cross-test
// pollution that made one of these pass alone and fail in sequence.
beforeEach(() => {
  localStorage.clear();
});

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
    // The toggle is owned by the CANVAS now, not by the surface, so it outlives the
    // surface and is available in the error state too.
    expect(screen.queryByTestId("raster-surface-toggle")).not.toBeNull();
    expect(screen.queryByTestId("raster-surface-pixel")).not.toBeNull();
    // The pixel editor itself must NOT be mounted on the default route.
    expect(screen.queryByTestId("pixel-editor")).toBeNull();
  });
});

describe("DesignerCanvas — the raster toggle survives the error (the dead-end)", () => {
  it("keeps the toggle on screen when the pixel editor fails", async () => {
    // THE REPORTED SEQUENCE: bitmap → click "Pixel editor" → parse fails → error.
    // The toggle used to live INSIDE BitmapSurface, so it unmounted with it and the
    // operator was stuck. It is now rendered by the canvas itself.
    renderCanvas(
      <DesignerCanvas
        asset={{ source: "project", projectId: "p1", path: "art/landscape_preview.png" }}
        projectId="p1"
      />,
    );
    await waitFor(() => expect(screen.queryByTestId("bitmap-surface")).not.toBeNull());

    fireEvent.click(screen.getByTestId("raster-surface-pixel"));

    // The pixel parse fails on an oversized image — that is expected and correct.
    await waitFor(() => expect(screen.queryByTestId("designer-doc-error")).not.toBeNull());
    // AND the way out must still be on screen.
    expect(screen.queryByTestId("raster-surface-toggle")).not.toBeNull();
    expect(screen.queryByTestId("raster-surface-bitmap")).not.toBeNull();
  });

  it("recovers back to the bitmap surface by clicking the toggle", async () => {
    renderCanvas(
      <DesignerCanvas
        asset={{ source: "project", projectId: "p1", path: "art/landscape_preview.png" }}
        projectId="p1"
      />,
    );
    await waitFor(() => expect(screen.queryByTestId("bitmap-surface")).not.toBeNull());

    fireEvent.click(screen.getByTestId("raster-surface-pixel"));
    await waitFor(() => expect(screen.queryByTestId("designer-doc-error")).not.toBeNull());

    // THE WAY OUT.
    fireEvent.click(screen.getByTestId("raster-surface-bitmap"));
    await waitFor(() => expect(screen.queryByTestId("bitmap-surface")).not.toBeNull());
    // The image is back, and the error is gone rather than lingering as a banner.
    expect(screen.queryByTestId("designer-doc-error")).toBeNull();
  });

  it("also offers recovery from the error banner itself", async () => {
    renderCanvas(
      <DesignerCanvas
        asset={{ source: "project", projectId: "p1", path: "art/landscape_preview.png" }}
        projectId="p1"
      />,
    );
    await waitFor(() => expect(screen.queryByTestId("bitmap-surface")).not.toBeNull());

    fireEvent.click(screen.getByTestId("raster-surface-pixel"));
    await waitFor(() => expect(screen.queryByTestId("designer-doc-error")).not.toBeNull());

    // The banner is where the operator is already looking, so the fix is reachable
    // from there too — not only from the toggle above it.
    fireEvent.click(screen.getByTestId("designer-doc-error-recover"));
    await waitFor(() => expect(screen.queryByTestId("bitmap-surface")).not.toBeNull());
    expect(screen.queryByTestId("designer-doc-error")).toBeNull();
  });

  it("does not persist the failed pixel choice, so reopening shows the bitmap", async () => {
    // The choice IS persisted per file (deliberately: a sprite should reopen as a
    // sprite). But an oversized image cannot be a pixel doc, so persisting "pixel"
    // would strand the operator on the error every time they opened the file.
    localStorage.clear();
    const first = renderCanvas(
      <DesignerCanvas
        asset={{ source: "project", projectId: "p1", path: "art/landscape_preview.png" }}
        projectId="p1"
      />,
    );
    await waitFor(() => expect(screen.queryByTestId("bitmap-surface")).not.toBeNull());
    fireEvent.click(screen.getByTestId("raster-surface-pixel"));
    await waitFor(() => expect(screen.queryByTestId("designer-doc-error")).not.toBeNull());

    first.unmount();

    // Reopen the same file: it must come back usable, not stuck in the error.
    renderCanvas(
      <DesignerCanvas
        asset={{ source: "project", projectId: "p1", path: "art/landscape_preview.png" }}
        projectId="p1"
      />,
    );
    await waitFor(() => expect(screen.queryByTestId("bitmap-surface")).not.toBeNull());
    expect(screen.queryByTestId("designer-doc-error")).toBeNull();
  });
});

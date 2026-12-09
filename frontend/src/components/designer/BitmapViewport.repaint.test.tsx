// @vitest-environment jsdom
// BitmapViewport — a repaint must happen when the PIXELS change.
//
// THE BUG THIS PINS: the brush and eraser appeared to do nothing. They were painting
// correctly — every pixel was written to the layer and flattened into the composite —
// but the viewport never redrew, because its paint effect depended on `canvas`, and the
// composite is ONE element for the document's lifetime. Mutating its pixels does not
// change its reference, so React saw no reason to re-run the effect.
//
// The fix is a `revision` counter the parent bumps on every pixel change. This test
// asserts the draw actually happens again, which is the only observable difference —
// jsdom cannot show a pixel, but it CAN count drawImage calls.

import { afterEach, describe, expect, it } from "vitest";
import { cleanup, render } from "@testing-library/react";

import { BitmapViewport } from "./BitmapViewport";

afterEach(cleanup);

/**
 * countDraws — instrument EVERY canvas in the document, because the viewport draws into
 * its OWN canvas (the display one), not into the source it is handed. Counting only the
 * source would count nothing, which is what the first version of this test did.
 */
function countDraws() {
  const calls = { drawImage: 0 };
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  (HTMLCanvasElement.prototype as any).getContext = function () {
    return {
      clearRect: () => {},
      drawImage: () => {
        calls.drawImage += 1;
      },
      save: () => {},
      restore: () => {},
      strokeRect: () => {},
      setLineDash: () => {},
      set imageSmoothingEnabled(_v: boolean) {},
      set strokeStyle(_v: string) {},
      set lineWidth(_v: number) {},
    };
  };
  return calls;
}

/** A plain source canvas — the flattened document. */
function sourceCanvas() {
  return document.createElement("canvas");
}

describe("BitmapViewport — repaints when the pixels change", () => {
  it("redraws when `revision` changes, even though the canvas is the SAME element", () => {
    const calls = countDraws();
    const canvas = sourceCanvas();
    const { rerender } = render(
      <BitmapViewport canvas={canvas} width={10} height={10} revision={0} />,
    );
    const afterMount = calls.drawImage;
    expect(afterMount).toBeGreaterThan(0);

    // Nothing about the canvas reference changed — only the revision. A brush stroke is
    // exactly this shape: same element, different pixels.
    rerender(<BitmapViewport canvas={canvas} width={10} height={10} revision={1} />);
    expect(calls.drawImage).toBeGreaterThan(afterMount);

    rerender(<BitmapViewport canvas={canvas} width={10} height={10} revision={2} />);
    expect(calls.drawImage).toBeGreaterThan(afterMount + 1);
  });

  it("does NOT redraw when nothing changed", () => {
    const calls = countDraws();
    const canvas = sourceCanvas();
    const { rerender } = render(
      <BitmapViewport canvas={canvas} width={10} height={10} revision={7} />,
    );
    const before = calls.drawImage;
    // Same revision, same everything: a repaint here would mean redrawing on every
    // parent render, which for a 2208x1800 image is visible lag.
    rerender(<BitmapViewport canvas={canvas} width={10} height={10} revision={7} />);
    expect(calls.drawImage).toBe(before);
  });

  it("redraws when the selection changes, so the marching-ants box follows the drag", () => {
    const calls = countDraws();
    const canvas = sourceCanvas();
    const { rerender } = render(
      <BitmapViewport canvas={canvas} width={10} height={10} revision={0} selection={null} />,
    );
    const before = calls.drawImage;
    rerender(
      <BitmapViewport
        canvas={canvas}
        width={10}
        height={10}
        revision={0}
        selection={{ x: 1, y: 1, width: 4, height: 4 }}
      />,
    );
    expect(calls.drawImage).toBeGreaterThan(before);
  });
});

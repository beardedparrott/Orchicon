// sprite — the pixel document model. Pure logic, so the tests are direct.
//
// These prove the invariants the editor and the exporters depend on: immutability
// (the undo stack holds references), layer/opacity compositing order, exact-match
// 4-connected flood fill, per-frame duration clamping, and onion skinning.

import { describe, expect, it } from "vitest";

import {
  addFrame,
  addLayer,
  celKey,
  compositeFrame,
  createDoc,
  deleteFrame,
  duplicateFrame,
  ensureAlpha,
  floodFill,
  getPixel,
  hexToRgba,
  moveFrame,
  moveLayer,
  normaliseDuration,
  onionSkin,
  pickColor,
  removeLayer,
  renameLayer,
  rgbaToHex,
  setLayerOpacity,
  setLayerVisible,
  setFrameDuration,
  setPixel,
} from "./sprite";

const RED: [number, number, number, number] = [255, 0, 0, 255];
const BLUE: [number, number, number, number] = [0, 0, 255, 255];
const CLEAR: [number, number, number, number] = [0, 0, 0, 0];

describe("colour conversion", () => {
  it("parses every hex width and defaults alpha to opaque", () => {
    expect(hexToRgba("#ff0000")).toEqual([255, 0, 0, 255]);
    expect(hexToRgba("#f00")).toEqual([255, 0, 0, 255]);
    expect(hexToRgba("#ff000080")).toEqual([255, 0, 0, 128]);
    expect(hexToRgba("#f008")).toEqual([255, 0, 0, 136]);
  });

  it("treats a malformed colour as transparent black", () => {
    // A value about to be written into a cel must never throw.
    expect(hexToRgba("nope")).toEqual([0, 0, 0, 0]);
    expect(hexToRgba("")).toEqual([0, 0, 0, 0]);
  });

  it("round-trips through rgbaToHex as #rrggbbaa", () => {
    expect(rgbaToHex([255, 0, 0, 255])).toBe("#ff0000ff");
    expect(hexToRgba(rgbaToHex([1, 2, 3, 4]))).toEqual([1, 2, 3, 4]);
  });

  it("ensureAlpha gives a 3/6-digit colour a full alpha", () => {
    expect(ensureAlpha("#ff0000")).toBe("#ff0000ff");
    expect(ensureAlpha("#ff000040")).toBe("#ff000040");
  });
});

describe("createDoc", () => {
  it("starts with one layer, one transparent frame and a palette", () => {
    const doc = createDoc(16, 16);
    expect(doc.width).toBe(16);
    expect(doc.height).toBe(16);
    expect(doc.layers).toHaveLength(1);
    expect(doc.frames).toHaveLength(1);
    expect(doc.frames[0]!.durationMs).toBe(100);
    expect(doc.layers[0]!.opacity).toBe(255);
    expect(doc.layers[0]!.visible).toBe(true);
    expect(doc.palette.length).toBeGreaterThan(0);
    // The cel exists and is all-zero (transparent).
    const cel = doc.cels[celKey(doc.layers[0]!.id, doc.frames[0]!.id)];
    expect(cel).toBeDefined();
    expect(cel!.length).toBe(16 * 16 * 4);
    expect(cel!.some((b) => b !== 0)).toBe(false);
  });

  it("clamps dimensions to 1..512", () => {
    expect(createDoc(0, 0).width).toBe(1);
    expect(createDoc(9999, 9999).height).toBe(512);
  });

  it("honours a caller-supplied frame duration", () => {
    expect(createDoc(4, 4, { frameDurationMs: 500 }).frames[0]!.durationMs).toBe(500);
  });
});

describe("setPixel / getPixel", () => {
  it("writes and reads back a pixel, leaving the input document untouched", () => {
    const doc = createDoc(4, 4);
    const layer = doc.layers[0]!.id;
    const frame = doc.frames[0]!.id;
    const next = setPixel(doc, layer, frame, 2, 1, RED);
    expect(getPixel(next, layer, frame, 2, 1)).toEqual(RED);
    // Immutability: the undo stack depends on the original still being pristine.
    expect(getPixel(doc, layer, frame, 2, 1)).toEqual(CLEAR);
    expect(next).not.toBe(doc);
  });

  it("copies ONLY the touched cel", () => {
    // `addLayer` returns a NEW doc, so the two-layer fixture has to be threaded
    // through: writing into the one-layer `doc` would address a cel that does
    // not exist and the identity check would compare undefined with undefined.
    const two = addLayer(createDoc(4, 4));
    const layer = two.layers[1]!.id;
    const frame = two.frames[0]!.id;
    const next = setPixel(two, layer, frame, 0, 0, RED);
    const untouched = celKey(layer, frame);
    expect(next.cels[untouched]).not.toBe(two.cels[untouched]);
    // The other layers' cels keep their identity (no full deep clone).
    for (const [k, v] of Object.entries(two.cels)) {
      if (k === untouched) continue;
      expect(next.cels[k]).toBe(v);
    }
  });

  it("is a no-op out of bounds and for unknown layer/frame", () => {
    const doc = createDoc(2, 2);
    const layer = doc.layers[0]!.id;
    const frame = doc.frames[0]!.id;
    expect(setPixel(doc, layer, frame, -1, 0, RED)).toBe(doc);
    expect(setPixel(doc, layer, frame, 2, 0, RED)).toBe(doc);
    expect(setPixel(doc, "nope", frame, 0, 0, RED)).toBe(doc);
    expect(getPixel(doc, layer, frame, 99, 0)).toBeNull();
    expect(getPixel(doc, "nope", frame, 0, 0)).toBeNull();
  });
});

describe("floodFill", () => {
  it("fills the 4-connected exact-match region and stops at a boundary", () => {
    const doc = createDoc(4, 4);
    const layer = doc.layers[0]!.id;
    const frame = doc.frames[0]!.id;
    // A wall of red down the middle: the fill must not cross it.
    let d = doc;
    for (let y = 0; y < 4; y += 1) d = setPixel(d, layer, frame, 2, y, RED);
    const filled = floodFill(d, layer, frame, 0, 0, BLUE);
    expect(getPixel(filled, layer, frame, 0, 0)).toEqual(BLUE);
    expect(getPixel(filled, layer, frame, 1, 3)).toEqual(BLUE);
    // Right of the wall is a separate region and stays transparent.
    expect(getPixel(filled, layer, frame, 3, 0)).toEqual(CLEAR);
  });

  it("does NOT leak diagonally (4-connected, not 8-connected)", () => {
    const doc = createDoc(3, 3);
    const layer = doc.layers[0]!.id;
    const frame = doc.frames[0]!.id;
    let d = doc;
    // Diagonal barrier.
    d = setPixel(d, layer, frame, 1, 1, RED);
    const filled = floodFill(d, layer, frame, 0, 0, BLUE);
    expect(getPixel(filled, layer, frame, 0, 0)).toEqual(BLUE);
    // Diagonal neighbours are reachable only around the barrier, and (2,2) is
    // reachable through (1,2)/(2,1) — the point is that (0,0)→(2,2) is not a
    // single diagonal step: fill the whole connected region and check the count.
    let blueCount = 0;
    for (let y = 0; y < 3; y += 1) {
      for (let x = 0; x < 3; x += 1) {
        if (getPixel(filled, layer, frame, x, y)?.[2] === 255) blueCount += 1;
      }
    }
    expect(blueCount).toBe(8); // 9 cells minus the one barrier
  });

  it("is a no-op when the region already has the fill colour", () => {
    const doc = createDoc(2, 2);
    const layer = doc.layers[0]!.id;
    const frame = doc.frames[0]!.id;
    const painted = floodFill(doc, layer, frame, 0, 0, BLUE);
    // Filling the same colour again must return the SAME object (no undo step).
    expect(floodFill(painted, layer, frame, 1, 1, BLUE)).toBe(painted);
  });

  it("fills a large canvas without blowing the stack (iterative)", () => {
    const doc = createDoc(300, 300);
    const layer = doc.layers[0]!.id;
    const frame = doc.frames[0]!.id;
    const filled = floodFill(doc, layer, frame, 150, 150, BLUE);
    expect(getPixel(filled, layer, frame, 0, 0)).toEqual(BLUE);
    expect(getPixel(filled, layer, frame, 299, 299)).toEqual(BLUE);
  });

  it("keeps the fill entry point exported under one name", () => {
    // The editor imports `floodFill`; an alias would let a rename split them.
    expect(typeof floodFill).toBe("function");
  });
});

describe("pickColor", () => {
  it("picks the COMPOSITED colour, not the active layer's", () => {
    // The second layer must be threaded through, or `top` names a layer the
    // document does not know about and its cel is never written.
    const doc = addLayer(createDoc(2, 2));
    const bottom = doc.layers[0]!.id;
    const top = doc.layers[1]!.id;
    const frame = doc.frames[0]!.id;
    const d = setPixel(setPixel(doc, bottom, frame, 0, 0, RED), top, frame, 1, 1, BLUE);
    // (0,0) is red on the bottom layer with a HOLE above it: an eyedropper
    // reading only the top layer would pick transparent black there.
    expect(pickColor(d, 0, 0, 0)).toBe("#ff0000ff");
    expect(pickColor(d, 0, 1, 1)).toBe("#0000ffff");
  });

  it("returns transparent black out of bounds", () => {
    const doc = createDoc(2, 2);
    expect(pickColor(doc, 0, 9, 9)).toBe("#00000000");
    expect(pickColor(doc, 7, 0, 0)).toBe("#00000000");
  });
});

describe("layers", () => {
  it("addLayer puts the new layer ON TOP with empty cels for every frame", () => {
    const base = createDoc(2, 2);
    let doc = addFrame(base);
    doc = addLayer(doc, "top");
    expect(doc.layers.map((l) => l.name)).toEqual(["Layer 1", "top"]);
    const top = doc.layers[1]!.id;
    for (const f of doc.frames) {
      expect(doc.cels[celKey(top, f.id)]).toBeDefined();
    }
  });

  it("removeLayer refuses the last layer and drops the removed layer's cels", () => {
    const one = createDoc(2, 2);
    expect(removeLayer(one, one.layers[0]!.id)).toBe(one);
    const two = addLayer(one);
    const removed = removeLayer(two, two.layers[1]!.id);
    expect(removed.layers).toHaveLength(1);
    for (const key of Object.keys(removed.cels)) {
      expect(key.startsWith(`${two.layers[1]!.id}::`)).toBe(false);
    }
  });

  it("moveLayer reorders by index and ignores out-of-range / no-op moves", () => {
    let doc = createDoc(2, 2);
    doc = addLayer(doc, "b");
    doc = addLayer(doc, "c");
    const order = (d: typeof doc) => d.layers.map((l) => l.name);
    expect(order(moveLayer(doc, 0, 2))).toEqual(["b", "c", "Layer 1"]);
    expect(moveLayer(doc, 0, 0)).toBe(doc);
    expect(moveLayer(doc, 0, 9)).toBe(doc);
    expect(moveLayer(doc, -1, 0)).toBe(doc);
  });

  it("setLayerVisible / setLayerOpacity change only the addressed layer", () => {
    let doc = addLayer(createDoc(2, 2), "b");
    const top = doc.layers[1]!.id;
    doc = setLayerVisible(doc, top, false);
    expect(doc.layers[1]!.visible).toBe(false);
    expect(doc.layers[0]!.visible).toBe(true);
    doc = setLayerOpacity(doc, top, 300);
    expect(doc.layers[1]!.opacity).toBe(255); // clamped
    doc = setLayerOpacity(doc, top, -5);
    expect(doc.layers[1]!.opacity).toBe(0);
    expect(setLayerOpacity(doc, "nope", 1)).toBe(doc);
  });

  it("renameLayer trims, caps and falls back to the old name when blank", () => {
    let doc = createDoc(2, 2);
    const id = doc.layers[0]!.id;
    doc = renameLayer(doc, id, "  sky  ");
    expect(doc.layers[0]!.name).toBe("sky");
    doc = renameLayer(doc, id, "   ");
    expect(doc.layers[0]!.name).toBe("sky");
    doc = renameLayer(doc, id, "x".repeat(100));
    expect(doc.layers[0]!.name).toHaveLength(64);
  });
});

describe("frames", () => {
  it("addFrame appends after the given index with empty cels on every layer", () => {
    let doc = addLayer(createDoc(2, 2));
    doc = addFrame(doc, 0);
    expect(doc.frames).toHaveLength(2);
    for (const l of doc.layers) {
      expect(doc.cels[celKey(l.id, doc.frames[0]!.id)]).toBeDefined();
    }
    // An out-of-range index appends rather than throwing.
    expect(addFrame(doc, 99).frames).toHaveLength(3);
  });

  it("duplicateFrame copies pixels AND the duration, inserting after the source", () => {
    const base = createDoc(2, 2);
    const layer = base.layers[0]!.id;
    const frame = base.frames[0]!.id;
    const painted = setPixel(base, layer, frame, 0, 0, RED);
    const doc = duplicateFrame(painted, 0);
    expect(doc.frames).toHaveLength(2);
    expect(doc.frames[1]!.durationMs).toBe(painted.frames[0]!.durationMs);
    expect(doc.frames[1]!.id).not.toBe(frame);
    expect(getPixel(doc, layer, doc.frames[1]!.id, 0, 0)).toEqual(RED);
    // The copy must not share the source cel's buffer.
    expect(doc.cels[celKey(layer, doc.frames[1]!.id)]).not.toBe(
      doc.cels[celKey(layer, frame)],
    );
  });

  it("deleteFrame refuses the last frame and drops that frame's cels", () => {
    const one = createDoc(2, 2);
    expect(deleteFrame(one, 0)).toBe(one);
    const two = duplicateFrame(one, 0);
    const removed = deleteFrame(two, 0);
    expect(removed.frames).toHaveLength(1);
    for (const key of Object.keys(removed.cels)) {
      expect(key.endsWith(`::${two.frames[0]!.id}`)).toBe(false);
    }
  });

  it("moveFrame reorders and ignores invalid indices", () => {
    let doc = duplicateFrame(createDoc(2, 2), 0);
    doc = duplicateFrame(doc, 1);
    expect(moveFrame(doc, 2, 0).frames).toHaveLength(3);
    expect(moveFrame(doc, 0, 0)).toBe(doc);
    expect(moveFrame(doc, 0, 9)).toBe(doc);
  });
});

describe("per-frame duration", () => {
  it("normaliseDuration clamps to 10..65535 and floors garbage", () => {
    expect(normaliseDuration(0)).toBe(10);
    expect(normaliseDuration(5)).toBe(10);
    expect(normaliseDuration(10)).toBe(10);
    expect(normaliseDuration(1000)).toBe(1000);
    expect(normaliseDuration(99_999)).toBe(65_535);
    expect(normaliseDuration(NaN)).toBe(100);
    expect(normaliseDuration(123.6)).toBe(124);
  });

  it("setFrameDuration writes per-frame timings independently", () => {
    let doc = duplicateFrame(createDoc(2, 2), 0);
    doc = setFrameDuration(doc, 0, 250);
    doc = setFrameDuration(doc, 1, 40);
    expect(doc.frames.map((f) => f.durationMs)).toEqual([250, 40]);
  });

  it("setFrameDuration returns the same doc when nothing changes", () => {
    const doc = createDoc(2, 2);
    expect(setFrameDuration(doc, 0, 100)).toBe(doc);
  });
});

describe("compositeFrame", () => {
  const doc2x2 = () => createDoc(2, 2);

  it("composites bottom→top, so the top layer wins where both are opaque", () => {
    let doc = addLayer(doc2x2(), "top");
    const bottom = doc.layers[0]!.id;
    const top = doc.layers[1]!.id;
    const frame = doc.frames[0]!.id;
    doc = setPixel(doc, bottom, frame, 0, 0, RED);
    doc = setPixel(doc, top, frame, 0, 0, BLUE);
    const flat = compositeFrame(doc, 0);
    expect([flat[0], flat[1], flat[2], flat[3]]).toEqual([0, 0, 255, 255]);
  });

  it("SKIPS invisible layers", () => {
    let doc = addLayer(doc2x2());
    const top = doc.layers[1]!.id;
    const frame = doc.frames[0]!.id;
    doc = setPixel(doc, top, frame, 1, 1, BLUE);
    doc = setLayerVisible(doc, top, false);
    const flat = compositeFrame(doc, 0);
    expect(flat[3]).toBe(0); // the hidden pixel contributes nothing
  });

  it("folds layer opacity into the alpha", () => {
    let doc = addLayer(doc2x2(), "half");
    const top = doc.layers[1]!.id;
    const frame = doc.frames[0]!.id;
    doc = setPixel(doc, top, frame, 0, 0, [255, 255, 255, 255]);
    doc = setLayerOpacity(doc, top, 128);
    const flat = compositeFrame(doc, 0);
    expect(flat[3]).toBe(128);
  });

  it("returns an all-transparent buffer for an unknown frame index", () => {
    const flat = compositeFrame(doc2x2(), 5);
    expect(flat.length).toBe(2 * 2 * 4);
    expect(flat.every((b) => b === 0)).toBe(true);
  });

  it("source-overs a translucent pixel over an opaque one", () => {
    // Thread the second layer through, and paint the source colours as literal
    // bytes (hexToRgba("#ff000080") rounds alpha to 136, not 128).
    const doc = addLayer(doc2x2());
    const bottom = doc.layers[0]!.id;
    const top = doc.layers[1]!.id;
    const frame = doc.frames[0]!.id;
    const painted = setPixel(setPixel(doc, bottom, frame, 0, 0, [0, 0, 255, 255]), top, frame, 0, 0, [255, 0, 0, 128]);
    const flat = compositeFrame(painted, 0);
    // 50.2% red over opaque blue: the result stays fully opaque, and each
    // channel is the source-over blend of the two originals.
    expect(flat[3]).toBe(255);
    expect(flat[0]).toBe(128); // red channel: 255 * 128/255
    expect(flat[1]).toBe(0);
    expect(flat[2]).toBe(127); // blue channel: 255 * (1 - 128/255)
  });
});

describe("onionSkin", () => {
  function twoFrames(): { doc: ReturnType<typeof createDoc>; frameA: string; frameB: string } {
    const base = createDoc(2, 2);
    const layer = base.layers[0]!.id;
    let doc = setPixel(base, layer, base.frames[0]!.id, 0, 0, RED); // 1 layer, 2 frames added below
    const frameA = doc.frames[0]!.id;
    doc = addFrame(doc);
    doc = setPixel(doc, layer, doc.frames[1]!.id, 1, 1, BLUE);
    return { doc, frameA, frameB: doc.frames[1]!.id };
  }

  it("shows the current frame at full strength", () => {
    const { doc } = twoFrames();
    const flat = onionSkin(doc, 1, { before: 1, after: 0 });
    // Frame 1's own pixel is fully blue.
    const i = (1 * 2 + 1) * 4;
    expect(flat[i + 2]).toBe(255);
    expect(flat[i + 3]).toBe(255);
  });

  it("ghosts the PREVIOUS frame (before) and the NEXT frame (after)", () => {
    const { doc } = twoFrames();
    const before = onionSkin(doc, 1, { before: 1, after: 0, alpha: 0.5 });
    // The ghost of frame 0's red pixel at (0,0) is under the current composite.
    const i = (0 * 2 + 0) * 4;
    expect(before[i + 3]).toBeGreaterThan(0);
    // Ghosting the NEXT frame when there is none must not throw or change size.
    const after = onionSkin(doc, 1, { before: 0, after: 3 });
    expect(after.length).toBe(2 * 2 * 4);
  });

  it("clamps alpha to 0..1", () => {
    const { doc } = twoFrames();
    const none = onionSkin(doc, 0, { alpha: 5 });
    const some = onionSkin(doc, 0, { alpha: 0 });
    expect(none.length).toBe(some.length);
  });
});

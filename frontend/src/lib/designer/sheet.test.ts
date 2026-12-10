// sheet — sprite-sheet geometry. Both PNG and Aseprite-JSON exports read the
// same layout, so a disagreement between `sheetLayout` and `composeSheet` would
// silently misplace every frame.

import { describe, expect, it } from "vitest";

import { compositeFrame, createDoc, duplicateFrame, setPixel } from "./sprite";
import { composeSheet, defaultCols, sheetLayout } from "./sheet";

function docWithFrames(n: number, w = 4, h = 3) {
  let doc = createDoc(w, h);
  for (let i = 1; i < n; i += 1) doc = duplicateFrame(doc, doc.frames.length - 1);
  return doc;
}

describe("defaultCols", () => {
  it("gives the smallest square-ish grid", () => {
    expect(defaultCols(0)).toBe(1);
    expect(defaultCols(1)).toBe(1);
    expect(defaultCols(4)).toBe(2);
    expect(defaultCols(9)).toBe(3);
    expect(defaultCols(5)).toBe(3); // ceil(sqrt(5))
  });
});

describe("sheetLayout", () => {
  it("lays frames out in rows of `cols`", () => {
    const layout = sheetLayout(docWithFrames(5, 4, 3), 2);
    expect(layout.cols).toBe(2);
    expect(layout.rows).toBe(3);
    expect(layout.width).toBe(8);
    expect(layout.height).toBe(9);
    expect(layout.rects).toHaveLength(5);
    expect(layout.rects[0]).toEqual({ x: 0, y: 0, width: 4, height: 3 });
    expect(layout.rects[1]).toEqual({ x: 4, y: 0, width: 4, height: 3 });
    expect(layout.rects[2]).toEqual({ x: 0, y: 3, width: 4, height: 3 });
    expect(layout.rects[3]).toEqual({ x: 4, y: 3, width: 4, height: 3 });
    // Index 4 wraps to the start of row 2, NOT the end of row 1.
    expect(layout.rects[4]).toEqual({ x: 0, y: 6, width: 4, height: 3 });
  });

  it("defaults to a square-ish grid", () => {
    expect(sheetLayout(docWithFrames(9)).cols).toBe(3);
    expect(sheetLayout(docWithFrames(9)).rows).toBe(3);
  });

  it("falls back to one frame per row for an impossible column count", () => {
    const doc = docWithFrames(3);
    expect(sheetLayout(doc, 0).cols).toBe(3);
    expect(sheetLayout(doc, 99).cols).toBe(3);
    expect(sheetLayout(doc, -2).cols).toBe(3);
  });

  it("handles a single-frame document", () => {
    const layout = sheetLayout(createDoc(2, 2));
    expect(layout.cols).toBe(1);
    expect(layout.rows).toBe(1);
    expect(layout.width).toBe(2);
    expect(layout.rects).toHaveLength(1);
  });
});

describe("composeSheet", () => {
  it("places each frame's composite in its own cell", () => {
    let doc = duplicateFrame(createDoc(2, 2), 0);
    doc = duplicateFrame(doc, 0);
    const layer = doc.layers[0]!.id;
    // Frame 0 red at (0,0), frame 1 blue at (1,0), frame 2 green at (0,1).
    doc = setPixel(doc, layer, doc.frames[0]!.id, 0, 0, [255, 0, 0, 255]);
    doc = setPixel(doc, layer, doc.frames[1]!.id, 1, 0, [0, 255, 0, 255]);
    doc = setPixel(doc, layer, doc.frames[2]!.id, 0, 1, [0, 0, 255, 255]);

    const sheet = composeSheet(doc, 2);
    expect(sheet.width).toBe(4);
    expect(sheet.height).toBe(4);
    expect(sheet.rgba).toHaveLength(4 * 4 * 4);

    const at = (x: number, y: number): [number, number, number] => {
      const i = (y * sheet.width + x) * 4;
      return [sheet.rgba[i]!, sheet.rgba[i + 1]!, sheet.rgba[i + 2]!];
    };
    // A cell's ORIGIN is (column*width, row*height); a pixel lands at origin plus
    // its frame-local offset. Frame 0 is cell (0,0) and its pixel is at (0,0).
    expect(at(0, 0)).toEqual([255, 0, 0]);
    // Frame 1 is cell index 1 → cell origin (2,0), and its pixel is at local (1,0)
    // → sheet (3,0).
    expect(at(3, 0)).toEqual([0, 255, 0]);
    // Frame 2 is cell index 2 → cell origin (0,2), and its pixel is at local (0,1)
    // → sheet (0,3).
    expect(at(0, 3)).toEqual([0, 0, 255]);
    // Everything else stayed transparent.
    expect(sheet.rgba[3]).toBe(255);
    let transparent = 0;
    for (let p = 0; p < 4 * 4; p += 1) if (sheet.rgba[p * 4 + 3] === 0) transparent += 1;
    expect(transparent).toBe(13);
  });

  it("matches sheetLayout's geometry for the default column count", () => {
    const doc = docWithFrames(6, 3, 2);
    const layout = sheetLayout(doc);
    const sheet = composeSheet(doc);
    expect(sheet.width).toBe(layout.width);
    expect(sheet.height).toBe(layout.height);
  });

  it("composites layers within each cell", () => {
    // composeSheet must show what the editor shows, not a single layer.
    let doc = createDoc(2, 2);
    const layer = doc.layers[0]!.id;
    doc = setPixel(doc, layer, doc.frames[0]!.id, 0, 0, [255, 0, 0, 255]);
    const flat = compositeFrame(doc, 0);
    const sheet = composeSheet(doc);
    expect(Array.from(sheet.rgba.subarray(0, 16))).toEqual(Array.from(flat));
  });
});

// @vitest-environment jsdom
// designerDraft — the pure half of the auto-save: the key, the codec, and the storage contract.
//
// WHY THESE ARE THE TESTS THAT MATTER: a draft is the one place this feature can LOSE an operator's
// work, so the cases that must hold are (a) a round trip that preserves the pixels exactly, (b) a
// corrupt entry that is removed rather than resurrected, and (c) a full store that reports "quota"
// instead of throwing into the editor.

import { beforeEach, describe, expect, it } from "vitest";
import { createDoc } from "@/lib/designer/sprite";

import {
  DRAFT_PREFIX,
  clearDraft,
  deserializeDoc,
  draftKey,
  loadDraft,
  saveDraft,
  serializeDoc,
  type DraftStorage,
} from "./designerDraft";

beforeEach(() => {
  localStorage.clear();
});

describe("draftKey", () => {
  it("is namespaced by project AND path", () => {
    expect(draftKey("p1", "art/hero.png")).toBe("orchicon:designer-draft:p1:art/hero.png");
    expect(draftKey("p1", "art/hero.png")).toBe(`${DRAFT_PREFIX}p1:art/hero.png`);
    // Two projects with the same relative path must not share a draft.
    expect(draftKey("p1", "art/hero.png")).not.toBe(draftKey("p2", "art/hero.png"));
    expect(draftKey("p1", "a.png")).not.toBe(draftKey("p1", "b.png"));
  });
});

describe("serializeDoc / deserializeDoc", () => {
  it("round-trips a sprite with every cel byte intact", () => {
    const doc = createDoc(4, 4, { layerName: "ink" });
    const layerId = doc.layers[0]!.id;
    const frameId = doc.frames[0]!.id;
    const cels = doc.cels as Record<string, Uint8ClampedArray>;
    cels[`${layerId}:${frameId}`] = new Uint8ClampedArray([255, 0, 0, 255, 0, 255, 0, 128]);

    const back = deserializeDoc(serializeDoc(doc));

    expect(back.width).toBe(4);
    expect(back.height).toBe(4);
    expect(back.layers).toEqual(doc.layers);
    expect(back.frames).toEqual(doc.frames);
    const restored = back.cels[`${layerId}:${frameId}`]!;
    expect(Array.from(restored)).toEqual([255, 0, 0, 255, 0, 255, 0, 128]);
  });

  it("survives JSON untouched — cels are base64, not byte objects", () => {
    const doc = createDoc(2, 2);
    const key = Object.keys(doc.cels)[0]!;
    doc.cels[key] = new Uint8ClampedArray([1, 2, 3, 4]);
    const wire = JSON.parse(JSON.stringify(serializeDoc(doc)));
    // A Uint8ClampedArray would stringify to {"0":1,…}; a base64 string stays a string.
    expect(typeof wire.cels[key]).toBe("string");
  });

  it("drops an unreadable cel rather than the whole draft", () => {
    const doc = createDoc(2, 2);
    const key = Object.keys(doc.cels)[0]!;
    const s = serializeDoc(doc);
    s.cels[key] = "!!!not base64!!!";
    s.cels["ok"] = "AQID";
    const back = deserializeDoc(s);
    expect(back.cels[key]).toBeUndefined();
    expect(Array.from(back.cels["ok"]!)).toEqual([1, 2, 3]);
  });
});

describe("saveDraft / loadDraft / clearDraft", () => {
  it("round-trips a text draft and stamps it v1 + savedAt", () => {
    expect(saveDraft("p1", "a.svg", { kind: "text", text: "<svg/>" })).toBe("ok");
    const d = loadDraft("p1", "a.svg");
    expect(d).toMatchObject({ v: 1, kind: "text", text: "<svg/>" });
    expect(typeof d!.savedAt).toBe("number");
  });

  it("round-trips a sprite draft", () => {
    const doc = createDoc(4, 4);
    saveDraft("p1", "s.png", { kind: "sprite", doc: serializeDoc(doc) });
    const d = loadDraft("p1", "s.png");
    expect(d!.kind).toBe("sprite");
    if (d!.kind !== "sprite") throw new Error("narrowing");
    expect(deserializeDoc(d!.doc).width).toBe(4);
  });

  it("returns null for a missing draft", () => {
    expect(loadDraft("p1", "never-written.svg")).toBeNull();
  });

  it("returns null AND removes a corrupt entry, so the badge cannot stay wrong", () => {
    localStorage.setItem(draftKey("p1", "bad.svg"), "{not json");
    expect(loadDraft("p1", "bad.svg")).toBeNull();
    expect(localStorage.getItem(draftKey("p1", "bad.svg"))).toBeNull();

    // A structurally-valid but unknown-version payload is equally untrustworthy.
    localStorage.setItem(draftKey("p1", "old.svg"), JSON.stringify({ v: 99, kind: "text", text: "x" }));
    expect(loadDraft("p1", "old.svg")).toBeNull();
    expect(localStorage.getItem(draftKey("p1", "old.svg"))).toBeNull();
  });

  it("reports quota instead of throwing when the store is full", () => {
    const full: DraftStorage = {
      getItem: () => null,
      setItem: () => {
        const err = new Error("full");
        err.name = "QuotaExceededError";
        throw err;
      },
      removeItem: () => {},
    };
    expect(saveDraft("p1", "big.png", { kind: "text", text: "x" }, full)).toBe("quota");
  });

  it("reports error when storage throws for any other reason, and never throws itself", () => {
    const broken: DraftStorage = {
      getItem: () => {
        throw new Error("disabled");
      },
      setItem: () => {
        throw new Error("disabled");
      },
      removeItem: () => {
        throw new Error("disabled");
      },
    };
    expect(saveDraft("p1", "a.svg", { kind: "text", text: "x" }, broken)).toBe("error");
    expect(loadDraft("p1", "a.svg", broken)).toBeNull();
    expect(() => clearDraft("p1", "a.svg", broken)).not.toThrow();
  });

  it("clearDraft removes the draft and is a no-op when there is none", () => {
    saveDraft("p1", "a.svg", { kind: "text", text: "x" });
    clearDraft("p1", "a.svg");
    expect(loadDraft("p1", "a.svg")).toBeNull();
    expect(() => clearDraft("p1", "a.svg")).not.toThrow();
  });
});
describe("table drafts — the workbook working copy", () => {
  const sheets = [
    { name: "Sheet1", rows: [["name", "qty"], ["widget", "42"]] },
    { name: "Notes", rows: [["a"], ["b"]] },
  ];

  it("round-trips the sheet model exactly", () => {
    expect(saveDraft("p1", "art/book.xlsx", { kind: "table", sheets })).toBe("ok");
    const d = loadDraft("p1", "art/book.xlsx");
    expect(d).not.toBeNull();
    expect(d!.kind).toBe("table");
    // The SHEET model survives — not base64 bytes, so a reload re-encodes rather than
    // storing the whole zip twice.
    expect(JSON.parse(JSON.stringify(d))).toEqual({ ...d, kind: "table" });
    if (d!.kind === "table") {
      expect(d!.sheets).toEqual(sheets);
    }
  });

  it("survives the JSON round trip a real store makes", () => {
    saveDraft("p1", "a.xlsx", { kind: "table", sheets });
    const wire = localStorage.getItem(draftKey("p1", "a.xlsx"));
    expect(wire).not.toBeNull();
    const parsed = JSON.parse(wire!) as { kind: string; sheets: typeof sheets };
    expect(parsed.kind).toBe("table");
    expect(parsed.sheets).toEqual(sheets);
  });

  it("removes a table draft whose sheets are missing — a blank grid would replace the file", () => {
    localStorage.setItem(
      draftKey("p1", "bad.xlsx"),
      JSON.stringify({ v: 1, kind: "table", savedAt: 1 }),
    );
    expect(loadDraft("p1", "bad.xlsx")).toBeNull();
    expect(localStorage.getItem(draftKey("p1", "bad.xlsx"))).toBeNull();
  });

  it("removes a draft written by a version with a kind this one cannot read", () => {
    // A FUTURE kind (a video surface, say) must not sit in storage with a badge that can
    // never be right — the unknown-kind guard drops it instead.
    localStorage.setItem(
      draftKey("p1", "future.mp4"),
      JSON.stringify({ v: 1, kind: "video", savedAt: 1 }),
    );
    expect(loadDraft("p1", "future.mp4")).toBeNull();
    expect(localStorage.getItem(draftKey("p1", "future.mp4"))).toBeNull();
  });

  it("clearDraft drops a table draft", () => {
    saveDraft("p1", "gone.xlsx", { kind: "table", sheets });
    clearDraft("p1", "gone.xlsx");
    expect(loadDraft("p1", "gone.xlsx")).toBeNull();
  });
});

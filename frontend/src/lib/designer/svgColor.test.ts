// @vitest-environment jsdom
// svgColor — pure string mapping, so the assertions are exact values in and out.

import { describe, expect, it } from "vitest";

import { FALLBACK_COLOR, colorInputFor, isColorInputValue } from "./svgColor";

describe("isColorInputValue", () => {
  it("accepts only a full six-digit hex", () => {
    expect(isColorInputValue("#ff0000")).toBe(true);
    expect(isColorInputValue("#Ff0000")).toBe(true);
    // Anything a colour input cannot round-trip.
    expect(isColorInputValue("#f00")).toBe(false);
    expect(isColorInputValue("")).toBe(false);
    expect(isColorInputValue("none")).toBe(false);
    expect(isColorInputValue("url(#g)")).toBe(false);
  });
});

describe("colorInputFor — hex forms", () => {
  it("passes a six-digit hex through, lower-cased, and says it is exact", () => {
    expect(colorInputFor("#FF0000")).toEqual({ value: "#ff0000", exact: true });
  });

  it("expands a three-digit hex", () => {
    expect(colorInputFor("#f00")).toEqual({ value: "#ff0000", exact: true });
    expect(colorInputFor("#abc")).toEqual({ value: "#aabbcc", exact: true });
  });

  it("drops the alpha from an eight-digit and a four-digit hex", () => {
    // A colour input has no alpha channel, so the alpha is dropped rather than rejected.
    expect(colorInputFor("#aabbccdd")).toEqual({ value: "#aabbcc", exact: true });
    expect(colorInputFor("#abc8")).toEqual({ value: "#aabbcc", exact: true });
  });
});

describe("colorInputFor — rgb() forms", () => {
  it("reads the integer forms, comma or space separated", () => {
    expect(colorInputFor("rgb(255, 0, 0)")).toEqual({ value: "#ff0000", exact: true });
    expect(colorInputFor("rgb(0 128 255)")).toEqual({ value: "#0080ff", exact: true });
  });

  it("reads percentages and the rgba() spelling", () => {
    expect(colorInputFor("rgb(100% 0% 0%)")).toEqual({ value: "#ff0000", exact: true });
    expect(colorInputFor("rgba(0, 128, 255, 0.5)")).toEqual({ value: "#0080ff", exact: true });
  });

  it("clamps channels a colour input cannot hold", () => {
    // 300 exceeds 255 and clamps to ff; 0 stays 00.
    expect(colorInputFor("rgb(300 255 0)").value).toBe("#ffff00");
  });
});

describe("colorInputFor — named colours", () => {
  it("resolves the CSS names, case-insensitively", () => {
    expect(colorInputFor("red")).toEqual({ value: "#ff0000", exact: true });
    expect(colorInputFor("RED")).toEqual({ value: "#ff0000", exact: true });
    expect(colorInputFor("green").value).toBe("#008000");
    expect(colorInputFor("slategray").value).toBe("#708090");
  });

  it("falls back to black, flagged inexact, for a paint it cannot represent", () => {
    for (const raw of ["", "none", "notacolor", "url(#grad)", "currentColor", "inherit", null, undefined]) {
      expect(colorInputFor(raw)).toEqual({ value: FALLBACK_COLOR, exact: false });
    }
  });
});

describe("colorInputFor — the input's own contract", () => {
  it("always returns a value a colour input accepts", () => {
    for (const raw of ["", "none", "#f00", "rgb(1 2 3)", "rgb(300 10 400)", "red", "nonsense"]) {
      expect(isColorInputValue(colorInputFor(raw).value), raw).toBe(true);
    }
  });
});
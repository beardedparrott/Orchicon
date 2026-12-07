// svgColor — the bridge between an SVG paint value and an `<input type="color">`.
//
// WHY A SWATCH AND A TEXT FIELD, NOT JUST THE SWATCH: half of SVG's fill vocabulary is
// not a colour (`none`, `url(#grad)`, `currentColor`, `inherit`), and a colour input can
// only represent `#rrggbb`. So the inspector keeps the text field authoritative and adds
// the picker ALONGSIDE it, always mounted: an element with no `fill` at all still gets a
// usable picker rather than a missing control, which is the point of the change.
//
// WHY A NAMED TABLE AND NOT A CANVAS ROUND TRIP: jsdom has no canvas (it logs
// "Not implemented" noise for `fillStyle`), and the mapping must be deterministic in
// tests. The table below is the CSS named-colour subset an SVG author actually writes.
// Anything outside it that is not a parseable colour falls back to black and is REPORTED
// as inexact, so the UI can say the swatch is approximate instead of silently pretending
// the element paints black.

/** A `#rrggbb` value — the only form a colour input can round-trip. */
const HEX6 = /^#([0-9a-f]{6})$/i;
/** A `#rrggbbaa` value: the alpha is dropped, the colour input has no alpha. */
const HEX8 = /^#([0-9a-f]{6})[0-9a-f]{2}$/i;
/** A `#rgb` shorthand. */
const HEX3 = /^#([0-9a-f]{3})$/i;
/** A `#rgba` shorthand: the alpha is dropped. */
const HEX4 = /^#([0-9a-f]{3})[0-9a-f]$/i;
/** `rgb(1 2 3)`, `rgb(1,2,3)` and the `rgba()` spelling — integers or percentages. */
const RGB = /^rgba?\(\s*(\d+%?)[\s,]+(\d+%?)[\s,]+(\d+%?)[\s,]*([0-9.]+)?\s*\)$/i;

/** The fallback swatch: what a paint value the swatch cannot hold shows. */
export const FALLBACK_COLOR = "#000000";

/**
 * The CSS named colours an SVG author writes. Keys are lower-case; the lookup
 * lower-cases, so `RED` and `red` agree. Values are the CSS ones (`green` is
 * `#008000`, not `#00ff00` — `lime` is the bright one).
 */
const NAMED: Readonly<Record<string, string>> = {
  black: "#000000",
  white: "#ffffff",
  red: "#ff0000",
  green: "#008000",
  blue: "#0000ff",
  yellow: "#ffff00",
  cyan: "#00ffff",
  aqua: "#00ffff",
  magenta: "#ff00ff",
  fuchsia: "#ff00ff",
  gray: "#808080",
  grey: "#808080",
  silver: "#c0c0c0",
  maroon: "#800000",
  olive: "#808000",
  lime: "#00ff00",
  teal: "#008080",
  navy: "#000080",
  purple: "#800080",
  orange: "#ffa500",
  pink: "#ffc0cb",
  brown: "#a52a2a",
  gold: "#ffd700",
  indigo: "#4b0082",
  violet: "#ee82ee",
  crimson: "#dc143c",
  coral: "#ff7f50",
  salmon: "#fa8072",
  tomato: "#ff6347",
  khaki: "#f0e68c",
  beige: "#f5f5dc",
  lavender: "#e6e6fa",
  turquoise: "#40e0d0",
  tan: "#d2b48c",
  chocolate: "#d2691e",
  darkgray: "#a9a9a9",
  darkgrey: "#a9a9a9",
  lightgray: "#d3d3d3",
  lightgrey: "#d3d3d3",
  darkblue: "#00008b",
  darkred: "#8b0000",
  darkgreen: "#006400",
  lightblue: "#add8e6",
  skyblue: "#87ceeb",
  steelblue: "#4682b4",
  slategray: "#708090",
};

/** Whether `value` is something a colour input can hold, without changing. */
export function isColorInputValue(value: string): boolean {
  return HEX6.test(value);
}

/** Three 0-255 channels as `#rrggbb`. */
function toHex(r: number, g: number, b: number): string {
  const part = (n: number): string => Math.max(0, Math.min(255, n)).toString(16).padStart(2, "0");
  return `#${part(r)}${part(g)}${part(b)}`;
}

/** One `rgb()` channel: an integer, or a percentage of 255. */
function channel(raw: string): number {
  return raw.endsWith("%") ? (Number.parseFloat(raw) / 100) * 255 : Number.parseFloat(raw);
}

export interface ColorInput {
  /** Always a valid `<input type="color">` value: `#rrggbb`, never empty. */
  value: string;
  /**
   * True when `value` IS the attribute's colour. False means the attribute holds
   * something the swatch cannot represent (`none`, `url(#g)`, an unknown name) and
   * `value` is only a stand-in — which is what lets the UI mark the swatch
   * approximate rather than lie about what the element paints.
   */
  exact: boolean;
}

/**
 * colorInputFor — the swatch value for a paint attribute.
 *
 * `null`/`undefined`/`""` is "the attribute is absent": an absent fill inherits, and the
 * honest stand-in for inheritance is black with `exact: false`.
 */
export function colorInputFor(raw: string | null | undefined): ColorInput {
  const value = (raw ?? "").trim();
  const lower = value.toLowerCase();

  const full = HEX6.exec(value) ?? HEX8.exec(value);
  if (full) return { value: `#${full[1].toLowerCase()}`, exact: true };

  const short = HEX3.exec(value) ?? HEX4.exec(value);
  if (short) {
    const [r, g, b] = short[1].split("");
    return { value: toHex(parseInt(r + r, 16), parseInt(g + g, 16), parseInt(b + b, 16)), exact: true };
  }

  const rgb = RGB.exec(value);
  if (rgb) {
    return { value: toHex(channel(rgb[1]), channel(rgb[2]), channel(rgb[3])), exact: true };
  }

  const named = NAMED[lower];
  if (named) return { value: named, exact: true };

  // `none` is a real answer (paint nothing) rather than an unknown one, but it is still
  // not a colour the input can hold, so it stays inexact and the swatch is a fallback.
  return { value: FALLBACK_COLOR, exact: false };
}
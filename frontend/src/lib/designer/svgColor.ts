// svgColor — the bridge between an SVG paint value and an `<input type="color">`.
//
// WHY A SWATCH AND A TEXT FIELD, NOT JUST THE SWATCH: half of SVG's fill vocabulary is
// not a colour (`none`, `url(#grad)`, `currentColor`, `inherit`), and a colour input can
// only represent `#rrggbb`. So the inspector keeps the text field authoritative and adds
// the picker ALONGSIDE it, always mounted: an element with no `fill` at all still gets a
// usable picker rather than a missing control, which is the point of the change.
//
// NO NAMED-COLOUR TABLE. CSS has ~148 named colours; hard-coding them here would be a
// maintenance liability for a case the text field already handles. Anything that is not a
// parseable colour falls back to black and is REPORTED as inexact, so the UI can say the
// swatch is approximate instead of silently pretending the element paints black.

/** A `#rrggbb` value — the only form a colour input can round-trip. */
const HEX6 = /^#([0-9a-f]{6})$/i;
/** A `#rgb` shorthand. */
const HEX3 = /^#([0-9a-f]{3})$/i;
/** `rgb(1 2 3)` and `rgb(1,2,3)`; percentages are NOT accepted (they need a base). */
const RGB = /^rgb\(\s*(\d+)[\s,]+(\d+)[\s,]+(\d+)\s*\)$/i;

/** The fallback swatch: what an unparseable paint value shows. */
export const FALLBACK_COLOR = "#000000";

/** Whether `value` is something a colour input can hold, without changing. */
export function isColorInputValue(value: string): boolean {
  return HEX6.test(value);
}

/** Three 0-255 channels as `#rrggbb`. */
function toHex(r: number, g: number, b: number): string {
  const part = (n: number): string => Math.max(0, Math.min(255, n)).toString(16).padStart(2, "0");
  return `#${part(r)}${part(g)}${part(b)}`;
}

export interface ColorInput {
  /** Always a valid `<input type="color">` value: `#rrggbb`, never empty. */
  value: string;
  /**
   * True when `value` IS the attribute's colour. False means the attribute holds something
   * the swatch cannot represent (`none`, `url(#g)`, `red`, ...) and `value` is only a
   * stand-in — which is what lets the UI mark the swatch approximate rather than lie.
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
  if (isColorInputValue(value)) return { value: value.toLowerCase(), exact: true };

  const short = HEX3.exec(value);
  if (short) {
    const [r, g, b] = short[1].split("");
    return { value: toHex(parseInt(r + r, 16), parseInt(g + g, 16), parseInt(b + b, 16)), exact: true };
  }

  const rgb = RGB.exec(value);
  if (rgb) {
    return { value: toHex(Number(rgb[1]), Number(rgb[2]), Number(rgb[3])), exact: true };
  }

  // `none` is a real answer (paint nothing) rather than an unknown one, but it is still
  // not a colour the input can hold, so it stays inexact and the swatch is a fallback.
  return { value: FALLBACK_COLOR, exact: false };
}

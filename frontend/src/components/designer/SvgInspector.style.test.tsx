// @vitest-environment jsdom
// An inline `style` declaration BEATS a presentation attribute. This is the reported bug.
//
// THE FAILURE, reproduced exactly: a shape carrying `style="opacity:1"` ignored the
// inspector's perfectly valid `opacity="0.3"` attribute —
//     attr=0.3  style=opacity:1  computed=1
// — so the control appeared to do nothing. And because the inspector read the ATTRIBUTE
// only, it showed "" for a shape whose opacity plainly existed in the file.
//
// Exported SVGs (Figma, Illustrator, most icon sets) put their paint in `style`, so this is
// the common case, not an edge one.

import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";

import { SvgDesigner } from "./SvgDesigner";

afterEach(cleanup);

/** #a declares opacity in style; #b has none at all; #c has only the attribute. */
const SVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
  <rect id="a" x="10" y="10" width="20" height="20" fill="#f00" style="opacity:1; stroke:#000"/>
  <rect id="b" x="40" y="10" width="20" height="20" fill="#0f0"/>
  <rect id="c" x="70" y="10" width="20" height="20" fill="#00f" opacity="0.9"/>
</svg>`;

function Harness() {
  const [source, setSource] = useState(SVG);
  return <SvgDesigner source={source} onChange={setSource} />;
}

const canvas = () => screen.getByTestId("designer-svg-canvas");
const field = (id: string) => screen.getByTestId(`designer-svg-insp-${id}`) as HTMLInputElement;

function select(id: string) {
  fireEvent.pointerDown(canvas().querySelector(`#${id}`)!, { clientX: 15, clientY: 15 });
  fireEvent.pointerUp(screen.getByTestId("designer-svg-viewport"), { clientX: 15, clientY: 15 });
}

async function type(id: string, value: string) {
  await waitFor(() => expect(field(id)).toBeTruthy());
  fireEvent.change(field(id), { target: { value } });
  fireEvent.blur(field(id));
}

describe("opacity declared in an inline style (the reported bug)", () => {
  it("shows the STYLE value, not an empty attribute", async () => {
    render(<Harness />);
    select("a");
    // Before the fix this read "" — the attribute was empty, and the operator saw a blank
    // field for a shape whose opacity was right there in the file.
    await waitFor(() => expect(field("opacity").value).toBe("1"));
  });

  it("writes into the STYLE, so the change is actually visible", async () => {
    render(<Harness />);
    select("a");
    await type("opacity", "0.3");

    await waitFor(() => {
      const el = canvas().querySelector("#a")!;
      // The style must carry it…
      expect(el.getAttribute("style")).toContain("opacity: 0.3");
      // …and the browser must agree, which is the only assertion that matches the symptom.
      expect(getComputedStyle(el).opacity).toBe("0.3");
    });
  });

  it("keeps the OTHER declarations in that style", async () => {
    // Rewriting the whole attribute from a parse would drop strokes, comments, anything the
    // parser does not understand. Editing one declaration must leave the rest alone.
    render(<Harness />);
    select("a");
    await type("opacity", "0.4");
    await waitFor(() => {
      const style = canvas().querySelector("#a")!.getAttribute("style") ?? "";
      expect(style).toContain("opacity: 0.4");
      expect(style).toContain("stroke: #000");
    });
  });
});

describe("shapes with no inline style still work through the attribute", () => {
  it("writes the attribute for a shape that has no style", async () => {
    render(<Harness />);
    select("b");
    await type("opacity", "0.5");
    await waitFor(() => {
      const el = canvas().querySelector("#b")!;
      // THE ATTRIBUTE IS THE CONTRACT HERE. jsdom does not fold presentation attributes into
      // getComputedStyle, so asserting on the computed value would be testing jsdom rather
      // than this code — the style case above is asserted on computed because there the
      // cascade IS the thing being proven.
      expect(el.getAttribute("opacity")).toBe("0.5");
      // And no stray style was created for a property the element never declared.
      expect(el.hasAttribute("style")).toBe(false);
    });
  });

  it("shows an ATTRIBUTE value when there is no style", async () => {
    render(<Harness />);
    select("c");
    await waitFor(() => expect(field("opacity").value).toBe("0.9"));
  });
});

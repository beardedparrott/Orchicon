// @vitest-environment jsdom
// The Layers panel has a "New layer" button, like the raster surfaces do.

import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";

import { SvgDesigner } from "./SvgDesigner";
import { insertGroupElement } from "@/lib/designer/svgDoc";

afterEach(cleanup);

const SVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><rect id="a" width="10" height="10"/></svg>`;

function Harness({ onSrc }: { onSrc: (s: string) => void }) {
  const [source, setSource] = useState(SVG);
  return (
    <SvgDesigner
      source={source}
      onChange={(s) => {
        setSource(s);
        onSrc(s);
      }}
    />
  );
}

describe("insertGroupElement", () => {
  it("appends an empty <g> with a unique id", () => {
    const first = insertGroupElement(SVG);
    expect(first.id).toBe("layer-1");
    expect(first.source).toMatch(/<g id="layer-1"\/>/);
    const second = insertGroupElement(first.source);
    expect(second.id).toBe("layer-2");
  });
});

describe("New layer button", () => {
  it("adds a layer row, writes a <g> to the source, and selects it", async () => {
    let out = "";
    render(<Harness onSrc={(s) => (out = s)} />);
    fireEvent.click(screen.getByTestId("designer-svg-layer-add"));
    await waitFor(() => expect(out).toContain('<g id="layer-1"/>'));
    // Two rows now: the rect and the new group; the group is the selected one.
    const rows = screen.getAllByTestId(/^designer-svg-layer-\d/);
    expect(rows.length).toBe(2);
    expect(rows[1].getAttribute("data-selected")).toBe("true");
    // Undo takes it back out.
    fireEvent.click(screen.getByText("Undo"));
    await waitFor(() => expect(out).not.toContain("layer-1"));
  });
});

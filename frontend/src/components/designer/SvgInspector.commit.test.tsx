// @vitest-environment jsdom
// A numeric inspector field must change the canvas WITHOUT needing a blur.
//
// THE REPORTED BUG, found in a real browser (every earlier test used change+blur, which is
// not how a person drives a number field): `Field` committed only on blur/Enter. The spinner
// arrows and the Up/Down keys never blur the input, so the field showed 0.3 while the
// document stayed at its old value — "I changed opacity and nothing happened".

import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";

import { SvgDesigner } from "./SvgDesigner";

afterEach(cleanup);

const SVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">
  <rect id="a" x="10" y="10" width="20" height="20" fill="#f00"/>
</svg>`;

function Harness() {
  const [source, setSource] = useState(SVG);
  return <SvgDesigner source={source} onChange={setSource} />;
}

const canvas = () => screen.getByTestId("designer-svg-canvas");
const field = () => screen.getByTestId("designer-svg-insp-opacity") as HTMLInputElement;
const rectOpacity = () => getComputedStyle(canvas().querySelector("#a")!).opacity;

async function selectA() {
  fireEvent.pointerDown(canvas().querySelector("#a")!, { clientX: 15, clientY: 15 });
  fireEvent.pointerUp(screen.getByTestId("designer-svg-viewport"), { clientX: 15, clientY: 15 });
  await waitFor(() => expect(field()).toBeTruthy());
}

/** An input event the way the browser reports it: with an `inputType`. */
function inputEvent(el: HTMLInputElement, value: string, inputType?: string) {
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
  setter.call(el, value);
  el.dispatchEvent(new InputEvent("input", { bubbles: true, inputType }));
}

describe("numeric field commits without a blur", () => {
  it("a spinner / arrow-key step (no text inputType) changes the canvas at once", async () => {
    render(<Harness />);
    await selectA();
    inputEvent(field(), "0.3"); // spinner click: the browser sets no text inputType
    // No blur, no Enter — and the rendered shape has already changed.
    expect(rectOpacity()).toBe("0.3");
  });

  it("typed digits commit after a pause, not as a half-typed value", async () => {
    render(<Harness />);
    await selectA();
    inputEvent(field(), "0", "insertText");
    inputEvent(field(), "0.1", "insertText");
    expect(rectOpacity()).toBe(""); // nothing committed mid-typing (unset)
    await waitFor(() => expect(rectOpacity()).toBe("0.1"), { timeout: 1500 });
  });

  it("Enter/blur still commit typed text immediately", async () => {
    render(<Harness />);
    await selectA();
    inputEvent(field(), "0.4", "insertText");
    fireEvent.blur(field());
    expect(rectOpacity()).toBe("0.4");
  });
});

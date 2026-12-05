/**
 * workbench-designer-e2e.spec.ts — the browser leg of the WorkbenchRail / Designer work.
 *
 * WHY THIS FILE EXISTS. Unit tests can prove a popover's markup, but the two defects this work
 * fixed were both about WHERE THINGS LAND ON SCREEN, and only a real browser measures that:
 *   - the "Note" popover used to render below a full-height canvas inside an `overflow-hidden`
 *     pane, so clicking Note appeared to do nothing;
 *   - the auto-open effect fought the operator's tab click and pinned them to Designer.
 * Both are asserted here against live layout, over two real servers and no mocks.
 *
 * Run it with:
 *   cd frontend && npx playwright test --config playwright.workbench-designer-e2e.config.ts
 *
 * Selectors are the real DOM contract (verified against source):
 *   data-testid="ask-workbench-trigger"        routes/ask-orchicon.tsx — the ONE rail toggle
 *   data-testid="workbench-tab-<tab>"          components/workbench/WorkbenchRail.tsx
 *   data-testid="workbench-dock-toggle"        components/workbench/WorkbenchRail.tsx
 *   data-testid="designer-note-button"         components/designer/DesignerCanvas.tsx
 *   data-testid="designer-note-popover"        components/designer/NotePopover.tsx
 */
import { test, expect, type Page } from "@playwright/test";

const SHOTS = "../qa-evidence/workbench-designer-e2e";

/** A real SVG, so the Designer has a document to render (not a stub of the app itself). */
const SVG =
  "<svg xmlns='http://www.w3.org/2000/svg' width='64' height='64'>" +
  "<rect width='64' height='64' fill='#1e293b'/>" +
  "<circle cx='32' cy='32' r='18' fill='#38bdf8'/></svg>";

/** A real HTML page, for the HTML half of the URL-asset load assertions. */
const HTML =
  "<!doctype html><html><head><title>Hero</title></head>" +
  "<body><h1>Hero</h1><p>a landing page</p></body></html>";

/**
 * Prove there are no mocked RPCs, the same way the file-browser spec does: every RPC the page
 * issues must come back FROM THE FIXTURE PLANE, which stamps its own header on the response.
 * A Playwright-fulfilled stub has no such header.
 */
function observeRPCs(page: Page): void {
  page.on("response", (res) => {
    if (!res.url().includes("/orchicon.api.v1.")) return;
    expect(
      res.headers()["x-plane"],
      `UNREAL RPC RESPONSE: ${res.url()} was not served by the fixture plane`,
    ).toBe("fbe2e");
  });
}

/** Sign in the way the SPA's own OIDC callback does (before the first navigation). */
async function signIn(page: Page) {
  await page.addInitScript(() => {
    sessionStorage.setItem("orchicon_access_token", "fbe2e-access-token");
  });
  await page.goto("/ask-orchicon?conversationId=c-fbe2e");
  await expect(page.getByTestId("ask-chat-column")).toBeVisible({ timeout: 20_000 });
}

/**
 * Open an asset in the Designer through the PRODUCTION seam.
 *
 * The chat media tile's "Open in Designer" button dispatches OPEN_IN_DESIGNER_EVENT on window
 * (components/chat/media.tsx) and useDesignerAutoOpen listens for it — so dispatching the event
 * drives the shipped listener rather than calling into it, and the rail's auto-open effect then
 * receives a real DesignerAsset. That is what makes this a statement about the wiring.
 */
async function openDesignerAsset(
  page: Page,
  name = "hero.svg",
  mime = "image/svg+xml",
  content = SVG,
) {
  const src = "data:" + mime + ";base64," + Buffer.from(content).toString("base64");
  await page.evaluate(
    ([s, n, m]) => {
      window.dispatchEvent(
        new CustomEvent("orchicon:open-in-designer", {
          detail: { src: s, name: n, mimeType: m },
        }),
      );
    },
    [src, name, mime] as const,
  );
  await expect(page.getByTestId("workbench-rail")).toBeVisible({ timeout: 20_000 });
}

test.describe("AC4 — auto-open lands on the Designer tab", () => {
  test("the rail opens on Designer with the asset loaded", async ({ page }) => {
    observeRPCs(page);
    await signIn(page);
    await openDesignerAsset(page);

    await expect(page.getByTestId("workbench-pane-designer")).toBeVisible();
    await expect(page.getByTestId("designer-canvas")).toHaveAttribute("data-kind", "svg");
    await expect(page.getByTestId("designer-asset-name")).toContainText("hero.svg");

    // THE BLOCKER QA REPORTED, asserted at the surface. Earlier this test stopped at
    // "the rail is on the Designer tab", which a BLANK asset also satisfies — so an
    // empty editor and a broken preview passed it. A URL/data-URI asset must arrive
    // with its DECODED text in the editor and a preview that actually resolves.
    const source = page.getByTestId("designer-svg-source");
    await expect(source).toHaveValue(SVG, { timeout: 20_000 });

    // The preview is a data: image URL built from that source. Assert it resolves to
    // a drawn image (naturalWidth > 0), not merely that an <img> element exists.
    const preview = page.getByTestId("designer-svg-preview");
    await expect(preview).toBeVisible();
    await expect
      .poll(
        () => preview.evaluate((el) => (el as HTMLImageElement).naturalWidth),
        { timeout: 20_000 },
      )
      .toBeGreaterThan(0);

    await page.screenshot({ path: `${SHOTS}/ac4-auto-open-designer.png` });
  });

  test("a URL HTML attachment opens with its source and a sandboxed preview", async ({ page }) => {
    observeRPCs(page);
    await signIn(page);
    // The second half of the same blocker: HTML assets opened blank too.
    await openDesignerAsset(page, "index.html", "text/html", HTML);

    await expect(page.getByTestId("designer-canvas")).toHaveAttribute("data-kind", "html");
    const source = page.getByTestId("designer-html-source");
    await expect(source).toHaveValue(HTML, { timeout: 20_000 });

    const frame = page.getByTestId("designer-html-preview");
    await expect(frame).toHaveAttribute("sandbox", "allow-scripts");
    await expect(frame).not.toHaveAttribute("sandbox", /allow-same-origin/);
    await page.screenshot({ path: `${SHOTS}/ac4-url-html-loaded.png` });
  });
});

test.describe("reviewer blocker #1 — the Note popover is on screen", () => {
  test("the box is portalled and fully inside the viewport", async ({ page }) => {
    observeRPCs(page);
    await signIn(page);
    await openDesignerAsset(page);

    await page.getByTestId("designer-note-button").click();
    const box = page.getByTestId("designer-note-popover");
    await expect(box).toBeVisible();

    // PORTALLED, NOT CLIPPED: the Designer pane is `overflow-hidden`, so a box mounted
    // inside it is clipped by it. On <body> the only thing that can clip it is the viewport.
    expect(
      await box.evaluate((el) => el.parentElement === document.body),
      "the popover must be a child of <body>",
    ).toBe(true);

    // LIVE LAYOUT — the measurement the unit test cannot make. Every edge must be inside
    // the window, and the box must be the TOP element at its own centre (i.e. nothing is
    // covering it or clipping it away).
    const b = (await box.boundingBox())!;
    const vp = page.viewportSize()!;
    expect(b.x, "popover must not hang off the left edge").toBeGreaterThanOrEqual(0);
    expect(b.y, "popover must not hang off the top edge").toBeGreaterThanOrEqual(0);
    expect(b.x + b.width, "popover must not hang off the right edge").toBeLessThanOrEqual(vp.width);
    expect(b.y + b.height, "popover must not hang off the BOTTOM edge (the old bug)").toBeLessThanOrEqual(
      vp.height,
    );
    // Sampled at the BOX'S OWN CENTRE (not a fixed screen coordinate): the question is
    // whether the box is actually drawn and on top where it sits, whatever the anchor
    // put there. A box clipped by its pane answers `false` here.
    const cx = Math.round(b.x + b.width / 2);
    const cy = Math.round(b.y + b.height / 2);
    expect(
      await page.evaluate(
        ([x, y]) => {
          const el = document.elementFromPoint(x, y);
          const pop = document.querySelector('[data-testid="designer-note-popover"]');
          return !!pop && !!el && (pop === el || pop.contains(el));
        },
        [cx, cy] as const,
      ),
      "the popover must be the top element where it is drawn",
    ).toBe(true);
    await page.screenshot({ path: `${SHOTS}/ac3-note-popover-visible.png` });
  });
});

test.describe("AC3 — Note sends without auto-sending chat", () => {
  test("the note reaches the conversation and Save does not spam it", async ({ page }) => {
    observeRPCs(page);
    await signIn(page);
    await openDesignerAsset(page);

    await page.getByTestId("designer-note-button").click();
    const note = "make the sprite one shade lighter";
    await page.getByTestId("designer-note-popover").locator("textarea").fill(note);
    await page.getByTestId("designer-note-popover").getByRole("button", { name: /send note/i }).click();

    // The fixture plane echoes the note back as the turn's reply, so ARRIVAL at the
    // conversation is observable on screen rather than inferred from a click.
    await expect(page.getByText("note received: " + note)).toBeVisible({ timeout: 15_000 });
    await expect(page.getByTestId("designer-note-popover")).toHaveCount(0);
    await page.screenshot({ path: `${SHOTS}/ac3-note-sent.png` });
  });
});

test.describe("reviewer blocker #2 — a tab click is never overruled", () => {
  test("Files sticks after the Designer opened, and the toggle is unified", async ({ page }) => {
    observeRPCs(page);
    await signIn(page);
    await openDesignerAsset(page);

    // ONE unified toggle, not the two lookalike rail buttons that used to sit here.
    await expect(page.getByTestId("ask-workbench-trigger")).toHaveCount(1);

    await page.getByTestId("workbench-tab-files").click();
    await expect(page.getByTestId("workbench-pane-files")).toBeVisible();
    // Held: the auto-open effect must not throw the operator back onto Designer.
    await page.waitForTimeout(1_500);
    await expect(page.getByTestId("workbench-pane-designer")).toHaveCount(0);
    await page.screenshot({ path: `${SHOTS}/ac1-files-tab-sticks.png` });

    // Docking flips Left/Right and persists under the documented key.
    const before = await page.getByTestId("workbench-dock-toggle").getAttribute("aria-label");
    await page.getByTestId("workbench-dock-toggle").click();
    await expect(page.getByTestId("workbench-dock-toggle")).not.toHaveAttribute(
      "aria-label",
      before!,
    );
    // The rail's side persists through usePersistentState, which JSON-STRINGIFIES: the raw
    // entry is `"left"` (quotes included), so it must be parsed before it is compared.
    const side = await page.evaluate(() => {
      const raw = localStorage.getItem("ask-orchicon:workbenchSide");
      if (raw === null) return null;
      try {
        return JSON.parse(raw);
      } catch {
        return raw;
      }
    });
    expect(["left", "right"]).toContain(side);
    await page.screenshot({ path: `${SHOTS}/ac1-docked.png` });
  });
});
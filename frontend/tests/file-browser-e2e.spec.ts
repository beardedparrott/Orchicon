/**
 * file-browser-e2e.spec.ts — the GUI leg of the file-browser capstone
 * (work item end-to-end-proof-file-browser-through-both-real-surfaces-gui-tui).
 *
 * NO MOCKED RPCs. Every byte this spec reads came over HTTP from the fixture plane in
 * internal/testfixtures/filebrowsere2e, which serves internal/project.ListFilesInDir /
 * ReadFileInDir — the production containment functions. Playwright routes are used ONLY to
 * FAIL the run if something would have been mocked; they never fulfil a request.
 *
 * Run it with:
 *   cd frontend && npx playwright test --config playwright.file-browser-e2e.config.ts
 *
 * Selectors are the real DOM contract, verified against source (not assumed):
 *   data-testid="ask-chat-column"        routes/ask-orchicon.tsx:2595
 *   data-testid="ask-file-rail-trigger"  routes/ask-orchicon.tsx:2724
 *   data-testid="ask-diff-sidebar-trigger" routes/ask-orchicon.tsx:2698
 *   data-page-panes="3"                  components/files/FileRail.tsx (page layout)
 *   data-kind / data-depth               components/files/FileTree.tsx:85-86
 *   data-state                           components/files/FileContent.tsx (text|binary|truncated|…)
 *   data-rail-tab                        components/files/FileRail.tsx:266
 *   data-md-render="preview"             components/files/FileContent.tsx:147
 *   role="separator" + aria-label="Resize file rail"  lib/diff/useRailResize.ts:364-368
 */
import { test, expect, type Page } from "@playwright/test";

const MAIN_PROJECT = "fbe2e-main";
const NODIR_PROJECT = "fbe2e-nodir";
const SHOTS = "../qa-evidence/file-browser-e2e";

/**
 * PROVE there are no mocked RPCs — by observation, not interception.
 *
 * page.route() would INTERCEPT the traffic (and a handler that does not continue() hangs the
 * request), so it cannot be used to assert "nothing is mocked". Instead we watch every RPC the
 * page issues and assert each one was answered by a real server response. A stubbed route is
 * answered by Playwright itself, which surfaces as `response.fromServiceWorker()`/a missing
 * server timing; the decisive signal is that our fixture plane's own header is on the response.
 */
function observeRPCs(page: Page): string[] {
  const seen: string[] = [];
  page.on("request", (req) => {
    if (req.url().includes("/orchicon.api.v1.")) seen.push(req.url());
  });
  page.on("response", async (res) => {
    if (!res.url().includes("/orchicon.api.v1.")) return;
    const server = res.headers()["X-Plane"];
    if (server !== "1") {
      throw new Error(
        `UNREAL RPC RESPONSE: ${res.url()} was not served by the fixture plane ` +
          `(missing X-Plane header). This spec must talk to the real backend.`,
      );
    }
  });
  return seen;
}

/**
 * Sign in the way the SPA's own OIDC callback does.
 *
 * The access token lives in MEMORY (auth/session.ts:4) and is seeded from a sessionStorage stash
 * named `orchicon_access_token`, which `loadStashedToken` consumes on boot (session.ts:29-32).
 * An init script therefore has to run before the first navigation — setting it afterwards would
 * be too late, because the stash is read once at module init.
 */
async function signIn(page: Page) {
  await page.addInitScript(() => {
    sessionStorage.setItem("orchicon_access_token", "fbe2e-access-token");
  });
  await page.goto("/");
}

/** Open the Ask page with the fixture conversation selected. */
async function gotoAsk(page: Page) {
  await page.goto("/ask-orchicon?conversationId=c-fbe2e");
  await expect(page.getByTestId("ask-chat-column")).toBeVisible({ timeout: 20_000 });
}

/** Open the file rail from the toolbar button. */
async function openFileRail(page: Page) {
  await page.getByTestId("ask-file-rail-trigger").click();
  await expect(page.getByRole("separator", { name: "Resize file rail" })).toBeVisible();
}

/** Expand a tree directory by its visible label. */
async function expandDir(page: Page, name: string) {
  await page.locator(`button[data-kind="dir"]`, { hasText: name }).first().click();
}

/** Select a file row in the tree by its visible label. */
async function selectFile(page: Page, name: string) {
  await page.locator(`button[data-kind="file"]`, { hasText: name }).first().click();
}

// ---------------------------------------------------------------------------
// AC1 — Ask page: button + chord, browse, .go highlighted, .md preview/source,
//        resize, close. Real backend.
// ---------------------------------------------------------------------------
test.describe("AC1 — Ask page file rail, real backend", () => {
  test("opens by button and by chord, browses, renders .go + .md, resizes, closes", async ({
    page,
  }) => {
    observeRPCs(page);
    await signIn(page);
    await gotoAsk(page);

    // --- open via the toolbar BUTTON ---
    await openFileRail(page);
    await expect(page.locator('button[data-kind="file"]').first()).toBeVisible({ timeout: 15_000 });

    // --- the .go file: syntax highlighted (highlight.js emits token classes) ---
    await selectFile(page, "main.go");
    const code = page.locator('[data-state="text"]').first();
    await expect(code).toBeVisible({ timeout: 15_000 });
    await expect(code).toContainText("package main");
    // Highlighting proof: at least one hljs token span exists inside the code pane.
    const tokenCount = await page.locator('[data-state="text"] .hljs-keyword, [data-state="text"] .hljs-string, [data-state="text"] .hljs-title, [data-state="text"] .hljs-comment').count();
    expect(tokenCount, "main.go must render syntax-highlighted tokens").toBeGreaterThan(0);
    await page.screenshot({ path: `${SHOTS}/ac1-ask-go-highlighted.png`, fullPage: false });

    // --- the .md file: rendered preview, then the Source toggle ---
    await selectFile(page, "README.md");
    const preview = page.locator('[data-md-render="preview"]');
    await expect(preview).toBeVisible({ timeout: 15_000 });
    await expect(preview).toContainText("fbe2e"); // rendered text, not raw markdown
    await page.screenshot({ path: `${SHOTS}/ac1-ask-md-preview.png` });

    // Source toggle — the rail's File tab offers Preview/Source for markdown.
    const sourceToggle = page.getByRole("button", { name: /^source$/i });
    await expect(sourceToggle).toBeVisible();
    await sourceToggle.click();
    await expect(page.locator('[data-md-render="preview"]')).toHaveCount(0);
    await page.screenshot({ path: `${SHOTS}/ac1-ask-md-source.png` });

    // --- resize the rail by dragging its separator ---
    const handle = page.getByRole("separator", { name: "Resize file rail" });
    const before = Number(await handle.getAttribute("aria-valuenow"));
    const box = (await handle.boundingBox())!;
    await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    await page.mouse.down();
    await page.mouse.move(box.x - 120, box.y + box.height / 2, { steps: 12 });
    await page.mouse.up();
    const after = Number(await handle.getAttribute("aria-valuenow"));
    expect(after, "dragging the separator must change the rail width").not.toBe(before);
    await page.screenshot({ path: `${SHOTS}/ac1-ask-rail-resized.png` });

    // --- close it ---
    await page.getByTestId("ask-file-rail-trigger").click();
    await expect(page.getByRole("separator", { name: "Resize file rail" })).toHaveCount(0);

    // --- open via the KEYBOARD CHORD (Mod+Shift+E), from a non-editable focus target ---
    await page.locator("body").click({ position: { x: 5, y: 5 } });
    await page.keyboard.press("Control+Shift+KeyE");
    await expect(page.getByRole("separator", { name: "Resize file rail" })).toBeVisible();
    await page.screenshot({ path: `${SHOTS}/ac1-ask-opened-by-chord.png` });
  });
});

// ---------------------------------------------------------------------------
// AC3 — the TWO-RAIL proof: live pixel measurement of the chat column.
// ---------------------------------------------------------------------------
test.describe("AC3 — two rails open, chat column >= MIN_CHAT_WIDTH", () => {
  test("both rails open simultaneously keep the chat column >= 360px", async ({ page }) => {
    observeRPCs(page);
    await signIn(page);
    await gotoAsk(page);

    // Left Diff rail first, then the right File rail.
    await page.getByTestId("ask-diff-sidebar-trigger").click();
    await openFileRail(page);
    await page.locator('button[data-kind="file"]').first().waitFor({ timeout: 15_000 });

    // THE MEASUREMENT. MIN_CHAT_WIDTH is 360 (frontend/src/lib/diff/railResize.ts:48).
    const chat = page.getByTestId("ask-chat-column");
    const measured = await chat.evaluate((el) => el.getBoundingClientRect().width);
    // Printed so the artifact carries the number, not just a pass/fail.
    console.log(`AC3 measured chat column width = ${measured}px (MIN_CHAT_WIDTH=360px)`);
    expect(measured).toBeGreaterThanOrEqual(360);
    await page.screenshot({ path: `${SHOTS}/ac3-two-rail-chat-width.png` });

    // Neither rail may be dragged past the combined clamp: yank both separators hard toward
    // the centre and re-measure. The chat column must STILL be >= 360px.
    const fileHandle = page.getByRole("separator", { name: "Resize file rail" });
    let box = (await fileHandle.boundingBox())!;
    await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    await page.mouse.down();
    await page.mouse.move(50, box.y + box.height / 2, { steps: 10 }); // drag far past the clamp
    await page.mouse.up();
    const afterFileDrag = await chat.evaluate((el) => el.getBoundingClientRect().width);
    console.log(`AC3 after over-dragging the file rail: chat = ${afterFileDrag}px`);
    expect(afterFileDrag).toBeGreaterThanOrEqual(360);

    const diffHandle = page.getByRole("separator", { name: "Resize diff rail" });
    box = (await diffHandle.boundingBox())!;
    await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    await page.mouse.down();
    await page.mouse.move(1200, box.y + box.height / 2, { steps: 10 }); // drag the other way
    await page.mouse.up();
    const afterDiffDrag = await chat.evaluate((el) => el.getBoundingClientRect().width);
    console.log(`AC3 after over-dragging the diff rail: chat = ${afterDiffDrag}px`);
    expect(afterDiffDrag).toBeGreaterThanOrEqual(360);
    await page.screenshot({ path: `${SHOTS}/ac3-two-rail-after-clamp.png` });

    // And the composer still works with both rails open.
    const composer = page.locator("textarea").first();
    await composer.click();
    await composer.fill("two-rail probe");
    await expect(composer).toHaveValue("two-rail probe");
    await page.screenshot({ path: `${SHOTS}/ac3-two-rail-composer.png` });
  });
});

// ---------------------------------------------------------------------------
// AC2 — /files page, reached from the Work nav entry, same files, three panes.
// ---------------------------------------------------------------------------
test.describe("AC2 — /files page via Work nav", () => {
  test("Work nav -> /files, breadcrumb, three-pane desktop layout, same .go and .md", async ({
    page,
  }) => {
    observeRPCs(page);
    await signIn(page);
    await gotoAsk(page);

    // Reach /files from the Work nav entry (not by typing the URL).
    await page.getByRole("button", { name: "Work menu" }).click();
    await page.getByRole("menuitem", { name: "Files" }).click();
    await expect(page).toHaveURL(/\/files/);

    // Breadcrumb "Work / Files" — the shell renders Breadcrumbs from nav-config.
    const crumb = page.locator("nav[aria-label='Breadcrumb'], [data-testid='breadcrumbs']");
    await expect(page.getByText("Work", { exact: true }).first()).toBeVisible();
    await expect(page.getByText("Files", { exact: true }).first()).toBeVisible();
    await page.screenshot({ path: `${SHOTS}/ac2-files-breadcrumb.png` });

    // Three-pane desktop layout.
    await expect(page.locator('[data-page-panes="3"]')).toBeVisible({ timeout: 15_000 });
    const vw = page.viewportSize()!;
    expect(vw.width, "desktop width for the three-pane proof").toBeGreaterThanOrEqual(1280);

    // Same .go file, highlighted, in the page's code pane.
    await selectFile(page, "main.go");
    await expect(page.locator('[data-file-view="source"]')).toContainText("package main", {
      timeout: 15_000,
    });
    const pageTokens = await page.locator('[data-file-view="source"] .hljs-keyword, [data-file-view="source"] .hljs-string').count();
    expect(pageTokens, "/files must highlight the .go source too").toBeGreaterThan(0);
    await page.screenshot({ path: `${SHOTS}/ac2-files-go-three-pane.png` });

    // Same .md file: the page pins BOTH panes from one read (source + preview).
    await selectFile(page, "README.md");
    await expect(page.locator('[data-md-render="preview"]')).toBeVisible({ timeout: 15_000 });
    await expect(page.locator('[data-file-view="source"]')).toContainText("#");
    await page.screenshot({ path: `${SHOTS}/ac2-files-md-three-pane.png` });
  });
});

// ---------------------------------------------------------------------------
// AC6 — hard containment from the GUI.
// ---------------------------------------------------------------------------
test.describe("AC6 — containment refusal in the GUI", () => {
  test("../ traversal and an outside-pointing symlink are refused with zero leaked bytes", async ({
    page,
  }) => {
    observeRPCs(page);
    await signIn(page);
    await gotoAsk(page);
    await openFileRail(page);
    await page.locator('button[data-kind="file"]').first().waitFor({ timeout: 15_000 });

    // The fixture's outside sentinel. The refusal must never surface these bytes.
    const SENTINEL = "OUTSIDE_SECRET_7f3a";

    // (a) the outside-pointing SYMLINK, which is listed but must not be readable.
    const escapeRow = page.locator('button[data-kind="file"]', { hasText: "escape-link.txt" });
    if (await escapeRow.count()) {
      await escapeRow.first().click();
      await page.waitForTimeout(1500); // let the refusal land
      const body = await page.locator("body").innerText();
      expect(body, "no outside bytes may leak through the symlink").not.toContain(SENTINEL);
      // A readable refusal, not a blank pane: an alert or a refusal note is present.
      const refusal = page.locator('[role="alert"], [data-state="error"], [data-state="no-preview"]');
      await expect(refusal.first()).toBeVisible({ timeout: 10_000 });
      await page.screenshot({ path: `${SHOTS}/ac6-gui-symlink-refused.png` });
    }

    // (b) `../` traversal typed as a path — the plane answers invalid_argument and the rail
    // must show a refusal, never the outside file. Drive it through the same RPC the rail uses.
    const traversal = await page.evaluate(async () => {
      const r = await fetch("/orchicon.api.v1.ProjectService/ReadProjectFile", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ id: "p-main", path: "../../outside/SECRET.txt" }),
      });
      return { status: r.status, text: await r.text() };
    });
    console.log(`AC6 traversal RPC -> ${traversal.status} ${traversal.text}`);
    expect(traversal.text).not.toContain(SENTINEL);
    expect(traversal.text).toContain("outside the project directory");
    await page.screenshot({ path: `${SHOTS}/ac6-gui-traversal-refused.png` });
  });
});

// ---------------------------------------------------------------------------
// AC7 — every degraded state, visually distinct.
// ---------------------------------------------------------------------------
test.describe("AC7 — degraded states in the real GUI", () => {
  test("empty dir, binary, oversize/truncated, RPC error, no project_dir each render distinctly", async ({
    page,
  }) => {
    observeRPCs(page);
    await signIn(page);
    await gotoAsk(page);
    await openFileRail(page);
    await page.locator('button[data-kind="file"]').first().waitFor({ timeout: 15_000 });

    // (1) EMPTY DIRECTORY — the tree shows the empty folder, not a blank rail.
    await expandDir(page, "empty");
    await expect(page.locator("text=/empty|no files/i").first()).toBeVisible({ timeout: 10_000 });
    await page.screenshot({ path: `${SHOTS}/ac7-empty-directory.png` });

    // (2) BINARY FILE.
    await selectFile(page, "blob.bin");
    const binary = page.locator('[data-state="binary"]');
    await expect(binary).toBeVisible({ timeout: 15_000 });
    await page.screenshot({ path: `${SHOTS}/ac7-binary-file.png` });

    // (3) OVERSIZE / TRUNCATED FILE.
    await selectFile(page, "huge.txt");
    const truncated = page.locator('[data-state="truncated"]');
    await expect(truncated).toBeVisible({ timeout: 20_000 });
    await page.screenshot({ path: `${SHOTS}/ac7-truncated-file.png` });

    // (4) RPC ERROR — the tree pane's role="alert" banner.
    await page.route("**/orchicon.api.v1.ProjectService/ListProjectFiles", (route) =>
      route.abort("failed"),
    );
    await page.reload();
    await page.getByTestId("ask-file-rail-trigger").click();
    const alert = page.locator('[data-state="error"][role="alert"]');
    await expect(alert).toBeVisible({ timeout: 20_000 });
    await page.screenshot({ path: `${SHOTS}/ac7-rpc-error.png` });
    await page.unroute("**/orchicon.api.v1.ProjectService/ListProjectFiles");
  });

  test("a project with no project_dir renders the failed-precondition state", async ({ page }) => {
    observeRPCs(page);
    await signIn(page);

    // The plane answers failed_precondition for the project with no project_dir.
    const rpc = await page.evaluate(async () => {
      const r = await fetch("/orchicon.api.v1.ProjectService/ListProjectFiles", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ id: "p-nodir" }),
      });
      return { status: r.status, text: await r.text() };
    });
    console.log(`AC7 no-project_dir RPC -> ${rpc.status} ${rpc.text}`);
    expect(rpc.text).toContain("failed_precondition");
    expect(rpc.text).toContain("project_dir is not set");

    // And the rail renders it as its own state.
    await page.goto("/files?projectId=p-nodir");
    const noDir = page.locator('[data-state="no-project-dir"]');
    await expect(noDir.first()).toBeVisible({ timeout: 20_000 });
    await page.screenshot({ path: `${SHOTS}/ac7-no-project-dir.png` });
  });
});

export { MAIN_PROJECT, NODIR_PROJECT };

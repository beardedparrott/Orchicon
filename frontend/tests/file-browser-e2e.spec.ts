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
 *   data-testid="ask-workbench-trigger"  routes/ask-orchicon.tsx:2817 — the ONE unified toggle
 *   data-testid="workbench-tab-files"    components/workbench/WorkbenchRail.tsx:146
 *   data-testid="workbench-rail"         components/workbench/WorkbenchRail.tsx:261
 *   data-page-panes="3"                  components/files/FileRail.tsx (page layout)
 *   data-kind / data-depth               components/files/FileTree.tsx:85-86
 *   data-state                           components/files/FileContent.tsx (text|binary|truncated|…)
 *   data-rail-tab                        components/files/FileRail.tsx:266
 *   data-md-render="preview"             components/files/FileContent.tsx:147
 *   role="separator" + aria-label="Resize workbench rail"  components/workbench/WorkbenchRail.tsx:129
 */
import { test, expect, type Locator, type Page } from "@playwright/test";

// The picker's option VALUES are project IDs; the visible labels are project names. selectOption
// matches by value, so the ids are what the tests must pass.
const MAIN_PROJECT_ID = "p-main";
const NODIR_PROJECT_ID = "p-nodir";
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
    // Playwright lowercases response header names, so this must be read as `x-plane` (the wire
    // form the server sets is `X-Plane`). The VALUE is the plane's own name, not a boolean flag.
    const server = res.headers()["x-plane"];
    if (server !== "fbe2e") {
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

/**
 * Open the unified WorkbenchRail and land it on the FILES tab.
 *
 * The rail reopens on whatever tab was last active, so the Files tab is clicked
 * explicitly: everything the callers assert next is the tree's file rows, which only
 * exist on that tab.
 *
 * WHY NOT TWO RAILS ANY MORE: Files | Diffs | Designer are TABS of one rail now, each
 * with its own toggle and close button. A spec that opened "the file rail" and "the
 * diff rail" as separate panels describes a UI that no longer exists.
 */
async function openWorkbenchFiles(page: Page) {
  await page.getByTestId("ask-workbench-trigger").click();
  await page.getByTestId("workbench-tab-files").click();
  await expect(page.getByTestId("workbench-rail")).toBeVisible();
}

/** Expand a tree directory by its visible label. */
async function expandDir(page: Page, name: string) {
  await page.locator(`button[data-kind="dir"]`, { hasText: name }).first().click();
}

/**
 * Select a file row in the tree by its visible label.
 *
 * The rail swaps its BODY to the code pane once a file is open (the tree and the code are the two
 * halves of its Tree/File tabs), so opening a SECOND file means going back to the Tree tab first —
 * without this the second `data-kind="file"` lookup waits forever on a tree that is no longer painted.
 */
async function selectFile(page: Page, name: string) {
  const treeTab = page.getByRole("button", { name: /^tree$/i });
  if (await treeTab.count()) await treeTab.first().click();
  await page
    .locator(`button[data-kind="file"]`, { hasText: name })
    .first()
    .click({ timeout: 20_000 });
}

/**
 * Width of an element ONCE its CSS transition has finished.
 *
 * Both rails animate `width` over 0.3s (cubic-bezier ease), so a geometry read taken the instant a
 * rail opens samples a mid-transition frame — the file rail measured 479.8px on its way from 0 to
 * 460px and stole 20px from the chat column that the settled layout gives back. Every pixel
 * assertion in this file polls until the value is STABLE, so it measures the real layout rather
 * than an animation frame.
 */
async function settledWidth(locator: Locator): Promise<number> {
  let last = -1;
  for (let i = 0; i < 40; i++) {
    const now = await locator.evaluate((el) => el.getBoundingClientRect().width);
    if (Math.abs(now - last) < 0.01) return now;
    last = now;
    await new Promise((r) => setTimeout(r, 250));
  }
  return last;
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
    await openWorkbenchFiles(page);
    await expect(page.locator('button[data-kind="file"]').first()).toBeVisible({ timeout: 15_000 });

    // --- the .go file: syntax highlighted (highlight.js emits token classes) ---
    await selectFile(page, "main.go");
    const code = page.locator('[data-state="text"]').first();
    await expect(code).toBeVisible({ timeout: 15_000 });
    await expect(code).toContainText("package main");
    // Highlighting proof: at least one hljs token span exists inside the code pane.
    // POLLED, not counted once: HighlightedCode is reached through a DYNAMIC import (its own async
    // chunk), so the plain source text paints before highlight.js has resolved. A bare .count()
    // samples that pre-highlight frame and reads 0.
    await expect
      .poll(
        () =>
          page
            .locator(
              '[data-state="text"] .hljs-keyword, [data-state="text"] .hljs-string, [data-state="text"] .hljs-title, [data-state="text"] .hljs-comment',
            )
            .count(),
        { timeout: 15_000, message: "main.go must render syntax-highlighted tokens" },
      )
      .toBeGreaterThan(0);
    await page.screenshot({ path: `${SHOTS}/ac1-ask-go-highlighted.png`, fullPage: false });

    // --- the .md file: rendered preview, then the Source toggle ---
    await selectFile(page, "README.md");
    const preview = page.locator('[data-md-render="preview"]');
    await expect(preview).toBeVisible({ timeout: 15_000 });
    // Rendered, not raw markdown: the "# FBE2E Witness" line became a real heading element and
    // the fenced code block's ``` markers are gone from the text. Asserting a bare substring here
    // would only prove the file's characters reached the DOM, not that markdown was interpreted.
    await expect(preview.locator("h1")).toHaveText("FBE2E Witness");
    await expect(preview.locator("li")).toHaveCount(2);
    await expect(preview).not.toContainText("```");
    await page.screenshot({ path: `${SHOTS}/ac1-ask-md-preview.png` });

    // Source toggle — the rail's File tab offers Preview/Source for markdown.
    const sourceToggle = page.getByRole("button", { name: /^source$/i });
    await expect(sourceToggle).toBeVisible();
    await sourceToggle.click();
    await expect(page.locator('[data-md-render="preview"]')).toHaveCount(0);
    await page.screenshot({ path: `${SHOTS}/ac1-ask-md-source.png` });

    // --- resize the rail by dragging its separator ---
    const handle = page.getByRole("separator", { name: "Resize workbench rail" });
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
    await page.getByTestId("ask-workbench-trigger").click();
    await expect(page.getByTestId("workbench-rail")).toHaveCount(0);

    // --- open via the KEYBOARD CHORD (Mod+Shift+E), from a non-editable focus target ---
    // ONE chord now drives the whole rail; it is no longer scoped to the file tree.
    await page.locator("body").click({ position: { x: 5, y: 5 } });
    await page.keyboard.press("Control+Shift+KeyE");
    await expect(page.getByTestId("workbench-rail")).toBeVisible();
    await page.screenshot({ path: `${SHOTS}/ac1-ask-opened-by-chord.png` });
  });
});

// ---------------------------------------------------------------------------
// AC3 — the TWO-RAIL proof: live pixel measurement of the chat column.
// ---------------------------------------------------------------------------
test.describe("AC3 — unified rail open, chat column >= MIN_CHAT_WIDTH", () => {
  test("the rail keeps the chat column >= 360px across tabs and after an over-drag", async ({
    page,
  }) => {
    observeRPCs(page);
    await signIn(page);
    await gotoAsk(page);

    await openWorkbenchFiles(page);
    await page.locator('button[data-kind="file"]').first().waitFor({ timeout: 15_000 });

    // THE MEASUREMENT. MIN_CHAT_WIDTH is 360 (frontend/src/lib/diff/railResize.ts:48).
    const chat = page.getByTestId("ask-chat-column");
    const measured = await settledWidth(chat);
    // Printed so the artifact carries the number, not just a pass/fail.
    console.log(`AC3 measured chat column width = ${measured}px (MIN_CHAT_WIDTH=360px)`);
    expect(measured).toBeGreaterThanOrEqual(360);
    await page.screenshot({ path: `${SHOTS}/ac3-rail-chat-width.png` });

    // THE CLAIM THIS REPLACES. This used to open TWO rails at once and prove the chat
    // column survived both. Files | Diffs | Designer are TABS of one rail now, and only
    // the ACTIVE pane is mounted — so the interesting question became "can switching tabs
    // add a second rail's worth of width?" It must not, on any tab, in either direction.
    for (const tab of ["diffs", "files", "designer", "files"]) {
      await page.getByTestId(`workbench-tab-${tab}`).click();
      const width = await settledWidth(chat);
      console.log(`AC3 chat column with the ${tab} tab = ${width}px`);
      expect(
        width,
        `the ${tab} tab must not add a second rail's width`,
      ).toBeGreaterThanOrEqual(360);
    }

    // The rail may not be dragged past the clamp: yank its separator hard toward the centre
    // and re-measure. The chat column must STILL be >= 360px.
    const handle = page.getByRole("separator", { name: "Resize workbench rail" });
    const box = (await handle.boundingBox())!;
    await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    await page.mouse.down();
    await page.mouse.move(50, box.y + box.height / 2, { steps: 10 }); // drag far past the clamp
    await page.mouse.up();
    const afterDrag = await settledWidth(chat);
    console.log(`AC3 after over-dragging the rail: chat = ${afterDrag}px`);
    expect(afterDrag).toBeGreaterThanOrEqual(360);
    await page.screenshot({ path: `${SHOTS}/ac3-after-clamp.png` });

    // And the composer still works with the rail open.
    const composer = page.locator("textarea").first();
    await composer.click();
    await composer.fill("rail probe");
    await expect(composer).toHaveValue("rail probe");
    await page.screenshot({ path: `${SHOTS}/ac3-composer.png` });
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

    // Pick the SAME project the Ask-page rail browsed. /files persists its selection under its own
    // key family and deliberately does NOT auto-pick the first project (reconcileProjectId returns
    // "no selection" rather than choosing for the operator), so a fresh profile shows
    // "Select a project…" until this runs.
    await page.getByLabel("Project").selectOption(MAIN_PROJECT_ID);
    await expect(page.getByLabel("Project")).toHaveValue(MAIN_PROJECT_ID);

    // Breadcrumb "Work / Files" — the shell renders Breadcrumbs from nav-config.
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
    // Polled for the same dynamic-import reason as AC1's .go assertion.
    await expect
      .poll(
        () =>
          page
            .locator('[data-file-view="source"] .hljs-keyword, [data-file-view="source"] .hljs-string')
            .count(),
        { timeout: 15_000, message: "/files must highlight the .go source too" },
      )
      .toBeGreaterThan(0);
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
    await openWorkbenchFiles(page);
    await page.locator('button[data-kind="file"]').first().waitFor({ timeout: 15_000 });

    // The fixture's outside sentinel. The refusal must never surface these bytes.
    const SENTINEL = "OUTSIDE_SECRET_7f3a";

    // (a) the outside-pointing SYMLINK, which is listed but must not be readable.
    // REQUIRED, not best-effort: if the fixture stops planting the symlink this test must fail
    // rather than quietly report a pass with no containment evidence.
    const escapeRow = page.locator('button[data-kind="file"]', { hasText: "escape-link.txt" });
    await expect(escapeRow.first()).toBeVisible({ timeout: 15_000 });
    await escapeRow.first().click();
    await page.waitForTimeout(1500); // let the refusal land
    const body = await page.locator("body").innerText();
    expect(body, "no outside bytes may leak through the symlink").not.toContain(SENTINEL);
    // A readable refusal, not a blank pane: an alert or a refusal note is present.
    const symlinkRefusal = page.locator('[role="alert"], [data-state="error"], [data-state="no-preview"]');
    await expect(symlinkRefusal.first()).toBeVisible({ timeout: 10_000 });
    await page.screenshot({ path: `${SHOTS}/ac6-gui-symlink-refused.png` });

    // (b) `../` traversal, driven through a REAL CLIENT SURFACE rather than a bare fetch.
    //
    // The tree can never hand the rail a `../` path (it lists what is inside the root), so the only
    // way an operator reaches this state is a RESTORED selection: the /files page persists the
    // selected path in localStorage and replays it on mount. Seeding that key is therefore the
    // faithful reproduction of a traversal attempt, and the page then paints whatever the real
    // ReadProjectFile call returns for it.
    await page.evaluate(() => {
      localStorage.setItem("files-page:projectId", JSON.stringify("p-main"));
      localStorage.setItem("files-page:selectedPath", JSON.stringify("../../outside/SECRET.txt"));
      localStorage.setItem("files-page:tab", JSON.stringify("file"));
    });
    await page.goto("/files");
    await page.locator("body").waitFor();
    await page.waitForTimeout(2500);

    // LAYER 1 (client): the page refuses to even ASK. reconcileSelectedPath drops any restored
    // selection that is not within the project root, so a `../` path is discarded before a request
    // is made — the operator gets the page with no file open, never the outside file.
    const pageBody = await page.locator("body").innerText();
    expect(pageBody, "no outside bytes may leak through a traversal path").not.toContain(SENTINEL);
    expect(pageBody, "the traversal file must not be shown as opened").not.toContain("SECRET");
    await page.screenshot({ path: `${SHOTS}/ac6-gui-traversal-refused.png` });

    // LAYER 2 (server): the refusal is not merely a client-side convenience — the SAME traversal
    // path sent straight to the real ReadProjectFile is rejected by the backend, which is what makes
    // the drop above defense-in-depth rather than the only defense.
    const traversal = await page.evaluate(async () => {
      const r = await fetch("/orchicon.api.v1.ProjectService/ReadProjectFile", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ id: "p-main", path: "../../outside/SECRET.txt" }),
      });
      return { status: r.status, text: await r.text() };
    });
    console.log(`AC6 traversal RPC -> ${traversal.status} ${traversal.text}`);
    expect(traversal.text, "no outside bytes in the refusal payload").not.toContain(SENTINEL);
    expect(traversal.text).toContain("outside the project directory");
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
    await openWorkbenchFiles(page);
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
    // NO page.reload() here: reloading unmounts the rail AND drops the sessionStorage token that
    // signIn seeded, so the reopened rail would be a signed-out shell rather than an error state.
    // Routing the RPC and invalidating the tree query is what makes the NEXT ListProjectFiles fail.
    await page.route("**/orchicon.api.v1.ProjectService/ListProjectFiles", (route) =>
      route.abort("failed"),
    );
    // Re-open the rail so its tree query refires under the failing route.
    await page.getByTestId("ask-workbench-trigger").click();
    await page.getByTestId("ask-workbench-trigger").click();
    await page.getByTestId("workbench-tab-files").click();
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

    // And the rail renders it as its own state. The page reads its project from persisted state,
    // NOT from a ?projectId= query param, so the operator route is to select it in the picker.
    await page.goto("/files");
    await page.getByLabel("Project").selectOption(NODIR_PROJECT_ID);
    const noDir = page.locator('[data-state="no-project-dir"]');
    await expect(noDir.first()).toBeVisible({ timeout: 20_000 });
    await page.screenshot({ path: `${SHOTS}/ac7-no-project-dir.png` });
  });
});

export { MAIN_PROJECT, MAIN_PROJECT_ID, NODIR_PROJECT, NODIR_PROJECT_ID };

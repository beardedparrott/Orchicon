/**
 * playwright.workbench-designer-e2e.config.ts — the GUI leg of the WorkbenchRail / Designer work.
 *
 * The same two-real-servers shape as playwright.file-browser-e2e.config.ts (a Go fixture plane +
 * the SPA dev server proxying Connect to it, no mocks), on ports of its OWN:
 *   1. the fixture plane on :18082 — built from this tree;
 *   2. the SPA dev server on :5176, proxying /orchicon.api.v1 and /auth to it.
 *
 * WHY SEPARATE PORTS AND A SEPARATE CONFIG. Both harnesses assert against ONE conversation shape
 * and mutate localStorage + aborted routes; sharing a plane would make a designer run fail on a
 * file-browser assertion and hide which change broke it. Deliberately NOT :5173/:8080 — :8080 is
 * this host's dev instance, whose projects are not the fixture's, so every observation would be a
 * statement about the wrong plane.
 */
import { defineConfig, devices } from "@playwright/test";

const PLANE_PORT = 18082;
const SPA_PORT = 5176;
const FIXTURE_ROOT = "/tmp/orchicon/wdbe";

export default defineConfig({
  testDir: "./tests",
  testMatch: /workbench-designer-e2e\.spec\.ts/,
  fullyParallel: false,
  workers: 1,
  forbidOnly: true,
  retries: 0,
  timeout: 120_000,
  expect: { timeout: 15_000 },
  reporter: [
    ["list"],
    ["html", { outputFolder: "../qa-evidence/workbench-designer-e2e/playwright-report", open: "never" }],
  ],
  use: {
    baseURL: `http://127.0.0.1:${SPA_PORT}`,
    // 1280x800 on purpose: the Note-popover fix is about a box that used to be pushed
    // off the BOTTOM of a short window, so a desktop viewport with real height is the
    // interesting case, and a mobile drawer is a different assertion (see the spec).
    viewport: { width: 1280, height: 800 },
    screenshot: "only-on-failure",
    trace: "retain-on-failure",
  },
  projects: [
    {
      name: "chromium-desktop",
      use: { ...devices["Desktop Chrome"], viewport: { width: 1280, height: 800 } },
    },
  ],
  webServer: [
    {
      command: `sh -c 'bash scripts/file-browser-e2e-fixture.sh ${FIXTURE_ROOT} >/dev/null && go build -o /tmp/orchicon/wdbe-plane ./internal/testfixtures/filebrowsere2e/cmd/filebrowsere2e && exec /tmp/orchicon/wdbe-plane -addr 127.0.0.1:${PLANE_PORT} -main-dir ${FIXTURE_ROOT}/project -broken-dir ${FIXTURE_ROOT}/missing-dir'`,
      cwd: "..",
      url: `http://127.0.0.1:${PLANE_PORT}/healthz`,
      reuseExistingServer: false,
      timeout: 180_000,
    },
    {
      command: `npx vite --config vite.file-browser-e2e.config.ts --port ${SPA_PORT} --strictPort`,
      cwd: ".",
      // The vite config reads its proxy target from E2E_PLANE_TARGET, defaulting to :18081.
      env: { E2E_PLANE_TARGET: `http://127.0.0.1:${PLANE_PORT}` },
      url: `http://127.0.0.1:${SPA_PORT}`,
      reuseExistingServer: false,
      timeout: 180_000,
    },
  ],
});

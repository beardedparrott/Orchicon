/**
 * playwright.file-browser-e2e.config.ts — the GUI leg of the file-browser capstone.
 *
 * TWO real servers, no mocks:
 *   1. the fixture plane (internal/testfixtures/filebrowsere2e) on :18081 — Go, serving the
 *      production containment functions over Connect;
 *   2. the SPA dev server (vite.file-browser-e2e.config.ts) on :5175, proxying /orchicon.api.v1
 *      and /auth to that plane.
 *
 * Deliberately NOT :5173 / :8080: :8080 is this host's dev instance, whose credential this run
 * does not hold, and reusing a dev server someone else left on :5173 would make the run pass or
 * fail against code that is not this branch.
 */
import { defineConfig, devices } from "@playwright/test";

const PLANE_PORT = 18081;
const SPA_PORT = 5175;
const FIXTURE_ROOT = "/tmp/orchicon/fbe2e";

export default defineConfig({
  testDir: "./tests",
  testMatch: /file-browser-e2e\.spec\.ts/,
  // The scenarios share one fixture plane and one dev server, and AC7 mutates routes on a page
  // it then reloads; serial keeps the measurements trustworthy.
  fullyParallel: false,
  workers: 1,
  forbidOnly: true,
  retries: 0,
  timeout: 120_000,
  expect: { timeout: 15_000 },
  reporter: [["list"], ["html", { outputFolder: "../qa-evidence/file-browser-e2e/playwright-report", open: "never" }]],
  use: {
    baseURL: `http://127.0.0.1:${SPA_PORT}`,
    // Desktop width: AC2's three-pane proof requires >= 1280px.
    viewport: { width: 1600, height: 900 },
    screenshot: "only-on-failure",
    trace: "retain-on-failure",
  },
  projects: [{ name: "chromium-desktop", use: { ...devices["Desktop Chrome"] } }],
  webServer: [
    {
      // The fixture plane is built from THIS tree and serves the real containment code.
      command: `sh -c 'bash scripts/file-browser-e2e-fixture.sh ${FIXTURE_ROOT} >/dev/null && go build -o /tmp/orchicon/fbe2e-plane ./internal/testfixtures/filebrowsere2e/cmd/filebrowsere2e && exec /tmp/orchicon/fbe2e-plane -addr 127.0.0.1:${PLANE_PORT} -main-dir ${FIXTURE_ROOT}/project -broken-dir ${FIXTURE_ROOT}/missing-dir'`,
      cwd: "..",
      url: `http://127.0.0.1:${PLANE_PORT}/healthz`,
      reuseExistingServer: false,
      timeout: 180_000,
    },
    {
      command: `npx vite --config vite.file-browser-e2e.config.ts --port ${SPA_PORT} --strictPort`,
      url: `http://127.0.0.1:${SPA_PORT}`,
      reuseExistingServer: false,
      timeout: 180_000,
    },
  ],
});

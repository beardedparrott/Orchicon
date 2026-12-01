import { existsSync } from 'node:fs';
import { resolve } from 'node:path';
import { defineConfig, devices } from '@playwright/test';
// Browser bundle pinned to the project (frontend/playwright.activity-e2e.config.ts idiom):
// the bundled shell lives at .dev/pw (a symlink to the host cache is acceptable).
const PROJECT_BUNDLE = resolve(process.cwd(), '..', '.dev', 'pw');
const revBin = (dir: string) =>
  resolve(dir, 'chromium_headless_shell-1234', 'chrome-headless-shell-linux64', 'chrome-headless-shell');
const inherited = process.env.PLAYWRIGHT_BROWSERS_PATH || '';
if (!inherited || !existsSync(revBin(inherited))) {
  process.env.PLAYWRIGHT_BROWSERS_PATH = PROJECT_BUNDLE;
}

/**
 * File-browser E2E (live dev plane, NO mocked RPCs).
 *
 * Requires: scripts/file-browser-e2e-seed.sh up  (writes /tmp/orchicon/file-browser-e2e/env.sh)
 *   E2E_USERNAME / E2E_PASSWORD: local-login credentials for the seeded dev tenant
 *   E2E_BASE_URL: SPA under test (default http://localhost:5173)
 *
 * Run: npx playwright test -c playwright.file-browser-e2e.config.ts
 */
export default defineConfig({
  testDir: './tests',
  testMatch: /file-browser-e2e\.spec\.ts/,
  fullyParallel: false,
  workers: 1,
  reporter: [['list'], ['html', { outputFolder: '../qa-evidence/file-browser-e2e/playwright-report', open: 'never' }]],
  use: {
    baseURL: process.env.E2E_BASE_URL ?? 'http://localhost:5173',
    ignoreHTTPSErrors: true,
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    video: 'off',
  },
  projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'] } }],
});

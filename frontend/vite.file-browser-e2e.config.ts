/// <reference types="vitest" />
import path from "node:path";
import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";
import { TanStackRouterVite } from "@tanstack/router-plugin/vite";

/**
 * vite.file-browser-e2e.config.ts — the SPA dev server for the file-browser capstone's GUI leg.
 *
 * It is vite.config.ts with ONE difference: the Connect API prefix and the auth routes proxy to the
 * FIXTURE PLANE on :18081 instead of the default :8080. The default port belongs to this host's dev
 * instance, whose credential this run does not hold and whose projects are not the fixture's — so
 * proxying there would make every observation a statement about the WRONG plane.
 *
 * Port 5175 (not 5173/5174): a dev server someone else left running must not be silently reused.
 */
const target = process.env.E2E_PLANE_TARGET || "http://127.0.0.1:18081";

export default defineConfig({
  test: { exclude: ["node_modules/**", "tests/**", "dist/**"] },
  plugins: [
    TanStackRouterVite({ target: "react", autoCodeSplitting: true }),
    react(),
  ] as unknown as never,
  resolve: { alias: { "@": path.resolve(__dirname, "./src") } },
  server: {
    // Pinned to 127.0.0.1: vite's default binds `localhost`, which on a host with IPv6 resolves to
    // ::1 while Playwright's webServer probe polls 127.0.0.1 — the probe then times out even though
    // the server is up. Both the host and the strict port are explicit for that reason.
    host: "127.0.0.1",
    port: 5175,
    strictPort: true,
    proxy: {
      "/orchicon.api.v1": { target, changeOrigin: true },
      "/auth": { target, changeOrigin: true },
    },
  },
});

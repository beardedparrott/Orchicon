// The absolute-file route's contract, asserted at the SOURCE.
//
// The server half is covered by Go tests in internal/project/absolutefile_test.go. What only
// the client can prove is that the Designer actually USES that route for an absolute asset
// instead of the project endpoints — which is the mistake that produced "path is outside the
// project directory".

import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";

const api = fs.readFileSync(
  path.join(__dirname, "../api/projectFiles.ts"),
  "utf8",
);
const hook = fs.readFileSync(
  path.join(__dirname, "../components/designer/useDesignerAsset.ts"),
  "utf8",
);
const canvas = fs.readFileSync(
  path.join(__dirname, "../components/designer/DesignerCanvas.tsx"),
  "utf8",
);

describe("absolute files use the absolute-file endpoint", () => {
  it("targets /api/v1/files/absolute, not a project route", () => {
    expect(api).toContain("/api/v1/files/absolute?path=");
  });

  it("has no project id anywhere in the absolute helpers", () => {
    // A project id in this URL would be the exact bug: an absolute path resolved against a
    // project root it does not belong to.
    const start = api.indexOf("absoluteFileUrl");
    const end = api.indexOf("useWriteProjectFile");
    const section = api.slice(start, end > start ? end : undefined);
    expect(section).not.toContain("projectId");
  });

  it("reads an absolute asset through it", () => {
    expect(hook).toContain("fetchAbsoluteFileBytes(asset.path)");
    // And does NOT hand an absolute asset to the project media reader.
    expect(hook).not.toContain("fetchProjectMediaBytes(asset.projectId, asset.path);\n      }\n      return fetchAbsoluteFileBytes");
  });

  it("saves an absolute asset through it", () => {
    expect(canvas).toContain('asset.source === "absolute"');
    expect(canvas).toContain("writeAbsoluteFileBytes");
  });

  it("never routes an absolute asset through planSave", () => {
    // planSave's rules are about a project; an absolute asset has none, so reaching it would
    // re-introduce the mismatch refusal.
    const idx = canvas.indexOf('if (asset.source === "absolute") {');
    expect(idx).toBeGreaterThan(-1);
    const afterAbsolute = canvas.indexOf("const plan = planSave(", idx);
    // The absolute branch returns before planSave is reached.
    const absoluteBranch = canvas.slice(idx, afterAbsolute);
    expect(absoluteBranch).toContain("return;");
  });
});

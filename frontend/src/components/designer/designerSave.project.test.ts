// planSave — a save must go to the ASSET'S project, not the conversation's.
//
// THE REPORTED BUG: "When saving a draft it says [invalid_argument] path is outside the
// project directory". A project asset's path is RELATIVE TO ITS OWN project root, so
// writing it against a different project id resolves inside the wrong root — and the
// server rightly refuses.
//
// It reached the operator because the Designer was handed the CONVERSATION's project
// while the file came from the FILE RAIL's project. Those are different ids whenever the
// operator switches projects in the file browser, which is a normal thing to do.

import { describe, expect, it } from "vitest";

import { planSave } from "./designerSave";
import type { DesignerAsset } from "@/lib/designer/asset";

const asset = (projectId: string): DesignerAsset => ({
  source: "project",
  projectId,
  path: "Assets/Art/Working/G10_Terrain/review/landscape_preview.png",
});

describe("planSave — cross-project saves", () => {
  it("refuses when the target project is not the asset's", () => {
    // THE BUG, stated directly. Before this check the plan was `ok: true` with the
    // asset's relative path against the conversation's project id.
    const r = planSave({
      asset: asset("project-A"),
      kind: "pixel",
      projectId: "project-B",
    });
    expect(r.ok).toBe(false);
    if (!r.ok) {
      expect(r.reason).toContain("different project");
    }
  });

  it("succeeds when they agree", () => {
    const r = planSave({
      asset: asset("project-A"),
      kind: "pixel",
      projectId: "project-A",
    });
    expect(r.ok).toBe(true);
  });

  it("still refuses when NO project is bound", () => {
    const r = planSave({ asset: asset("project-A"), kind: "pixel", projectId: "" });
    expect(r.ok).toBe(false);
  });

  it("does not apply the check to a URL asset, which has no project of its own", () => {
    // A chat attachment has no projectId; it saves wherever the operator says.
    const r = planSave({
      asset: { source: "url", src: "data:image/png;base64,xx", name: "a.png", mimeType: "image/png" },
      kind: "pixel",
      projectId: "project-B",
      savePathInput: "art/from-chat.png",
    });
    expect(r.ok).toBe(true);
  });
});

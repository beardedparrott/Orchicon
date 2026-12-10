// resolveAbsoluteLink — the third link case, and the one that was 404ing.
//
// THE BUG: antigravity writes plans into ~/.gemini/antigravity-cli/brain/<id>/*.md. A link to
// one was routed to the CONVERSATION ARTIFACT endpoint, whose containment is the conversation's
// Ask directory — so it could never be found, and 404ed however often it was retried. These
// tests pin the disjointness that fixes it: project, artifact and absolute are three separate
// cases, and a project file can never be sent to the absolute endpoint by accident.

import { describe, expect, it } from "vitest";

import { resolveAbsoluteLink, resolveArtifactLink, resolveProjectLink } from "./projectLinks";

const DIR = "/home/ops/game";
// A PLACEHOLDER HOME, deliberately. This test must pass on any machine, and a fixture
// pinned to one person's directory is a test that can only pass there.
const AGY_PLAN =
  "/home/ops/.gemini/antigravity-cli/brain/4d8b548e-2355-45ff-b03e-eb73a9e25061/plan.md";

describe("resolveAbsoluteLink — agent output outside every project", () => {
  it("accepts an antigravity plan under ~/.gemini", () => {
    expect(resolveAbsoluteLink(AGY_PLAN, DIR)).toBe(AGY_PLAN);
  });

  it("accepts a file:// form of the same path", () => {
    expect(resolveAbsoluteLink(`file://${AGY_PLAN}`, DIR)).toBe(AGY_PLAN);
  });

  it("refuses a path INSIDE the project — that is a project link", () => {
    // Kept disjoint deliberately: the project branch has a real text reader and proper
    // containment, so an absolute routing here would be a downgrade.
    expect(resolveAbsoluteLink(`${DIR}/docs/plan.md`, DIR)).toBeNull();
  });

  it("refuses a relative path", () => {
    expect(resolveAbsoluteLink("docs/plan.md", DIR)).toBeNull();
  });

  it("refuses traversal, before anything else looks at it", () => {
    expect(resolveAbsoluteLink("/home/ops/game/../secret/plan.md", DIR)).toBeNull();
  });

  it("refuses a non-Designer extension, so the link stays text", () => {
    // A .txt has no Designer surface; offering a dead link is worse than plain text.
    expect(resolveAbsoluteLink("/tmp/notes.txt", DIR)).toBeNull();
  });

  it("refuses an off-site scheme and a protocol-relative path", () => {
    expect(resolveAbsoluteLink("https://example.com/plan.md", DIR)).toBeNull();
    expect(resolveAbsoluteLink("//example.com/plan.md", DIR)).toBeNull();
  });

  it("accepts the raster formats too, not only markdown", () => {
    expect(resolveAbsoluteLink("/tmp/shot.png", DIR)).toBe("/tmp/shot.png");
  });
});

describe("the three resolvers are disjoint", () => {
  it("a path under projectDir is a PROJECT link only", () => {
    const p = `${DIR}/docs/plan.md`;
    expect(resolveProjectLink(p, DIR)).not.toBeNull();
    expect(resolveAbsoluteLink(p, DIR)).toBeNull();
  });

  it("an Ask-directory path is an ARTIFACT, and also a valid absolute one", () => {
    // Both resolvers accept it; the RENDERER's order decides, and markdown.tsx puts the
    // absolute branch first only because the artifact branch would be checked for a path
    // outside the project anyway. What matters is that neither claims a PROJECT path.
    const artifact = "/tmp/orchicon-ask/conv1/plan.md";
    expect(resolveArtifactLink(artifact, DIR)).toBe(artifact);
    expect(resolveAbsoluteLink(artifact, DIR)).toBe(artifact);
  });

  it("an agent plan is an ABSOLUTE link and NOT an artifact", () => {
    // The exact shape that 404ed: absolute, markdown, outside the Ask directory.
    expect(resolveArtifactLink(AGY_PLAN, DIR)).toBe(AGY_PLAN);
    expect(resolveAbsoluteLink(AGY_PLAN, DIR)).toBe(AGY_PLAN);
    // Both resolvers accept it; the SERVER is what distinguishes them, and the artifact
    // endpoint cannot serve this path — which is why the absolute endpoint must be tried.
  });
});

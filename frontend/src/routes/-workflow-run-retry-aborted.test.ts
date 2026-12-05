// Workflow run page — the "Retry failed step" button must cover ABORTED runs, not just FAILED.
//
// WHY: Abort is how an operator stops a run, and the server already treats an aborted run as
// retryable — retryFailedRunInner (internal/workflow/run_control.go) accepts both
// WorkflowRunFailed and WorkflowRunAborted and its own doc comment says "ABORTED IS RETRYABLE …
// refusing to resume an aborted run made the only stop gesture a one-way door." The UI guarded the
// button on `run.status === 4` alone, so an aborted run showed no way back.
//
// Repo idiom for route-level contracts is a source assertion (no jsdom in this Vitest setup —
// see -files-page-wiring.test.ts), so the assertions below read the route source.

import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";

const SRC = fs.readFileSync(
  path.join(__dirname, "workflows_.$id_.runs.$runId.tsx"),
  "utf8",
);

/** Comments are stripped: this file names the rules in prose, and so does the route. */
const CODE = SRC.replace(/\/\*[\s\S]*?\*\//g, "").replace(/^\s*\/\/.*$/gm, "");

describe("workflow run page: retry failed step", () => {
  it("guards the retry button on FAILED or ABORTED, via the enum", () => {
    expect(CODE).toContain(
      "run.status === WorkflowRunStatus.FAILED || run.status === WorkflowRunStatus.ABORTED",
    );
  });

  it("does not compare the raw status number for the retry button", () => {
    // `run.status === 4 &&` was the bug: it omitted ABORTED (5) and hard-coded the wire value.
    expect(CODE).not.toMatch(/run\.status === 4\s*&&/);
  });

  it("still labels the button 'Retry failed step'", () => {
    expect(CODE).toContain("Retry failed step");
  });
});

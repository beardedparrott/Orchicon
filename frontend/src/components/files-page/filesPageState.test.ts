// Pure tests for the /files page state layer.
//
// The order of the checks is the contract: a failed project list must never be
// reported as "no projects", and a still-loading list must never be reported as
// "nothing selected" — both are the kind of misreport that sends an operator
// looking in the wrong place.

import { describe, expect, it } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";

import { Project } from "@/api/gen/orchicon/api/v1/project_pb";
import {
  FILES_PAGE_KEYS,
  classifyFilesPage,
  reconcileProjectId,
  reconcileSelectedPath,
} from "./filesPageState";

function project(id: string, name = id, projectDir = `/srv/${id}`): Project {
  return new Project({ id, name, projectDir });
}

describe("classifyFilesPage", () => {
  it("reports an error BEFORE anything else, even while loading", () => {
    const state = classifyFilesPage({
      isLoading: true,
      error: new ConnectError("boom", Code.Unavailable),
      projects: undefined,
      projectId: "p1",
    });
    expect(state.kind).toBe("projects-error");
    if (state.kind !== "projects-error") throw new Error("unreachable");
    expect(state.message).toBe("boom");
  });

  it("reports loading before emptiness — an unfinished list is not an empty one", () => {
    expect(
      classifyFilesPage({ isLoading: true, error: null, projects: undefined, projectId: "" }).kind,
    ).toBe("projects-loading");
    expect(
      classifyFilesPage({ isLoading: true, error: null, projects: [], projectId: "" }).kind,
    ).toBe("projects-loading");
  });

  it("distinguishes no projects from no selection", () => {
    expect(
      classifyFilesPage({ isLoading: false, error: null, projects: [], projectId: "" }).kind,
    ).toBe("no-projects");
    expect(
      classifyFilesPage({ isLoading: false, error: null, projects: [project("p1")], projectId: "" })
        .kind,
    ).toBe("no-selection");
  });

  it("is ready only for an id that resolves to a project in the list", () => {
    const ready = classifyFilesPage({
      isLoading: false,
      error: null,
      projects: [project("p1", "One"), project("p2")],
      projectId: "p2",
    });
    expect(ready.kind).toBe("ready");
    if (ready.kind !== "ready") throw new Error("unreachable");
    expect(ready.project.id).toBe("p2");

    // A deleted project's id must NOT be ready — the rail would be mounted
    // against a project the server will refuse.
    expect(
      classifyFilesPage({
        isLoading: false,
        error: null,
        projects: [project("p1")],
        projectId: "gone",
      }).kind,
    ).toBe("no-selection");
  });
});

describe("reconcileProjectId", () => {
  it("KEEPS the saved id while the list is still unknown", () => {
    // The cold-start case: clearing here would wipe the operator's choice on
    // every load, because projects is undefined until the RPC lands.
    expect(reconcileProjectId("p1", undefined)).toBe("p1");
  });

  it("keeps a saved id that is still in the list", () => {
    expect(reconcileProjectId("p1", [{ id: "p0" }, { id: "p1" }])).toBe("p1");
  });

  it("clears a saved id whose project was deleted", () => {
    expect(reconcileProjectId("gone", [{ id: "p1" }])).toBe("");
    expect(reconcileProjectId("gone", [])).toBe("");
  });

  it("leaves an empty id empty", () => {
    expect(reconcileProjectId("", [{ id: "p1" }])).toBe("");
  });
});

describe("reconcileSelectedPath", () => {
  it("keeps a path inside the project root", () => {
    expect(reconcileSelectedPath("/srv/p1/src/main.go", "/srv/p1")).toBe("/srv/p1/src/main.go");
    // The root itself is inside the root.
    expect(reconcileSelectedPath("/srv/p1", "/srv/p1")).toBe("/srv/p1");
  });

  it("clears a path outside the root, or one that spells an escape", () => {
    expect(reconcileSelectedPath("/etc/passwd", "/srv/p1")).toBe("");
    expect(reconcileSelectedPath("/srv/p2/file.go", "/srv/p1")).toBe("");
    expect(reconcileSelectedPath("/srv/p1/../p2/file.go", "/srv/p1")).toBe("");
  });

  it("clears everything when the project has no project_dir", () => {
    expect(reconcileSelectedPath("/srv/p1/a.go", "")).toBe("");
    expect(reconcileSelectedPath("", "/srv/p1")).toBe("");
  });
});

describe("FILES_PAGE_KEYS", () => {
  it("is its own namespaced family, out of the rail's way", () => {
    for (const key of Object.values(FILES_PAGE_KEYS)) {
      expect(key.startsWith("files-page:")).toBe(true);
    }
    expect(FILES_PAGE_KEYS.projectId).toBe("files-page:projectId");
  });
});

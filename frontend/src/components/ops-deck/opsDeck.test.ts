// opsDeck.test.ts — the pure helpers behind the Ops Deck page.
//
// Node environment on purpose: none of this logic touches the DOM, so it needs no
// jsdom and no providers. The helpers are where the page's real behaviour lives
// (ordering, the queue-order bead chain, crumb collapsing, the confirm-on-top rule,
// the keyboard map, reduced-motion-independent pure state), so they are tested
// directly rather than through a render.
import { describe, expect, it } from "vitest";
import { Timestamp } from "@bufbuild/protobuf";

import type { OpsAttention } from "@/api/gen/orchicon/api/v1/workflow_service_pb";
import {
  AHEAD_SECONDS,
  attentionOnTop,
  beadGlyph,
  collapseCrumbs,
  crumbTo,
  execStatusNum,
  filterLanes,
  isEllipsis,
  laneSignature,
  opsKeyAction,
  parseAheadParam,
  parseOpsDeckSearch,
  pendingStepApprovalFor,
  projectAccent,
  relativeTime,
  sortIncoming,
  sortedBeads,
  sparklinePoints,
} from "./opsDeck";
import { laneFixture, bead, crumb, attentionRow, incomingRow } from "./fixtures";

describe("look-ahead window", () => {
  it("maps each preset to its seconds and defaults garbage to 24h", () => {
    expect(AHEAD_SECONDS["6h"]).toBe(21_600);
    expect(AHEAD_SECONDS["24h"]).toBe(86_400);
    expect(AHEAD_SECONDS["7d"]).toBe(604_800);
    expect(parseAheadParam("7d")).toBe("7d");
    expect(parseAheadParam("6h")).toBe("6h");
    for (const junk of [undefined, null, "", "7D", " 7d", 7, ["7d"], {}]) {
      expect(parseAheadParam(junk)).toBe("24h");
    }
  });

  it("validates the whole search object, defaulting each field independently", () => {
    expect(parseOpsDeckSearch({ project: "p1", ahead: "6h" })).toEqual({ project: "p1", ahead: "6h" });
    expect(parseOpsDeckSearch({})).toEqual({ project: "", ahead: "24h" });
    expect(parseOpsDeckSearch({ project: 42, ahead: "nonsense" })).toEqual({ project: "", ahead: "24h" });
  });
});

describe("incoming rail ordering and relative time", () => {
  const now = new Date("2026-01-01T12:00:00Z");
  const at = (minutes: number) => Timestamp.fromDate(new Date(now.getTime() + minutes * 60_000));

  it("sorts soonest-first even when the server sent them unordered", () => {
    const rows = [
      incomingRow({ kind: "scheduled", at: at(120) }),
      incomingRow({ kind: "queued", at: at(0) }),
      incomingRow({ kind: "recurring", at: at(15) }),
    ];
    expect(sortIncoming(rows).map((r) => r.at?.seconds)).toEqual([
      at(0).seconds,
      at(15).seconds,
      at(120).seconds,
    ]);
  });

  it("renders now / +15m / +2h / +3d", () => {
    expect(relativeTime(at(0).toDate(), now)).toBe("now");
    expect(relativeTime(at(-5).toDate(), now)).toBe("now");
    expect(relativeTime(at(15).toDate(), now)).toBe("+15m");
    expect(relativeTime(at(120).toDate(), now)).toBe("+2h");
    expect(relativeTime(at(3 * 24 * 60).toDate(), now)).toBe("+3d");
    expect(relativeTime(undefined, now)).toBe("now");
  });
});

describe("bead chain", () => {
  it("orders beads by queue index, not by arrival", () => {
    const ordered = sortedBeads([
      bead({ stepId: "c", queueIndex: 3 }),
      bead({ stepId: "a", queueIndex: 1 }),
      bead({ stepId: "b", queueIndex: 2 }),
    ]);
    expect(ordered.map((b) => b.stepId)).toEqual(["a", "b", "c"]);
  });

  it("maps each status to its glyph: done ●, running ◉, upcoming ○, failed ✕, approval ◈, paused ⏸", () => {
    expect(beadGlyph(4).glyph).toBe("●");
    expect(beadGlyph(3).glyph).toBe("◉");
    expect(beadGlyph(1).glyph).toBe("○");
    expect(beadGlyph(2).glyph).toBe("○");
    expect(beadGlyph(5).glyph).toBe("✕");
    expect(beadGlyph(8).glyph).toBe("◈");
    expect(beadGlyph(7).glyph).toBe("⏸");
    // An unknown status degrades to the upcoming bead rather than rendering nothing.
    expect(beadGlyph(99).glyph).toBe("○");
  });
});

describe("breadcrumbs", () => {
  const crumbs = [
    crumb({ id: "proj-1", title: "Orchicon", kind: "project" }),
    crumb({ id: "feat-1", title: "Ops Deck", kind: "work_item" }),
    crumb({ id: "task-1", title: "GUI page", kind: "work_item" }),
  ];

  it("links the project to /projects/$id and every lower crumb to /work-items/$id", () => {
    expect(crumbTo(crumbs[0])).toEqual({ to: "/projects/$id", params: { id: "proj-1" } });
    expect(crumbTo(crumbs[1])).toEqual({ to: "/work-items/$id", params: { id: "feat-1" } });
  });

  it("keeps every crumb when the chain fits", () => {
    expect(collapseCrumbs(crumbs, 3)).toHaveLength(3);
  });

  it("collapses the middle to … while keeping the project and the leaf", () => {
    const deep = [...crumbs, crumb({ id: "leaf", title: "vitals strip", kind: "work_item" })];
    const out = collapseCrumbs(deep, 3);
    expect(out).toHaveLength(3);
    expect((out[0] as typeof crumbs[0]).id).toBe("proj-1");
    const ellipsis = out[1];
    expect(isEllipsis(ellipsis)).toBe(true);
    if (isEllipsis(ellipsis)) {
      expect(ellipsis.title).toBe("Orchicon › Ops Deck › GUI page › vitals strip");
    }
    expect((out[2] as typeof crumbs[0]).id).toBe("leaf");
  });
});

describe("project accent", () => {
  it("is deterministic for the same project and varies across projects", () => {
    expect(projectAccent("proj-1")).toBe(projectAccent("proj-1"));
    const spread = new Set(["a", "b", "c", "d", "e", "f", "g", "h"].map(projectAccent));
    expect(spread.size).toBeGreaterThan(1);
    // Empty id (an unfiled run) still gets a class, never undefined.
    expect(projectAccent("")).toMatch(/^bg-/);
  });
});

describe("sparkline", () => {
  it("renders a flat baseline for no/zero data and scales to the max", () => {
    expect(sparklinePoints([], 120, 24)).toBe("0,24 120,24");
    expect(sparklinePoints([0, 0, 0], 120, 24)).toBe("0,24 120,24");
    expect(sparklinePoints([1, 2], 100, 10)).toBe("0.00,5.00 100.00,0.00");
  });
});

describe("lane filtering", () => {
  const working = laneFixture({ runId: "run-working" });
  // A blocked lane has no live execution: the worker stopped, which is the blockage.
  const blocked = laneFixture({ runId: "run-blocked", blockageKind: "step_failed", active: [] });

  it("all returns every lane; working keeps only lanes with an active execution", () => {
    expect(filterLanes([working, blocked], "all")).toHaveLength(2);
    expect(filterLanes([working, blocked], "working").map((l) => l.run?.id)).toEqual(["run-working"]);
  });

  it("needs keeps blocked lanes and lanes an attention row points at", () => {
    const attention = [attentionRow({ kind: "step_approval", workflowRunId: "run-working", stepRunId: "sr-1" })];
    expect(filterLanes([working, blocked], "needs", attention).map((l) => l.run?.id)).toEqual([
      "run-working",
      "run-blocked",
    ]);
  });
});

describe("needs-you placement rule", () => {
  it("moves the band to the top only for severity >= 3", () => {
    expect(attentionOnTop([])).toBe(false);
    expect(attentionOnTop([attentionRow({ severity: 2 })])).toBe(false);
    expect(attentionOnTop([attentionRow({ severity: 3 })])).toBe(true);
  });
});

describe("lane change signature", () => {
  it("changes when a bead status changes and not when only counters move", () => {
    const a = laneFixture({ stepStatuses: [4, 3, 1] });
    const b = laneFixture({ stepStatuses: [4, 4, 1] });
    const c = laneFixture({ stepStatuses: [4, 3, 1], costUsd: 9.99 });
    expect(laneSignature(a)).not.toBe(laneSignature(b));
    // Cost is excluded on purpose: it ticks every poll and must not flash the lane.
    expect(laneSignature(a)).toBe(laneSignature(c));
  });
});

describe("keyboard map", () => {
  const key = (k: string, extra: Partial<{ target: EventTarget | null; ctrlKey: boolean; metaKey: boolean }> = {}) => ({
    key: k,
    target: null as EventTarget | null,
    ...extra,
  });

  it("maps j/k/Enter/o/a/m/p/f/Esc", () => {
    expect(opsKeyAction(key("j"))).toBe("next");
    expect(opsKeyAction(key("k"))).toBe("prev");
    expect(opsKeyAction(key("Enter"))).toBe("toggle");
    expect(opsKeyAction(key("o"))).toBe("open");
    expect(opsKeyAction(key("a"))).toBe("approve");
    expect(opsKeyAction(key("m"))).toBe("message");
    expect(opsKeyAction(key("p"))).toBe("pause");
    expect(opsKeyAction(key("f"))).toBe("filter");
    expect(opsKeyAction(key("Escape"))).toBe("escape");
    expect(opsKeyAction(key("z"))).toBeNull();
  });

  it("ignores bare letters while the operator is typing and never steals a modifier chord", () => {
    const input = { tagName: "INPUT", isContentEditable: false } as unknown as EventTarget;
    const textarea = { tagName: "TEXTAREA", isContentEditable: false } as unknown as EventTarget;
    const select = { tagName: "SELECT", isContentEditable: false } as unknown as EventTarget;
    const editable = { tagName: "DIV", isContentEditable: true } as unknown as EventTarget;
    for (const t of [input, textarea, select, editable]) {
      expect(opsKeyAction(key("j", { target: t }))).toBeNull();
    }
    expect(opsKeyAction(key("p", { ctrlKey: true }))).toBeNull();
    expect(opsKeyAction(key("a", { metaKey: true }))).toBeNull();
  });
});

describe("execution status mapping", () => {
  it("inverts EXEC_STATUS_LABELS so the badge gets a number", () => {
    expect(execStatusNum("running")).toBe(2);
    expect(execStatusNum("healthy")).toBe(3);
    expect(execStatusNum("succeeded")).toBe(9);
    expect(execStatusNum("failed")).toBe(10);
    expect(execStatusNum("unknown-status")).toBe(0);
  });
});

describe("pending step approval lookup", () => {
  const rows: OpsAttention[] = [
    attentionRow({ kind: "tool_approval", workflowRunId: "run-1", severity: 2 }),
    attentionRow({ kind: "step_approval", workflowRunId: "run-1", stepRunId: "sr-7", severity: 3 }),
  ];
  it("finds the step approval for a run and ignores tool approvals", () => {
    expect(pendingStepApprovalFor("run-1", rows)?.stepRunId).toBe("sr-7");
    expect(pendingStepApprovalFor("run-2", rows)).toBeUndefined();
  });
});

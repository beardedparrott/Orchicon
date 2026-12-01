// THE OPS DECK'S LANES, RAILS, QUEUE AND VITALS HOLD NO LIVENESS (feature D3).
//
// The risk this guards is concrete and this project has already paid for it once:
// `headsUpStatic.test.ts` exists because a grid of small tiles each polling was
// enough load to make the GUI stop responding. The Ops Deck puts EVERY live run on
// one page — so if a lane polled, an operator with forty runs in flight would poll
// forty times per interval, and the page that exists to show them what is happening
// would be the thing that stops responding.
//
// So liveness is budgeted, deliberately, in exactly two places:
//   1. OpsDeckPage.tsx — ONE snapshot query (5 s), ONE tenant-wide workflow-event
//      stream (debounced into a single invalidation) and ONE tenant-wide OpsPulse
//      stream (the live "doing now" feed, coalesced server-side to ≤1 pulse per
//      execution per second and client-side to ≤1 store flush per 500 ms);
//   2. HeadsUpExpandedModal — the per-execution stream the operator explicitly opens.
// Nothing else on this page may subscribe or schedule. The pulse stream in
// particular must stay on the page: giving each lane its own would be one socket per
// run in flight, which is exactly the Heads-Up grid failure with a new name.
//
// WHY SOURCE-LEVEL ASSERTIONS: the failure mode is a hook call or a timer inside a
// small presentational component, and proving its absence through rendered output
// would need a React Query harness with a mocked transport for an invariant that is
// fully decidable from the source. This is the cheapest place that keeps it true.
//
// `code()` strips comments so a RATIONALE that names `setInterval` (as the
// components' own headers do) is not mistaken for code.
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { describe, expect, it } from "vitest";

const read = (rel: string) => readFileSync(resolve(process.cwd(), rel), "utf8");

/** Strip comments so a MENTION of a pattern is not read as a use of it. */
function code(src: string): string {
  return src
    .replace(/\/\*[\s\S]*?\*\//g, "")
    .replace(/^\s*\/\/.*$/gm, "");
}

const PRESENTATIONAL = [
  "src/components/ops-deck/RunLane.tsx",
  "src/components/ops-deck/IncomingRail.tsx",
  "src/components/ops-deck/AttentionQueue.tsx",
  "src/components/ops-deck/VitalsStrip.tsx",
] as const;

/** Every pattern that would make one of these components live on its own. */
const FORBIDDEN = [
  // Any server-stream subscription.
  "useStreamWorkflowEvents",
  "useStreamExecutionEvents",
  "useStreamOpsPulse",
  "useStream(",
  "useStream",
  // Any self-scheduled fetch.
  "setInterval",
  "refetchInterval",
  // Any React Query call at all: these components take props, never fetches. This is
  // the strongest form of the rule and the easiest to keep — a lane that needs data
  // takes it as a prop, so it cannot grow a query by accident.
  "useQuery",
  "useQueries",
  "useInfiniteQuery",
] as const;

describe("the Ops Deck's lanes, rail, queue and vitals never poll", () => {
  for (const file of PRESENTATIONAL) {
    it(`${file} contains no stream, timer or refetchInterval`, () => {
      const c = code(read(file));
      for (const pat of FORBIDDEN) {
        expect(c, `${file} must not contain \`${pat}\` — liveness belongs to the page`).not.toContain(pat);
      }
    });
  }

  it("RunLane does not fetch its own steps — the expanded panel does", () => {
    // RunLane renders beads from the snapshot it is handed. The inline heads-up grid
    // is a SEPARATE component (LaneExpanded) so that a collapsed lane costs nothing,
    // which only holds while RunLane itself declares no query hooks.
    const c = code(read("src/components/ops-deck/RunLane.tsx"));
    expect(c).not.toContain("useGetWorkflow(");
    expect(c).not.toContain("useGetWorkflowStepRuns");
    expect(c).not.toContain("useListExecutions");
  });
});

describe("liveness is confined to the page and the opened modal", () => {
  it("the page owns exactly ONE snapshot query and ONE event stream", () => {
    const c = code(read("src/components/ops-deck/OpsDeckPage.tsx"));
    // One snapshot hook, one stream hook — matched at the call site so a second
    // subscription (e.g. a per-lane stream) cannot slip in unnoticed.
    expect(c.match(/useGetOpsSnapshot\(/g)).toHaveLength(1);
    expect(c.match(/useStreamWorkflowEvents\(/g)).toHaveLength(1);
    // ONE OpsPulse stream for the page, never one per lane (feature D4).
    expect(c.match(/useStreamOpsPulse\(/g)).toHaveLength(1);
    // No hand-rolled liveness beside them.
    expect(c).not.toContain("setInterval");
    expect(c).not.toContain("refetchInterval");
    // The stream's events are DEBOUNCED into an invalidation, never applied directly.
    expect(c).toContain("useDebouncedInvalidation");
    expect(c).toContain("onEvent: scheduleSnapshotInvalidation");
    // The pulse stream's terminal pulses ride the SAME debounce — a wave of
    // completions must cost one refetch, not one each.
    expect(c).toContain("onTerminal: scheduleSnapshotInvalidation");
    // …and it must never bump React state per pulse.
    expect(c).not.toContain("setPulseTick");
  });

  it("lane/rail/queue/vitals take their live activity as a PROP, never a stream", () => {
    // RunLane renders `liveActivity` (fed by the page's one pulse stream) and falls
    // back to the snapshot's lastActivity. It must not reach for the feed itself.
    const lane = code(read("src/components/ops-deck/RunLane.tsx"));
    expect(lane).toContain("liveActivity?: string;");
    expect(lane).toContain("doing now:");
    for (const pat of FORBIDDEN) {
      expect(lane, `RunLane must not contain \`${pat}\``).not.toContain(pat);
    }
  });

  it("the snapshot poll lives in the hook, at the file's 5s convention", () => {
    const c = code(read("src/api/workflows.ts"));
    expect(c).toContain("export function useGetOpsSnapshot");
    expect(c).toContain("refetchInterval: 5_000");
  });

  it("the page's own modals leak nothing into the static components", () => {
    // The lane's expanded grid is the ONLY place in this folder that fetches, and it
    // is mounted conditionally by RunLane — so a collapsed lane holds no query.
    const lane = code(read("src/components/ops-deck/RunLane.tsx"));
    expect(lane).toContain("expanded && runId ? <LaneExpanded");
    const expanded = code(read("src/components/ops-deck/LaneExpanded.tsx"));
    expect(expanded).toContain("useGetWorkflowStepRuns");
    // …and even it opens no stream of its own; the bead click opens the modal.
    expect(expanded).not.toContain("useStreamWorkflowEvents");
  });
});

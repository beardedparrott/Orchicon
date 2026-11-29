import { describe, expect, it } from "vitest";
import { QueryClient } from "@tanstack/query-core";

import { Conversation } from "@/api/gen/orchicon/api/v1/ask_orchicon_pb";
import { askKeys, seedConversationCache } from "@/api/askOrchicon";

describe("seedConversationCache", () => {
  it("seeds both detail and list caches when fullsend changes so neither stays stale", () => {
    const qc = new QueryClient();
    const initial = new Conversation({ id: "c1", projectId: "p1", fullsend: false });
    const other = new Conversation({ id: "c2", projectId: "p2", fullsend: false });
    qc.setQueryData(askKeys.conversation("c1"), initial);
    qc.setQueryData(askKeys.conversations, [initial, other]);

    const updated = new Conversation({ id: "c1", projectId: "p1", fullsend: true });
    seedConversationCache(qc, "c1", updated, { fullsend: true });

    expect(qc.getQueryData<Conversation>(askKeys.conversation("c1"))?.fullsend).toBe(true);
    expect(
      qc.getQueryData<Conversation[]>(askKeys.conversations)?.find((c) => c.id === "c1")?.fullsend,
    ).toBe(true);
    expect(
      qc.getQueryData<Conversation[]>(askKeys.conversations)?.find((c) => c.id === "c2")?.fullsend,
    ).toBe(false);
  });

  it("patches cached fullsend in place even when mutation response omits conversation", () => {
    const qc = new QueryClient();
    const initial = new Conversation({ id: "c1", fullsend: true });
    qc.setQueryData(askKeys.conversation("c1"), initial);
    qc.setQueryData(askKeys.conversations, [initial]);

    seedConversationCache(qc, "c1", undefined, { fullsend: false });

    expect(qc.getQueryData<Conversation>(askKeys.conversation("c1"))?.fullsend).toBe(false);
    expect(qc.getQueryData<Conversation[]>(askKeys.conversations)?.[0]?.fullsend).toBe(false);
  });

  it("seeds conversation detail on create or project move", () => {
    const qc = new QueryClient();
    const moved = new Conversation({ id: "c1", projectId: "p-new" });
    qc.setQueryData(askKeys.conversations, [new Conversation({ id: "c1", projectId: "p-old" })]);

    seedConversationCache(qc, "c1", moved);

    expect(qc.getQueryData<Conversation>(askKeys.conversation("c1"))?.projectId).toBe("p-new");
    expect(qc.getQueryData<Conversation[]>(askKeys.conversations)?.[0]?.projectId).toBe("p-new");
  });
});

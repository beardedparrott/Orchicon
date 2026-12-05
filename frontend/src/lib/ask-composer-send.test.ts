// Regression tests for the Ask composer's send-lock and interject state (the
// "stuck Send button" fix). These cover the three pure helpers extracted from
// ask-orchicon.tsx: the send-lock guard, the interject state updater, and the
// turnStarted ack merge.
import { describe, it, expect } from "vitest";
import {
  shouldSendLockGuard,
  interjectStreamState,
  turnStartedStreamState,
} from "@/lib/ask-composer-send";

describe("shouldSendLockGuard", () => {
  it("does NOT lock while a turn is streaming — a submit during a stream is a deliberate interject", () => {
    // The old guard (`sending && !isStreaming`) never fired here, but the new
    // guard must also not fire: interjecting mid-stream is allowed.
    expect(shouldSendLockGuard(true, true, "reply-1")).toBe(false);
    expect(shouldSendLockGuard(true, true, null)).toBe(false);
  });

  it("does NOT lock once the turn is acked (pendingReplyId) even when sending is still true", () => {
    // THE STUCK-SEND CASE: sending stays true across the whole stream lifetime
    // (onSend awaits runStream), but the server owns the turn. A stop or a
    // conversation switch must not wedge the composer.
    expect(shouldSendLockGuard(true, false, "reply-1")).toBe(false);
  });

  it("DOES lock a second submit while the first still awaits its ack (double-click)", () => {
    expect(shouldSendLockGuard(true, false, null)).toBe(true);
  });

  it("does NOT lock the first submit", () => {
    expect(shouldSendLockGuard(false, false, null)).toBe(false);
  });

  it("never locks when nothing is pending and nothing is streaming", () => {
    expect(shouldSendLockGuard(false, true, "reply-1")).toBe(false);
  });

  it("releases the lock when the stream slot is no longer owned (switched conversation / stopped turn)", () => {
    // THE OTHER HALF OF THE WEDGE: `sending` is component-global and onSend resolves
    // only when the stream ends, so after a switch to an idle conversation (or a Stop)
    // the stale lock must NOT swallow the next Send. The slot is the authority.
    expect(shouldSendLockGuard(true, false, null, false)).toBe(false);
  });

  it("still locks a double-click while the slot IS owned and unacked", () => {
    expect(shouldSendLockGuard(true, false, null, true)).toBe(true);
  });

  it("defaults to an owned slot, so an unknown slot keeps the double-click guard", () => {
    // A caller that does not know the slot (the hero composer, no conversation yet)
    // gets the conservative behaviour: only a real double-click is swallowed.
    expect(shouldSendLockGuard(true, false, null)).toBe(true);
  });
});

describe("interjectStreamState", () => {
  it("preserves pendingReplyId and items so a pre-ack failure cannot drop the running reply", () => {
    const prev = { pendingReplyId: "reply-42", items: [{ type: "text", value: "hi" }] };
    const next = interjectStreamState(prev);
    expect(next.pendingReplyId).toBe("reply-42");
    expect(next.items).toBe(prev.items);
  });

  it("preserves a null pendingReplyId (fresh interject before any ack)", () => {
    const next = interjectStreamState({ pendingReplyId: null, items: [] });
    expect(next.pendingReplyId).toBe(null);
    expect(next.items).toEqual([]);
  });
});

describe("turnStartedStreamState", () => {
  it("keeps the transcript when the ack carries the reply the slot already shows (interject case)", () => {
    const prev = { pendingReplyId: "reply-42", items: [{ type: "text", value: "hi" }] };
    expect(turnStartedStreamState(prev, "reply-42").keepItems).toBe(true);
  });

  it("clears the transcript for a NEW reply id (fresh send)", () => {
    const prev = { pendingReplyId: "reply-42", items: [{ type: "text", value: "hi" }] };
    expect(turnStartedStreamState(prev, "reply-99").keepItems).toBe(false);
  });
});
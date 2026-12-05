// The GUI half of the "stuck Send button" fix (AC4): the pure helpers are pinned by
// src/lib/ask-composer-send.test.ts, but a helper nobody CALLS fixes nothing. The repo idiom
// for route-level contracts with no jsdom is a source assertion (see
// -ask-verb-rotation-wiring.test.ts / -ask-compact-progress.test.ts), so this test reads the
// route source and asserts the three load-bearing facts:
//
//  1. ChatInputField no longer guards with a component-global `sending && !isStreaming` that
//     spans the whole stream lifetime — the guard goes through shouldSendLockGuard and takes
//     the slot-ownership fact with it.
//  2. The page passes that fact in, derived from the ACTIVE conversation's stream slot, so a
//     switch to an idle conversation releases a lock left behind by another one.
//  3. interjectStreaming no longer clears pendingReplyId/items before the ack, and the
//     turnStarted ack keeps the transcript when it carries the reply already on screen.

import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";

const src = fs.readFileSync(path.join(__dirname, "ask-orchicon.tsx"), "utf8");

// The composer's submit path, from `const handleSubmit` to the next useCallback.
function handleSubmitBody(): string {
  const start = src.indexOf("const handleSubmit = useCallback");
  expect(start, "ChatInputField's handleSubmit exists").not.toBe(-1);
  const end = src.indexOf("const handleKeyDown", start);
  return src.slice(start, end === -1 ? undefined : end);
}

function interjectBody(): string {
  const start = src.indexOf("const interjectStreaming = useCallback");
  expect(start, "interjectStreaming exists").not.toBe(-1);
  const end = src.indexOf("const handleCompactConversation", start);
  return src.slice(start, end === -1 ? undefined : end);
}

describe("ask-orchicon composer send-lock — the wiring (GUI half of AC4)", () => {
  it("guards the submit through shouldSendLockGuard, not a component-global sending && !isStreaming", () => {
    const body = handleSubmitBody();
    expect(body).toContain("shouldSendLockGuard(");
    // The wedge itself: the old guard, verbatim, must be gone from the submit path.
    expect(body).not.toContain("if (sending && !isStreaming) return;");
    // ...and the slot-ownership fact must reach it, or a stale lock still survives a switch.
    expect(body).toContain("slotOwned");
  });

  it("derives the lock's slot ownership from the active conversation's stream slot", () => {
    // slotOwned is the page-level fact ChatInputField consumes: streaming OR an acked reply.
    expect(src).toContain("const slotOwned = isStreaming || pendingReplyId !== null;");
    // And it is passed down, not merely computed.
    expect(src).toMatch(/<ChatInputField[\s\S]{0,900}?pendingReplyId=/);
  });

  it("interjectStreaming preserves the running reply's identity and transcript until the ack", () => {
    const body = interjectBody();
    expect(body).toContain("interjectStreamState(prev)");
    // The two clears that made a pre-ack failure drop isStreaming with the interjection lost.
    expect(body).not.toContain("pendingReplyId: null,");
    expect(body).not.toContain("items: [],");
  });

  it("the turnStarted ack keeps the transcript when it carries the reply already on screen", () => {
    expect(src).toContain("turnStartedStreamState(prev, assistantMessageId)");
  });
});

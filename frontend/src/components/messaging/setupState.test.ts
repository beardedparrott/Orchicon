// setupState.test.ts — pure-logic coverage of the Messaging wizard's derived state (epic 9/11).
import { describe, expect, it } from "vitest";

import {
  ALERT_CLASSES,
  DEFAULT_FULLSEND_TTL_SECONDS,
  MODE_OPTIONS,
  TTL_OPTIONS,
  parseAlertPrefs,
  setupStepFor,
  slackDmUrl,
  validateTokenPrefix,
} from "./setupState";
import type {
  MessagingConnection,
  MessagingLink,
} from "@/api/gen/orchicon/api/v1/messaging_pb";

function conn(creds: string[]): MessagingConnection {
  return {
    credentials: creds.map((key) => ({ key, secretId: `sec-${key}` })),
  } as unknown as MessagingConnection;
}

function link(identityId: string, revoked = false): MessagingLink {
  return {
    orchiconUserId: identityId,
    revokedAt: revoked ? ({ seconds: 1n } as never) : undefined,
  } as unknown as MessagingLink;
}

describe("setupStepFor (resumable progress, plan D7)", () => {
  it("resumes at step 1 with no slack connection", () => {
    expect(setupStepFor(undefined, [], "me")).toBe(1);
  });

  it("resumes at step 2 when the connection has no token refs yet", () => {
    expect(setupStepFor(conn([]), [], "me")).toBe(2);
    expect(setupStepFor(conn(["app_token"]), [], "me")).toBe(2);
  });

  it("resumes at step 3 when tokens are saved but the caller is not linked", () => {
    const c = conn(["app_token", "bot_token"]);
    expect(setupStepFor(c, [], "me")).toBe(3);
    expect(setupStepFor(c, [link("other")], "me")).toBe(3);
    // A revoked link does not count as linked.
    expect(setupStepFor(c, [link("me", true)], "me")).toBe(3);
  });

  it("is done when the caller has an active link", () => {
    const c = conn(["app_token", "bot_token"]);
    expect(setupStepFor(c, [link("me")], "me")).toBe("done");
  });
});

describe("validateTokenPrefix (inline, before submit)", () => {
  it("flags an xoxp- token in the bot field as a user token", () => {
    expect(validateTokenPrefix("bot", "xoxp-abc")).toContain("user token");
    expect(validateTokenPrefix("bot", "xoxp-abc")).toContain("xoxb-");
  });

  it("flags an app token in the bot field and a bot/user token in the app field", () => {
    expect(validateTokenPrefix("bot", "xapp-1-abc")).toContain("other field");
    expect(validateTokenPrefix("app", "xoxb-abc")).toContain("App-Level Token");
    expect(validateTokenPrefix("app", "xoxp-abc")).toContain("user token");
  });

  it("accepts plausible prefixes and stays quiet while empty", () => {
    expect(validateTokenPrefix("bot", "")).toBeNull();
    expect(validateTokenPrefix("bot", "xoxb-2-abc")).toBeNull();
    expect(validateTokenPrefix("app", "xapp-1-abc")).toBeNull();
    expect(validateTokenPrefix("app", "garbage")).toContain("xapp-");
  });
});

describe("slackDmUrl", () => {
  it("builds the app_redirect deep link from team + bot ids", () => {
    expect(slackDmUrl("T123", "UBOT")).toBe(
      "https://slack.com/app_redirect?team=T123&channel=UBOT",
    );
  });
  it("returns empty when either id is missing (button is hidden)", () => {
    expect(slackDmUrl("", "UBOT")).toBe("");
    expect(slackDmUrl("T123", "")).toBe("");
  });
});

describe("option vocabularies", () => {
  it("offers the three bridge modes with wire values", () => {
    expect(MODE_OPTIONS.map((m) => m.value)).toEqual(["brainstorm", "iteration", "quick_work"]);
  });
  it("fullsend TTL options are 30m/1h/2h/4h/8h with a 2h default", () => {
    expect(TTL_OPTIONS.map((t) => t.value)).toEqual([1800, 3600, 7200, 14400, 28800]);
    expect(DEFAULT_FULLSEND_TTL_SECONDS).toBe(7200);
  });
  it("alert classes match the server wire keys", () => {
    expect(ALERT_CLASSES.map((c) => c.key)).toEqual([
      "work_item", "run_failed", "run_succeeded", "approval", "recovery", "automation", "stalled",
    ]);
  });
});

describe("parseAlertPrefs", () => {
  it("falls back to the important preset on absent or invalid JSON", () => {
    expect(parseAlertPrefs(undefined).preset).toBe("important");
    expect(parseAlertPrefs("{not json").preset).toBe("important");
    expect(parseAlertPrefs('"string"').preset).toBe("important");
  });
  it("reads preset, class booleans and reply_footer", () => {
    const prefs = parseAlertPrefs(
      JSON.stringify({ preset: "everything", classes: { run_succeeded: false }, reply_footer: true }),
    );
    expect(prefs.preset).toBe("everything");
    expect(prefs.classes).toEqual({ run_succeeded: false });
    expect(prefs.reply_footer).toBe(true);
  });
  it("ignores unknown preset values and non-boolean class entries", () => {
    const prefs = parseAlertPrefs(JSON.stringify({ preset: "banana", classes: { approval: "yes" } }));
    expect(prefs.preset).toBe("important");
    expect(prefs.classes).toEqual({});
  });
});
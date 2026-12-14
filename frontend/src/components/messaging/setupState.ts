// setupState.ts — the PURE logic of the Control → Messaging Slack setup wizard (epic 9/11).
//
// Everything here is deterministic and React-free so it is unit-testable without jsdom: which
// step the wizard resumes at (derived from server state, plan D7 — no local wizard store), the
// inline token-prefix validation, the Slack DM deep link, and the fixed option vocabularies
// (modes, alert classes, fullsend TTLs).
import type {
  MessagingConnection,
  MessagingLink,
} from "@/api/gen/orchicon/api/v1/messaging_pb";
import { CONVERSATION_MODES } from "@/lib/conversationModes";
import { ConversationMode } from "@/api/gen/orchicon/api/v1/ask_orchicon_pb";

// --- resumable setup step (plan D7) -----------------------------------------------------

export type SetupStep = 1 | 2 | 3 | "done";

export const STEP_TITLES: Record<SetupStep, string> = {
  1: "Create the app",
  2: "Paste tokens",
  3: "Link your account",
  done: "Status",
};

/** hasCred reports whether the connection stores a credential ref for the key. */
export function hasCred(conn: MessagingConnection | undefined, key: string): boolean {
  return !!conn?.credentials.some((c) => c.key === key);
}

/**
 * setupStepFor derives the wizard's resume point from SERVER state only:
 *   no slack connection            ⇒ 1 (create the app)
 *   connection, no bot+app tokens ⇒ 2 (paste tokens) — a half-finished setup persists as a
 *                                    disabled connection created at "Save & check"
 *   tokens but no active link for the caller ⇒ 3 (link your account)
 *   linked                         ⇒ "done" (status page)
 */
export function setupStepFor(
  conn: MessagingConnection | undefined,
  links: MessagingLink[],
  identityId: string,
): SetupStep {
  if (!conn) return 1;
  if (!(hasCred(conn, "bot_token") && hasCred(conn, "app_token"))) return 2;
  const linked = links.some(
    (l) => l.orchiconUserId === identityId && !l.revokedAt,
  );
  return linked ? "done" : 3;
}

// --- inline token-prefix validation -------------------------------------------------------

export type TokenField = "app" | "bot";

/**
 * validateTokenPrefix returns a plain-English error to show UNDER the field while the user
 * types (before submit), or null when the value is empty (not yet judged) or plausible.
 * The bot field's user-token message is the AC2 evidence.
 */
export function validateTokenPrefix(field: TokenField, value: string): string | null {
  if (value === "") return null;
  if (field === "bot") {
    if (value.startsWith("xoxp-"))
      return "That's a user token (xoxp-). Paste the Bot User OAuth Token — it starts with xoxb-.";
    if (value.startsWith("xapp-"))
      return "That's the App-Level Token — it belongs in the other field.";
    if (!value.startsWith("xoxb-"))
      return "Bot tokens start with xoxb-.";
    return null;
  }
  // app field
  if (value.startsWith("xoxb-"))
    return "That's a bot token (xoxb-). Paste the App-Level Token — it starts with xapp-.";
  if (value.startsWith("xoxp-"))
    return "That's a user token (xoxp-). Paste the App-Level Token — it starts with xapp-.";
  if (!value.startsWith("xapp-"))
    return "App-level tokens start with xapp-.";
  return null;
}

// --- Slack deep link ---------------------------------------------------------------------

/**
 * slackDmUrl builds the "Open DM in Slack" link from the ids validation returned
 * (auth.test team_id + bot user id). Empty inputs ⇒ "" (the caller hides the button).
 */
export function slackDmUrl(teamId: string, botUserId: string): string {
  if (!teamId || !botUserId) return "";
  return `https://slack.com/app_redirect?team=${encodeURIComponent(teamId)}&channel=${encodeURIComponent(botUserId)}`;
}

// --- fixed option vocabularies -------------------------------------------------------------

/** Mode segmented control: the WIRE values the bridge reads (internal/messaging/commands.go),
 * with the labels/blurbs from the shared mode vocabulary. */
const MODE_WIRE: Record<number, string> = {
  [ConversationMode.BRAINSTORM]: "brainstorm",
  [ConversationMode.ITERATION]: "iteration",
  [ConversationMode.QUICK_WORK]: "quick_work",
};

export const MODE_OPTIONS: { value: string; label: string; blurb: string }[] =
  CONVERSATION_MODES.filter((m) => MODE_WIRE[m.value] !== undefined).map((m) => ({
    value: MODE_WIRE[m.value],
    label: m.label,
    blurb: m.blurb,
  }));

export const DEFAULT_MODE = "brainstorm";

/** Alert classes (wire keys from internal/channels/notifier/classes.go, doc-table order). */
export const ALERT_CLASSES: { key: string; label: string }[] = [
  { key: "work_item", label: "Work item succeeded / failed" },
  { key: "run_failed", label: "Run failed (no work item)" },
  { key: "run_succeeded", label: "Run succeeded (no work item)" },
  { key: "approval", label: "Approval required" },
  { key: "recovery", label: "Recovery escalated" },
  { key: "automation", label: "Automation finished" },
  { key: "stalled", label: "Execution stalled" },
];

export type AlertPreset = "important" | "everything" | "off";

export const ALERT_PRESETS: { value: AlertPreset; label: string }[] = [
  { value: "important", label: "Important only" },
  { value: "everything", label: "Everything" },
  { value: "off", label: "Off" },
];

export const DEFAULT_PRESET: AlertPreset = "important";

/** Fullsend time limit options (seconds); the default is 2 hours. */
export const TTL_OPTIONS: { value: number; label: string }[] = [
  { value: 1800, label: "30 minutes" },
  { value: 3600, label: "1 hour" },
  { value: 7200, label: "2 hours" },
  { value: 14400, label: "4 hours" },
  { value: 28800, label: "8 hours" },
];

export const DEFAULT_FULLSEND_TTL_SECONDS = 7200;

export const MAX_FAVOURITES = 10;

/** browserTimeZone is the quiet-hours default: the browser's IANA zone. */
export function browserTimeZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}

// --- alert prefs JSON (shape from internal/channels/notifier/prefs.go) ---------------------

export interface AlertPrefs {
  preset: AlertPreset;
  classes: Record<string, boolean>;
  // reply_footer is display-only until the notifier honours it (plan D, DECISION (revisitable)).
  reply_footer?: boolean;
}

/** parseAlertPrefs tolerates absent/invalid JSON and falls back to the preset default. */
export function parseAlertPrefs(json: string | undefined): AlertPrefs {
  if (!json) return { preset: DEFAULT_PRESET, classes: {} };
  try {
    const parsed = JSON.parse(json);
    if (typeof parsed !== "object" || parsed === null)
      return { preset: DEFAULT_PRESET, classes: {} };
    const preset =
      parsed.preset === "everything" || parsed.preset === "off"
        ? parsed.preset
        : parsed.preset === "important"
          ? "important"
          : DEFAULT_PRESET;
    const classes: Record<string, boolean> = {};
    if (typeof parsed.classes === "object" && parsed.classes !== null) {
      for (const c of ALERT_CLASSES) {
        if (typeof parsed.classes[c.key] === "boolean") classes[c.key] = parsed.classes[c.key];
      }
    }
    const prefs: AlertPrefs = { preset, classes };
    if (typeof parsed.reply_footer === "boolean") prefs.reply_footer = parsed.reply_footer;
    return prefs;
  } catch {
    return { preset: DEFAULT_PRESET, classes: {} };
  }
}
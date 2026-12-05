// note — the "Note to Agent" loop: turn what the operator typed, plus the file
// they were looking at, into ONE message the conversation can act on.
//
// WHY A HELPER AND NOT INLINE STRING BUILDING: the message is a contract with the
// model. It must (a) never be empty, (b) carry the active file so the model knows
// what "this" means, and (c) carry the file's CONTENTS when they are small enough,
// so a note about a 40-line SVG does not send the model off to re-read the file
// (an extra tool call, and a chance to read a different revision).
//
// The 64 KiB ceiling is deliberate: a whole asset in a chat message is a lot of
// context, and a large one is better referenced by path than pasted.

import { baseName } from "./assetKind";

/** Largest asset body embedded in a note. Beyond this, only the path is sent. */
export const NOTE_CONTENT_LIMIT = 64 * 1024;

export interface NoteInput {
  /** What the operator typed. May be empty or whitespace-only. */
  text: string;
  /** The file the note is about, or "" when nothing is loaded. */
  path: string;
  /** That file's contents, when the Designer has them. */
  content?: string;
}

/**
 * buildNoteText — the message to send, or `null` when there is nothing to send.
 *
 * "Nothing" means no text AND no file: an empty note about no file would post a
 * blank message into the conversation, which is the one outcome worse than not
 * posting.
 */
export function buildNoteText(input: NoteInput): string | null {
  const text = (input.text ?? "").trim();
  const path = (input.path ?? "").trim();
  const content = input.content;

  if (!text && !path) return null;

  // A note about a file gets the file named, so the model can act on it even when
  // the note itself says nothing about which file.
  const header = path ? `Regarding \`${path}\`: ` : "";

  // Contents only when they are text and small enough to be useful inline.
  const embeddable =
    typeof content === "string" &&
    content.length > 0 &&
    content.length <= NOTE_CONTENT_LIMIT &&
    // A binary body (an `.aseprite`, a decoded `.gif`) must not go into a chat
    // message: it would arrive as mojibake and cost tokens. A NUL byte in the
    // body is the tell. This is a string test rather than a regex literal on
    // purpose: the `no-control-regex` lint rule rejects a control character
    // inside a regex, and `includes` is behaviour-identical here.
    !content.includes("\u0000");

  if (!embeddable) return `${header}${text}`.trim() || null;

  return [
    `${header}${text}`.trim(),
    "",
    "Current contents:",
    "```",
    content,
    "```",
  ].join("\n");
}

/**
 * noteSummary — the one-line description the composer shows for a pending note
 * ("note about assets/hero.svg"), kept out of the send path so it cannot drift.
 */
export function noteSummary(input: NoteInput): string {
  const text = (input.text ?? "").trim();
  const path = (input.path ?? "").trim();
  const name = path ? baseName(path) : text.slice(0, 40);
  return name ? `note about ${name}` : "note";
}

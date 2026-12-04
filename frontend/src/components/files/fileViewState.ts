// fileViewState — the pure classification of a directory listing or a file read
// into the ONE state its pane renders.
//
// WHY THIS IS A SEPARATE, PURE MODULE: the whole point of the file rail is
// that a degraded state is never disguised as a healthy one. "Empty directory"
// is a real answer; "the RPC failed" is not, and the two must never share a
// rendering. Encoding that as a total function over the query snapshot makes
// the ordering testable in node (no jsdom in this repo) and makes it impossible
// for a component to accidentally check `entries.length === 0` before it checks
// `error`.
//
// ORDER IS THE CONTRACT: error FIRST, then loading, then emptiness.

import { Code, ConnectError } from "@connectrpc/connect";

import type {
  FileTreeEntry,
  ReadProjectFileResponse,
} from "@/api/gen/orchicon/api/v1/project_pb";
import { isMarkdownPath, languageForPath } from "./fileLanguage";

export type DirState =
  | { kind: "loading" }
  | { kind: "no-project-dir" }
  | { kind: "error"; message: string }
  | { kind: "empty" }
  | { kind: "entries"; entries: FileTreeEntry[] };

export type FileState =
  /** nothing selected yet */
  | { kind: "idle" }
  | { kind: "loading" }
  | { kind: "no-project-dir" }
  /** a durable refusal (bad path, gone, protected location) */
  | { kind: "refused"; message: string }
  /** anything else: transport failure, Internal, unexpected */
  | { kind: "error"; message: string }
  | { kind: "binary"; name: string; size: number; mediaType: string }
  | { kind: "text"; name: string; text: string; size: number; returned: number;
      truncated: boolean; language: string | null; markdown: boolean };

// Codes that mean "the server understood and declined" rather than "something
// went wrong". Retrying them is pointless and rendering them as a generic
// failure understates what the operator can do about them.
const REFUSAL_CODES: ReadonlySet<Code> = new Set([
  Code.InvalidArgument,
  Code.NotFound,
  Code.PermissionDenied,
  Code.FailedPrecondition,
]);

/**
 * isNoProjectDir reports whether an error is specifically "this project has no
 * project_dir configured".
 *
 * It MUST also match the message: the backend returns FailedPrecondition for
 * BOTH "project_dir is not set" (internal/project/service.go:632,
 * readfile.go:49) and "project_dir is not accessible" / "protected location"
 * (readfile.go:57-71). Only the first is the actionable "configure a directory"
 * state; the others are refusals with a different remedy.
 */
export function isNoProjectDir(err: unknown): boolean {
  if (!(err instanceof ConnectError)) return false;
  return (
    err.code === Code.FailedPrecondition &&
    /project_dir is not set/i.test(err.rawMessage ?? err.message ?? "")
  );
}

/** messageOf extracts a human message from anything thrown by a query. */
export function messageOf(err: unknown): string {
  if (err instanceof ConnectError) {
    return err.rawMessage || err.message || "request refused";
  }
  if (err instanceof Error) return err.message || "connection failed";
  return "connection failed";
}

/** basenameOf splits a path on either slash for display. */
function nameOf(path: string): string {
  const parts = path.split(/[/\\]/);
  return parts[parts.length - 1] || path;
}

/**
 * classifyDirState maps a directory-listing query snapshot to its state.
 *
 * The error branch is FIRST, so a failed RPC can never render as "empty".
 */
export function classifyDirState(q: {
  isLoading: boolean;
  error: unknown;
  entries?: FileTreeEntry[];
}): DirState {
  if (q.error) {
    if (isNoProjectDir(q.error)) return { kind: "no-project-dir" };
    return { kind: "error", message: messageOf(q.error) };
  }
  if (q.isLoading) return { kind: "loading" };
  const entries = q.entries ?? [];
  if (entries.length === 0) return { kind: "empty" };
  return { kind: "entries", entries };
}

/**
 * classifyFileState maps a file-read query snapshot to its state.
 *
 * A binary file is NEVER decoded: `binary` carries only metadata, and there is
 * deliberately no `text` field on it, so a caller cannot render bytes as prose
 * by accident.
 */
export function classifyFileState(q: {
  path: string;
  isLoading: boolean;
  error: unknown;
  data?: ReadProjectFileResponse;
}): FileState {
  if (!q.path) return { kind: "idle" };
  if (q.error) {
    if (isNoProjectDir(q.error)) return { kind: "no-project-dir" };
    if (q.error instanceof ConnectError && REFUSAL_CODES.has(q.error.code)) {
      return { kind: "refused", message: messageOf(q.error) };
    }
    return { kind: "error", message: messageOf(q.error) };
  }
  if (q.isLoading || !q.data) return { kind: "loading" };

  const d = q.data;
  const name = nameOf(q.path);
  const size = Number(d.size);
  if (d.isBinary) {
    return { kind: "binary", name, size, mediaType: d.mediaType };
  }
  const returned = d.content.byteLength;
  return {
    kind: "text",
    name,
    text: decodeText(d.content),
    size,
    returned,
    truncated: d.truncated,
    language: languageForPath(q.path),
    markdown: isMarkdownPath(q.path),
  };
}

/** formatBytes renders a byte count for humans (0 B, 1.5 KiB, 2.0 MiB). */
export function formatBytes(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "0 B";
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let v = n;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i += 1;
  }
  // Bytes are integers; larger units read better with one decimal.
  return i === 0 ? `${Math.round(v)} B` : `${v.toFixed(1)} ${units[i]}`;
}

/**
 * decodeText turns wire bytes into a string, never throwing.
 *
 * `fatal: false` is the point: a file that is not quite valid UTF-8 (a stray
 * Latin-1 byte in an otherwise-textual file) must render with replacement
 * characters rather than blanking the pane.
 */
export function decodeText(bytes: Uint8Array): string {
  return new TextDecoder("utf-8", { fatal: false }).decode(bytes);
}

// FileContent — the right-hand pane of the file rail: one file, in exactly one
// of the honest states the read can produce.
//
// EVERY DEGRADED STATE IS ITS OWN RENDER. The states come from
// ./fileViewState, which resolves them error-FIRST, so this component never has
// to decide whether "no text" means "empty file", "binary", or "the RPC died" —
// it just renders the state it was given. `data-state` carries the state kind so
// tests (and the console) can assert which one landed.
//
// MARKDOWN: rendered through @/components/markdown.tsx — the SAME component the
// chat and work-item surfaces use, so file previews and transcripts cannot drift
// apart. A .md file additionally offers Preview / Source: Source is the
// syntax-highlighted raw text, Preview is the rendered tree.
//
// HIGHLIGHTER: imported LAZILY. `HighlightedCode` pulls highlight.js core plus
// ~16 grammars (~130 KB), and the file rail is mounted on the Ask and Execution
// pages — paying that in the main entry chunk for a pane the operator may never
// open is not acceptable. The dynamic import puts it in its own chunk; until it
// resolves the pane shows the plain-text <pre> below, which is also what a test
// harness sees when it renders synchronously (renderToStaticMarkup does not
// resolve lazy components — it renders the Suspense fallback).

import { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { ComponentType } from "react";

import { Markdown } from "@/components/markdown";
import { cn } from "@/lib/utils";

import { FindInFileBar } from "./FindInFileBar";
import {
  FIND_ACTIVE_CLASS,
  FIND_MATCH_CLASS,
  findTextMatches,
  splitByMatches,
} from "./findInFile";
import type { TextMatch } from "./findInFile";
import { formatBytes } from "./fileViewState";
import type { FileState } from "./fileViewState";
import { useFindInFile } from "./useFindInFile";

/**
 * The component contract a code view must satisfy (HighlightedCode or a test double).
 *
 * `matches`/`activeMatch` are OPTIONAL so an existing double keeps type-checking;
 * a view that supports in-file search marks its matches and scrolls the active one
 * into view (HighlightedCode does; the plain fallback in this file does too).
 */
export type CodeView = ComponentType<{
  code: string;
  language: string | null;
  matches?: TextMatch[];
  activeMatch?: number;
}>;

const LazyHighlightedCode = lazy(() => import("./HighlightedCode"));

export type MarkdownView = "preview" | "source";

/**
 * FileView selects WHICH half of the contract this pane renders, so the /files
 * page can show the source and the preview SIDE BY SIDE instead of behind a
 * toggle.
 *
 * - "auto" (default): today's behaviour — the markdown Preview/Source toggle
 *   lives in the header. The rails keep the default, so their rendering is
 *   unchanged.
 * - "source": always the highlighted source, never the toggle.
 * - "preview": the rendered markdown for a markdown text state; every other
 *   state renders ONE muted no-preview note (role="status", never alert) so a
 *   binary/error/truncated state is announced once — in the code pane — and not
 *   repeated beside it.
 */
export type FileView = "auto" | "source" | "preview";

export interface FileContentProps {
  state: FileState;
  /** "auto" (default) keeps the markdown toggle; "source"/"preview" pin a pane. */
  view?: FileView;
  /**
   * Override the code view. Production leaves this undefined and gets the lazy
   * highlight.js chunk; the node test harness injects the eagerly-imported
   * component so a synchronous render can assert the highlighted spans.
   */
  codeView?: CodeView;
  className?: string;
}

const BASES = "flex min-h-0 flex-1 flex-col overflow-hidden";

/** StateBanner is the shared shape of every non-content state. */
function StateBanner({
  kind,
  title,
  detail,
  tone = "muted",
}: {
  kind: string;
  title: string;
  detail?: string;
  tone?: "muted" | "error" | "warn";
}) {
  const toneClass =
    tone === "error"
      ? "border-destructive/40 bg-destructive/10 text-destructive"
      : tone === "warn"
        ? "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-400"
        : "border-border/40 bg-muted/40 text-muted-foreground";
  return (
    <div
      // role="alert" ONLY for failures: a screen reader must announce a refusal
      // or a transport error, and must NOT announce "this file is binary" as if
      // something broke.
      role={tone === "error" ? "alert" : "status"}
      data-state={kind}
      className={cn("m-3 rounded-md border px-3 py-2 text-xs", toneClass)}
    >
      <div className="font-medium">{title}</div>
      {detail && <div className="mt-0.5 break-words opacity-80">{detail}</div>}
    </div>
  );
}

/**
 * PlainCode is the Suspense fallback AND the no-language path: raw text in a
 * <pre>, no highlighter, no byte-rendering risk.
 */
function PlainCode({
  code,
  language,
  matches,
  activeMatch,
}: {
  code: string;
  language: string | null;
  matches?: TextMatch[];
  activeMatch?: number;
}) {
  // In-file search (AC2): the no-highlighter path renders <mark> nodes through
  // splitByMatches — plain React children, no HTML injection, no hljs import.
  const segments = matches && matches.length > 0 ? splitByMatches(code, matches) : null;
  return (
    <pre
      data-highlight="plain"
      data-language={language ?? "none"}
      data-find-count={matches?.length ?? 0}
      className="file-code m-0 overflow-auto p-3 font-mono text-xs leading-relaxed"
    >
      <code>
        {segments
          ? segments.map((seg, i) =>
              seg.match === null ? (
                seg.text
              ) : (
                <mark
                  key={i}
                  data-find-match={seg.match}
                  data-find-active={seg.match === activeMatch ? "true" : undefined}
                  className={seg.match === activeMatch ? FIND_ACTIVE_CLASS : FIND_MATCH_CLASS}
                >
                  {seg.text}
                </mark>
              ),
            )
          : code}
      </code>
    </pre>
  );
}

/**
 * PreviewPane is the "preview" half of the pinned-pane contract.
 *
 * It renders the rendered markdown for a markdown text state, and ONE muted
 * note for everything else. The note is deliberately role="status" and not
 * role="alert": "there is nothing to preview here" is not a failure, and the
 * pane beside this one already carries whichever alert is real. That is also why
 * the truncated notice is NOT repeated here — the code pane owns it.
 */
function PreviewPane({
  state,
  memoText,
  className,
}: {
  state: FileState;
  memoText: string;
  className?: string;
}) {
  if (state.kind === "text" && state.markdown && memoText !== "") {
    return (
      <div data-state="text" data-file-view="preview" className={cn(BASES, className)}>
        <div className="flex shrink-0 items-center gap-2 border-b border-border/40 px-3 py-1.5">
          <span className="truncate font-mono text-[11px] font-medium" title={state.name}>
            {state.name}
          </span>
          <span className="ml-auto shrink-0 text-[10px] text-muted-foreground">Preview</span>
        </div>
        <div className="min-h-0 flex-1 overflow-auto">
          <div data-md-render="preview" className="p-4">
            <Markdown>{memoText}</Markdown>
          </div>
        </div>
      </div>
    );
  }

  const note =
    state.kind === "idle"
      ? "Select a Markdown file to preview it."
      : state.kind === "text"
        ? "No rendered preview for this file type — its source is shown alongside."
        : "Nothing to preview.";

  return (
    <div
      role="status"
      data-state="no-preview"
      data-preview-of={state.kind}
      className={cn(
        BASES,
        "items-center justify-center p-6 text-center text-xs text-muted-foreground",
        className,
      )}
    >
      {note}
    </div>
  );
}

export function FileContent({ state, codeView, className, view = "auto" }: FileContentProps) {
  // Preview/Source is a per-view preference, not persisted app state: it lives
  // with the mounted pane. Hooks run unconditionally, above every return.
  const [mdView, setMdView] = useState<MarkdownView>("preview");
  const CodeView = codeView;

  const text = state.kind === "text" ? state.text : "";
  const memoText = useMemo(() => text, [text]);

  // --- in-file search (AC2) -------------------------------------------------
  // One controller for the whole pane. The search callback is memoised on the
  // file text, so unrelated re-renders do not re-scan the file.
  const search = useCallback(
    (q: string, cs: boolean) => findTextMatches(memoText, q, cs),
    [memoText],
  );
  const find = useFindInFile(search);
  const scrollRef = useRef<HTMLDivElement>(null);

  // Scroll the active match into view on every Next/Prev (and on the first match
  // after a query lands). Optional-call: jsdom has no scrollIntoView.
  useEffect(() => {
    if (!find.open || find.active < 0) return;
    scrollRef.current
      ?.querySelector<HTMLElement>('[data-find-active="true"]')
      ?.scrollIntoView?.({ block: "center", inline: "nearest" });
  }, [find.open, find.active, find.matches]);

  // D10: matches only make sense in SOURCE. Opening find while the markdown
  // preview is active switches the pane to source, so the marks are visible.
  useEffect(() => {
    if (!find.open) return;
    if (state.kind === "text" && state.markdown && view === "auto" && mdView === "preview") {
      setMdView("source");
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [find.open]);
  const findMatchesForView = find.open ? find.matches : undefined;

  if (view === "preview") {
    // BEFORE the state ladder: a pinned preview pane answers every state with
    // either rendered markdown or a single note, so a binary/error state is
    // rendered exactly once (in the code pane) rather than three times.
    return <PreviewPane state={state} memoText={memoText} className={className} />;
  }

  if (state.kind === "idle") {
    return (
      <div
        data-state="idle"
        className={cn(BASES, "items-center justify-center p-6 text-center text-xs text-muted-foreground", className)}
      >
        Select a file to view its contents.
      </div>
    );
  }

  if (state.kind === "loading") {
    return (
      <div
        data-state="loading"
        className={cn(BASES, "items-center justify-center p-6 text-xs text-muted-foreground", className)}
      >
        Loading file…
      </div>
    );
  }

  if (state.kind === "no-project-dir") {
    // DISTINCT from a generic error on purpose: the remedy is "set the project
    // directory", not "retry". Comes from CodeFailedPrecondition with
    // "project_dir is not set" (internal/project/readfile.go:49).
    return (
      <StateBanner
        kind="no-project-dir"
        title="No project directory configured"
        detail="This project has no project_dir set, so there is nothing to browse. Set the project directory on the project to use the file browser."
        tone="warn"
      />
    );
  }

  if (state.kind === "refused") {
    return (
      <StateBanner
        kind="refused"
        title="That file can't be opened"
        detail={`${state.message}. The browser is limited to this project's directory.`}
        tone="error"
      />
    );
  }

  if (state.kind === "error") {
    return (
      <StateBanner
        kind="error"
        title="Couldn't read that file"
        detail={`${state.message}. The contents shown would not be the file's, so nothing is shown.`}
        tone="error"
      />
    );
  }

  if (state.kind === "binary") {
    // NEVER decoded: the state carries no text field at all.
    return (
      <StateBanner
        kind="binary"
        title={`${state.name} is a binary file`}
        detail={`${formatBytes(state.size)}${state.mediaType ? ` · ${state.mediaType}` : ""}. Binary contents can't be shown as text.`}
      />
    );
  }

  // ---- text ----
  // A zero-byte file is a REAL, successful read — distinct from loading, from a
  // truncated read, and above all from an error. It must not render as a blank
  // pane that a reader would take for a failure.
  if (state.returned === 0 && state.text === "") {
    return (
      <div data-state="empty-file" className={cn(BASES, className)}>
        <div className="flex shrink-0 items-center gap-2 border-b border-border/40 px-3 py-1.5">
          <span className="truncate font-mono text-[11px] font-medium" title={state.name}>
            {state.name}
          </span>
          <span className="shrink-0 text-[10px] text-muted-foreground">0 B</span>
        </div>
        <div className="m-3 rounded-md border border-border/40 bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
          This file is empty.
        </div>
      </div>
    );
  }

  const isMarkdown = state.markdown;
  const showToggle = isMarkdown && view === "auto";
  const showSource = view === "source" || !isMarkdown || mdView === "source";

  return (
    <div
      data-state="text"
      data-file-view={view}
      className={cn(BASES, className)}
      // Cmd/Ctrl+F opens the find bar when focus is inside the pane (D4): the
      // handler is on the pane root so it only fires for a focused descendant.
      onKeyDown={(e) => {
        find.onPaneKeyDown(e);
      }}
    >
      <div className="flex shrink-0 items-center gap-2 border-b border-border/40 px-3 py-1.5">
        <span className="truncate font-mono text-[11px] font-medium" title={state.name}>
          {state.name}
        </span>
        <span className="shrink-0 text-[10px] text-muted-foreground">
          {formatBytes(state.size)}
          {state.language ? ` · ${state.language}` : ""}
        </span>
        {/* The find bar and the markdown toggle share one right-aligned cluster, so
            the layout does not shift when the bar opens or when a pane has no bar
            (markdown preview). */}
        <div className="ml-auto flex shrink-0 items-center gap-1">
          {/* view === "preview" already returned above. In markdown AUTO mode the
              bar stays visible even while the preview is showing (D10): opening
              find — by button or Ctrl+F — flips the pane to source, because a
              match you cannot see is not a match. */}
          {(showSource || view === "auto") && <FindInFileBar find={find} />}
          {showToggle && (
          <div className="flex shrink-0 items-center gap-1" role="group" aria-label="Markdown view">
            {(["preview", "source"] as const).map((v) => (
              <button
                key={v}
                type="button"
                onClick={() => setMdView(v)}
                aria-pressed={mdView === v}
                data-md-view={v}
                className={cn(
                  "rounded px-2 py-0.5 text-[10px] font-medium capitalize transition",
                  mdView === v
                    ? "bg-accent text-accent-foreground"
                    : "text-muted-foreground hover:text-foreground",
                )}
              >
                {v}
              </button>
            ))}
          </div>
          )}
        </div>
      </div>

      {state.truncated && (
        // The notice names BOTH numbers so "truncated" is not an abstraction:
        // the operator sees exactly how much of the file they are not looking at.
        <div
          role="status"
          data-state="truncated"
          className="shrink-0 border-b border-amber-500/40 bg-amber-500/10 px-3 py-1 text-[10px] text-amber-700 dark:text-amber-400"
        >
          Truncated: showing the first {formatBytes(state.returned)} of {formatBytes(state.size)}.
        </div>
      )}

      <div
        ref={scrollRef}
        tabIndex={0}
        data-testid="file-content-scroll"
        className="min-h-0 flex-1 overflow-auto outline-none"
      >
        {!showSource ? (
          <div data-md-render="preview" className="p-4">
            <Markdown>{memoText}</Markdown>
          </div>
        ) : (
          <div data-md-render={isMarkdown ? "source" : undefined}>
            <Suspense
              fallback={
                <PlainCode
                  code={memoText}
                  language={state.language}
                  matches={findMatchesForView}
                  activeMatch={find.active}
                />
              }
            >
              {CodeView ? (
                <CodeView
                  code={memoText}
                  language={state.language}
                  matches={findMatchesForView}
                  activeMatch={find.active}
                />
              ) : (
                <LazyHighlightedCode
                  code={memoText}
                  language={state.language}
                  matches={findMatchesForView}
                  activeMatch={find.active}
                />
              )}
            </Suspense>
          </div>
        )}
      </div>
    </div>
  );
}

export default FileContent;

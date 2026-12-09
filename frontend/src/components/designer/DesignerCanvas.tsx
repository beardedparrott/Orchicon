// DesignerCanvas — the Designer tab: one asset, five surfaces, save and note.
//
// It owns the SEAM between the pure Designer logic and the host route:
//  - it loads the asset (useDesignerAsset) and picks a surface from its kind;
//  - it hands text edits and pixel documents back through `onAssetChange`, and the
//    route persists them with WriteProjectFile — this component never writes;
//  - saving goes through `planSave` (components/designer/designerSave.ts) so the
//    routing rules are unit-tested rather than clicked;
//  - "Note" opens NotePopover, which attaches the active file context and sends
//    through `onSendNote`. It NEVER touches the composer itself.
//
// SAVING DOES NOT SEND A CHAT MESSAGE. That is the whole point of the loop: an
// operator iterating on a sprite should not have the conversation reply to their
// own save. Only the explicit "Note" button posts.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { MessageSquarePlus, Save } from "lucide-react";

import { cn } from "@/lib/utils";
import { useWriteProjectFile, writeAbsoluteFileBytes } from "@/api/projectFiles";
import type { DesignerAsset } from "@/lib/designer/asset";
import { assetKey, assetLabel, assetPath } from "@/lib/designer/asset";
import { blankDoc, loadDoc } from "@/lib/designer/loadDoc";
import { createDoc, type SpriteDoc } from "@/lib/designer/sprite";
import { compositeFrame } from "@/lib/designer/sprite";
import { encodeGif } from "@/lib/designer/gif";
import { composeSheet } from "@/lib/designer/sheet";
import { rgbaToPngBytes } from "@/lib/designer/png";
import { buildNoteText } from "@/lib/designer/note";
import { tableFormatFor } from "@/lib/designer/assetKind";
import { encodeTable, readXlsx, type TableFormat } from "@/lib/designer/xlsx";
import { parseDelimited, type Delimiter } from "@/lib/designer/csv";
import type { TableSheet } from "@/lib/designer/table";

import { HtmlDesigner } from "./HtmlDesigner";
import { MarkdownDesigner } from "./MarkdownDesigner";
import { NotePopover } from "./NotePopover";
import { PixelEditor } from "./PixelEditor";
import { BitmapSurface } from "./BitmapSurface";
import { SvgDesigner } from "./SvgDesigner";
import { TableDesigner } from "./TableDesigner";
import { useDesignerAsset } from "./useDesignerAsset";
import { draftSiblingPath, planSave, sidecarPaths } from "./designerSave";
import {
  clearDraft,
  deserializeDoc,
  loadDraft,
  saveDraft,
  serializeDoc,
  type DraftInput,
} from "./designerDraft";

/**
 * DRAFT_DEBOUNCE_MS — how long an edit waits before it is written to the draft store.
 *
 * 500 ms is the usual "settled" window: long enough that a burst of keystrokes in the SVG source
 * pane costs one localStorage write rather than one per character, short enough that an operator who
 * closes the tab immediately after typing still keeps the edit.
 */
const DRAFT_DEBOUNCE_MS = 500;

/**
 * tableSaveBytes — the bytes a table save writes.
 *
 * THE TARGET FORMAT COMES FROM THE SAVE PATH, not from the surface that is open: a `.csv` saved
 * to `out.xlsx` (a Save-as) becomes a workbook, and an `.xlsx` saved to `out.csv` becomes text.
 * A project asset always saves to its own path, so there the target is the format it opened as.
 *
 * WHY AN UNEDITED WORKBOOK WRITES ITS LOADED BYTES BACK: `sheets` is present only once the operator
 * has edited the grid. Without it, re-encoding would be a silent rewrite of a file nobody touched,
 * and the encoder cannot preserve the styles the reader drops. `text` covers the csv/tsv side, which
 * saves VERBATIM in the same family so an untouched file keeps its own quoting, EOL and trailing
 * newline.
 */
async function tableSaveBytes(input: {
  target: TableFormat;
  current: TableFormat | null;
  sheets: TableSheet[] | null;
  bytes: Uint8Array | null;
  text: string;
}): Promise<Uint8Array> {
  const { target, current, sheets, bytes, text } = input;
  const delimiter: Delimiter = current === "tsv" ? "\t" : ",";
  if (target === "xlsx") {
    if (sheets) return encodeTable("xlsx", sheets);
    if (current === "xlsx") return bytes ?? new Uint8Array(0);
    return encodeTable("xlsx", [{ name: "Sheet1", rows: parseDelimited(text, delimiter) }]);
  }
  if (current === "xlsx") {
    // A workbook saved as csv/tsv (a Save-as): the edited grid, else the file as it loaded.
    return encodeTable(target, sheets ?? (bytes ? await readXlsx(bytes) : []));
  }
  if (target === current) return new TextEncoder().encode(text);
  return encodeTable(target, [{ name: "", rows: parseDelimited(text, delimiter) }]);
}

export interface DesignerCanvasProps {
  asset: DesignerAsset | null;
  projectId: string;
  /** Called when the operator edits a text asset (svg/html). */
  onTextChange?: (path: string, text: string) => void;
  /** Called when the operator edits a pixel document. */
  onDocChange?: (path: string, doc: SpriteDoc) => void;
  /** Sends a note to the conversation. Resolve true on delivery. */
  onSendNote?: (text: string) => Promise<boolean>;
  /** Toast-style feedback; defaults to nothing (the route owns its toasts). */
  onNotice?: (message: string, kind: "success" | "error" | "info") => void;
  /**
   * Open a file at an ABSOLUTE host path, with no project association.
   *
   * Optional: a host that cannot edit outside projects (the TUI, an older embedding) simply
   * omits it and the field never renders — the surface stays exactly as it was.
   */
  onOpenAbsolutePath?: (path: string) => void;
  className?: string;
}

export function DesignerCanvas({
  asset,
  projectId,
  onTextChange,
  onDocChange,
  onSendNote,
  onNotice,
  onOpenAbsolutePath,
  className,
}: DesignerCanvasProps) {
  const state = useDesignerAsset(asset);
  const write = useWriteProjectFile();

  const [textDraft, setTextDraft] = useState<string | null>(null);
  const [doc, setDoc] = useState<SpriteDoc | null>(null);
  /**
   * tableSheets — the working copy of an `.xlsx` workbook: the SHEET model, not the bytes.
   * `null` means "nothing edited yet", which is what lets an unedited save write the loaded bytes
   * back untouched. csv/tsv never uses this — its edits are text, through `textDraft`.
   */
  const [tableSheets, setTableSheets] = useState<TableSheet[] | null>(null);
  /**
   * tableBytes — a workbook's bytes FROZEN at load, once per asset key.
   *
   * WHY FROZEN: TableDesigner re-seeds whenever its `bytes` PROP REFERENCE changes (its effect deps
   * are `[format, bytes]`). Handing it `state.bytes` straight through would re-seed — and drop the
   * operator's unsaved grid — on any refetch of the same file. This is the same reason `parsedKey`
   * exists for the pixel document.
   */
  const [tableBytes, setTableBytes] = useState<Uint8Array | null>(null);
  const [docError, setDocError] = useState<string | null>(null);
  const [savePathInput, setSavePathInput] = useState("");
  const [noteOpen, setNoteOpen] = useState(false);
  const [saveAsOpen, setSaveAsOpen] = useState(false);
  /** The absolute path being typed in the empty state. */
  const [absolutePathInput, setAbsolutePathInput] = useState("");
  /**
   * draftActive drives the "Draft (unsaved)" badge. It is true while the working copy holds an edit
   * the operator has NOT saved — set on the first edit, on a restored draft, and cleared on save or
   * on "Discard Draft".
   */
  const [draftActive, setDraftActive] = useState(false);
  /**
   * reloadNonce re-runs the seed effect so "Discard Draft" can re-read the file from disk. Bumping
   * it is the only way to get the ON-DISK bytes back into a canvas whose parsed key is already set.
   */
  const [reloadNonce, setReloadNonce] = useState(0);
  /**
   * dirty — the working copy differs from what is on disk. Kept in a REF, not state: it is read by
   * effects and timers that must see the value NOW, and flipping it must not re-render the canvas
   * on every keystroke.
   */
  const dirtyRef = useRef(false);
  /**
   * latest — the working copy as of the most recent render, so `flushDraft` can write it from a
   * timer or an unmount cleanup that has no access to the current closure's values.
   */
  const latestRef = useRef<{
    key: string | null;
    projectId: string;
    path: string;
    kind: string | null;
    text: string;
    doc: SpriteDoc | null;
    tableFormat: TableFormat | null;
    sheets: TableSheet[] | null;
  }>({
    key: null,
    projectId: "",
    path: "",
    kind: null,
    text: "",
    doc: null,
    tableFormat: null,
    sheets: null,
  });
  const debounceRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  /** Keys already told about a full draft store — the notice fires once per asset, not per keystroke. */
  const quotaNotifiedRef = useRef<Set<string>>(new Set());
  const seededKey = useRef<string | null>(null);
  // The asset whose bytes have ALREADY been turned into a document. Separate from
  // `seededKey` on purpose: the two fire at different times. Seeding happens on the
  // key change (before the load), parsing happens when the bytes ARRIVE — one ref
  // for both meant the parse was skipped forever, because the first pass sets the
  // key with `bytes === null` and every later pass then looks like "already seeded".
  const parsedKey = useRef<string | null>(null);
  // Declared before the Cmd/Ctrl+S effect below, which closes over it.
  const rootRef = useRef<HTMLDivElement>(null);
  // The "Note" button. NotePopover is anchored to THIS, not to the canvas: the
  // popover portals to <body> (the Designer pane is `overflow-hidden`), so it needs
  // an element whose viewport rect it can measure against.
  const noteButtonRef = useRef<HTMLButtonElement>(null);

  const key = asset ? assetKey(asset) : null;
  const kind = state.kind;
  /**
   * writeProjectId — the project a SAVE must target, which is the ASSET's own project.
   *
   * THE BUG THIS FIXES: the canvas was handed `effectiveProjectId` (the conversation's
   * current project) but writes went to whatever project the operator had picked in the
   * file rail. Open `Assets/.../landscape_preview.png` from project A while the
   * conversation sits on project B, and the save was sent to B's root with A's relative
   * path — the server correctly refused with "path is outside the project directory".
   *
   * A project asset carries its own projectId (see DesignerAsset), and that is the only
   * authority for where its bytes belong: the file IS in that project. The prop remains
   * the fallback for a URL asset, which has no project until the operator types a path.
   */
  const writeProjectId = asset?.source === "project" ? asset.projectId : projectId;
  /**
   * rasterSurface — BITMAP or PIXEL for an image asset.
   *
   * BITMAP IS THE DEFAULT, as agreed: pushing a large raster through SpriteDoc is
   * what produced the sheared 512px static (createDoc clamps both axes and the copy
   * had no stride remap). The operator can switch to the pixel tools explicitly, and
   * that choice is remembered PER FILE — a sprite opened twice must not need the
   * toggle setting twice.
   *
   * NO HEURISTIC: nothing inspects the bytes to guess which it is. A 64x64 sprite and
   * a 64x64 photo crop are the same file shape, and guessing wrong on the bitmap side
   * is lossy.
   */
  const [rasterSurface, setRasterSurface] = useState<"bitmap" | "pixel">(() => {
    if (!asset || asset.source !== "project") return "bitmap";
    try {
      const stored = localStorage.getItem(
        `orchicon:designer-surface:${asset.projectId}:${asset.path}`,
      );
      return stored === "pixel" ? "pixel" : "bitmap";
    } catch {
      return "bitmap";
    }
  });
  /** Persist the operator's surface choice for THIS file. */
  const chooseRasterSurface = useCallback(
    (next: "bitmap" | "pixel") => {
      setRasterSurface(next);
      // A docError belongs to the PIXEL parse. Leaving that surface must drop it, or
      // the error card keeps gating the bitmap render (`!docError` on both branches)
      // even though nothing on this route needs a SpriteDoc.
      if (next === "bitmap") {
        setDocError(null);
        parsedKey.current = null;
      }
      if (!asset || asset.source !== "project") return;
      try {
        localStorage.setItem(
          `orchicon:designer-surface:${asset.projectId}:${asset.path}`,
          next,
        );
      } catch {
        /* storage disabled: the choice still applies for this session */
      }
    },
    [asset],
  );
  /** The asset's own path (or attachment name) — what its extension and mime type describe. */
  // The FULL path (or the attachment name): the extension decides the surface and the
  // save encoding, and a bare label could have lost it.
  const assetName = asset ? (asset.source === "url" ? asset.name : asset.path) : "";
  /**
   * tableFormat — which tabular format this asset is, or null when it is not a table.
   *
   * "csv" is the fallback only for a table-kind asset with no decodable signal (a bare
   * `application/octet-stream` attachment): the grid can still edit and save it.
   */
  const tableFormat: TableFormat | null =
    kind === "table"
      ? (tableFormatFor(assetName, asset?.source === "url" ? asset.mimeType : undefined) ?? "csv")
      : null;
  // Text assets are edited as text (markdown and csv/tsv included); a pixel asset as a
  // document; an xlsx as a sheet model, which is not text and has no `currentText`.
  const isText =
    kind === "svg" ||
    kind === "html" ||
    kind === "markdown" ||
    (kind === "table" && tableFormat !== "xlsx");
  const currentText = textDraft ?? (isText ? state.text : "");

  /**
   * flushDraft — write the current working copy to the draft store, if it is dirty.
   *
   * THE ONLY WRITER IS localStorage: this never calls WriteProjectFile. An unsaved edit is a
   * suggestion, not a decision, so the file in project_dir is untouched until the operator presses
   * Save. Called from the debounce timer, from the asset-switch reset (BEFORE the reset wipes the
   * values), from the pagehide listener, and from unmount.
   */
  const flushDraft = useCallback(() => {
    if (debounceRef.current !== null) {
      clearTimeout(debounceRef.current);
      debounceRef.current = null;
    }
    const l = latestRef.current;
    if (!dirtyRef.current || !l.key || !l.projectId || !l.path) return;
    // A workbook's working copy is its sheet model; csv/tsv edits are text (the branch below);
    // a pixel document is a sprite.
    let draft: DraftInput;
    if (l.kind === "pixel" && l.doc) {
      draft = { kind: "sprite", doc: serializeDoc(l.doc) };
    } else if (l.tableFormat === "xlsx") {
      // Nothing edited means nothing to keep: an empty table draft would restore over the file
      // with a blank grid, which is worse than no draft.
      if (!l.sheets) return;
      draft = { kind: "table", sheets: l.sheets };
    } else {
      draft = { kind: "text", text: l.text };
    }
    const result = saveDraft(l.projectId, l.path, draft);
    if (result === "quota" && !quotaNotifiedRef.current.has(l.key)) {
      quotaNotifiedRef.current.add(l.key);
      onNotice?.("Draft too large to keep locally — Save to keep your edits.", "info");
    }
  }, [onNotice]);

  /** scheduleDraft — debounce a pending flush so a burst of edits costs one write. */
  const scheduleDraft = useCallback(() => {
    if (debounceRef.current !== null) clearTimeout(debounceRef.current);
    debounceRef.current = setTimeout(() => {
      debounceRef.current = null;
      flushDraft();
    }, DRAFT_DEBOUNCE_MS);
  }, [flushDraft]);

  // (Re)seed the working copy when a DIFFERENT asset is opened. Keyed on the asset
  // key rather than the loaded state, so a refetch of the same file does not drop
  // the operator's unsaved edit.
  useEffect(() => {
    if (!asset || !key) return;
    if (seededKey.current !== key) {
      // Flush the PREVIOUS asset's working copy FIRST: switching files is exactly when an unsaved
      // edit is easiest to lose, and everything below resets the values it reads.
      flushDraft();
      seededKey.current = key;
      parsedKey.current = null;
      dirtyRef.current = false;
      setTextDraft(null);
      setSavePathInput("");
      setNoteOpen(false);
      setSaveAsOpen(false);
      setDoc(null);
      setDocError(null);
      setTableSheets(null);
      setTableBytes(null);

      // Restore THIS file's draft, if one exists. Project assets only: a chat attachment has no
      // projectId:path identity to file it under, and its edits are never persisted.
      const path = asset.source === "project" ? asset.path : "";
      const draft =
        asset.source === "project" && path
          ? loadDraft(asset.projectId, path)
          : null;
      if (draft?.kind === "text") {
        setTextDraft(draft.text);
        dirtyRef.current = true;
        setDraftActive(true);
      } else if (draft?.kind === "sprite") {
        setDoc(deserializeDoc(draft.doc));
        // Mark the key parsed so the bytes-arrived branch below does NOT overwrite the restored
        // document with the on-disk version — that would silently discard the operator's work.
        parsedKey.current = key;
        dirtyRef.current = true;
        setDraftActive(true);
      } else if (draft?.kind === "table") {
        // A `table` draft is only ever WRITTEN for an xlsx, so restoring one is correct even
        // while `kind` is still unknown (the asset may not have loaded yet). The sheets are
        // re-encoded into the bytes the surface reads, and `parsedKey` is set so the
        // bytes-arrived branch below does not overwrite the draft with the on-disk workbook.
        setTableSheets(draft.sheets);
        parsedKey.current = key;
        void encodeTable("xlsx", draft.sheets)
          .then(setTableBytes)
          .catch((err: unknown) =>
            setDocError(err instanceof Error ? err.message : String(err)),
          );
        dirtyRef.current = true;
        setDraftActive(true);
      } else {
        setDraftActive(false);
      }
    }
    // A workbook FREEZES its bytes once per asset key — see the `tableBytes` note above for why
    // an unfrozen reference would drop an unsaved grid edit on any refetch.
    if (kind === "table" && tableFormat === "xlsx") {
      if (!state.bytes || parsedKey.current === key) return;
      parsedKey.current = key;
      setTableBytes(state.bytes);
      return;
    }
    // Only a pixel asset is parsed. A text asset's document IS its text, which
    // `useDesignerAsset` hands back decoded; feeding SVG source to `loadDoc` would
    // throw and park the canvas on a blank sprite.
    if (kind !== "pixel" || !state.bytes) return;
    // AND ONLY WHEN THE PIXEL SURFACE IS ACTUALLY SHOWING.
    //
    // THIS IS THE BUG THAT MADE THE BITMAP SURFACE INVISIBLE. loadDoc builds a
    // SpriteDoc, whose createDoc clamps BOTH axes to 512 — so for a 2208x1800 image it
    // throws the oversize refusal. That rejection set docError, and docError gates
    // BOTH surfaces (`kind === "pixel" && !docError && ...`), so the canvas rendered the
    // error card even though the bitmap surface never needed a SpriteDoc at all.
    //
    // Parsing is now the PIXEL surface's prerequisite, not the asset's. On the bitmap
    // route nothing is parsed until the operator asks for the pixel editor, which is
    // also why opening a large image no longer costs a doomed decode-and-clamp.
    if (rasterSurface !== "pixel") return;
    // Already parsed (and the operator may have edited it since), so do not redo it:
    // a refetch of the same file must not drop their edits.
    if (parsedKey.current === key) return;
    parsedKey.current = key;
    // Parse eagerly: a `.gif`/`.png`/`.aseprite` needs its bytes decoded before the
    // pixel editor has anything to show, and doing it here keeps the render pure.
    void loadDoc({
      path: asset.source === "url" ? asset.name : asset.path,
      bytes: state.bytes,
      // Only a URL asset carries a mime type; a project asset's kind comes from
      // its own extension.
      mimeType: asset.source === "url" ? asset.mimeType : undefined,
    })
      .then((parsed) => {
        setDocError(null);
        setDoc(parsed);
      })
      .catch((err) => {
        setDocError(err instanceof Error ? err.message : String(err));
        setDoc(null);
        // A FAILED PIXEL PARSE MUST NOT STAY PERSISTED. The choice is remembered per
        // file (deliberately - a sprite should reopen as a sprite), but an image the
        // pixel model cannot represent will fail IDENTICALLY every time. Persisting it
        // would reopen the file straight into the error, with the operator stranded on
        // a surface that can never work. Dropping it means the file comes back on the
        // bitmap surface, which is the one that can open it.
        if (asset?.source === "project") {
          try {
            localStorage.removeItem(
              `orchicon:designer-surface:${asset.projectId}:${asset.path}`,
            );
          } catch {
            /* storage disabled: nothing persisted to clear */
          }
        }
      });
  }, [asset, key, kind, tableFormat, state.bytes, projectId, flushDraft, reloadNonce, rasterSurface]);

  // Refresh the working-copy snapshot AFTER the seed effect above so switching assets
  // flushes the PREVIOUS asset's edits under its own path before `latestRef` points at
  // the incoming asset (whose text is still empty while loading).
  useEffect(() => {
    latestRef.current = {
      key,
      projectId,
      path: asset?.source === "project" ? asset.path : "",
      kind,
      text: currentText,
      doc,
      tableFormat,
      sheets: tableSheets,
    };
  });

  const handleText = useCallback(
    (next: string) => {
      setTextDraft(next);
      latestRef.current.text = next;
      if (asset?.source === "project" && projectId) {
        dirtyRef.current = true;
        setDraftActive(true);
        scheduleDraft();
      }
      if (asset?.source === "project" && onTextChange) onTextChange(asset.path, next);
    },
    [asset, onTextChange, projectId, scheduleDraft],
  );

  const handleDoc = useCallback(
    (next: SpriteDoc) => {
      setDoc(next);
      latestRef.current.doc = next;
      if (asset?.source === "project" && projectId) {
        dirtyRef.current = true;
        setDraftActive(true);
        scheduleDraft();
      }
      if (asset?.source === "project" && onDocChange) onDocChange(asset.path, next);
    },
    [asset, onDocChange, projectId, scheduleDraft],
  );

  /**
   * handleSheets — a workbook grid edit.
   *
   * csv/tsv deliberately do NOT come through here: their working copy is text, which TableDesigner
   * re-serializes for us and reports through `onChange`. Only xlsx has a non-text working copy.
   */
  const handleSheets = useCallback(
    (next: TableSheet[]) => {
      if (tableFormat !== "xlsx") return;
      setTableSheets(next);
      latestRef.current.sheets = next;
      if (asset?.source === "project" && projectId) {
        dirtyRef.current = true;
        setDraftActive(true);
        scheduleDraft();
      }
    },
    [asset, projectId, scheduleDraft, tableFormat],
  );

  /**
   * discardDraft — throw the draft away and show the file as it is on disk.
   *
   * Bumping `reloadNonce` re-runs the seed effect, and clearing `parsedKey` lets the pixel bytes be
   * parsed again; without both, a discarded sprite would keep showing the discarded pixels.
   */
  const discardDraft = useCallback(() => {
    if (debounceRef.current !== null) {
      clearTimeout(debounceRef.current);
      debounceRef.current = null;
    }
    if (asset?.source === "project" && asset.path) clearDraft(asset.projectId, asset.path);
    quotaNotifiedRef.current.delete(asset ? assetKey(asset) : "");
    dirtyRef.current = false;
    setTextDraft(null);
    setDoc(null);
    // `parsedKey` is cleared below, so the seed effect re-freezes the workbook's ON-DISK bytes.
    setTableSheets(null);
    setTableBytes(null);
    parsedKey.current = null;
    setDraftActive(false);
    setReloadNonce((n) => n + 1);
  }, [asset, projectId]);

  // ---- export / save ----------------------------------------------------

  /** The sprite document, or a blank one so an export never has nothing to write. */
  const docForExport = doc ?? createDoc(32, 32);

  const exportPngBytes = useCallback(
    async (what: "png-frame" | "png-sheet"): Promise<Uint8Array> => {
      if (what === "png-frame") {
        const flat = compositeFrame(docForExport, 0);
        // sprite.ts hands back Uint8ClampedArray (a canvas-ready view); the PNG
        // encoder wants a plain Uint8Array, so copy rather than cast.
        return rgbaToPngBytes(new Uint8Array(flat), docForExport.width, docForExport.height);
      }
      const sheet = composeSheet(docForExport);
      return rgbaToPngBytes(new Uint8Array(sheet.rgba), sheet.width, sheet.height);
    },
    [docForExport],
  );

  const exportGifBytes = useCallback(async (): Promise<Uint8Array> => {
    const frames = docForExport.frames.map((f, i) => ({
      rgba: compositeFrame(docForExport, i),
      delayMs: f.durationMs,
    }));
    return encodeGif({
      width: docForExport.width,
      height: docForExport.height,
      frames,
      loop: docForExport.frames.length > 1,
    });
  }, [docForExport]);

  /** The Aseprite JSON sheet that accompanies a PNG export of the sprite. */
  const exportSheetJson = useCallback(
    (imagePath: string): string => {
      const cols = Math.max(1, docForExport.frames.length);
      const rects = docForExport.frames.map((_, i) => ({
        x: (i % cols) * docForExport.width,
        y: Math.floor(i / cols) * docForExport.height,
        w: docForExport.width,
        h: docForExport.height,
      }));
      return JSON.stringify(
        {
          frames: docForExport.frames.map((f, i) => ({
            frame: rects[i],
            duration: f.durationMs,
          })),
          size: { w: cols * docForExport.width, h: Math.ceil(docForExport.frames.length / cols) * docForExport.height },
          meta: { image: imagePath, app: "orchicon-designer" },
        },
        null,
        2,
      );
    },
    [docForExport],
  );

  /**
   * saveBitmapBytes — write the flattened bitmap, honouring draft-vs-final and the
   * asset's own project.
   *
   * Extracted because the bitmap surface used to write directly to the original path
   * from its own callback: that skipped the draft/final split AND the project guard, so
   * "Save draft" overwrote and a cross-project save was refused by the server with a
   * containment error instead of being caught before the call.
   */
  const saveBitmapBytes = useCallback(
    async (bytes: Uint8Array, options: { draft?: boolean } = {}) => {
      if (!asset) return;
      // AN ABSOLUTE ASSET SAVES TO ITS OWN PATH, through the endpoint that takes absolute
      // paths. It has no project root, so the project save rules above do not apply to it —
      // and routing it through them is what produced "path is outside the project
      // directory" in the first place.
      if (asset.source === "absolute") {
        const path = options.draft ? draftSiblingPath(asset.path) : asset.path;
        try {
          const landed = await writeAbsoluteFileBytes(path, new Uint8Array(bytes));
          onNotice?.(
            options.draft
              ? `Saved draft ${landed} — your original is untouched`
              : `Saved ${landed}`,
            "success",
          );
        } catch (err) {
          onNotice?.(err instanceof Error ? err.message : "The edit could not be saved.", "error");
        }
        return;
      }
      if (asset.source !== "project") return;
      const path = options.draft ? draftSiblingPath(asset.path) : asset.path;
      try {
        await write.mutateAsync({
          id: asset.projectId,
          path,
          content: new Uint8Array(bytes),
          createParents: true,
        });
        if (!options.draft) {
          clearDraft(asset.projectId, asset.path);
          dirtyRef.current = false;
          setDraftActive(false);
        }
        onNotice?.(
          options.draft
            ? `Saved draft ${path} — your original is untouched`
            : `Saved ${path}`,
          "success",
        );
      } catch (err) {
        onNotice?.(err instanceof Error ? err.message : "The edit could not be saved.", "error");
      }
    },
    [asset, write, onNotice],
  );

  const doSave = useCallback(async (options: { draft?: boolean } = {}) => {
    if (!asset) return;
    // An ABSOLUTE asset has no project, so planSave's project rules do not describe it.
    // Its text/pixel bytes go through the same routes, to its own path.
    if (asset.source === "absolute") {
      const target = options.draft ? draftSiblingPath(asset.path) : asset.path;
      try {
        if (isText) {
          await writeAbsoluteFileBytes(target, new TextEncoder().encode(currentText));
        } else if (doc) {
          const what = docForExport.frames.length > 1 ? "png-sheet" : "png-frame";
          await writeAbsoluteFileBytes(target, await exportPngBytes(what));
        } else {
          onNotice?.("Nothing has been loaded to save yet.", "error");
          return;
        }
        onNotice?.(
          options.draft ? `Saved draft ${target} — your original is untouched` : `Saved ${target}`,
          "success",
        );
      } catch (err) {
        onNotice?.(err instanceof Error ? err.message : "The edit could not be saved.", "error");
      }
      return;
    }
    const plan = planSave({
      asset,
      kind: kind ?? "pixel",
      // THE ASSET'S PROJECT, NOT THE PROP. Passing the conversation's project made the
      // mismatch guard fire on every save from a file opened via the file rail — which
      // is the bug being fixed, and would have been reintroduced here.
      projectId: writeProjectId,
      savePathInput,
    });
    if (!plan.ok) {
      onNotice?.(plan.reason, "error");
      // A URL asset needs a destination before it can be saved.
      if (asset.source === "url") setSaveAsOpen(true);
      return;
    }

    // SAVE DRAFT WRITES A SIBLING FILE, never the original.
    //
    // The operator asked for two buttons so a mistake is impossible: "Save final" is the
    // ONLY path that overwrites project_dir. A draft lands beside the file as
    // `<base>.draft<ext>` (landscape_preview.draft.png), which keeps it visible in Files,
    // readable by an agent, and honest in git status — rather than hidden in browser
    // storage where nothing else can see it.
    const targetPath = options.draft ? draftSiblingPath(plan.path) : plan.path;
    // planSave already refused a mismatch; this asserts the invariant at the write site
    // so a future caller cannot route a save around it.
    if (asset.source === "project" && asset.projectId !== writeProjectId) {
      onNotice?.("This file belongs to a different project than the one being saved to.", "error");
      return;
    }
    try {
      if (kind === "table") {
        // The target format comes from the SAVE PATH, so a Save-as can change the format
        // (csv -> xlsx, xlsx -> csv). Markdown needs no branch: it is `mode === "text"`.
        const target = tableFormatFor(plan.path) ?? tableFormat ?? "csv";
        const content = await tableSaveBytes({
          target,
          current: tableFormat,
          sheets: tableSheets,
          bytes: tableBytes ?? state.bytes,
          text: currentText,
        });
        await write.mutateAsync({
          id: writeProjectId,
          path: targetPath,
          content: new Uint8Array(content),
          createParents: true,
        });
      } else if (plan.mode === "text") {
        const bytes = new TextEncoder().encode(currentText);
        // `new Uint8Array(buf)` copies into an ArrayBuffer-backed view, which is
        // what WriteProjectFile's generated signature requires.
        await write.mutateAsync({
          id: writeProjectId,
          path: targetPath,
          content: new Uint8Array(bytes),
          createParents: true,
        });
      } else if (plan.mode === "aseprite-sidecars") {
        // The Designer READS .aseprite but does not write it, so it saves the
        // PNG + JSON pair Aseprite imports — and says which files it wrote.
        const png = await exportPngBytes("png-sheet");
        const sides = sidecarPaths(plan.path);
        await write.mutateAsync({
          id: projectId,
          path: sides.image,
          content: new Uint8Array(png),
          createParents: true,
        });
        const json = new TextEncoder().encode(exportSheetJson(sides.image));
        await write.mutateAsync({
          id: projectId,
          path: sides.sheet,
          content: new Uint8Array(json),
          createParents: true,
        });
        onNotice?.(`Saved ${sides.image} and ${sides.sheet}`, "success");
      } else if (plan.mode === "gif") {
        const gif = await exportGifBytes();
        await write.mutateAsync({
          id: writeProjectId,
          path: targetPath,
          content: new Uint8Array(gif),
          createParents: true,
        });
      } else {
        const what = docForExport.frames.length > 1 ? "png-sheet" : "png-frame";
        const png = await exportPngBytes(what);
        await write.mutateAsync({
          id: writeProjectId,
          path: targetPath,
          content: new Uint8Array(png),
          createParents: true,
        });
      }
      // The save IS the operator's decision, so the draft that stood in for it is now stale: drop
      // it and clear the badge. Leaving it would restore over the file they just wrote.
      // Only a FINAL save resolves the unsaved-edit state; a draft is a checkpoint.
      if (!options.draft) {
        clearDraft(writeProjectId, plan.path);
        dirtyRef.current = false;
        setDraftActive(false);
      }
      onNotice?.(options.draft ? `Saved draft ${targetPath} — your original is untouched` : `Saved ${targetPath}`, "success");
    } catch (err) {
      onNotice?.(err instanceof Error ? err.message : "The edit could not be saved.", "error");
    }
  }, [
    asset,
    kind,
    projectId,
    writeProjectId,
    savePathInput,
    currentText,
    tableFormat,
    tableSheets,
    tableBytes,
    state.bytes,
    docForExport,
    exportGifBytes,
    exportPngBytes,
    exportSheetJson,
    onNotice,
    write,
  ]);

  // Flush a pending draft when the tab is hidden or closed. `pagehide` is the reliable one on
  // mobile Safari (where `beforeunload` does not fire); `beforeunload` covers a desktop reload.
  useEffect(() => {
    const onLeave = () => flushDraft();
    window.addEventListener("pagehide", onLeave);
    window.addEventListener("beforeunload", onLeave);
    return () => {
      window.removeEventListener("pagehide", onLeave);
      window.removeEventListener("beforeunload", onLeave);
      // Closing the pane or unmounting the Designer is a "switching away" — the last chance to
      // keep an edit the debounce timer has not written yet.
      flushDraft();
    };
  }, [flushDraft]);

  // Cmd/Ctrl+S saves, but ONLY while the Designer has focus: a global handler
  // would hijack the browser's own save on every page.
  useEffect(() => {
    if (!asset) return;
    const onKey = (e: KeyboardEvent) => {
      if (!(e.metaKey || e.ctrlKey) || e.key.toLowerCase() !== "s") return;
      const node = document.activeElement;
      if (!node || !rootRef.current?.contains(node)) return;
      e.preventDefault();
      void doSave();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [asset, doSave]);

  const sendNote = useCallback(
    async (text: string): Promise<boolean> => {
      if (!onSendNote) return false;
      const message = buildNoteText({
        text,
        path: asset ? assetPath(asset) || savePathInput : "",
        content: isText ? currentText : undefined,
      });
      if (!message) return false;
      return onSendNote(message);
    },
    [onSendNote, asset, savePathInput, isText, currentText],
  );

  const contextLabel = useMemo(() => {
    if (!asset) return "";
    const p = assetPath(asset);
    return p || assetLabel(asset);
  }, [asset]);

  if (!asset) {
    return (
      <div
        data-testid="designer-empty"
        className={cn("flex h-full flex-col items-center justify-center gap-1 p-4 text-center", className)}
      >
        <p className="text-xs text-muted-foreground">
          Nothing open in the Designer.
        </p>
        <p className="text-[10px] text-muted-foreground/70">
          Pick a file in Files, or use “Open in Designer” on a chat image.
        </p>
        {onOpenAbsolutePath && (
          /*
            OPEN ANY ABSOLUTE PATH. An agent drops its output in /tmp and it belongs to no
            project; there is nothing to navigate to and no project to associate it with.
            This field is the entry point for exactly that, and it is offered HERE because
            the empty Designer is where an operator with no file open is already looking.
          */
          <form
            className="mt-2 flex w-full max-w-md items-center gap-1"
            onSubmit={(e) => {
              e.preventDefault();
              const p = absolutePathInput.trim();
              if (p) onOpenAbsolutePath(p);
            }}
          >
            <input
              value={absolutePathInput}
              onChange={(e) => setAbsolutePathInput(e.target.value)}
              placeholder="/tmp/agent-output.png"
              aria-label="Absolute file path"
              data-testid="designer-absolute-path-input"
              className="min-w-0 flex-1 rounded border border-border/60 bg-background px-1.5 py-0.5 text-[10px]"
            />
            <button
              type="submit"
              data-testid="designer-absolute-path-open"
              className="rounded bg-primary px-2 py-0.5 text-[10px] font-medium text-primary-foreground"
            >
              Open
            </button>
          </form>
        )}
      </div>
    );
  }

  if (state.status === "loading") {
    return (
      <div data-testid="designer-loading" className={cn("p-4 text-xs text-muted-foreground", className)}>
        Loading {assetLabel(asset)}…
      </div>
    );
  }

  if (state.status === "error") {
    return (
      <div
        role="alert"
        data-testid="designer-error"
        className={cn("m-2 rounded border border-destructive/40 bg-destructive/10 p-2 text-[11px] text-destructive", className)}
      >
        {state.error}
      </div>
    );
  }

  return (
    <div
      ref={rootRef}
      data-testid="designer-canvas"
      data-kind={kind ?? "none"}
      className={cn("relative flex h-full min-h-0 flex-col", className)}
    >
      {/* header */}
      <div className="flex shrink-0 items-center gap-1 border-b border-border/60 px-2 py-1">
        <span data-testid="designer-asset-name" className="truncate text-[11px] font-medium">
          {assetLabel(asset)}
        </span>
        {asset.source === "project" ? (
          <span data-testid="designer-asset-path" className="truncate text-[10px] text-muted-foreground">
            {asset.path}
          </span>
        ) : (
          <span className="text-[10px] text-muted-foreground">from the chat</span>
        )}

        <div className="ml-auto flex items-center gap-1">
          {draftActive && (
            <>
              <span
                data-testid="designer-draft-badge"
                className="rounded bg-amber-500/15 px-1.5 py-0.5 text-[10px] font-medium text-amber-700 dark:text-amber-300"
                title="This edit is kept in your browser only. The file in project_dir is unchanged until you press Save."
              >
                Draft (unsaved)
              </span>
              <button
                type="button"
                onClick={discardDraft}
                data-testid="designer-discard-draft"
                title="Throw away the draft and show the saved file"
                className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground underline underline-offset-2 hover:bg-accent hover:text-foreground"
              >
                Discard Draft
              </button>
            </>
          )}
          <button
            type="button"
            onClick={() => setSaveAsOpen((v) => !v)}
            aria-pressed={saveAsOpen}
            data-testid="designer-save-as"
            className="rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground"
          >
            Save as
          </button>
          <button
            type="button"
            onClick={() => void doSave({ draft: true })}
            disabled={write.isPending}
            data-testid="designer-save-draft"
            title="Write a sibling .draft file; your original is untouched"
            className="flex items-center gap-1 rounded border border-border/60 px-2 py-0.5 text-[10px] font-medium text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-50"
          >
            Save draft
          </button>
          <button
            type="button"
            onClick={() => void doSave()}
            disabled={write.isPending}
            data-testid="designer-save"
            title="Overwrite the original file (Cmd/Ctrl+S)"
            className="flex items-center gap-1 rounded bg-primary px-2 py-0.5 text-[10px] font-medium text-primary-foreground disabled:opacity-50"
          >
            <Save className="h-3 w-3" aria-hidden="true" />
            {write.isPending ? "Saving…" : "Save final"}
          </button>
          <button
            ref={noteButtonRef}
            type="button"
            onClick={() => setNoteOpen((v) => !v)}
            aria-expanded={noteOpen}
            data-testid="designer-note-button"
            title="Note to the agent about this file"
            className="flex items-center gap-1 rounded px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-accent hover:text-foreground"
          >
            <MessageSquarePlus className="h-3 w-3" aria-hidden="true" />
            Note
          </button>
        </div>
      </div>

      {saveAsOpen && asset.source === "url" && (
        <div className="flex shrink-0 items-center gap-1 border-b border-border/60 px-2 py-1">
          <label className="text-[10px] text-muted-foreground" htmlFor="designer-save-as-input">
            Save to
          </label>
          <input
            id="designer-save-as-input"
            value={savePathInput}
            onChange={(e) => setSavePathInput(e.target.value)}
            placeholder="assets/hero.png"
            data-testid="designer-save-as-input"
            className="min-w-0 flex-1 rounded border border-border/60 bg-background px-1.5 py-0.5 text-[10px]"
          />
        </div>
      )}

      {/* surface */}
      <div className="flex min-h-0 flex-1 flex-col">
        {kind === "html" && <HtmlDesigner source={currentText} onChange={handleText} />}
        {kind === "svg" && <SvgDesigner source={currentText} onChange={handleText} />}
        {kind === "markdown" && <MarkdownDesigner source={currentText} onChange={handleText} />}
        {/*
          No `onExport`: the header's Save owns writing to project_dir, and a second export
          button would promise a download the operator did not ask for. `bytes` is the FROZEN
          workbook (see `tableBytes`); csv/tsv is `source` text.
        */}
        {kind === "table" && tableFormat && !docError && (
          <TableDesigner
            format={tableFormat}
            source={tableFormat === "xlsx" ? undefined : currentText}
            bytes={tableFormat === "xlsx" ? tableBytes : undefined}
            onChange={handleText}
            onSheetsChange={handleSheets}
          />
        )}
        {/*
          THE RASTER SURFACE TOGGLE LIVES HERE, NOT INSIDE THE SURFACE.

          WHY IT MOVED: the toggle was rendered by BitmapSurface, so choosing "Pixel
          editor" unmounted the only control that could take you back. On a large image
          the pixel parse then failed, the error card replaced the surface, and the
          operator was STUCK — the reported bug. A control that can move you between two
          states must not live inside one of them.

          It is rendered for every pixel-kind asset and every outcome, including the
          error state, so there is always a way back.
        */}
        {kind === "pixel" && (
          <div
            data-testid="raster-surface-toggle"
            role="group"
            aria-label="Raster surface"
            className="flex shrink-0 items-center gap-1 border-b border-border/60 px-2 py-1"
          >
            {(["bitmap", "pixel"] as const).map((surface) => (
              <button
                key={surface}
                type="button"
                onClick={() => chooseRasterSurface(surface)}
                aria-pressed={rasterSurface === surface}
                data-testid={`raster-surface-${surface}`}
                className={cn(
                  "rounded px-2 py-0.5 text-[10px] capitalize transition",
                  rasterSurface === surface
                    ? "bg-accent text-accent-foreground"
                    : "text-muted-foreground hover:bg-accent hover:text-foreground",
                )}
              >
                {surface === "bitmap" ? "Bitmap" : "Pixel editor"}
              </button>
            ))}
            <span className="ml-auto text-[10px] text-muted-foreground">
              {rasterSurface === "bitmap"
                ? "Full-resolution editing"
                : "Pixel art · 512 px limit"}
            </span>
          </div>
        )}

        {/*
          THE ERROR IS A NOTICE, NOT A SCREEN. It used to REPLACE the surface area, which
          meant a failure took the toolbar with it and left no route back. Now it is a
          banner above whatever surface is selected, and the toggle stays live above it.

          It carries its own "Back to bitmap" action as well: the banner is where the
          operator's attention already is, so the fix should be reachable from it.
        */}
        {kind === "pixel" && docError && (
          <div
            role="alert"
            data-testid="designer-doc-error"
            className="m-2 flex items-start gap-2 rounded border border-destructive/40 bg-destructive/10 p-2 text-[11px] text-destructive"
          >
            <span className="min-w-0 flex-1">{docError}</span>
            <button
              type="button"
              onClick={() => chooseRasterSurface("bitmap")}
              data-testid="designer-doc-error-recover"
              className="shrink-0 rounded border border-destructive/40 px-1.5 py-0.5 font-medium hover:bg-destructive/15"
            >
              Back to bitmap
            </button>
          </div>
        )}
        {/*
          A PIXEL-KIND ASSET OPENS IN THE BITMAP SURFACE BY DEFAULT.
          The pixel editor is unchanged and still available — an explicit choice,
          because its 512 px ceiling is what corrupted a 2208x1800 image. `rasterSurface`
          remembers the operator's pick per file.
        */}
        {kind === "pixel" && rasterSurface === "bitmap" && state.bytes && (
          <BitmapSurface
            bytes={state.bytes}
            name={asset.source === "url" ? asset.name : asset.path}
            mimeType={asset.source === "url" ? asset.mimeType : undefined}
            onExportRequest={async (bytes, _mime, options) => {
              // THE BITMAP SURFACE ROUTES THROUGH THE SAME RULES as every other save, so
              // the draft/final split and the project-mismatch guard exist in ONE place.
              // An earlier version wrote straight to the original from here, which is how
              // "Save draft" on a bitmap still overwrote — and how the wrong project was
              // targeted with no check at all.
              if (!asset || asset.source !== "project") return;
              await saveBitmapBytes(bytes, { draft: options?.draft === true });
            }}
          />
        )}
        {/* The pixel editor renders only with a document; without one the notice above
            already explains why, and this would show a blank canvas pretending the file
            opened. */}
        {kind === "pixel" && rasterSurface === "pixel" && !docError && (
          <PixelEditor doc={doc ?? blankDoc()} onDocChange={handleDoc} />
        )}
        {kind === null && (
          <div className="p-3 text-[11px] text-muted-foreground">
            The Designer cannot open this file.
          </div>
        )}
      </div>

      <NotePopover
        open={noteOpen}
        onClose={() => setNoteOpen(false)}
        onSend={sendNote}
        contextLabel={contextLabel}
        anchorRef={noteButtonRef}
      />
    </div>
  );
}

export default DesignerCanvas;

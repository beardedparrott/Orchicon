// DesignerCanvas — the Designer tab: one asset, three surfaces, save and note.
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
import { useWriteProjectFile } from "@/api/projectFiles";
import type { DesignerAsset } from "@/lib/designer/asset";
import { assetKey, assetLabel, assetPath } from "@/lib/designer/asset";
import { blankDoc, loadDoc } from "@/lib/designer/loadDoc";
import { createDoc, type SpriteDoc } from "@/lib/designer/sprite";
import { compositeFrame } from "@/lib/designer/sprite";
import { encodeGif } from "@/lib/designer/gif";
import { composeSheet } from "@/lib/designer/sheet";
import { rgbaToPngBytes } from "@/lib/designer/png";
import { buildNoteText } from "@/lib/designer/note";

import { HtmlDesigner } from "./HtmlDesigner";
import { NotePopover } from "./NotePopover";
import { PixelEditor } from "./PixelEditor";
import { SvgDesigner } from "./SvgDesigner";
import { useDesignerAsset } from "./useDesignerAsset";
import { planSave, sidecarPaths } from "./designerSave";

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
  className?: string;
}

export function DesignerCanvas({
  asset,
  projectId,
  onTextChange,
  onDocChange,
  onSendNote,
  onNotice,
  className,
}: DesignerCanvasProps) {
  const state = useDesignerAsset(asset);
  const write = useWriteProjectFile();

  const [textDraft, setTextDraft] = useState<string | null>(null);
  const [doc, setDoc] = useState<SpriteDoc | null>(null);
  const [savePathInput, setSavePathInput] = useState("");
  const [noteOpen, setNoteOpen] = useState(false);
  const [saveAsOpen, setSaveAsOpen] = useState(false);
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
  // Text assets are edited as text; pixel assets as a document.
  const isText = kind === "svg" || kind === "html";
  const currentText = textDraft ?? (isText ? state.text : "");

  // (Re)seed the working copy when a DIFFERENT asset is opened. Keyed on the asset
  // key rather than the loaded state, so a refetch of the same file does not drop
  // the operator's unsaved edit.
  useEffect(() => {
    if (!asset || !key) return;
    if (seededKey.current !== key) {
      seededKey.current = key;
      parsedKey.current = null;
      setTextDraft(null);
      setSavePathInput("");
      setNoteOpen(false);
      setSaveAsOpen(false);
      setDoc(null);
    }
    // Only a pixel asset is parsed. A text asset's document IS its text, which
    // `useDesignerAsset` hands back decoded; feeding SVG source to `loadDoc` would
    // throw and park the canvas on a blank sprite.
    if (kind !== "pixel" || !state.bytes) return;
    // Already parsed (and the operator may have edited it since), so do not redo it:
    // a refetch of the same file must not drop their edits.
    if (parsedKey.current === key) return;
    parsedKey.current = key;
    // Parse eagerly: a `.gif`/`.png`/`.aseprite` needs its bytes decoded before the
    // pixel editor has anything to show, and doing it here keeps the render pure.
    void loadDoc({
      path: asset.source === "project" ? asset.path : asset.name,
      bytes: state.bytes,
      // Only a URL asset carries a mime type; a project asset's kind comes from
      // its own extension.
      mimeType: asset.source === "url" ? asset.mimeType : undefined,
    })
      .then((parsed) => setDoc(parsed))
      .catch(() => setDoc(blankDoc()));
  }, [asset, key, kind, state.bytes]);

  const handleText = useCallback(
    (next: string) => {
      setTextDraft(next);
      if (asset?.source === "project" && onTextChange) onTextChange(asset.path, next);
    },
    [asset, onTextChange],
  );

  const handleDoc = useCallback(
    (next: SpriteDoc) => {
      setDoc(next);
      if (asset?.source === "project" && onDocChange) onDocChange(asset.path, next);
    },
    [asset, onDocChange],
  );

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

  const doSave = useCallback(async () => {
    if (!asset) return;
    const plan = planSave({
      asset,
      kind: kind ?? "pixel",
      projectId,
      savePathInput,
    });
    if (!plan.ok) {
      onNotice?.(plan.reason, "error");
      // A URL asset needs a destination before it can be saved.
      if (asset.source === "url") setSaveAsOpen(true);
      return;
    }

    try {
      if (plan.mode === "text") {
        const bytes = new TextEncoder().encode(currentText);
        // `new Uint8Array(buf)` copies into an ArrayBuffer-backed view, which is
        // what WriteProjectFile's generated signature requires.
        await write.mutateAsync({
          id: projectId,
          path: plan.path,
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
          id: projectId,
          path: plan.path,
          content: new Uint8Array(gif),
          createParents: true,
        });
      } else {
        const what = docForExport.frames.length > 1 ? "png-sheet" : "png-frame";
        const png = await exportPngBytes(what);
        await write.mutateAsync({
          id: projectId,
          path: plan.path,
          content: new Uint8Array(png),
          createParents: true,
        });
      }
      onNotice?.(`Saved ${plan.path}`, "success");
    } catch (err) {
      onNotice?.(err instanceof Error ? err.message : "The edit could not be saved.", "error");
    }
  }, [
    asset,
    kind,
    projectId,
    savePathInput,
    currentText,
    docForExport,
    exportGifBytes,
    exportPngBytes,
    exportSheetJson,
    onNotice,
    write,
  ]);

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
            onClick={() => void doSave()}
            disabled={write.isPending}
            data-testid="designer-save"
            title="Save to project_dir (Cmd/Ctrl+S)"
            className="flex items-center gap-1 rounded bg-primary px-2 py-0.5 text-[10px] font-medium text-primary-foreground disabled:opacity-50"
          >
            <Save className="h-3 w-3" aria-hidden="true" />
            {write.isPending ? "Saving…" : "Save"}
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
      <div className="min-h-0 flex-1">
        {kind === "html" && <HtmlDesigner source={currentText} onChange={handleText} />}
        {kind === "svg" && <SvgDesigner source={currentText} onChange={handleText} />}
        {kind === "pixel" && (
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

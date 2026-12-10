// SvgInspector — the compact property editor for one selected element.
//
// WHY LOCAL STRING STATE PER FIELD: paint fields are text, and half of SVG's fill
// vocabulary is not a colour (`url(#grad)`, `none`, `currentColor`). Committing on every
// keystroke would re-parse the document and move the caret out from under the operator
// mid-word, so a field holds a string and commits on Enter or blur.
//
// EMPTY MEANS ABSENT, not "transparent": clearing fill removes the attribute entirely
// (setElementAttrs' `null`), so the element falls back to inheritance instead of gaining
// an explicit `fill=""` the next reader has to interpret.
//
// Number fields commit only on a finite parse — `1e`, `-` and the empty string are all
// valid mid-typing states, and writing NaN into an attribute would break the document.

import { useEffect, useMemo, useRef, useState } from "react";

import {
  SvgDocError,
  elementBox,
  findElement,
  getStyleProp,
  parseSvg,
  reorderElement,
  setElementAttrs,
  setElementBounds,
  setElementStyleProp,
  setElementText,
  type SvgRef,
} from "@/lib/designer/svgDoc";
import { colorInputFor } from "@/lib/designer/svgColor";
import { cn } from "@/lib/utils";

export interface SvgInspectorProps {
  source: string;
  selectedRef: SvgRef;
  /** True while the document does not parse: editing a broken tree would guess. */
  disabled: boolean;
  onEdit: (next: string, nextRef?: SvgRef) => void;
  onDelete: () => void;
  onError: (message: string) => void;
}

interface FieldProps {
  id: string;
  label: string;
  value: string;
  /** Paint fields accept keywords; number fields are `type="number"`. */
  numeric?: boolean;
  /**
   * A fill/stroke field: ALWAYS renders a colour picker alongside the text input, even
   * when the value is empty, `none`, or a named colour the picker cannot represent.
   */
  paint?: boolean;
  disabled?: boolean;
  onCommit: (value: string) => void;
}

/**
 * CASCADE_CRITICAL — properties whose control must win against the file's own styling.
 *
 * Every one of these is a property an operator changes to SEE something immediately, and
 * every one is routinely also set by an inline `style` or a class in exported SVGs. Writing
 * the presentation attribute for those is correct markup that can be silently overruled,
 * which reads as a dead control.
 */
const CASCADE_CRITICAL = new Set(["opacity", "fill-opacity", "stroke-opacity"]);

/**
 * clampOpacity — a value SVG will actually honour.
 *
 * THE BUG THIS PREVENTS: an opacity outside 0..1 is INVALID per spec, and renderers ignore
 * the attribute entirely. So typing "15" — which an operator reasonably reads as "15 out of
 * 100", or simply types without thinking — produced no visual change whatsoever, which
 * looks exactly like a broken control. Clamping to 1.0 makes the input do what it says and
 * pivots the slider to the maximum instead of silently doing nothing.
 *
 * An empty value is preserved as: it means "remove the attribute", which is how the field
 * clears back to inherited/default opacity.
 */
function clampOpacity(raw: string): string {
  const n = parseNumeric(raw);
  if (n === null) return "";
  // A percentage is accepted too, because "50" reads as 50% to most people.
  const value = n > 1 && n <= 100 ? n / 100 : n;
  return String(Math.max(0, Math.min(1, value)));
}

/**
 * parseNumeric — a finite number from what the operator typed, or null.
 *
 * NULL MEANS "DO NOT WRITE ANYTHING". `1e999` is Infinity, `abc` is NaN, and both used to be
 * written through verbatim: the attribute then holds text SVG silently ignores, so the
 * control appears to do nothing at all.
 */
function parseNumeric(raw: string): number | null {
  const trimmed = (raw ?? "").trim();
  if (trimmed === "") return null;
  const n = Number(trimmed);
  return Number.isFinite(n) ? n : null;
}

/**
 * clampNonNegative — a length/radius/font size that SVG will honour.
 *
 * THE SAME CLASS OF DEFECT AS OPACITY, found by auditing the other fields: a negative or
 * non-numeric value for `stroke-width`, `rx`/`ry` or `font-size` is INVALID per spec and
 * renderers drop the attribute entirely. So typing `-5` produced no visible change and no
 * error — indistinguishable from a broken control. Zero stays legal for a radius (it draws
 * nothing, which is what the operator asked for) and for stroke-width (a hairline).
 *
 * An empty value still means "remove the attribute", which is how a field clears back to
 * the inherited/default value.
 */
function clampNonNegative(raw: string, fallback = ""): string {
  const n = parseNumeric(raw);
  if (n === null) return fallback;
  return String(Math.max(0, n));
}

/** clampPositive — as above, but zero is refused too (a zero font renders nothing semantic). */
function clampPositive(raw: string, fallback = ""): string {
  const n = parseNumeric(raw);
  if (n === null) return fallback;
  return String(Math.max(Number.EPSILON, n));
}


/**
 * Field — one labelled input with draft state, committed on Enter or blur.
 *
 * The draft resets when `value` changes underneath it (a selection change, an undo, a
 * drag) — otherwise the field would keep showing what the operator typed against an
 * element that has since moved.
 */
function Field({ id, label, value, numeric, paint, disabled, onCommit }: FieldProps) {
  const [draft, setDraft] = useState(value);
  const [dirty, setDirty] = useState(false);

  useEffect(() => {
    setDraft(value);
    setDirty(false);
  }, [value]);

  // A numeric edit lands in the document WITHOUT waiting for blur. The spinner arrows and the
  // Up/Down keys never blur the field, so a blur-only commit left the canvas on the OLD value
  // while the field showed the new one — "the control says 0.3 and nothing changed". The
  // browser reports those edits with no text `inputType`; typed digits are debounced instead
  // so "0.1" is not committed as "0" first. Blur and Enter still commit at once.
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const cancelTimer = (): void => {
    if (timer.current !== null) clearTimeout(timer.current);
    timer.current = null;
  };
  useEffect(() => cancelTimer, []);

  const validNumeric = (text: string): boolean => !numeric || text.trim() === "" || Number.isFinite(Number(text));

  const commit = (): void => {
    cancelTimer();
    if (!dirty) return;
    setDirty(false);
    if (!validNumeric(draft)) {
      setDraft(value);
      return;
    }
    onCommit(draft);
  };

  const onInput = (next: string, inputType: string | undefined): void => {
    setDraft(next);
    setDirty(true);
    if (!numeric || !validNumeric(next)) return;
    cancelTimer();
    const typed = typeof inputType === "string" && /^(insert|delete)/.test(inputType);
    if (!typed) {
      setDirty(false);
      onCommit(next);
      return;
    }
    timer.current = setTimeout(() => {
      timer.current = null;
      setDirty(false);
      onCommit(next);
    }, 350);
  };

  return (
    <label className="flex items-center gap-1" htmlFor={id}>
      <span className="w-14 shrink-0 text-[10px] text-muted-foreground">{label}</span>
      <input
        id={id}
        data-testid={`designer-svg-insp-${id.replace(/^designer-svg-insp-/, "")}`}
        type={numeric ? "number" : "text"}
        // A step so the spinner and arrow keys change a value by something visible; a
        // bare `type=number` steps by 1, which for opacity means 0 -> 1 in one click.
        // ONE STEP FOR EVERY NUMERIC FIELD. A bare number input steps by 1, which for
        // opacity means 0 -> 1 in a click and for a stroke width is a leap an operator did
        // not ask for. 0.1 is fine-grained enough to be usable everywhere it applies.
        step={numeric ? (id === "designer-svg-insp-opacity" ? 0.1 : 1) : undefined}
        min={id === "designer-svg-insp-opacity" ? 0 : undefined}
        max={id === "designer-svg-insp-opacity" ? 1 : undefined}
        value={draft}
        disabled={disabled}
        spellCheck={false}
        onChange={(e) => onInput(e.target.value, (e.nativeEvent as InputEvent).inputType)}
        onBlur={commit}
        onKeyDown={(e) => {
          if (e.key === "Enter") e.currentTarget.blur();
          if (e.key === "Escape") {
            cancelTimer();
            setDraft(value);
            setDirty(false);
          }
        }}
        className="min-w-0 flex-1 rounded border border-border/60 bg-background px-1 py-0.5 text-[10px] outline-none focus:border-ring"
      />
      {/* A colour picker, ALWAYS mounted for a paint field — even when the value is
          empty, `none`, or a named colour the picker cannot represent. colorInputFor
          gives a valid #rrggbb stand-in and reports whether it is exact, so an
          approximate swatch is labelled rather than silently lying about the paint. */}
      {paint ? (
        <input
          type="color"
          data-testid={`${id}-color`}
          aria-label={`${label} colour picker`}
          value={colorInputFor(draft).value}
          disabled={disabled}
          title={colorInputFor(draft).exact ? undefined : "Not a plain colour — the swatch is an approximation"}
          onChange={(e) => {
            setDraft(e.target.value);
            setDirty(true);
            onCommit(e.target.value);
          }}
          className="h-5 w-5 shrink-0 cursor-pointer rounded border border-border/60 bg-background p-0"
        />
      ) : null}
    </label>
  );
}

export function SvgInspector({ source, selectedRef, disabled, onEdit, onDelete, onError }: SvgInspectorProps) {
  // Everything is derived from `source`, so the inspector shows the document the canvas
  // is rendering rather than a copy of its own.
  const info = useMemo(() => {
    try {
      const p = parseSvg(source);
      const el = findElement(p, selectedRef);
      return {
        tag: el.localName,
        /**
         * get — the value ACTUALLY IN EFFECT.
         *
         * INLINE STYLE WINS OVER THE PRESENTATION ATTRIBUTE. A shape carrying
         * `style="opacity:1"` ignores a perfectly valid `opacity="0.3"` attribute, so
         * reading the attribute alone showed "" for a shape whose opacity plainly existed,
         * and any edit the operator made looked like it did nothing. Whenever a property is
         * declared in `style`, that is the value the inspector must show.
         */
        get: (name: string): string => getStyleProp(el, name) || (el.getAttribute(name) ?? ""),
        /**
         * set — write to the surface that WINS THE CASCADE.
         *
         * A presentation attribute loses to an inline `style`, and both lose to a stylesheet
         * rule. The inspector cannot audit a stylesheet, so for a property where the operator
         * expects an immediate visible change, the only surface that is reliably authoritative
         * is the element's OWN `style` declaration.
         *
         * WHY THAT MATTERS HERE: writing `opacity="0.1"` was correct markup and produced no
         * visible change on a real file, twice, for reasons the attribute alone could not
         * settle. Writing the declaration makes the control win against the file's own style
         * and against a class rule, which is what "I moved the slider, so it must move"
         * means. Other properties (fill, geometry, ids) are written to the attribute — for
         * those the presentation attribute is the normal, idiomatic edit.
         *
         * A stale ATTRIBUTE of the same name is removed at the same time, so the file carries
         * ONE source of truth for the property instead of two that disagree.
         */
        set: (name: string, value: string | null): string => {
          if (!CASCADE_CRITICAL.has(name)) {
            return setElementAttrs(source, selectedRef, { [name]: value });
          }
          let next = setElementStyleProp(source, selectedRef, name, value);
          // Drop a now-shadowed attribute, so nobody later reads it and wonders which won.
          if (el.hasAttribute(name)) next = setElementAttrs(next, selectedRef, { [name]: null });
          return next;
        },
        text: el.textContent ?? "",
        box: elementBox(source, selectedRef),
      };
    } catch {
      // A stale ref (deleted element, undo past an insert): render nothing rather than
      // an inspector for an element that is not there.
      return null;
    }
  }, [source, selectedRef]);

  if (!info) return null;

  /** Run one document edit, reporting an SvgDocError instead of throwing into React. */
  const edit = (fn: () => string, nextRef?: SvgRef): void => {
    try {
      onEdit(fn(), nextRef);
    } catch (err) {
      onError(err instanceof SvgDocError ? err.message : "the edit could not be applied");
    }
  };

  /**
   * setAttr — write one property, through the surface that is actually authoritative.
   *
   * `info.set` decides between the inline style and the presentation attribute. Writing the
   * attribute alone was the reported bug: the file's own `style="opacity:1"` overruled it.
   */
  const setAttr = (name: string, value: string): void =>
    edit(() => info.set(name, value === "" ? null : value));

  const geometry = (name: "x" | "y" | "width" | "height", value: string): void => {
    const box = info.box;
    if (!box) return;
    const parsed = parseNumeric(value);
    // AN UNPARSEABLE VALUE IS IGNORED, not written: `abc` would produce NaN bounds and
    // setElementBounds throws on those, so the operator would get an error banner for a
    // typo. Doing nothing is the honest answer and the field resets on the next render.
    if (parsed === null) return;
    // WIDTH AND HEIGHT ARE NON-NEGATIVE. A negative one throws today, which reads as a
    // failure rather than "that value does not fit"; clamping keeps the edit usable and
    // matches how the drag handles already behave.
    const safe =
      name === "width" || name === "height" ? Math.max(0, parsed) : parsed;
    edit(() => setElementBounds(source, selectedRef, { ...box, [name]: safe }));
  };

  const reorder = (op: "forward" | "backward"): void => {
    try {
      const result = reorderElement(source, selectedRef, op);
      onEdit(result.source, result.ref);
    } catch (err) {
      onError(err instanceof SvgDocError ? err.message : "the reorder could not be applied");
    }
  };

  const fields: Array<{
    id: string;
    label: string;
    value: string;
    numeric?: boolean;
    paint?: boolean;
    commit: (v: string) => void;
  }> = [];
  // A `<text>`'s content is edited here too: one run of text, committed on Enter/blur.
  if (info.tag === "text") {
    fields.push({
      id: "content",
      label: "Text",
      value: info.text,
      commit: (v) => edit(() => setElementText(source, selectedRef, v)),
    });
  }
  fields.push(
    { id: "fill", label: "Fill", value: info.get("fill"), paint: true, commit: (v) => setAttr("fill", v) },
    { id: "stroke", label: "Stroke", value: info.get("stroke"), paint: true, commit: (v) => setAttr("stroke", v) },
    {
      id: "stroke-width",
      label: "Stroke W",
      value: info.get("stroke-width"),
      numeric: true,
      // A NEGATIVE OR NON-NUMERIC stroke-width IS DROPPED BY THE RENDERER, so writing it
      // through looks like a dead control. Zero stays legal: a hairline.
      commit: (v) => setAttr("stroke-width", clampNonNegative(v)),
    },
    {
      id: "opacity",
      label: "Opacity",
      value: info.get("opacity"),
      numeric: true,
      // OPACITY IS A 0..1 SCALE, NOT A FREE NUMBER. A `step` of 0.1 makes the spinner and
      // the arrow keys move by a visible amount, and a value outside the range is
      // CLAMPED rather than written through — `opacity="2"` is ignored by SVG renderers,
      // so it looks exactly like the control doing nothing.
      commit: (v) => setAttr("opacity", clampOpacity(v)),
    },
  );
  // rx/ry: an ellipse's radii, or a rect's corner radius.
  if (info.tag === "ellipse" || info.tag === "rect") {
    fields.push(
      // A negative radius is invalid and ignored by the renderer; zero draws nothing,
      // which is at least what the operator asked for.
      { id: "rx", label: "Rx", value: info.get("rx"), numeric: true, commit: (v) => setAttr("rx", clampNonNegative(v)) },
      { id: "ry", label: "Ry", value: info.get("ry"), numeric: true, commit: (v) => setAttr("ry", clampNonNegative(v)) },
    );
  }
  // stroke-dasharray is a LIST ("4 2"), not a number, so it stays a text field.
  fields.push({
    id: "stroke-dasharray",
    label: "Dash",
    value: info.get("stroke-dasharray"),
    commit: (v) => setAttr("stroke-dasharray", v),
  });
  // font-size is the `<text>` size; it lives here so resizing and typing agree.
  if (info.tag === "text") {
    fields.push({
      id: "font-size",
      label: "Font",
      value: info.get("font-size"),
      numeric: true,
      // A negative or zero font-size is invalid and rendered as nothing.
      commit: (v) => setAttr("font-size", clampPositive(v)),
    });
  }
  // Geometry is optional: a `<g>` or a `<path>` with no readable box shows nothing, and
  // the fields for it would be permanently disabled.
  if (info.box) {
    fields.push(
      { id: "x", label: "X", value: fmt(info.box.x), numeric: true, commit: (v) => geometry("x", v) },
      { id: "y", label: "Y", value: fmt(info.box.y), numeric: true, commit: (v) => geometry("y", v) },
      { id: "width", label: "W", value: fmt(info.box.width), numeric: true, commit: (v) => geometry("width", v) },
      { id: "height", label: "H", value: fmt(info.box.height), numeric: true, commit: (v) => geometry("height", v) },
    );
  }

  return (
    <div
      data-testid="designer-svg-inspector"
      data-tag={info.tag}
      className={cn(
        // `shrink` (not `shrink-0`) for the same reason as SvgLayers: opening the inspector on
        // selection must not take the canvas to 0px. The canvas keeps a floor in SvgDesigner.
        // LEFT PANEL, divider on its RIGHT. It was on the right (border-l) until the
        // layers panel moved to match BitmapSurface and PixelEditor; the two swapped.
        "flex w-44 shrink min-w-0 flex-col gap-1.5 overflow-y-auto border-r border-border/60 p-2",
        disabled && "pointer-events-none opacity-50",
      )}
    >
      <div className="text-[10px] font-medium uppercase tracking-wide text-muted-foreground">
        {info.tag}
        {disabled ? " (read-only)" : ""}
      </div>
      {fields.map((f) => (
        <Field
          key={f.id}
          id={`designer-svg-insp-${f.id}`}
          label={f.label}
          value={f.value}
          numeric={f.numeric}
          paint={f.paint}
          disabled={disabled}
          onCommit={f.commit}
        />
      ))}
      <label className="flex items-center gap-1" htmlFor="designer-svg-insp-stroke-linecap">
        <span className="w-14 shrink-0 text-[10px] text-muted-foreground">Line Cap</span>
        <select
          id="designer-svg-insp-stroke-linecap"
          data-testid="designer-svg-insp-stroke-linecap"
          value={info.get("stroke-linecap") || "butt"}
          disabled={disabled}
          onChange={(e) => setAttr("stroke-linecap", e.target.value)}
          className="min-w-0 flex-1 rounded border border-border/60 bg-background px-1 py-0.5 text-[10px] outline-none focus:border-ring"
        >
          <option value="butt">butt</option>
          <option value="round">round</option>
          <option value="square">square</option>
        </select>
      </label>
      <div className="mt-1 flex flex-wrap gap-1">
        <button
          type="button"
          data-testid="designer-svg-bring-forward"
          onClick={() => reorder("forward")}
          className="rounded border border-border/60 px-1.5 py-0.5 text-[10px] hover:bg-accent"
        >
          Bring Forward
        </button>
        <button
          type="button"
          data-testid="designer-svg-send-backward"
          onClick={() => reorder("backward")}
          className="rounded border border-border/60 px-1.5 py-0.5 text-[10px] hover:bg-accent"
        >
          Send Backward
        </button>
        <button
          type="button"
          data-testid="designer-svg-delete"
          onClick={onDelete}
          className="rounded border border-destructive/40 px-1.5 py-0.5 text-[10px] text-destructive hover:bg-destructive/10"
        >
          Delete
        </button>
      </div>
    </div>
  );
}

function fmt(n: number): string {
  const rounded = Math.round(n * 1e4) / 1e4;
  return String(Object.is(rounded, -0) ? 0 : rounded);
}

export default SvgInspector;
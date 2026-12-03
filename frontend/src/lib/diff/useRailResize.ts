// useRailResize — the drag/keyboard interaction for a resizable rail's INNER
// edge handle (trailing for a left rail, leading for a right rail). One hook so
// every mount (Ask page, execution page, the file rail) behaves identically and
// the route components only own the persisted width.
//
// The width itself is HOST-owned + persisted (usePersistentState, per-page
// key); this hook only translates pointer/keyboard input into a clamped new
// width and reports whether a drag is in flight (so the host of the slide
// transition can suspend it — an animating edge would lag behind the pointer).
//
// TWO RAILS ON ONE ROW. The Ask and Execution rows can now hold the left diff
// rail AND a right file rail around the chat column. Each rail therefore has to
// know about the OTHER: a `pairedWidth` option carries the other rail's stored
// width, and the geometry comes from `clampTwoRails` (lib/diff/railResize) —
// evaluated with identical inputs by both rails, so the two always agree about
// how much room is left and the chat keeps its MIN_CHAT_WIDTH. Clamping
// independently would reserve the chat's width twice and squeeze it out.
//
// Contract with the sibling "wrap / measured-width / unified" item: the host
// puts `effectiveWidth` as an INLINE width on the rail's outer node — the same
// node that item's useRailWidth observes — so its measured-width decision
// re-derives automatically on every drag. No CSS variable, no second source.

import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";

import {
  clampRailWidth,
  clampTwoRails,
  MIN_CHAT_WIDTH,
  RAIL_DEFAULT_WIDTH,
  stepRailWidth,
} from "@/lib/diff/railResize";

export interface UseRailResizeOptions {
  /** the flex row the rail is the first child of (clamps against its width) */
  containerRef: React.RefObject<HTMLElement | null>;
  /**
   * the rail's OWN outer node, when it is rendered inline in `containerRef`.
   * Used to reserve the row's OTHER fixed siblings (the Ask page's 288px
   * conversations panel) and the flex gaps, so widening the rail can never
   * push them out and squeeze the chat. Optional: without it (or when the rail
   * is a detached drawer, not a direct child of the row) only MIN_CHAT_WIDTH is
   * reserved.
   */
  railRef?: React.RefObject<HTMLElement | null>;
  /** host-owned desired width (persisted) */
  width: number;
  /** host setter; called with the clamped width */
  onWidthChange: (w: number) => void;
  /**
   * Which edge of the row the rail sits on. A LEFT rail's handle is its
   * trailing edge (drags right to widen); a RIGHT rail's handle is its leading
   * edge (drags LEFT to widen), and the chat column is then the rail's
   * PREVIOUS sibling rather than its next one. Defaults to "left" so the diff
   * rail's behaviour is unchanged.
   */
  side?: "left" | "right";
  /**
   * The OTHER rail's host-stored width while it is open INLINE in the same
   * row; null/undefined when it is closed. Both rails pass each other's stored
   * width so both evaluate `clampTwoRails` with identical inputs — that paired
   * evaluation is what stops two rails each reserving MIN_CHAT_WIDTH out of the
   * same row and squeezing the chat column below it (or off the screen).
   */
  pairedWidth?: number | null;
  /** accessible name for the handle; defaults to the diff rail's label */
  label?: string;
}

export interface UseRailResizeResult {
  /** container-clamped width, for the inline style and aria-valuenow */
  effectiveWidth: number;
  /** container-clamped ceiling, for aria-valuemax */
  maxWidth: number;
  /** true while a pointer drag is in flight */
  dragging: boolean;
  /** spread onto the handle element (ARIA + tab + pointer/keyboard handlers) */
  handleProps: React.HTMLAttributes<HTMLDivElement>;
}

export function useRailResize({
  containerRef,
  railRef,
  width,
  onWidthChange,
  side = "left",
  pairedWidth = null,
  label = "Resize diff rail",
}: UseRailResizeOptions): UseRailResizeResult {
  const [containerWidth, setContainerWidth] = useState(0);
  // Width the row must keep for everything that is NEITHER rail: the row's
  // fixed siblings + flex gaps. The chat's own MIN_CHAT_WIDTH is added on top
  // (see `reserved` below), because it is the constant every clamp protects.
  // Starts at 0 so an unmeasured row reserves only the chat; measured below.
  const [fixed, setFixed] = useState(0);
  // Kept as a derived name because every clamp below (and the source pins in
  // useRailResize.test.ts) speaks in terms of the reservation.
  const reserved = MIN_CHAT_WIDTH + fixed;
  const [dragging, setDragging] = useState(false);

  // The setter is stable on both mounts (usePersistentState memoises it), but
  // the hook must not depend on that: keep it in a ref so the effects below
  // never re-subscribe because an inline lambda changed identity.
  const onWidthChangeRef = useRef(onWidthChange);
  onWidthChangeRef.current = onWidthChange;
  const widthRef = useRef(width);
  widthRef.current = width;

  // Nodes are tracked as state so the ResizeObserver effect can key on node
  // IDENTITY. A deps-less layout effect re-reads the ref every render (the
  // node exists even while the rail is closed; a stable RefObject never
  // retriggers a deps-based effect), and setState with the same node bails
  // out — so the observer is created once, not on every drag frame.
  const [node, setNode] = useState<HTMLElement | null>(null);
  // The rail's OWN node identity: when the rail opens (inline) or closes, the
  // ref goes null <-> element and the measurement below must re-run to (re)read
  // the row's fixed siblings. setState bails on an unchanged node.
  const [railNode, setRailNode] = useState<HTMLElement | null>(null);
  useLayoutEffect(() => {
    setNode(containerRef.current ?? null);
    setRailNode(railRef?.current ?? null);
  });

  useEffect(() => {
    if (!node || typeof node.getBoundingClientRect !== "function") return;

    const measure = () => {
      const w = node.getBoundingClientRect().width;
      if (!Number.isFinite(w) || w <= 0) return;
      setContainerWidth((prev) => (Math.abs(prev - w) < 0.5 ? prev : w));

      // Reserve the row's fixed siblings + flex gaps. The rail is a DIRECT child
      // of the row and the chat column (flex-1 min-w-0) is its neighbour on the
      // inner side, so every OTHER direct child (the w-72 conversations panel, a
      // <dialog> overlay) plus the inter-child gaps is width the rail must never
      // take. Only measured while the rail is genuinely a CHILD of this row: a
      // drawer is rendered inside the row as a `fixed inset-0` overlay, so
      // `node.contains(railEl)` would be TRUE for it and its full-screen wrapper
      // would be counted as a fixed sibling (reserving the whole viewport and
      // flooring the write-back at RAIL_MIN_WIDTH). `parentElement` is exact.
      const railEl = railNode ?? railRef?.current ?? null;
      if (!railEl || railEl.parentElement !== node) {
        setFixed((prev) => (prev === 0 ? prev : 0));
        return;
      }
      const children = Array.from(node.children);
      // The chat column is the rail's neighbour on its INNER side: the next
      // sibling for a left rail, the previous one for a right rail.
      const chatEl =
        side === "right" ? railEl.previousElementSibling : railEl.nextElementSibling;
      let sum = 0;
      let fixedTotal = 0;
      for (const c of children) {
        const cw = c.getBoundingClientRect().width;
        sum += cw;
        if (c === railEl || c === chatEl) continue;
        // NEITHER rail counts as fixed: this rail is excluded by identity above,
        // and the PAIRED rail is accounted for by `pairedWidth` (its host-stored
        // width) — counting its measured DOM width too would double-book it and
        // make each rail's reservation depend on the other's live drag.
        if ((c as HTMLElement).hasAttribute?.("data-resizable-rail")) continue;
        fixedTotal += cw;
      }
      const gaps = Math.max(0, w - sum);
      const next = fixedTotal + gaps;
      setFixed((prev) => (Math.abs(prev - next) < 0.5 ? prev : next));
    };
    measure();

    // Absent in the repo's component-test harness (no jsdom) and in any host
    // that renders without layout — measuring once above is already enough.
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(measure);
    ro.observe(node);
    // Observe every child too: toggling the Ask page's conversations panel does
    // not resize the ROW, but it does resize the flex-1 chat column — observing
    // the children makes the reservation re-read when a fixed sibling appears
    // or disappears instead of keeping a stale (too-small) reservation.
    for (const c of Array.from(node.children)) ro.observe(c);
    return () => ro.disconnect();
  }, [node, railNode, railRef, side]);

  // THE SHARED TWO-RAIL GEOMETRY. Both rails evaluate the same `clampTwoRails`
  // over the same row and each reads its OWN side out, so they cannot disagree:
  // the ceiling one rail drags to is exactly what the other already reserved.
  const other = pairedWidth != null && Number.isFinite(pairedWidth) ? pairedWidth : null;
  const layout = clampTwoRails({
    containerWidth,
    fixed,
    left: side === "left" ? width : other,
    right: side === "right" ? width : other,
  });
  const effectiveWidth = (side === "left" ? layout.left : layout.right) ?? RAIL_DEFAULT_WIDTH;
  const maxWidth = side === "left" ? layout.leftMax : layout.rightMax;
  const minWidth = layout.min;

  // Re-clamp on shrink: a width stored on a wide window must be persisted back
  // clamped when the container narrows, so the chat column cannot be pushed out
  // by a stale value. Converges in one pass (the write makes them equal).
  //
  // NOTE `storedWidth`, not `effectiveWidth`: the paired squeeze is DISPLAY-ONLY.
  // Persisting it would make opening one rail permanently shrink the other's
  // stored width, so closing it again would not restore it.
  const storedWidth = clampRailWidth(width, containerWidth, reserved);
  useEffect(() => {
    if (storedWidth !== width) onWidthChangeRef.current(storedWidth);
  }, [storedWidth, width]);

  // The width actually ON SCREEN, for the handlers below: a keyboard step must
  // start from what the operator can see (a squeezed rail), not from a stored
  // width the paired clamp is currently hiding.
  const effectiveRef = useRef(effectiveWidth);
  effectiveRef.current = effectiveWidth;

  /** clamp any candidate width into THIS layout's [min, max] range */
  const clampToLayout = useCallback(
    (w: number) => Math.max(minWidth, Math.min(maxWidth, Number.isFinite(w) ? w : RAIL_DEFAULT_WIDTH)),
    [minWidth, maxWidth],
  );

  // Drag bookkeeping. `startWidthRef` is the width at pointerdown so an Escape
  // mid-drag can restore it; `pointerIdRef` lets us ignore foreign pointers.
  const startWidthRef = useRef(width);
  const pointerIdRef = useRef<number | null>(null);
  const draggingRef = useRef(false);
  draggingRef.current = dragging;

  const release = useCallback((el: HTMLElement | null, pointerId: number | null) => {
    if (el && pointerId !== null && el.releasePointerCapture) {
      try {
        el.releasePointerCapture(pointerId);
      } catch {
        /* capture may already be gone (e.g. the element unmounted mid-drag) */
      }
    }
    pointerIdRef.current = null;
    setDragging(false);
  }, []);

  const onPointerDown = useCallback((e: React.PointerEvent<HTMLDivElement>) => {
    // preventDefault stops the browser starting a text selection / native drag
    // behind the pointer; it ALSO suppresses the default focus-on-pointerdown,
    // so focus the handle explicitly — the keyboard step keys must work right
    // after a click, not only after Tab. preventScroll keeps a click on the
    // edge from nudging the page scroll.
    e.preventDefault();
    e.currentTarget.focus?.({ preventScroll: true });
    startWidthRef.current = widthRef.current;
    pointerIdRef.current = e.pointerId;
    // Capture on the handle: moves keep arriving even when the pointer leaves
    // the rail, and a drag that ends outside terminates via pointerup/cancel
    // rather than leaking a half-started drag.
    e.currentTarget.setPointerCapture?.(e.pointerId);
    setDragging(true);
    // NOTE: deliberately no width write here — a click that is not a drag must
    // not change the width (the width is only written on pointermove).
  }, []);

  const onPointerMove = useCallback(
    (e: React.PointerEvent<HTMLDivElement>) => {
      if (!draggingRef.current) return;
      if (pointerIdRef.current !== null && e.pointerId !== pointerIdRef.current) return;
      const containerRect = containerRef.current?.getBoundingClientRect?.();
      // A LEFT rail is the row's leading child, so the pointer's offset from the
      // container's left edge IS the desired width. A RIGHT rail measures from its
      // OWN right edge, NOT the container's: on the Ask page the row also holds the
      // 288px conversations panel to the right of the file rail, so the container's
      // right edge is 288px away and the rail would jump that much wider on the
      // first pointermove.
      const rect = side === "right"
        ? (railNode ?? railRef?.current)?.getBoundingClientRect?.() ?? containerRect
        : containerRect;
      const desired =
        side === "right"
          ? (rect?.right ?? 0) - (e.clientX ?? 0)
          : (e.clientX ?? 0) - (rect?.left ?? 0);
      onWidthChangeRef.current(clampToLayout(desired));
    },
    [containerRef, railNode, railRef, side, clampToLayout],
  );

  const onPointerUp = useCallback(
    (e: React.PointerEvent<HTMLDivElement>) => {
      if (!draggingRef.current) return;
      if (pointerIdRef.current !== null && e.pointerId !== pointerIdRef.current) return;
      release(e.currentTarget, e.pointerId);
    },
    [release],
  );

  // pointercancel = the browser took the pointer away (touch/OS gesture): end
  // the drag exactly like a pointerup so nothing hangs.
  const onPointerCancel = onPointerUp;

  const onLostPointerCapture = useCallback(() => {
    pointerIdRef.current = null;
    setDragging(false);
  }, []);

  const onKeyDown = useCallback(
    (e: React.KeyboardEvent<HTMLDivElement>) => {
      // Step from the width ON SCREEN: while a paired rail is open this can be
      // narrower than the stored width, and stepping the stored value would make
      // the first keypress jump instead of nudge.
      const current = effectiveRef.current;
      const clampTo = (next: number) => {
        e.preventDefault();
        onWidthChangeRef.current(clampToLayout(next));
      };
      // Moving the handle toward the rail's INNER side widens it. The handle
      // is on the trailing edge for a left rail (so right widens) and on the
      // leading edge for a right rail (so LEFT widens).
      const widen: -1 | 1 = side === "right" ? -1 : 1;
      switch (e.key) {
        case "ArrowLeft": // the handle moves left
          clampTo(stepRailWidth(current, -widen as -1 | 1, containerWidth, reserved));
          break;
        case "ArrowRight": // the handle moves right
          clampTo(stepRailWidth(current, widen, containerWidth, reserved));
          break;
        case "Home":
          clampTo(minWidth);
          break;
        case "End":
          clampTo(maxWidth);
          break;
        case "Escape":
          if (draggingRef.current) {
            e.preventDefault();
            // Escape restores the STORED width (the pre-drag value), not the
            // squeezed display width the drag started from.
            onWidthChangeRef.current(startWidthRef.current);
            release(e.currentTarget, pointerIdRef.current);
          }
          break;
        default:
          break;
      }
    },
    [containerWidth, reserved, release, side, minWidth, maxWidth, clampToLayout],
  );

  const onDoubleClick = useCallback(() => {
    onWidthChangeRef.current(clampToLayout(RAIL_DEFAULT_WIDTH));
  }, [clampToLayout]);

  // Drag cursor + selection are owned by the body: the pointer is captured by
  // the handle but visually sweeps across the chat column, so both must apply
  // there too. Cleanup is unconditional → no stuck cursor/selection after any
  // ending (pointerup, pointercancel, lost capture, unmount mid-drag).
  useEffect(() => {
    if (!dragging || typeof document === "undefined") return;
    const body = document.body.style;
    const prevCursor = body.cursor;
    const prevSelect = body.userSelect;
    body.cursor = "col-resize";
    body.userSelect = "none";
    return () => {
      body.cursor = prevCursor;
      body.userSelect = prevSelect;
    };
  }, [dragging]);

  const handleProps: React.HTMLAttributes<HTMLDivElement> = {
    role: "separator",
    "aria-orientation": "vertical",
    "aria-label": label,
    "aria-valuenow": Math.round(effectiveWidth),
    "aria-valuemin": Math.round(minWidth),
    "aria-valuemax": Math.round(maxWidth),
    tabIndex: 0,
    onPointerDown,
    onPointerMove,
    onPointerUp,
    onPointerCancel,
    onLostPointerCapture,
    onKeyDown,
    onDoubleClick,
  };

  return { effectiveWidth, maxWidth, dragging, handleProps };
}

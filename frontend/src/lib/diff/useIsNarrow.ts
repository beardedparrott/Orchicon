// The shared "is the viewport too narrow for an inline rail?" hook.
//
// WHY THIS EXISTS: DiffSidebar and FileRail each carried a PRIVATE copy of
// MOBILE_BREAKPOINT plus a private `useIsNarrow`. That duplication was tolerable
// while only two rails existed; the unified WorkbenchRail needs the same
// breakpoint (its drawer fallback) and a THIRD copy would be the copy that
// drifts. The two rails keep their private copies for now — refactoring them is
// a later cleanup, not this change — so nothing about their behaviour moves.
//
// The hook is SSR-safe: `renderToStaticMarkup` has no window, and `false` (wide)
// is the safe answer, because the narrow answer switches a rail into an overlay
// drawer that must never be assumed.

import { useEffect, useState } from "react";

/** Viewport width (px) below which a rail becomes an overlay drawer. */
export const MOBILE_BREAKPOINT = 768;

export function useIsNarrow(): boolean {
  const [narrow, setNarrow] = useState(
    () => typeof window !== "undefined" && window.innerWidth < MOBILE_BREAKPOINT,
  );
  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") return;
    const mq = window.matchMedia(`(max-width: ${MOBILE_BREAKPOINT - 1}px)`);
    const update = () => setNarrow(mq.matches);
    update();
    mq.addEventListener?.("change", update);
    return () => mq.removeEventListener?.("change", update);
  }, []);
  return narrow;
}

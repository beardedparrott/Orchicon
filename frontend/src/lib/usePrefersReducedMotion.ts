// usePrefersReducedMotion — the operator's OS-level motion preference.
//
// The Ops Deck's HUD treatment (a pulsing running bead, a 1.2 s highlight on a
// lane that just changed) is decoration, and decoration must never make the page
// unusable for someone who asked their system for less motion. The page reads the
// preference ONCE and passes it down, so every animated child agrees and no
// component subscribes to its own media query.
//
// `matchMedia` is absent in jsdom and in any non-browser render, so the hook is
// total: no window, no matchMedia, or a media query that throws all read as
// "motion allowed" rather than crashing a page whose only sin is a glow.
import { useEffect, useState } from "react";

const QUERY = "(prefers-reduced-motion: reduce)";

function readPreference(): boolean {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
    return false;
  }
  try {
    return window.matchMedia(QUERY).matches === true;
  } catch {
    return false;
  }
}

export function usePrefersReducedMotion(): boolean {
  const [reduced, setReduced] = useState<boolean>(readPreference);

  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") return;
    let mql: MediaQueryList;
    try {
      mql = window.matchMedia(QUERY);
    } catch {
      return;
    }
    const onChange = (e: MediaQueryListEvent | { matches: boolean }) => {
      setReduced(e.matches === true);
    };
    // `addEventListener` is the modern API; older Safari only has addListener.
    if (typeof mql.addEventListener === "function") {
      mql.addEventListener("change", onChange);
      return () => mql.removeEventListener("change", onChange);
    }
    if (typeof mql.addListener === "function") {
      mql.addListener(onChange);
      return () => mql.removeListener(onChange);
    }
    return;
  }, []);

  return reduced;
}

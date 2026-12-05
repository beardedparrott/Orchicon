// workbenchState — the pure state rules for the unified WorkbenchRail.
//
// WHY PURE: three things about this rail are worth pinning in a test rather than a
// click, and all three are pure functions of (persisted value, action):
//
//  1. WHICH SIDE the rail docks on, and the localStorage key that remembers it
//     (`ask-orchicon:workbenchSide`).
//  2. WHICH TAB is active, and the rules for switching between Files/Diffs/Designer.
//  3. WHETHER THE RAIL IS OPEN — including the "auto-open on a Designer asset"
//     rule, which must open the rail ON THE DESIGNER TAB and must never fight an
//     operator who closed it during the same turn.
//
// The storage keys live here so the route, the rail and its wiring test all read
// the same strings: a test that hard-codes a different key would pass while the
// feature was broken.

import type { DesignerKind } from "@/lib/designer/assetKind";

/** The rail's three tabs, in render order. */
export type WorkbenchTab = "files" | "diffs" | "designer";

export const WORKBENCH_TABS: readonly WorkbenchTab[] = ["files", "diffs", "designer"] as const;

/** Which edge of the chat column the rail sits on. */
export type WorkbenchSide = "left" | "right";

/**
 * The persisted keys. `ask-orchicon:workbenchSide` is the one the acceptance
 * criteria name; the other two keep the rail's open state and active tab across a
 * reload, which is the behaviour the two separate rails already had.
 */
export const WORKBENCH_SIDE_KEY = "ask-orchicon:workbenchSide";
export const WORKBENCH_OPEN_KEY = "ask-orchicon:workbenchOpen";
export const WORKBENCH_TAB_KEY = "ask-orchicon:workbenchTab";
/** The two rails' own persisted widths, unchanged from before the merge. */
export const FILE_RAIL_WIDTH_KEY = "ask-orchicon:fileRailWidth";
export const DIFF_RAIL_WIDTH_KEY = "ask-orchicon:diffRailWidth";
/** The unified rail's width (one rail now, so one width). */
export const WORKBENCH_WIDTH_KEY = "ask-orchicon:workbenchWidth";

export function isWorkbenchTab(v: unknown): v is WorkbenchTab {
  return typeof v === "string" && (WORKBENCH_TABS as readonly string[]).includes(v);
}

export function isWorkbenchSide(v: unknown): v is WorkbenchSide {
  return v === "left" || v === "right";
}

/**
 * normaliseSide — a persisted side, defaulting to "right".
 *
 * "right" is the default because that is where the file rail already lived; an
 * existing operator's muscle memory and their persisted value both survive the
 * merge.
 */
export function normaliseSide(v: unknown): WorkbenchSide {
  return isWorkbenchSide(v) ? v : "right";
}

/** normaliseTab — a persisted tab, defaulting to "files". */
export function normaliseTab(v: unknown): WorkbenchTab {
  return isWorkbenchTab(v) ? v : "files";
}

/**
 * readSide — the persisted docking side, or the default.
 *
 * Guarded for SSR and for a storage that throws (a disabled localStorage in some
 * privacy modes): the rail must still render, just un-persisted.
 */
export function readSide(storage?: Pick<Storage, "getItem"> | null): WorkbenchSide {
  try {
    const s = storage ?? (typeof localStorage === "undefined" ? null : localStorage);
    return normaliseSide(s?.getItem(WORKBENCH_SIDE_KEY) ?? null);
  } catch {
    return "right";
  }
}

/** writeSide — persist the side. Never throws (see readSide). */
export function writeSide(side: WorkbenchSide, storage?: Pick<Storage, "setItem"> | null): void {
  try {
    const s = storage ?? (typeof localStorage === "undefined" ? null : localStorage);
    s?.setItem(WORKBENCH_SIDE_KEY, side);
  } catch {
    // A rail that cannot remember its side is still a rail.
  }
}

export interface AutoOpenState {
  open: boolean;
  tab: WorkbenchTab;
}

/**
 * applyAutoOpen — the state after a turn produced a Designer asset.
 *
 * THE RULE: open the rail, and put it on the DESIGNER tab. `alreadyOpenOnDesigner`
 * short-circuits so a second asset in the same turn does not re-dispatch a
 * redundant open (which would remount the editor and drop an unsaved edit).
 */
export function applyAutoOpen(
  state: AutoOpenState,
  asset: { kind: DesignerKind } | null,
): AutoOpenState {
  if (!asset) return state;
  if (state.open && state.tab === "designer") return state;
  return { open: true, tab: "designer" };
}

/**
 * railBorder — the border class for a docked rail.
 *
 * Exported so the rail and its test agree: a left rail is separated from the chat
 * on its RIGHT edge, a right rail on its LEFT edge. Getting this backwards puts a
 * double border between the rail and the chat.
 */
export function railBorder(side: WorkbenchSide): string {
  return side === "right" ? "border-l border-border/60" : "border-r border-border/60";
}

/**
 * sideLabel — the accessible name of the dock toggle.
 *
 * The label names the ACTION ("Dock right"), not the current state, because a
 * toggle whose name describes its state has to be read twice to know what a click
 * does.
 */
export function sideLabel(side: WorkbenchSide): string {
  return side === "right" ? "Dock left" : "Dock right";
}

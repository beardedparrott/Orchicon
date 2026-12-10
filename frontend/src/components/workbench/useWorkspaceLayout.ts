import { useEffect, useReducer } from "react";

import {
  layoutReducer,
  readLayout,
  writeLayout,
  type LayoutAction,
  type WorkspaceLayout,
} from "./workspaceLayout";

/**
 * useWorkspaceLayout — the workspace's layout state, persisted.
 *
 * WHY A HOOK AND NOT A STORE: the layout belongs to one route, lives in the page, and is written back
 * to localStorage on every change. A store would add a provider and a selector to buy nothing.
 *
 * IT WRITES ON EVERY CHANGE — which is exactly why `layoutReducer` returns the SAME object when
 * nothing happened: a no-op dispatch must not rewrite localStorage on an unrelated click.
 *
 * THE TUI IS NOT AFFECTED. `internal/tui/**` keeps its own tab/rail model: a terminal has no
 * drag-and-drop and no pixel widths.
 */
export function useWorkspaceLayout(): {
  layout: WorkspaceLayout;
  dispatch: (action: LayoutAction) => void;
} {
  const [layout, dispatch] = useReducer(layoutReducer, undefined, () => readLayout());

  // This is the ONLY writer of the persisted key, so a garbage value can only come from a hand-edit
  // or an older build — which is what normaliseLayout is for.
  useEffect(() => {
    writeLayout(layout);
  }, [layout]);

  return { layout, dispatch };
}
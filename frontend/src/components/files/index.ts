// Public surface of the shared file browser.
//
// Both GUI hosts import from here — the rail mount on the Ask/Execution pages
// and the /files page — so the component, its layout/tab types and the icon the
// host toolbars toggle it with all come from one place.

export { FileRail, FileRailIcon } from "./FileRail";
export type { FileRailProps, FileRailTab, FileRailLayout } from "./FileRail";

// The toggle chord lives with the rail it toggles: both GUI hosts install the
// same listener, and keeping the predicate here means the collision surface is
// auditable (and unit-tested) in one place rather than duplicated per route.
export {
  FILE_RAIL_ARIA_KEYSHORTCUTS,
  FILE_RAIL_CHORD_HINT,
  isEditableTarget,
  isFileRailChord,
} from "./fileRailChord";
export type { ChordEvent } from "./fileRailChord";

// Re-exported for hosts that render their own preview chrome around the pane
// (the /files page does) without re-implementing the state contract.
export { FileContent } from "./FileContent";
export type { FileView, MarkdownView } from "./FileContent";
export { FileTree } from "./FileTree";

// In-file search: the shared bar, its controller hook and the pure matching
// helpers (findInFile.ts is dependency-free — safe to import anywhere without
// pulling highlight.js into the chunk).
export { FindInFileBar } from "./FindInFileBar";
export type { FindInFileBarProps } from "./FindInFileBar";
export { useFindInFile } from "./useFindInFile";
export type { FindController } from "./useFindInFile";
export {
  MAX_FIND_MATCHES,
  FIND_MATCH_CLASS,
  FIND_ACTIVE_CLASS,
  findTextMatches,
  findCellMatches,
  findCountLabel,
  cycleIndex,
  splitByMatches,
  markMatchesInHtml,
  textareaScrollTopFor,
} from "./findInFile";
export type { TextMatch, CellMatch, TextSegment } from "./findInFile";

// Public surface of the shared file browser.
//
// Both GUI hosts import from here — the rail mount on the Ask/Execution pages
// and the /files page — so the component, its layout/tab types and the icon the
// host toolbars toggle it with all come from one place.

export { FileRail, FileRailIcon } from "./FileRail";
export type { FileRailProps, FileRailTab, FileRailLayout } from "./FileRail";

// Re-exported for hosts that render their own preview chrome around the pane
// (the /files page does) without re-implementing the state contract.
export { FileContent } from "./FileContent";
export { FileTree } from "./FileTree";

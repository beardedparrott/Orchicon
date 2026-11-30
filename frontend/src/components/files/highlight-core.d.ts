// Ambient types for the highlight.js CORE entry point.
//
// `highlight.js` ships its types only for the package root and for
// `highlight.js/lib/languages/*` (see node_modules/highlight.js/types/index.d.ts).
// The `lib/core` subpath — the whole reason we can ship a ~130 KB async chunk
// instead of the ~900 KB full build with ~190 languages — has no declaration,
// and with `strict` on, importing it is a TS7016 error rather than an `any`.
//
// The runtime module IS the same HLJSApi shape (it is core.js, the object the
// full build extends), so re-using that type is accurate rather than a
// convenience cast.
declare module "highlight.js/lib/core" {
  import type { HLJSApi } from "highlight.js";
  const hljs: HLJSApi;
  export default hljs;
}

# Designer bitmap surface — design decisions

Status: decided, not yet built. This note records the decisions taken in the
conversation that found the oversized-PNG corruption, so the build starts from
settled ground rather than re-deriving them.

## The bug that started this

`Assets/Art/Working/G10_Terrain/review/landscape_preview.png` is 2191 × 1800
RGBA8. Opening it in the Designer rendered coloured static.

The chain, verified in source:

1. `raster.ts` `pixelsToDoc` called `createDoc(2191, 1800)` while holding
   15,775,200 bytes of RGBA.
2. `sprite.ts` `clampDim` silently caps both axes at `MAX_DIMENSION = 512`.
3. `raster.ts` then did `cel.set(rgba.subarray(0, Math.min(...)))` — a linear
   copy with no stride remap. Source stride 8764 bytes/row against a
   destination stride of 2048, so every row was sheared relative to the one
   above it. **That `Math.min` was the corruption.**
4. Pressing Save wrote the sheared 512 × 512 back over the operator's original.

Fixed in `913029e44`: importers now refuse an oversized source
(`assertFitsPixelDoc` / `oversizePixelMessage`) instead of letting `createDoc`
clamp. `MAX_DIMENSION` stays 512 — it is the pixel-art contract (a 512×512×4 cel
is already 1 MiB, undo holds whole documents, drafts live in `localStorage`).
The fault was never the clamp; it was that the IMPORT accepted an image it could
not represent.

GIF was a worse error and PNG was the silent one: `gifToDoc` had a bare
`cel.set`, so an oversized GIF threw `RangeError: offset is out of bounds`, and
Aseprite clips per-pixel (`aseprite.ts` blit), so it silently crops.

## Surface split

Pixel art and bitmap editing are **different document models**, not one model at
two sizes. SVG already proves the pattern: `SvgDesigner` is a different surface
with a different model.

| Surface | Model | Domain |
| --- | --- | --- |
| `SvgDesigner` | SVG source + tree | vector |
| `PixelEditor` | `SpriteDoc` — cels, layers, frames, palette | ≤512, indexed, hard edges, animation |
| `BitmapEditor` (new) | `BitmapDoc` — full-res rasters, layers, blend modes | any size within budget, continuous tone |

`MAX_DIMENSION = 512` stays. It is correct for pixel art; it was only ever wrong
because a 2191 px image was pushed through it.

## Decisions taken

### 1. Bitmap is the DEFAULT; pixel mode is an explicit toggle

No classifier. There is no reliable way to tell pixel art from a bitmap from the
file — a 64×64 sprite and a 64×64 photo crop are the same file shape — so the
scoring approach was dropped in favour of one default plus an explicit toggle.

- Every raster opens in **bitmap mode**.
- A toggle switches to pixel mode.
- The toggle **persists per file**, keyed
  `orchicon:designer-surface:<projectId>:<path>` (same shape as
  `designerDraft.draftKey`). Without persistence the operator re-toggles the same
  sprite on every open, which is worse than a classifier.
- Above 512 px the toggle is **lossy by arithmetic** and must warn before it
  acts: "Open in pixel editor (downscales to 512 × 420)".
- Bitmap mode renders **nearest-neighbour** (`imageRendering: pixelated`), so
  opening pixel art in bitmap mode does not turn it to mush.

### 2. Canvas is the foundation — for performance, not for memory

Canvas does **not** reduce bytes. A 2191 × 1800 RGBA layer is 15.05 MiB in a JS
array or in a canvas backing store alike.

What canvas buys:

- Compositing becomes per-layer `drawImage` instead of the current per-pixel JS
  walk in `sprite.ts` `compositeFrame`.
- Blend modes come free via `globalCompositeOperation` (`multiply`, `overlay`,
  `screen`, …) — otherwise hundreds of lines of hand-written per-pixel maths.
- Brush strokes become `lineTo`/`arc` on a layer context instead of `setPixel`
  per cell.
- `canvas.toBlob('image/jpeg' | 'image/webp', quality)` gives JPEG and WebP
  encoding with no dependency. Today there is **no JPEG encoder**, which is why
  `designerSave.ts` `jpegSaveTarget` silently redirects a `.jpg` save to a
  sibling `.png`. Canvas removes that compromise.

### 3. Memory budget — 32M layer-pixels

Measured browser canvas limits
([canvas-size test results](https://jhildenbiddle.github.io/canvas-size/#/?id=test-results)):

| Browser | Max area | As RGBA |
| --- | --- | --- |
| Chrome 73+ / Edge 80+ desktop | 16,384² (268,435,456 px) | 1 GiB |
| Safari desktop | 16,384² | 1 GiB |
| Firefox 122+ | 23,168² | 2 GiB |
| **Mobile Safari** | **4,096² (16,777,216 px)** | **64 MiB** |

Chosen budget:

- **Per side: 8,192 px** — under every desktop canvas limit.
- **Total layer-pixels: 32,000,000 (~128 MiB RGBA).** At 2191 × 1800
  (3,943,800 px) that is **8 layers at full native resolution**.
- **Undo: 64 MiB of retained dirty-rect patches**, oldest evicted.
- **Probed at runtime, never assumed.** Mobile Safari's limit is 16× smaller than
  desktop, so the effective budget is the smaller of the chosen figure and
  whatever the browser reports.

A canvas that exceeds the browser limit **fails silently** — it renders blank
with no error. That is the same failure class as the bug above, so the surface
must probe with a scratch canvas before creating a real one, and refuse
explicitly past budget rather than cutting the operator's image off. Adding a
layer past budget is refused with a reason; the existing image is never
truncated.

### 4. Undo is patch-based, never snapshot-based

`history.ts` holds whole `SpriteDoc` snapshots, which is fine at 512² (~1 MiB per
cel) and unworkable here: one undo step at 2191 × 1800 would retain 15.05 MiB.
So `BitmapDoc` undo captures only the **dirty rect** of each operation via
`getImageData` on the affected bounding box, under the 64 MiB cap. This is the
single biggest architectural difference between the two surfaces.

## Save model — two buttons

The operator confirmed that **Save final overwriting the original is the point**.
The danger is not overwrite; it is overwriting with the wrong thing (which is
what the 512 px clamp did).

- **Save draft** → a **sibling file** in the same directory:
  `landscape_preview.draft.png`. Visible in Files, readable by agents, shows in
  `git status`. Chosen over a hidden working folder so the draft is discoverable.
- **Save final** → overwrites the original, at true resolution.
- A document that was clamped or downscaled on load must be **structurally
  incapable** of targeting its own source path — the guard is a property of the
  asset, not a UI convention.

The existing `localStorage` auto-draft (`designerDraft.ts`, ~5 MB quota) stays for
crash/close safety on the text and pixel surfaces. It **cannot** hold a bitmap
document and must not try; a bitmap is save-only or IndexedDB, not base64 in
`localStorage`.

## Integration map

`DesignerKind` is a union that many things enumerate. Every one must learn about
`bitmap`:

**Depends on**

- `lib/designer/sprite.ts` — `MAX_DIMENSION`, `createDoc`, `emptyCel`, `celKey`.
- `lib/designer/history.ts` — the snapshot stack the bitmap model must NOT reuse.
- `lib/designer/raster.ts` — `loadPixels`, and the new ceiling guards.
- `lib/designer/inflate.ts`, `png.ts` — PNG encode/decode primitives.

**Depended on by**

- `components/designer/DesignerCanvas.tsx` — surface dispatch.
- `components/designer/PixelEditor.tsx` — unchanged; keeps `SpriteDoc`.
- `components/designer/designerSave.ts` — `planSave` / `modeForKind`, plus the
  draft-vs-final split and JPEG/WebP via `toBlob`.

**Must learn about it** (the half that gets forgotten)

- `lib/designer/assetKind.ts` — the `DesignerKind` union, `EXT_TO_KIND`,
  `MIME_TO_KIND`.
- `lib/designer/assetKind.ts` `AUTO_OPEN_KINDS` — and
  `assetKind.test.ts` asserts the exact array `["html","svg","pixel"]`, so it
  **will go red** when a kind is added. Update with intent; do not delete.
- `components/designer/useDesignerAsset.ts` — `needsBinaryTransport`.
- `DesignerCanvas.tsx` — `isText`, `tableFormat`, `flushDraft`, `doSave`.
- `components/designer/designerDraft.ts` — `DRAFT_KINDS` and `DraftInput`.
- `lib/projectLinks.ts` — `DESIGNER_LINK_EXTS` / `linkTarget`.
- `components/files/FileRail.tsx` — `isDesignerPath` gating "Open in Designer".

**Observes it**

- `raster.ts` had **no test file at all** until `913029e44`, which is how a
  2191 px image shipped broken. The bitmap surface must ship with tests from the
  first commit, and the end-to-end proof is the operator's real
  `landscape_preview.png` rendering correctly through the real pane.
- `component/designer/*` jsdom tests; jsdom has no 2D canvas, so canvas-dependent
  behaviour needs either a mock or a Playwright check.

## Not yet built

- `BitmapDoc` model + tile/patch undo under the 64 MiB cap.
- The viewport: fit-to-pane, 1:1, wheel zoom, pan, nearest-neighbour rendering.
- Tools: crop, resize, rotate/flip, rectangular select + move, brush + eraser with
  size/softness, eyedropper, fill.
- Layer stack with blend modes and adjustment filters.
- The `bitmap` `DesignerKind` and its whole integration sweep above.
- Save draft / Save final split with a structural save-fence.

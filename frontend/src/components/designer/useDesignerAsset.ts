// useDesignerAsset — read one Designer asset into text and/or bytes.
//
// WHY THE SOURCE DECIDES THE TRANSPORT, not the extension:
//
//  - a PROJECT TEXT asset (svg/html/md/mdx/csv/tsv) comes from ReadProjectFile, which
//    returns the body decoded and flags `isBinary` / `truncated`. A truncated body is
//    NOT a usable document: editing it and saving would silently destroy the tail of
//    the file, so it is an error here.
//  - a PROJECT BINARY asset (png/gif/webp/aseprite, and an `.xlsx` workbook) comes from
//    the MEDIA endpoint. ReadProjectFile reports is_binary and returns an EMPTY body
//    for those, so the media endpoint is the only way to get their bytes.
//  - a URL asset (a chat attachment, an MCP image block) has no project path; it is
//    fetched from its src, which may be a data: URI, an API path or a blob URL. Its
//    BYTES still have to be DECODED: an SVG or HTML page arrives here as text bytes
//    and the editor needs them as a string, exactly as ReadProjectFile's body would
//    have given them.
//
// The result is `{status, kind, text?, bytes?, error?}`. `kind` comes from the
// asset's own extension (with the mime type as fallback), so a caller can pick a
// surface without re-deriving it.

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";

import {
  fetchAbsoluteFileBytes,
  fetchMediaSrcBytes,
  fetchProjectMediaBytes,
  useReadProjectFile,
} from "@/api/projectFiles";
import { assetKey, type DesignerAsset } from "@/lib/designer/asset";
import { designerKindFor, extOf, tableFormatFor, type DesignerKind } from "@/lib/designer/assetKind";

/** The kinds whose payload is a document, so fetched bytes must be decoded to text. */
const TEXT_KINDS: readonly DesignerKind[] = ["svg", "html", "markdown", "table"];

/**
 * decodeText — the UTF-8 decode every text asset goes through.
 *
 * One place, so the project path and the URL path cannot drift into different
 * decodings.
 */
function decodeText(bytes: Uint8Array): string {
  return new TextDecoder().decode(bytes);
}

export interface DesignerAssetState {
  status: "idle" | "loading" | "ready" | "error";
  /** Which surface should render this asset. */
  kind: DesignerKind | null;
  /** Decoded text, for svg/html. Empty for a binary asset. */
  text: string;
  /** Raw bytes, for every binary asset (and available for text too). */
  bytes: Uint8Array | null;
  /** A message an operator can act on, when status is "error". */
  error: string | null;
}

/** The query key, exported so a cache-invalidating caller can name it. */
export function designerAssetKey(asset: DesignerAsset): string {
  return assetKey(asset);
}

/**
 * needsBinaryTransport — true when the asset's bytes must come from the media endpoint.
 *
 * A pixel document, and a WORKBOOK: `.xlsx` is a zip, so ReadProjectFile reports is_binary and
 * returns an EMPTY body for it (which the text path below turns into an error). Every other kind —
 * svg/html/markdown/table-as-csv-or-tsv — is text and goes through ReadProjectFile.
 */
export function needsBinaryTransport(asset: DesignerAsset): boolean {
  // ABSOLUTE IS A TRANSPORT, NOT A FORMAT — this is the distinction that broke it.
  //
  // An absolute asset has no project text reader, so its bytes ALWAYS arrive over the
  // absolute-file endpoint. But "arrives as bytes" is not "is binary": a .md in /tmp is a
  // DOCUMENT whose bytes happen to come from there. Treating the transport as the format
  // made every absolute markdown file decode to text: "" — the Designer showed a valid,
  // non-empty file as EMPTY.
  //
  // So an absolute asset is binary only when its KIND is binary, decided exactly as a
  // project asset's is.
  const absoluteName = asset.source === "absolute" ? asset.path : "";
  if (asset.source === "absolute") {
    const absKind = designerKindFor(absoluteName);
    if (absKind === "pixel") return true;
    return absKind === "table" && tableFormatFor(absoluteName) === "xlsx";
  }
  const name = asset.source === "project" ? asset.path : asset.name;
  const mime = asset.source === "url" ? asset.mimeType : undefined;
  const kind = designerKindFor(name, mime);
  if (kind === "pixel") return true;
  return kind === "table" && tableFormatFor(name, mime) === "xlsx";
}

/**
 * useDesignerAsset — the load state for one asset.
 *
 * A null/undefined asset yields `idle` without firing a query, so a rail that mounts
 * before the operator has picked anything does not hit the network.
 */
export function useDesignerAsset(
  asset: DesignerAsset | null,
  options: { enabled?: boolean } = {},
): DesignerAssetState {
  const enabled = (options.enabled ?? true) && !!asset;
  const binary = asset ? needsBinaryTransport(asset) : false;
  const kind: DesignerKind | null = asset
    ? designerKindFor(
        asset.source === "url" ? asset.name : asset.path,
        asset.source === "url" ? asset.mimeType : undefined,
      )
    : null;

  // Text path: only for a project asset that is not binary.
  const textQuery = useReadProjectFile(
    asset?.source === "project" && !binary ? asset.projectId : "",
    asset?.source === "project" && !binary ? asset.path : "",
    enabled && !!asset && asset.source === "project" && !binary,
  );

  // Byte path: project binaries through the media endpoint, URL assets through
  // fetchMediaSrcBytes. One query, keyed by the asset, so switching files refetches
  // and re-selecting the same file does not.
  const byteQuery = useQuery({
    queryKey: ["designer-asset", assetKey(asset ?? { source: "url", src: "", name: "", mimeType: "" })],
    enabled:
      enabled &&
      !!asset &&
      // ABSOLUTE ALWAYS FETCHES, text or not: the absolute endpoint is its ONLY transport,
      // so gating it on `binary` left a text absolute asset with nothing to read.
      (binary || asset.source === "url" || asset.source === "absolute") &&
      // A URL asset with no src has nothing to fetch.
      (asset.source === "project" || asset.source === "absolute" || !!asset.src),
    staleTime: 0,
    retry: 0,
    queryFn: async (): Promise<Uint8Array> => {
      if (!asset) return new Uint8Array(0);
      if (asset.source === "url") return fetchMediaSrcBytes(asset.src);
      if (asset.source === "absolute") return fetchAbsoluteFileBytes(asset.path);
      return fetchProjectMediaBytes(asset.projectId, asset.path);
    },
  });

  return useMemo<DesignerAssetState>(() => {
    if (!asset) return { status: "idle", kind: null, text: "", bytes: null, error: null };
    if (!enabled) return { status: "idle", kind, text: "", bytes: null, error: null };

    if (binary || asset.source === "url" || asset.source === "absolute") {
      if (byteQuery.isLoading) return { status: "loading", kind, text: "", bytes: null, error: null };
      if (byteQuery.error) {
        return {
          status: "error",
          kind,
          text: "",
          bytes: null,
          error: byteQuery.error instanceof Error ? byteQuery.error.message : String(byteQuery.error),
        };
      }
      if (byteQuery.data) {
        // THE URL TEXT BUG: a chat attachment's SVG/HTML arrives as bytes (a data:
        // URI, a blob, an API path), so decoding to text is THIS path's job.
        // Returning text: "" here is what made the Designer render an empty editor
        // and a broken preview for "Open in Designer" and MCP image attachments —
        // the bytes were in hand and never turned into a document.
        // …but a BINARY asset (a raster, a workbook) must not be UTF-8-decoded: the result is
        // garbage, and for an xlsx it is also a lie about what the surface will show.
        const text = kind && TEXT_KINDS.includes(kind) && !binary ? decodeText(byteQuery.data) : "";
        return { status: "ready", kind, text, bytes: byteQuery.data, error: null };
      }
      return { status: "loading", kind, text: "", bytes: null, error: null };
    }

    // Project text.
    if (textQuery.isLoading) return { status: "loading", kind, text: "", bytes: null, error: null };
    if (textQuery.error) {
      return {
        status: "error",
        kind,
        text: "",
        bytes: null,
        error: textQuery.error instanceof Error ? textQuery.error.message : String(textQuery.error),
      };
    }
    const data = textQuery.data;
    if (!data) return { status: "loading", kind, text: "", bytes: null, error: null };
    if (data.isBinary) {
      // The media endpoint would have handled this; reaching here means the kind was
      // inferred wrong, and silently showing an empty document would be worse.
      return {
        status: "error",
        kind,
        text: "",
        bytes: null,
        error: `${extOf(asset.path)} is binary — reload the Designer`,
      };
    }
    if (data.truncated) {
      // Editing a truncated document and saving would destroy its tail.
      return {
        status: "error",
        kind,
        text: "",
        bytes: null,
        error: "This file is too large for the Designer to open and edit safely.",
      };
    }
    const bytes = data.content ? new Uint8Array(data.content) : new Uint8Array(0);
    return {
      status: "ready",
      kind,
      text: decodeText(bytes),
      bytes,
      error: null,
    };
  }, [asset, enabled, kind, binary, byteQuery.isLoading, byteQuery.error, byteQuery.data, textQuery]);
}
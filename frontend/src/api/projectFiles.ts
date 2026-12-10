import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

import { projectClient } from "@/api/clients";
import { projectKeys } from "@/api/projects";
import { getAccessToken } from "@/auth/session";
import type {
  FileTreeEntry,
  Project,
  ReadProjectFileResponse,
  WriteProjectFileResponse,
} from "@/api/gen/orchicon/api/v1/project_pb";

// useListProjectDir fetches the immediate children of a directory.
// If dirPath is provided, lists that path directly (filesystem browse).
// Otherwise uses projectId + subpath.
export function useListProjectDir(
  projectId: string,
  subpath: string,
  dirPath?: string,
) {
  return useQuery({
    queryKey: [...projectKeys.all, "files", projectId, subpath, dirPath] as const,
    queryFn: async () => {
      const res = await projectClient.listProjectFiles({
        id: projectId,
        subpath,
        dirPath,
      });
      return {
        parentPath: res.parentPath,
        dirName: res.dirName,
        entries: (res.entries || []) as FileTreeEntry[],
      };
    },
    enabled: !!projectId || !!dirPath,
    staleTime: 30_000,
    // Poll so the browse tree reflects the latest files/directories on the
    // machine while the page is open — the control plane lists the host
    // filesystem live (bind-mounted into the container), but nothing
    // re-fetched without a poll. The project/work-item context section
    // "should automatically have the most newest files".
    refetchInterval: 5_000,
  });
}

// projectFileKeys namespaces the CONTENT of a single file, deliberately apart
// from the "files" listing prefix so re-rooting a project can drop cached
// bodies without also throwing away the (cheap) directory listings.
export const projectFileKeys = {
  all: (projectId: string) => [...projectKeys.all, "file", projectId] as const,
  read: (projectId: string, path: string) =>
    [...projectKeys.all, "file", projectId, path] as const,
};

// A refusal from ReadProjectFile is a durable answer, not a transient fault:
// the path is outside the project root, the file is gone, the project has no
// project_dir, or a protected location is denied. Retrying those only multiplies
// the failures, so the retry predicate lets anything ELSE (transport blips) take
// the default budget.
const PERMANENT_READ_CODES: ReadonlySet<Code> = new Set([
  Code.FailedPrecondition,
  Code.InvalidArgument,
  Code.NotFound,
  Code.PermissionDenied,
]);

// useReadProjectFile fetches one file's content from the project tree.
//
// No refetchInterval: a body is up to 2 MiB, unlike the cheap directory
// listings beside it, so polling it would be pure waste. staleTime matches
// useListProjectDir so the tree and the pane age together.
export function useReadProjectFile(
  projectId: string,
  path: string,
  enabled = true,
) {
  return useQuery({
    queryKey: projectFileKeys.read(projectId, path),
    queryFn: async (): Promise<ReadProjectFileResponse> =>
      projectClient.readProjectFile({ id: projectId, path }),
    enabled: enabled && !!projectId && !!path,
    staleTime: 30_000,
    retry: (count, err) =>
      !(err instanceof ConnectError && PERMANENT_READ_CODES.has(err.code)) &&
      count < 2,
  });
}

// useListDirPath fetches children of an arbitrary directory path
// (filesystem browse mode — no project needed).
export function useListDirPath(dirPath: string) {
  return useQuery({
    queryKey: ["filesystem", dirPath] as const,
    queryFn: async () => {
      const res = await projectClient.listProjectFiles({
        id: "",
        subpath: "",
        dirPath,
      });
      return {
        parentPath: res.parentPath,
        dirName: res.dirName,
        entries: (res.entries || []) as FileTreeEntry[],
      };
    },
    enabled: !!dirPath,
    staleTime: 30_000,
    refetchInterval: 5_000,
  });
}

// useUpdateProjectDir updates the project_dir on a project.
export function useUpdateProjectDir() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: { id: string; projectDir: string }) => {
      const res = await projectClient.updateProject({
        id: input.id,
        projectDir: input.projectDir,
      });
      return res.project as Project;
    },
    onSuccess: (project) => {
      qc.invalidateQueries({ queryKey: projectKeys.list() });
      qc.invalidateQueries({ queryKey: projectKeys.detail(project.id) });
      qc.invalidateQueries({
        queryKey: [...projectKeys.all, "files", project.id],
      });
      // Re-rooting the project invalidates every cached file BODY too — the
      // same path now means a different file on disk.
      qc.invalidateQueries({ queryKey: projectFileKeys.all(project.id) });
    },
  });
}

// useUpdateContextFiles saves the selected context file paths.
export function useUpdateContextFiles() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: { id: string; contextFiles: string[] }) => {
      const res = await projectClient.updateProject({
        id: input.id,
        contextFiles: { files: input.contextFiles },
      });
      return res.project as Project;
    },
    onSuccess: (project) => {
      qc.invalidateQueries({ queryKey: projectKeys.list() });
      qc.invalidateQueries({ queryKey: projectKeys.detail(project.id) });
      // A context-files save can change what the browse tree should show
      // (the stored selection) — clear the file-tree cache too.
      qc.invalidateQueries({
        queryKey: [...projectKeys.all, "files", project.id],
      });
    },
  });
}

// ---------------------------------------------------------------------------
// Designer Mode surfaces: WriteProjectFile + authed media/blob object URLs.
//
// WHY THESE ARE fetch(), NOT the Connect client: an <img src> (or a CSS
// url()) cannot carry an Authorization header, and these endpoints require a
// bearer credential. The only way to render a stored image from a protected
// endpoint is to fetch it WITH the header and hand the result to the renderer
// as an object URL. That is what the two helpers below do. They deliberately
// do NOT refresh on 401 — a media fetch is a view concern, and the app shell's
// session handling owns re-auth; mirroring clients.ts's interceptor here would
// duplicate the refresh single-flight for no benefit.
// ---------------------------------------------------------------------------

// apiBaseUrl mirrors clients.ts transportOptions: same-origin in the browser,
// a fixed localhost fallback under test/SSR so the helpers stay importable
// outside a window.
function apiBaseUrl(): string {
  return typeof window !== "undefined"
    ? window.location.origin
    : "http://localhost:8080";
}

// blobRefUrl builds GET /api/v1/blobs/{ref}. Each ref SEGMENT is encoded
// individually and the slashes survive: the ref is a path (ask_orchicon/<tenant>
// /<conversation>/<name>), and encoding the whole string would turn every "/"
// into %2F and 404 the route.
export function blobRefUrl(ref: string): string {
  const encoded = ref
    .split("/")
    .map((seg) => encodeURIComponent(seg))
    .join("/");
  return `${apiBaseUrl()}/api/v1/blobs/${encoded}`;
}

// mediaUrl builds GET /api/v1/projects/{id}/media?path={path}. The path is a
// QUERY parameter, so it is encoded as a whole (slashes included).
export function mediaUrl(projectId: string, path: string): string {
  return `${apiBaseUrl()}/api/v1/projects/${encodeURIComponent(projectId)}/media?path=${encodeURIComponent(path)}`;
}

// fetchProjectMediaObjectURL fetches a project media file with the bearer and
// returns an object URL for an <img>/<svg> element. The caller owns revoking
// the URL (URL.revokeObjectURL) when the element unmounts.
export async function fetchProjectMediaObjectURL(
  projectId: string,
  path: string,
): Promise<string> {
  const res = await fetch(mediaUrl(projectId, path), {
    headers: {
      ...(getAccessToken() ? { Authorization: `Bearer ${getAccessToken()}` } : {}),
    },
  });
  if (!res.ok) {
    throw new Error(`media fetch failed: ${res.status}`);
  }
  const blob = await res.blob();
  return URL.createObjectURL(blob);
}

// fetchBlobObjectURL fetches an Ask attachment blob with the bearer and returns
// an object URL. Same ownership contract as fetchProjectMediaObjectURL.
export async function fetchBlobObjectURL(ref: string): Promise<string> {
  const res = await fetch(blobRefUrl(ref), {
    headers: {
      ...(getAccessToken() ? { Authorization: `Bearer ${getAccessToken()}` } : {}),
    },
  });
  if (!res.ok) {
    throw new Error(`blob fetch failed: ${res.status}`);
  }
  const blob = await res.blob();
  return URL.createObjectURL(blob);
}

// ---------------------------------------------------------------------------
// BYTE ACCESS (Designer)
// ---------------------------------------------------------------------------
//
// The Designer needs BYTES, not object URLs: it decodes a GIF with its own codec
// and an `.aseprite` with its own parser, so a URL it cannot read back is useless.
// The existing `fetch*ObjectURL` helpers stay for <img>/<svg> consumers.

// fetchProjectMediaBytes fetches a project media file with the bearer and returns
// its raw bytes. The media endpoint serves BINARY correctly, which ReadProjectFile
// does not (it reports is_binary and returns an empty body), so every binary
// Designer asset — png, gif, webp, aseprite — comes through here.
export async function fetchProjectMediaBytes(
  projectId: string,
  path: string,
): Promise<Uint8Array> {
  const res = await fetch(mediaUrl(projectId, path), {
    headers: {
      ...(getAccessToken() ? { Authorization: `Bearer ${getAccessToken()}` } : {}),
    },
  });
  if (!res.ok) {
    throw new Error(`media fetch failed: ${res.status}`);
  }
  return new Uint8Array(await res.arrayBuffer());
}

// dataUriToBytes decodes a `data:<mime>;base64,<payload>` URI without a network
// round trip. Exported because a chat attachment can arrive this way (an MCP image
// block is exactly this shape) and the Designer must be able to read it.
export function dataUriToBytes(uri: string): Uint8Array {
  const comma = uri.indexOf(",");
  if (comma < 0) throw new Error("malformed data URI");
  const header = uri.slice(0, comma);
  const payload = uri.slice(comma + 1);
  if (!/;base64$/i.test(header)) {
    // A non-base64 data URI is percent-encoded text, which is what an inline SVG
    // attachment usually is.
    return new TextEncoder().encode(decodeURIComponent(payload));
  }
  const binary = atob(payload.replace(/\s+/g, ""));
  const out = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i += 1) out[i] = binary.charCodeAt(i);
  return out;
}

// fetchMediaSrcBytes reads ANY Designer asset source into bytes: a `data:` URI,
// an API path served by this instance (bearer), or anything else (a plain fetch,
// no credentials — a remote URL is not ours to authenticate).
export async function fetchMediaSrcBytes(src: string): Promise<Uint8Array> {
  if (src.startsWith("data:")) return dataUriToBytes(src);
  const base = apiBaseUrl();
  const isApiPath =
    src.startsWith("/api/v1/") || src.startsWith(`${base}/api/v1/`) || src.startsWith("blob:");
  if (isApiPath && !src.startsWith("blob:")) {
    const res = await fetch(src, {
      headers: {
        ...(getAccessToken() ? { Authorization: `Bearer ${getAccessToken()}` } : {}),
      },
    });
    if (!res.ok) {
      // A 404 ON THE ARTIFACT ENDPOINT IS NOT A TRANSPORT FAILURE, and saying "asset fetch
      // failed: 404" hides that. That endpoint only serves files under the conversation's
      // Ask directory; a link to a path the turn did not write there — an absolute path, a
      // file in another folder — cannot be found however many times it is retried. The
      // operator needs to know the DIFFERENCE between "the plane is down" and "that file is
      // not where this route can look".
      if (res.status === 404 && src.includes("/artifact?")) {
        throw new Error(
          "This markdown file is not in the conversation's artifact directory, so the " +
            "artifact route cannot serve it. If it lives somewhere else on disk, open it " +
            "with the Designer's path field instead.",
        );
      }
      throw new Error(`asset fetch failed: ${res.status}`);
    }
    return new Uint8Array(await res.arrayBuffer());
  }
  // A `blob:` URL is same-origin and needs no headers; a remote URL is fetched
  // without credentials so a third-party host is not sent our token.
  const res = await fetch(src, { credentials: "omit" });
  if (!res.ok) throw new Error(`asset fetch failed: ${res.status}`);
  return new Uint8Array(await res.arrayBuffer());
}

// useWriteProjectFile saves edited content back to project_dir through the
// WriteProjectFile RPC (Designer Mode). On success it invalidates BOTH the
// directory listing (the file may be new) and the cached read-file body (the
// bytes changed) — a stale body is the classic "I saved but still see the old
// sprite" bug.
export function useWriteProjectFile() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: {
      id: string;
      path: string;
      // Narrowed to Uint8Array<ArrayBuffer> to match the generated
      // WriteProjectFileRequest.content field: proto3 bytes maps to the
      // ArrayBuffer-backed view, and a Uint8Array<ArrayBufferLike> (which
      // may be SharedArrayBuffer-backed) is not assignable to it. Callers
      // that only have a wide view should copy it into a fresh ArrayBuffer
      // (e.g. new Uint8Array(buf.slice())) rather than widen this signature.
      content: Uint8Array<ArrayBuffer>;
      createParents?: boolean;
    }): Promise<WriteProjectFileResponse> =>
      projectClient.writeProjectFile({
        id: input.id,
        path: input.path,
        content: input.content,
        createParents: input.createParents ?? false,
      }),
    onSuccess: (_res, input) => {
      qc.invalidateQueries({
        queryKey: [...projectKeys.all, "files", input.id],
      });
      qc.invalidateQueries({ queryKey: projectFileKeys.all(input.id) });
      qc.invalidateQueries({
        queryKey: projectFileKeys.read(input.id, input.path),
      });
    },
  });
}

// ---------------------------------------------------------------------------
// ABSOLUTE-PATH FILES (Designer, no project association)
// ---------------------------------------------------------------------------
//
// A file in /tmp that an agent produced is not a project file and has no project root. The
// project endpoints cannot reach it — their containment is the project_dir — so these two
// helpers talk to /api/v1/files/absolute, which takes ABSOLUTE paths only, requires
// project:read / project:write, refuses protected plane state, and audits every write.
//
// WHY fetch() AND NOT THE CONNECT CLIENT: the endpoint is a plain http.Handler next to the
// media route (same reason — a Connect RPC would need the project id this asset does not
// have), and a body write with a bearer token is exactly what fetch is good at.

/** absoluteFileUrl — GET/POST /api/v1/files/absolute?path=... */
export function absoluteFileUrl(path: string): string {
  return `${apiBaseUrl()}/api/v1/files/absolute?path=${encodeURIComponent(path)}`;
}

/** fetchAbsoluteFileBytes — an absolute host path's bytes. */
export async function fetchAbsoluteFileBytes(path: string): Promise<Uint8Array> {
  const res = await fetch(absoluteFileUrl(path), {
    headers: {
      ...(getAccessToken() ? { Authorization: `Bearer ${getAccessToken()}` } : {}),
    },
  });
  if (!res.ok) {
    // The server's message says WHY (protected state, not found, no entitlement), and an
    // operator needs that sentence rather than "request failed".
    const text = await res.text().catch(() => "");
    throw new Error(text.trim() || `could not open ${path} (${res.status})`);
  }
  return new Uint8Array(await res.arrayBuffer());
}

/**
 * writeAbsoluteFileBytes — write bytes to an absolute host path.
 *
 * Returns the path the bytes actually landed on, which the server reports after resolving
 * symlinks. Showing the operator THAT rather than their request text is the difference
 * between "saved" and "saved somewhere else".
 */
export async function writeAbsoluteFileBytes(path: string, content: Uint8Array): Promise<string> {
  const res = await fetch(absoluteFileUrl(path), {
    method: "POST",
    headers: {
      ...(getAccessToken() ? { Authorization: `Bearer ${getAccessToken()}` } : {}),
      "Content-Type": "application/octet-stream",
    },
    body: new Uint8Array(content),
  });
  if (!res.ok) {
    const text = await res.text().catch(() => "");
    throw new Error(text.trim() || `could not save ${path} (${res.status})`);
  }
  const data = (await res.json().catch(() => ({}))) as { path?: string };
  return data.path || path;
}

// Pure tests for the state classification — the rule that a degraded state is
// never disguised as a healthy one.

import { describe, expect, it } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";

import {
  FileTreeEntry,
  ReadProjectFileResponse,
} from "@/api/gen/orchicon/api/v1/project_pb";
import {
  classifyDirState,
  classifyFileState,
  decodeText,
  formatBytes,
  isNoProjectDir,
} from "./fileViewState";

function entry(name: string, isDir = false, size = 0): FileTreeEntry {
  return new FileTreeEntry({
    name,
    path: `/repo/${name}`,
    isDir,
    size: BigInt(size),
  });
}

type Bytes = Uint8Array<ArrayBuffer>;

function resp(init: Partial<{
  text: string;
  size: number;
  truncated: boolean;
  isBinary: boolean;
  mediaType: string;
  content: Bytes;
}>) {
  // TextEncoder types as Uint8Array<ArrayBufferLike>; the generated message
  // field is Uint8Array<ArrayBuffer> (protobuf owns a plain ArrayBuffer), so the
  // whole expression is narrowed once here rather than at every call site.
  const content = (init.content ?? new TextEncoder().encode(init.text ?? "")) as Bytes;
  return new ReadProjectFileResponse({
    content,
    size: BigInt(init.size ?? 0),
    truncated: init.truncated ?? false,
    isBinary: init.isBinary ?? false,
    mediaType: init.mediaType ?? "",
  });
}

describe("isNoProjectDir", () => {
  it("matches the missing-project_dir FailedPrecondition", () => {
    const err = new ConnectError("project_dir is not set on this project", Code.FailedPrecondition);
    expect(isNoProjectDir(err)).toBe(true);
  });

  it("does NOT match the other FailedPrecondition refusals", () => {
    // readfile.go:57-71 returns FailedPrecondition for these too — they are
    // refusals with a different remedy, not "configure a directory".
    expect(
      isNoProjectDir(new ConnectError("project_dir is not accessible", Code.FailedPrecondition)),
    ).toBe(false);
    expect(
      isNoProjectDir(new ConnectError("protected location", Code.FailedPrecondition)),
    ).toBe(false);
  });

  it("does not match a different code with the same text", () => {
    expect(isNoProjectDir(new ConnectError("project_dir is not set", Code.Internal))).toBe(false);
    expect(isNoProjectDir(new Error("project_dir is not set"))).toBe(false);
    expect(isNoProjectDir(null)).toBe(false);
  });
});

describe("classifyDirState", () => {
  it("reports the error even when the entry list is also empty", () => {
    // THE regression this module exists for: an RPC failure must never look
    // like an empty directory.
    const state = classifyDirState({
      isLoading: false,
      error: new ConnectError("list directory: permission denied", Code.Internal),
      entries: [],
    });
    expect(state.kind).toBe("error");
    expect(state.kind === "error" && state.message).toContain("permission denied");
  });

  it("reports the no-project-dir state distinctly", () => {
    const state = classifyDirState({
      isLoading: false,
      error: new ConnectError("project_dir is not set on this project", Code.FailedPrecondition),
      entries: [],
    });
    expect(state.kind).toBe("no-project-dir");
  });

  it("is empty only when loaded with zero entries and no error", () => {
    expect(classifyDirState({ isLoading: false, error: null, entries: [] }).kind).toBe("empty");
    expect(classifyDirState({ isLoading: false, error: null, entries: undefined }).kind).toBe("empty");
    expect(classifyDirState({ isLoading: false, error: null, entries: [entry("a.go")] }).kind).toBe(
      "entries",
    );
  });

  it("prefers loading while the first fetch is in flight", () => {
    expect(classifyDirState({ isLoading: true, error: null }).kind).toBe("loading");
  });
});

describe("classifyFileState", () => {
  it("is idle with no selected path", () => {
    expect(classifyFileState({ path: "", isLoading: false, error: null }).kind).toBe("idle");
  });

  it("classifies a binary file as metadata only — no text field at all", () => {
    const state = classifyFileState({
      path: "/repo/logo.png",
      isLoading: false,
      error: null,
      data: resp({ isBinary: true, size: 4096, mediaType: "image/png" }),
    });
    expect(state.kind).toBe("binary");
    expect(state).not.toHaveProperty("text");
    if (state.kind === "binary") {
      expect(state.name).toBe("logo.png");
      expect(state.size).toBe(4096);
      expect(state.mediaType).toBe("image/png");
    }
  });

  it("reports truncation with the returned size below the on-disk size", () => {
    const state = classifyFileState({
      path: "/repo/big.log",
      isLoading: false,
      error: null,
      data: resp({ text: "hello", size: 33_554_432, truncated: true }),
    });
    expect(state.kind).toBe("text");
    if (state.kind === "text") {
      expect(state.truncated).toBe(true);
      expect(state.returned).toBe(5);
      expect(state.size).toBe(33_554_432);
      expect(state.returned).toBeLessThan(state.size);
    }
  });

  it("derives language and markdown from the path", () => {
    const go = classifyFileState({
      path: "/repo/main.go",
      isLoading: false,
      error: null,
      data: resp({ text: "package main", size: 12 }),
    });
    expect(go.kind === "text" && go.language).toBe("go");
    expect(go.kind === "text" && go.markdown).toBe(false);

    const md = classifyFileState({
      path: "/repo/README.md",
      isLoading: false,
      error: null,
      data: resp({ text: "# Hi", size: 4 }),
    });
    expect(md.kind === "text" && md.markdown).toBe(true);

    const unknown = classifyFileState({
      path: "/repo/foo.unknownext",
      isLoading: false,
      error: null,
      data: resp({ text: "x", size: 1 }),
    });
    expect(unknown.kind === "text" && unknown.language).toBeNull();
  });

  it("calls a durable refusal a refusal, not a generic error", () => {
    const outside = classifyFileState({
      path: "/etc/passwd",
      isLoading: false,
      error: new ConnectError("path is outside the project directory", Code.InvalidArgument),
    });
    expect(outside.kind).toBe("refused");
    expect(outside.kind === "refused" && outside.message).toContain("outside the project directory");

    const gone = classifyFileState({
      path: "/repo/gone.go",
      isLoading: false,
      error: new ConnectError("file not found", Code.NotFound),
    });
    expect(gone.kind).toBe("refused");

    const notAccessible = classifyFileState({
      path: "/repo/x.go",
      isLoading: false,
      error: new ConnectError("project_dir is not accessible", Code.FailedPrecondition),
    });
    expect(notAccessible.kind).toBe("refused");
  });

  it("calls a transport failure a generic error", () => {
    const state = classifyFileState({
      path: "/repo/a.go",
      isLoading: false,
      error: new Error("fetch failed"),
    });
    expect(state.kind).toBe("error");
    expect(state.kind === "error" && state.message).toBe("fetch failed");
  });

  it("reports the no-project-dir state for the missing project_dir", () => {
    const state = classifyFileState({
      path: "/repo/a.go",
      isLoading: false,
      error: new ConnectError("project_dir is not set on this project", Code.FailedPrecondition),
    });
    expect(state.kind).toBe("no-project-dir");
  });

  it("is loading while a read is in flight and there is no data yet", () => {
    expect(classifyFileState({ path: "/repo/a.go", isLoading: true, error: null }).kind).toBe(
      "loading",
    );
  });
});

describe("formatBytes", () => {
  it("renders the units an operator reads", () => {
    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(-1)).toBe("0 B");
    expect(formatBytes(512)).toBe("512 B");
    expect(formatBytes(1536)).toBe("1.5 KiB");
    expect(formatBytes(2_097_152)).toBe("2.0 MiB");
    expect(formatBytes(33_554_432)).toBe("32.0 MiB");
  });
});

describe("decodeText", () => {
  it("decodes UTF-8 and never throws on invalid bytes", () => {
    expect(decodeText(new TextEncoder().encode("héllo"))).toBe("héllo");
    // 0xff is not a valid UTF-8 lead byte — replacement characters, not a throw.
    expect(() => decodeText(new Uint8Array([0xff, 0xfe]))).not.toThrow();
    expect(decodeText(new Uint8Array([0xff, 0xfe])).length).toBeGreaterThan(0);
  });
});

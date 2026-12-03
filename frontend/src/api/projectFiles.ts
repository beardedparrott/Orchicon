import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

import { projectClient } from "@/api/clients";
import { projectKeys } from "@/api/projects";
import type {
  FileTreeEntry,
  Project,
  ReadProjectFileResponse,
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

package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"connectrpc.com/connect"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/protectedpath"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// maxWriteBytes bounds one WriteProjectFile payload (16 MiB). ReadProjectFile caps what a client
// may ASK for at 2 MiB; writing needs a different number because a Designer-Mode sprite sheet or an
// exported SVG is legitimately larger than what a read path inlines into a response body. It is
// still a bound: the handler is a network endpoint, and unbounded is not a policy.
const maxWriteBytes = 16 << 20 // 16 MiB

// writeProjectFile writes content to path inside projectDir, atomically.
//
// It is the filesystem half of the WriteProjectFile RPC; the RPC adds the tenant lookup and the
// audit row. Split this way so the containment rules are testable without a database.
//
// THE CONTAINMENT IS resolveProjectTarget, THE SAME FUNCTION readProjectFile and media.go call.
// A write endpoint that re-implements the read's checks is the exact failure mode the extraction in
// readfile.go exists to prevent, and the write path is where a missed check turns into a destroyed
// file rather than a leaked one.
//
// WHAT IS ATOMIC, AND WHAT THAT BUYS. The bytes go to a temp file in the TARGET'S OWN DIRECTORY —
// not /tmp, so the rename stays on one filesystem and cannot fail with EXDEV — then fsync, then
// os.Rename over the target. A reader therefore sees either the whole old file or the whole new
// one, never a half-written sprite. Rename is atomic per-filesystem; that is the whole trick.
//
// WHAT IS REFUSED BEYOND CONTAINMENT:
//   - a path with any `.git` component: this RPC edits project files, and writing into the object
//     database corrupts the repository's history in a way `git status` cannot see coming.
//   - a target whose PARENT is protected (when create_parents creates it) or not a directory.
//   - content over maxWriteBytes.
func writeProjectFile(projectDir, path string, content []byte, createParents bool) (*apiv1.WriteProjectFileResponse, error) {
	absRoot, target, err := resolveProjectTarget(projectDir, path)
	if err != nil {
		return nil, err
	}
	if len(content) > maxWriteBytes {
		return nil, connect.NewError(connect.CodeInvalidArgument,
			fmt.Errorf("content exceeds the %d byte write limit", maxWriteBytes))
	}
	if hasGitComponent(absRoot, target) {
		return nil, connect.NewError(connect.CodeInvalidArgument,
			errors.New("path is inside .git; project files only, never repository internals"))
	}

	dir := filepath.Dir(target)
	parentInfo, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if !createParents {
				return nil, connect.NewError(connect.CodeNotFound, errors.New("file not found"))
			}
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, connect.NewError(connect.CodeInternal, errors.New("create parent directory failed"))
			}
			if pi, serr := os.Stat(dir); serr != nil {
				return nil, connect.NewError(connect.CodeInternal, errors.New("create parent directory failed"))
			} else {
				parentInfo = pi
			}
		} else {
			return nil, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
		}
	}
	if !parentInfo.IsDir() {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("path is not under a directory"))
	}
	// A directory created moments ago by create_parents is checked with the SAME roots as the read
	// path: containment of the file alone says nothing about the directory that had to be created to
	// hold it, and that directory is the one that can point back at protected plane state.
	if err := assertNotProtected(target); err != nil {
		return nil, err
	}

	// Preserve the existing file's mode so a save does not silently widen (or narrow) permissions on
	// a file someone else manages; new files are 0644.
	mode := os.FileMode(0o644)
	if info, serr := os.Lstat(target); serr == nil && info.Mode().IsRegular() {
		mode = info.Mode().Perm()
	}

	tmp, err := os.CreateTemp(dir, ".orchicon-write-*")
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}
	tmpName := tmp.Name()
	// Any failure before the rename leaves a temp file behind: remove it, or a repeated failed save
	// litters the project directory with invisible dotfiles nobody can attribute.
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()

	if _, werr := tmp.Write(content); werr != nil {
		_ = tmp.Close()
		return nil, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}
	// fsync BEFORE the rename: without it the directory entry can be durable while the bytes are
	// still in page cache, which is how a "successful" save turns into a zero-byte file after a
	// crash — and a crash is exactly when the operator most needs to trust the answer.
	if ferr := tmp.Sync(); ferr != nil {
		_ = tmp.Close()
		return nil, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}
	if cerr := tmp.Close(); cerr != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}
	if err := os.Rename(tmpName, target); err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}
	committed = true

	info, err := os.Lstat(target)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}
	return &apiv1.WriteProjectFileResponse{
		Size:       info.Size(),
		ModifiedAt: timestamppb.New(info.ModTime()),
	}, nil
}

// assertNotProtected refuses a target that resolves into protected plane state. The read path gets
// this from resolveProjectTarget; the write path repeats it AFTER create_parents has run, because a
// freshly created parent directory is a new thing to check and the read path never creates anything.
func assertNotProtected(target string) error {
	if protectedpath.WithinAny(target, protectedpath.StateRoots("")) != "" {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("path is inside protected plane state"))
	}
	if real, err := filepath.EvalSymlinks(filepath.Dir(target)); err == nil {
		if protectedpath.WithinAny(real, protectedpath.StateRoots("")) != "" {
			return connect.NewError(connect.CodeInvalidArgument, errors.New("path is inside protected plane state"))
		}
	}
	return nil
}

// hasGitComponent reports whether target sits under a `.git` directory inside root. Checked
// component-wise on the RELATIVE path, so an absolute project_dir that happens to contain a `.git`
// path segment is not misread as a repository-internals write.
func hasGitComponent(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return true // unknown relationship: refuse
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == ".git" {
			return true
		}
	}
	return false
}

// WriteProjectFile writes bytes to a regular file inside the project's project_dir.
//
// THE TENANT SCOPING IS THE LOOKUP, NOT THE CHECK. project_dir comes from a tenant-scoped
// db.GetProject, exactly as ReadProjectFile does: a caller who names another tenant's project id
// gets NotFound and never reaches the filesystem, so the containment rules cannot be talked into
// serving a directory the caller has no business naming.
//
// TUI-EXCLUDED BY DESIGN: Designer Mode is a web/desktop surface that renders sprites, SVGs and
// HTML. A terminal has no renderer for any of them, so this RPC is deliberately not wired into the
// TUI — the same reason MediaHandler is not.
func (s *Service) WriteProjectFile(ctx context.Context, req *connect.Request[apiv1.WriteProjectFileRequest]) (*connect.Response[apiv1.WriteProjectFileResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if req.Msg.Id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("id must not be empty"))
	}

	// Read the project (tenant-scoped) in its own transaction, then leave it: the file write is not
	// a database operation, and holding a tx across a 16 MiB fsync would pin a connection for the
	// duration of the disk I/O.
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	var projectDir string
	var p db.ProjectRow
	p, err = db.GetProject(ctx, ttx.Tx, tenantID, req.Msg.Id)
	if err != nil {
		ttx.Rollback(ctx)
		return nil, mapDBError(err)
	}
	projectDir = p.ProjectDir
	if err := ttx.Commit(ctx); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("commit: %w", err))
	}
	if projectDir == "" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("project_dir is not set on this project"))
	}

	resp, err := writeProjectFile(projectDir, req.Msg.Path, req.Msg.Content, req.Msg.CreateParents)
	if err != nil {
		return nil, err
	}

	// THE AUDIT ROW IS WRITTEN AFTER THE FILE, IN ITS OWN TRANSACTION. That order is deliberate: the
	// write has either happened or not by now, and a failed audit must not claim the file changed
	// when it did. The snapshot carries the path, size and mtime — NEVER content, which is the one
	// thing an audit table must not become a copy of.
	if err := s.recordFileWrite(ctx, tenantID, p, displayPath(projectDir, req.Msg.Path), resp); err != nil {
		// The file is written; say so plainly rather than rolling the RPC back into a lie. The row is
		// recoverable, the edit is not.
		s.log.Warn("WriteProjectFile: audit row failed (file was written)",
			"project", p.ID, "error", err)
	}
	return connect.NewResponse(resp), nil
}

// recordFileWrite writes the project.file_written audit row for one successful write.
func (s *Service) recordFileWrite(ctx context.Context, tenantID string, p db.ProjectRow, relPath string, resp *apiv1.WriteProjectFileResponse) error {
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return err
	}
	defer ttx.Rollback(ctx)
	snapshot, jerr := json.Marshal(map[string]any{
		"project_id":  p.ID,
		"path":        relPath,
		"size":        resp.Size,
		"modified_at": resp.ModifiedAt.AsTime().UTC(),
	})
	if jerr != nil {
		return jerr
	}
	if err := recordAudit(ctx, ttx.Tx, tenantID, "project.file_written", "project", p.ID, nil, json.RawMessage(snapshot)); err != nil {
		return err
	}
	return ttx.Commit(ctx)
}

// displayPath renders a write path relative to project_dir for the audit trail, falling back to the
// caller's own string when the two are not lexically related. The absolute path stays out of the
// audit row so a row cannot become a map of the operator's filesystem.
func displayPath(projectDir, path string) string {
	if rel, err := filepath.Rel(projectDir, path); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	if abs, aerr := filepath.Abs(path); aerr == nil {
		if rel, err := filepath.Rel(projectDir, abs); err == nil && !strings.HasPrefix(rel, "..") {
			return rel
		}
	}
	return strings.TrimSpace(path)
}

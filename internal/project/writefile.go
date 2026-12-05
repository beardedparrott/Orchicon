package project

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/audit"
	"github.com/beardedparrott/orchicon/internal/contextfiles"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/protectedpath"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// maxWriteBytes bounds one WriteProjectFile payload (16 MiB). ReadProjectFile caps what a client may
// ASK for at 2 MiB; writing needs a different number because a Designer-Mode sprite sheet or an
// exported SVG is legitimately larger than what a read path inlines into a response body. It is still
// a bound: the handler is a network endpoint, and unbounded is not a policy. Exceeding it is
// CodeResourceExhausted, the precise code for "the request was too large".
const maxWriteBytes = 16 << 20 // 16 MiB

// writeResult is the DB-free outcome of one successful writeProjectFile call. It carries exactly the
// fields the audit snapshot needs — Rel/Size/SHA256/Created — so the snapshot construction is a pure
// function that can be unit-tested without a database (asserting it never contains content).
type writeResult struct {
	Rel     string    // path relative to project_dir, for the audit trail
	Size    int64     // bytes written
	ModTime time.Time // mtime after the atomic write
	Created bool      // true when the file did not exist before (create_parents may have created dirs)
	SHA256  string    // hex digest of the written content
}

// writeProjectFile writes content to path inside projectDir, atomically.
//
// It is the filesystem half of the WriteProjectFile RPC; the RPC adds the tenant lookup and the
// audit row. Split this way so the containment rules are testable without a database (AC3 evidence).
//
// THE CONTAINMENT IS resolveProjectTarget, THE SAME FUNCTION readProjectFile and media.go call.
// A write endpoint that re-implements the read's checks is the exact failure mode the extraction in
// readfile.go exists to prevent, and the write path is where a missed check turns into a destroyed
// file rather than a leaked one.
//
// THE SYMLINKED-PARENT GAP (plan §0): contextfiles.ResolveWithin only EvalSymlinks the FULL target
// when it EXISTS. A not-yet-existing file under a symlinked parent therefore passes lexically — and
// create_parents would then CREATE it outside project_dir. So verifyParentWritable walks the parent's
// ancestry component-by-component BEFORE creating anything, follows every symlink, and refuses a link
// that escapes the real root or lands in protected plane state — with no filesystem mutation on
// refusal. This closes the gap the read path never has to worry about because the read path never
// creates directories.
//
// WHAT IS ATOMIC. The bytes go to a temp file in the TARGET'S OWN DIRECTORY — not /tmp, so the
// rename stays on one filesystem and cannot fail with EXDEV — then fsync, then os.Rename over the
// target. A reader therefore sees either the whole old file or the whole new one, never a half-written
// sprite. Rename is atomic per-filesystem; that is the whole trick.
//
// WHAT IS REFUSED BEYOND CONTAINMENT:
//   - a path with any `.git` component: this RPC edits project files, and writing into the object
//     database corrupts the repository's history in a way `git status` cannot see coming.
//   - target == root (the project_dir itself is not a file).
//   - an existing target that is a symlink or otherwise not a regular file.
//   - content over maxWriteBytes.
func writeProjectFile(projectDir, path string, content []byte, createParents bool) (writeResult, error) {
	if len(content) > maxWriteBytes {
		return writeResult{}, connect.NewError(connect.CodeResourceExhausted,
			fmt.Errorf("content exceeds the %d byte write limit", maxWriteBytes))
	}
	absRoot, target, err := resolveProjectTarget(projectDir, path)
	if err != nil {
		return writeResult{}, err
	}
	if target == absRoot {
		return writeResult{}, connect.NewError(connect.CodeInvalidArgument, errors.New("path must name a file"))
	}
	if hasGitComponent(absRoot, target) {
		return writeResult{}, connect.NewError(connect.CodeInvalidArgument,
			errors.New("path is inside .git; project files only, never repository internals"))
	}

	dir := filepath.Dir(target)
	// Verify the parent BEFORE any directory is created, walking symlinks component-by-component.
	// ResolveWithin's EvalSymlinks only sees the parent as it exists; a symlink anywhere in the
	// parent's ANCESTRY is invisible to it, so MkdirAll first would CREATE the directory through a
	// link that points outside the root before the refusal ever happened — a write side effect in a
	// path that was supposed to be denied. The walk follows each symlink one level at a time, so a
	// link that escapes the real root (or lands in protected plane state) is refused with no
	// filesystem mutation at all; the walk's final gate re-checks the resolved parent as a second
	// check for plain (non-escaping) links.
	if err := verifyParentWritable(absRoot, dir, createParents); err != nil {
		return writeResult{}, err
	}
	parentInfo, perr := os.Stat(dir)
	if perr != nil {
		// verifyParentWritable created it; a Stat failure here is genuinely internal.
		return writeResult{}, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}
	if !parentInfo.IsDir() {
		return writeResult{}, connect.NewError(connect.CodeInvalidArgument, errors.New("path is not under a directory"))
	}

	// An existing target must be a regular file, not a symlink or a device. Lstat (not Stat) so a
	// symlink to a regular file is still caught: the write must not follow a link out of the root.
	created := true
	mode := os.FileMode(0o644)
	if li, lerr := os.Lstat(target); lerr == nil {
		if !li.Mode().IsRegular() {
			return writeResult{}, connect.NewError(connect.CodeInvalidArgument, errNotRegular)
		}
		created = false
		// Preserve the existing file's mode so a save does not silently widen (or narrow) permissions
		// on a file someone else manages.
		mode = li.Mode().Perm()
	} else if !errors.Is(lerr, os.ErrNotExist) {
		return writeResult{}, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}

	digest := sha256.Sum256(content)
	tmp, err := os.CreateTemp(dir, ".orchicon-write-*")
	if err != nil {
		return writeResult{}, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}
	tmpName := tmp.Name()
	// Any failure before the rename leaves a temp file behind: remove it, or a repeated failed save
	// litters the project directory with invisible dotfiles nobody can attribute. No-op after success.
	defer func() { _ = os.Remove(tmpName) }()

	if _, werr := tmp.Write(content); werr != nil {
		_ = tmp.Close()
		return writeResult{}, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}
	// fsync BEFORE the rename: without it the directory entry can be durable while the bytes are still
	// in page cache, which is how a "successful" save turns into a zero-byte file after a crash — and a
	// crash is exactly when the operator most needs to trust the answer.
	if ferr := tmp.Sync(); ferr != nil {
		_ = tmp.Close()
		return writeResult{}, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}
	if cerr := tmp.Close(); cerr != nil {
		return writeResult{}, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return writeResult{}, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}
	if err := os.Rename(tmpName, target); err != nil {
		return writeResult{}, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}

	info, err := os.Lstat(target)
	if err != nil {
		return writeResult{}, connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}
	rel, rerr := filepath.Rel(absRoot, target)
	if rerr != nil {
		rel = strings.TrimSpace(path)
	}
	return writeResult{
		Rel:     rel,
		Size:    info.Size(),
		ModTime: info.ModTime(),
		Created: created,
		SHA256:  hex.EncodeToString(digest[:]),
	}, nil
}

// verifyParentWritable gates the parent directory of a write BEFORE anything is created:
//
//   - the parent must exist, or create_parents must be set (else NotFound — "file not found" is
//     the operator-friendly answer for a save into a missing folder);
//   - every symlink in the parent's ancestry must be followed, and the FINAL real location must sit
//     inside the real project root and outside protected plane state. Walking component-by-component
//     is the point: EvalSymlinks(parent) alone cannot see a link buried in the parent's ANCESTRY,
//     and MkdirAll would happily create the directory through such a link — a write side effect on a
//     refused path. Nothing here mutates the filesystem on refusal.
func verifyParentWritable(absRoot, dir string, createParents bool) error {
	// Guard: dir must be the root or strictly under it. The caller's target came from
	// ResolveWithin so this cannot fire in practice, but a future caller must not be able to walk
	// an unrelated absolute path through this function.
	if dir != absRoot && !strings.HasPrefix(dir, absRoot+string(filepath.Separator)) {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("path is outside the project directory"))
	}
	// Walk from the root down, resolving each component. cur is the real (symlink-resolved)
	// location of the path walked so far.
	cur := absRoot
	rest := strings.TrimPrefix(dir, absRoot)
	rest = strings.TrimPrefix(rest, string(filepath.Separator))
	if rest == "" {
		// dir IS the root: legal (a file written straight into project_dir).
		return nil
	}
	for _, comp := range strings.Split(rest, string(filepath.Separator)) {
		if comp == "" || comp == "." {
			continue
		}
		candidate := filepath.Join(cur, comp)
		info, err := os.Lstat(candidate)
		switch {
		case err == nil && info.Mode()&os.ModeSymlink != 0:
			// Follow the link one level at a time so the walk stays anchored inside the root.
			linkTarget, lerr := os.Readlink(candidate)
			if lerr != nil {
				return connect.NewError(connect.CodeInternal, errors.New("write file failed"))
			}
			if !filepath.IsAbs(linkTarget) {
				linkTarget = filepath.Join(cur, linkTarget)
			}
			linkTarget = filepath.Clean(linkTarget)
			realRoot, rerr := filepath.EvalSymlinks(absRoot)
			if rerr != nil {
				return connect.NewError(connect.CodeInternal, errors.New("write file failed"))
			}
			if _, werr := contextfiles.ResolveWithin(realRoot, linkTarget); werr != nil {
				return connect.NewError(connect.CodeInvalidArgument, errors.New("path is outside the project directory"))
			}
			if protectedpath.WithinAny(linkTarget, protectedpath.StateRoots("")) != "" {
				return connect.NewError(connect.CodeInvalidArgument, errors.New("path is inside protected plane state"))
			}
			cur = linkTarget
		case err == nil && info.IsDir():
			cur = candidate
		case errors.Is(err, os.ErrNotExist):
			if !createParents {
				return connect.NewError(connect.CodeNotFound, errors.New("parent directory not found"))
			}
			if err := os.MkdirAll(candidate, 0o755); err != nil {
				return connect.NewError(connect.CodeInternal, errors.New("create parent directory failed"))
			}
			cur = candidate
		case err == nil:
			// Exists but is neither a directory nor a symlink: the parent cannot be a directory.
			return connect.NewError(connect.CodeInvalidArgument, errors.New("path is not under a directory"))
		default:
			return connect.NewError(connect.CodeInternal, errors.New("write file failed"))
		}
	}
	// Final gate on the resolved parent itself (belt and braces for links followed above).
	realParent, pe := filepath.EvalSymlinks(dir)
	if pe != nil {
		return connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}
	realRoot, rerr := filepath.EvalSymlinks(absRoot)
	if rerr != nil {
		return connect.NewError(connect.CodeInternal, errors.New("write file failed"))
	}
	if _, werr := contextfiles.ResolveWithin(realRoot, realParent); werr != nil {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("path is outside the project directory"))
	}
	if protectedpath.WithinAny(realParent, protectedpath.StateRoots("")) != "" {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("path is inside protected plane state"))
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

// fileWrittenAuditSnapshot builds the audit `after` projection for one successful write. It carries
// the path, size, created flag and content digest — NEVER the content itself, which is the one thing
// an audit table must not become a copy of. Kept as a pure function so the "no content" invariant is
// unit-testable without a database.
func fileWrittenAuditSnapshot(res writeResult) map[string]any {
	return map[string]any{
		"path":    res.Rel,
		"size":    res.Size,
		"created": res.Created,
		"sha256":  res.SHA256,
	}
}

// WriteProjectFile writes bytes to a regular file inside the project's project_dir.
//
// THE TENANT SCOPING IS THE LOOKUP, NOT THE CHECK. project_dir comes from a tenant-scoped
// db.GetProject, exactly as ReadProjectFile does: a caller who names another tenant's project id
// gets NotFound and never reaches the filesystem, so the containment rules cannot be talked into
// serving a directory the caller has no business naming.
//
// TUI-EXCLUDED BY DESIGN: Designer Mode is a web/desktop surface that renders sprites, SVGs and HTML.
// A terminal has no renderer for any of them, so this RPC is deliberately not wired into the TUI —
// the same reason MediaHandler is not.
func (s *Service) WriteProjectFile(ctx context.Context, req *connect.Request[apiv1.WriteProjectFileRequest]) (*connect.Response[apiv1.WriteProjectFileResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if req.Msg.Id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("id must not be empty"))
	}
	if len(req.Msg.Content) > maxWriteBytes {
		return nil, connect.NewError(connect.CodeResourceExhausted,
			fmt.Errorf("content exceeds the %d byte write limit", maxWriteBytes))
	}

	// One tenant-scoped transaction for the project read AND the audit row: the audit must be in the
	// same tx as the read so a failure rolls back consistently. The file write itself happens between
	// the read and the commit — it is not a database operation, but keeping it inside the tx window
	// means a committed tx always has a matching file write.
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)

	p, err := db.GetProject(ctx, ttx.Tx, tenantID, req.Msg.Id)
	if err != nil {
		return nil, mapDBError(err)
	}
	if strings.TrimSpace(p.ProjectDir) == "" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("project_dir is not set on this project"))
	}

	res, err := writeProjectFile(p.ProjectDir, req.Msg.Path, req.Msg.Content, req.Msg.CreateParents)
	if err != nil {
		return nil, err
	}

	// THE AUDIT ROW IS WRITTEN AFTER THE FILE, IN THE SAME TX, THEN COMMITTED. The write has either
	// happened or not by now. If the audit/commit fails the file IS already written, so the RPC
	// returns Internal but logs a WARN naming the project + path — the row is recoverable, the edit is
	// not, and silently swallowing the failure would hide a real problem.
	snapshot := audit.Snapshot(fileWrittenAuditSnapshot(res))
	if aerr := recordAudit(ctx, ttx.Tx, tenantID, "project.file_written", "project", p.ID, nil, snapshot); aerr != nil {
		s.log.Warn("WriteProjectFile: audit row failed (file was written)",
			"project", p.ID, "path", res.Rel, "error", aerr)
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("commit: %w", err))
	}

	return connect.NewResponse(&apiv1.WriteProjectFileResponse{
		Size:       res.Size,
		ModifiedAt: timestamppb.New(res.ModTime),
	}), nil
}

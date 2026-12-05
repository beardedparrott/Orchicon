package project

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"

	"connectrpc.com/connect"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/contextfiles"
	"github.com/beardedparrott/orchicon/internal/protectedpath"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const sniffBytes = 8 << 10 // 8 KiB NUL-byte sniff window for binary detection

func isBinarySample(b []byte) bool {
	if len(b) > sniffBytes {
		b = b[:sniffBytes]
	}
	return bytes.IndexByte(b, 0) >= 0
}

// sniffBinaryFile reports whether the regular file at path contains a NUL byte in its first
// sniffBytes. Callers must verify the target is a regular file first so opening cannot block.
func sniffBinaryFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, sniffBytes)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return false
	}
	return isBinarySample(buf[:n])
}

// resolveProjectTarget is the containment gate SHARED by every filesystem surface in this package
// (readfile, media.go, writefile.go). Extracting it is not cosmetic: readfile.go's checks were
// correct but private, so a second caller would have had to re-derive them, and the day the two
// copies drift the weaker one becomes the one an attacker walks through.
//
// It resolves reqPath inside projectDir and returns (absRoot, target). Every error is a
// *connect.Error with a FIXED message, so neither the project_dir nor an outside absolute path is
// ever forwarded to a client.
//
// The order of the checks is load-bearing:
//  1. project_dir set + accessible — nothing to contain against otherwise.
//  2. project_dir is not a protected root, and its symlink-resolved self is not either. A project
//     rooted at $HOME, at /, or at a directory that CONTAINS $HOME/.orchicon must be refused
//     before any path under it is resolved.
//  3. the path resolves within project_dir (contextfiles.ResolveWithin: ".." rejected, a symlink
//     that resolves outside the root rejected).
//  4. the resolved target is not inside a protected STATE root — $XDG_DATA_HOME/orchicon,
//     ~/.orchicon. StateRoots, NOT Roots, so a legitimate project under $HOME is never refused.
//     Re-checked after EvalSymlinks so a symlink cannot point into plane state.
func resolveProjectTarget(projectDir, reqPath string) (string, string, error) {
	if strings.TrimSpace(projectDir) == "" {
		return "", "", connect.NewError(connect.CodeFailedPrecondition, errors.New("project_dir is not set on this project"))
	}
	if strings.TrimSpace(reqPath) == "" {
		return "", "", connect.NewError(connect.CodeInvalidArgument, errors.New("path must not be empty"))
	}

	absRoot, err := filepath.Abs(projectDir)
	if err != nil {
		return "", "", connect.NewError(connect.CodeFailedPrecondition, errors.New("project_dir is not accessible"))
	}
	absRoot = filepath.Clean(absRoot)
	rootInfo, err := os.Stat(absRoot)
	if err != nil || !rootInfo.IsDir() {
		return "", "", connect.NewError(connect.CodeFailedPrecondition, errors.New("project_dir is not accessible"))
	}

	roots := protectedpath.Roots("")
	if protectedpath.DestroyedBy(absRoot, roots, nil) != "" {
		return "", "", connect.NewError(connect.CodeFailedPrecondition, errors.New("project_dir is a protected location; re-root the project to read files"))
	}
	if realRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
		if protectedpath.DestroyedBy(realRoot, roots, nil) != "" {
			return "", "", connect.NewError(connect.CodeFailedPrecondition, errors.New("project_dir is a protected location; re-root the project to read files"))
		}
	}

	target, err := contextfiles.ResolveWithin(absRoot, reqPath)
	if err != nil {
		// ResolveWithin embeds the target and root paths in its error; never forward it.
		return "", "", connect.NewError(connect.CodeInvalidArgument, errors.New("path is outside the project directory"))
	}

	stateRoots := protectedpath.StateRoots("")
	if protectedpath.WithinAny(target, stateRoots) != "" {
		return "", "", connect.NewError(connect.CodeInvalidArgument, errors.New("path is inside protected plane state"))
	}
	if realTarget, err := filepath.EvalSymlinks(target); err == nil {
		if protectedpath.WithinAny(realTarget, stateRoots) != "" {
			return "", "", connect.NewError(connect.CodeInvalidArgument, errors.New("path is inside protected plane state"))
		}
	}
	return absRoot, target, nil
}

// readProjectFile resolves reqPath within projectDir, enforces root and plane-state containment,
// and reads up to maxReadBytes of a regular file. Every error is returned as a *connect.Error
// with a fixed message so outside paths are never leaked to callers.
func readProjectFile(projectDir, reqPath string) (*apiv1.ReadProjectFileResponse, error) {
	_, target, err := resolveProjectTarget(projectDir, reqPath)
	if err != nil {
		return nil, err
	}

	// Stat before Open so non-regular files (e.g. FIFOs) are rejected without blocking on open.
	// Residual TOCTOU between Stat and Open is accepted here, matching listDirectory.
	info, err := os.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, connect.NewError(connect.CodeNotFound, errors.New("file not found"))
		}
		return nil, connect.NewError(connect.CodeInternal, errors.New("read file failed"))
	}
	if !info.Mode().IsRegular() {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("path is not a regular file"))
	}

	f, err := os.Open(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, connect.NewError(connect.CodeNotFound, errors.New("file not found"))
		}
		return nil, connect.NewError(connect.CodeInternal, errors.New("read file failed"))
	}
	defer f.Close()

	fInfo, err := f.Stat()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("read file failed"))
	}
	if !fInfo.Mode().IsRegular() {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("path is not a regular file"))
	}

	buf, err := io.ReadAll(io.LimitReader(f, maxReadBytes+1))
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("read file failed"))
	}

	resp := &apiv1.ReadProjectFileResponse{
		Size:       fInfo.Size(),
		ModifiedAt: timestamppb.New(fInfo.ModTime()),
		MediaType:  mime.TypeByExtension(filepath.Ext(target)),
	}
	if isBinarySample(buf) {
		resp.IsBinary = true
		return resp, nil
	}
	if len(buf) > maxReadBytes {
		resp.Content = buf[:maxReadBytes]
		resp.Truncated = true
	} else {
		resp.Content = buf
	}
	return resp, nil
}

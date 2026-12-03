package project

import (
	"errors"
	"strings"

	"connectrpc.com/connect"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

// errOutsideRoot marks a listing request that escapes project_dir. It never carries paths, so
// mapping it to a fixed message keeps outside absolute paths out of client-visible errors.
var errOutsideRoot = errors.New("path is outside the project directory")

// ReadFileInDir is ReadProjectFile's containment + read without the DB lookup (projectDir "" →
// FailedPrecondition). Exported so the TUI real-PTY E2E plane serves the SAME rules as the server.
func ReadFileInDir(projectDir, path string) (*apiv1.ReadProjectFileResponse, error) {
	return readProjectFile(projectDir, path)
}

// ListFilesInDir is ListProjectFiles' listing with the error mapping clients rely on:
//   projectDir == ""              → CodeFailedPrecondition "project_dir is not set on this project"
//     (same text as readfile.go, so isNoProjectDir matches)
//   errors.Is(err, errOutsideRoot) → CodeInvalidArgument "path is outside the project directory"
//   any other error                → CodeInternal "list directory failed" (fixed text; no paths)
func ListFilesInDir(projectDir, subpath string) (*apiv1.ListProjectFilesResponse, error) {
	if strings.TrimSpace(projectDir) == "" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("project_dir is not set on this project"))
	}
	parentPath, dirName, entries, err := listDirectory(projectDir, subpath)
	if err != nil {
		if errors.Is(err, errOutsideRoot) {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("path is outside the project directory"))
		}
		return nil, connect.NewError(connect.CodeInternal, errors.New("list directory failed"))
	}
	return &apiv1.ListProjectFilesResponse{
		ParentPath: parentPath,
		DirName:    dirName,
		Entries:    entries,
	}, nil
}

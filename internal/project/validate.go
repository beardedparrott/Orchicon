// Package project implements the ProjectService Connect handler (docs/07_API_Specification.md
// §3.1).
package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/contextfiles"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
	"github.com/beardedparrott/orchicon/internal/tenant"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// maxNameLen / maxSlugLen bound input size to prevent abuse. Slugs are
// also constrained to URL-safe characters by the slug regex.
const (
	maxNameLen      = 500
	maxSlugLen      = 63
	maxGoalKeyLen   = 100
	maxGoalValueLen = 10000
	maxGoalsLen     = 1 << 20 // 1 MiB; goals is a JSON document
	maxContextFiles = 1000    // max number of context files
	maxFilePathLen  = 4096    // max length of a single file path
	maxDirEntries   = 10000   // max entries returned by listDirectory
	maxReadBytes    = 2 << 20 // 2 MiB; max content returned by ReadProjectFile
)

// slugRE defines the canonical slug character set: lowercase alphanumerics and hyphens, must start
// and end alphanumeric.
var slugRE = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// validateName trims and bounds-checks a project name. An empty name
// after trimming is rejected (InvalidArgument).
func validateName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("name must not be empty")
	}
	// A CONTROL CHARACTER IS REFUSED HERE, WITH ITS NAME, rather than by Postgres with a byte offset.
	if i := strings.IndexFunc(name, isControlRune); i >= 0 {
		r := []rune(name)[i]
		return "", fmt.Errorf("name must not contain control characters (found %#U at character %d); "+
			"it is invisible on screen, and the database cannot store it", r, i+1)
	}
	if utf8.RuneCountInString(name) > maxNameLen {
		return "", fmt.Errorf("name must be at most %d characters", maxNameLen)
	}
	return name, nil
}

// validateSlug validates a slug for updates: must match the slug regex
// and not exceed max length.
func validateSlug(slug string) (string, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return "", errors.New("slug must not be empty")
	}
	if !slugRE.MatchString(slug) {
		return "", fmt.Errorf("slug must match %s", slugRE.String())
	}
	if len(slug) > maxSlugLen {
		return "", fmt.Errorf("slug must be at most %d characters", maxSlugLen)
	}
	return slug, nil
}

// normalizeSlug validates the slug if provided; otherwise derives one from the name (lowercased,
// spaces → hyphens, non-safe chars stripped).
func normalizeSlug(slug, name string) (string, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		slug = deriveSlug(name)
	}
	if !slugRE.MatchString(slug) {
		return "", fmt.Errorf("slug must match %s", slugRE.String())
	}
	if len(slug) > maxSlugLen {
		return "", fmt.Errorf("slug must be at most %d characters", maxSlugLen)
	}
	return slug, nil
}

// deriveSlug produces a best-effort slug from a name: lowercase, replace whitespace runs with
// single hyphens, drop characters outside [a-z0-9-].
func deriveSlug(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			prevDash = false
		case r == ' ' || r == '_' || r == '-':
			if !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "project"
	}
	return out
}

// convertGoalsToJSON converts a list of GoalField key-value pairs into a
// JSON object for storage. Empty input produces an empty JSON object.
func convertGoalsToJSON(goals []*apiv1.GoalField) ([]byte, error) {
	if len(goals) == 0 {
		return []byte("{}"), nil
	}
	m := make(map[string]string, len(goals))
	for _, gf := range goals {
		key := strings.TrimSpace(gf.Key)
		if key == "" {
			return nil, errors.New("goal key must not be empty")
		}
		if utf8.RuneCountInString(key) > maxGoalKeyLen {
			return nil, fmt.Errorf("goal key must be at most %d characters", maxGoalKeyLen)
		}
		val := gf.Value
		if utf8.RuneCountInString(val) > maxGoalValueLen {
			return nil, fmt.Errorf("goal value must be at most %d characters", maxGoalValueLen)
		}
		m[key] = val
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("marshal goals: %w", err)
	}
	if len(b) > maxGoalsLen {
		return nil, fmt.Errorf("goals must be at most %d bytes", maxGoalsLen)
	}
	return b, nil
}

// validateGoals ensures the goals JSON is valid and size-bounded.
// Used when goals arrive as a pre-encoded JSON string (legacy path).
func validateGoals(goals string) ([]byte, error) {
	goals = strings.TrimSpace(goals)
	if goals == "" {
		return []byte("{}"), nil
	}
	if len(goals) > maxGoalsLen {
		return nil, fmt.Errorf("goals must be at most %d bytes", maxGoalsLen)
	}
	if !json.Valid([]byte(goals)) {
		return nil, errors.New("goals must be valid JSON")
	}
	return []byte(goals), nil
}

// goalsToFields parses a JSON-encoded goals string into GoalField messages.
// Used by the response path so the frontend can render goals as fields.
func goalsToFields(goals string) ([]*apiv1.GoalField, error) {
	if goals == "" || goals == "{}" {
		return nil, nil
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(goals), &m); err != nil {
		return nil, err
	}
	fields := make([]*apiv1.GoalField, 0, len(m))
	for k, v := range m {
		fields = append(fields, &apiv1.GoalField{Key: k, Value: v})
	}
	return fields, nil
}

// requireTenant resolves the tenant id from the context.
func requireTenant(ctx context.Context) (string, error) {
	id := tenant.FromContext(ctx)
	if id == "" {
		return "", errors.New("no tenant in context")
	}
	return id, nil
}

// statusFromProto maps a proto enum value to a domain status string.
// Unknown/UNSPECIFIED returns empty string.
func statusFromProto(status apiv1.ProjectStatus) string {
	switch status {
	case apiv1.ProjectStatus_PROJECT_STATUS_DRAFTING:
		return domain.ProjectDrafting
	case apiv1.ProjectStatus_PROJECT_STATUS_ACTIVE:
		return domain.ProjectActive
	case apiv1.ProjectStatus_PROJECT_STATUS_PAUSED:
		return domain.ProjectPaused
	case apiv1.ProjectStatus_PROJECT_STATUS_ARCHIVED:
		return domain.ProjectArchived
	case apiv1.ProjectStatus_PROJECT_STATUS_DELETED:
		return domain.ProjectDeleted
	default:
		return ""
	}
}

// statusToProto maps a domain status string to the proto enum value.
func statusToProto(status string) int32 {
	switch status {
	case domain.ProjectDrafting:
		return 1
	case domain.ProjectActive:
		return 2
	case domain.ProjectPaused:
		return 3
	case domain.ProjectArchived:
		return 4
	case domain.ProjectDeleted:
		return 5
	default:
		return 0
	}
}

// validateProjectDir validates and cleans a project directory path.
func validateProjectDir(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("project_dir must not be empty")
	}
	if len(dir) > maxFilePathLen {
		return "", fmt.Errorf("project_dir exceeds max length of %d characters", maxFilePathLen)
	}
	// Expand ~
	if strings.HasPrefix(dir, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("expand home dir: %w", err)
		}
		dir = filepath.Join(home, dir[2:])
	} else if dir == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("expand home dir: %w", err)
		}
		dir = home
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve absolute path: %w", err)
	}
	abs = filepath.Clean(abs)
	// In the single-container deployment the project_dir is a HOST path that is only mounted after
	// `scripts/container.sh up` re-creates the container.
	if os.Getenv("ORCHICON_CONTAINER_MODE") == "1" {
		return abs, nil
	}
	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("project_dir %q does not exist", abs)
		}
		return "", fmt.Errorf("stat project_dir: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("project_dir %q is not a directory", abs)
	}
	return abs, nil
}

// validateContextFiles validates a list of context file paths.
func validateContextFiles(files []string) error {
	return contextfiles.Validate(files)
}

// contextFilesToJSON marshals a list of file paths to a JSON byte array.
func contextFilesToJSON(files []string) ([]byte, error) {
	return contextfiles.ToJSON(files)
}

// contextFilesFromJSON unmarshals a JSON byte array to a list of file paths.
func contextFilesFromJSON(data []byte) ([]string, error) {
	return contextfiles.FromJSON(data)
}

// listDirectory returns the immediate children of a directory path.
func listDirectory(rootDir string, relPath string) (string, string, []*apiv1.FileTreeEntry, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", "", nil, fmt.Errorf("resolve project_dir %q: %w", rootDir, err)
	}
	subpath := strings.TrimSpace(relPath)
	fullPath := absRoot
	if subpath != "" {
		fullPath, err = contextfiles.ResolveWithin(absRoot, subpath)
		if err != nil {
			// ResolveWithin embeds the target + root paths in its error; never forward it.
			return "", "", nil, errOutsideRoot
		}
		rel, rerr := filepath.Rel(absRoot, fullPath)
		if rerr != nil {
			return "", "", nil, fmt.Errorf("list %q: %w", subpath, rerr)
		}
		subpath = rel
	}
	info, err := os.Stat(fullPath)
	if err != nil {
		return "", "", nil, fmt.Errorf("stat %q: %w", fullPath, err)
	}
	if !info.IsDir() {
		return "", "", nil, fmt.Errorf("%q is not a directory", fullPath)
	}
	dirName := filepath.Base(absRoot)
	if subpath != "" {
		dirName = filepath.Base(fullPath)
	}
	osEntries, err := os.ReadDir(fullPath)
	if err != nil {
		return "", "", nil, fmt.Errorf("read dir %q: %w", fullPath, err)
	}
	// evalRoot is the symlink-resolved root: an entry whose resolved target escapes it is listed
	// from Lstat only (no Stat, no sniff), so outside bytes never reach the client.
	evalRoot, evalErr := filepath.EvalSymlinks(absRoot)
	if evalErr != nil {
		evalRoot = absRoot
	}
	var out []*apiv1.FileTreeEntry
	for _, e := range osEntries {
		if len(out) >= maxDirEntries {
			break
		}
		abs := filepath.Join(fullPath, e.Name())
		if e.Type()&os.ModeSymlink != 0 {
			resolved, rerr := filepath.EvalSymlinks(abs)
			outside := rerr != nil
			if !outside {
				if rel, relErr := filepath.Rel(evalRoot, resolved); relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					outside = true
				}
			}
			if outside {
				// An outside-resolving symlink: fixed neutral metadata from Lstat only.
				lstat, lerr := os.Lstat(abs)
				if lerr != nil {
					continue
				}
				out = append(out, &apiv1.FileTreeEntry{
					Name:       e.Name(),
					Path:       abs,
					IsDir:      false,
					ModifiedAt: timestamppb.New(lstat.ModTime()),
				})
				continue
			}
		}
		childInfo, err := os.Stat(abs)
		if err != nil {
			continue
		}
		entry := &apiv1.FileTreeEntry{
			Name:       e.Name(),
			Path:       abs,
			IsDir:      childInfo.IsDir(),
			ModifiedAt: timestamppb.New(childInfo.ModTime()),
		}
		if !childInfo.IsDir() {
			entry.Size = childInfo.Size()
			entry.IsBinary = childInfo.Mode().IsRegular() && sniffBinaryFile(abs)
		}
		out = append(out, entry)
	}
	return subpath, dirName, out, nil
}

// rowToProto maps a db.ProjectRow to the generated proto Project type.
// Timestamps are converted to timestamppb.
func rowToProto(p db.ProjectRow) *apiv1.Project {
	proj := &apiv1.Project{
		Id:           p.ID,
		TenantId:     p.TenantID,
		Name:         p.Name,
		Slug:         p.Slug,
		Status:       apiv1.ProjectStatus(statusToProto(p.Status)),
		Goals:        string(p.Goals),
		Version:      int32(p.Version),
		CreatedAt:    timestamppb.New(p.CreatedAt),
		UpdatedAt:    timestamppb.New(p.UpdatedAt),
		ProjectDir:   p.ProjectDir,
		ContextFiles: contextFilesFromJSONOrEmpty(p.ContextFiles),
		// SkillFiles is the SELECTABLE skill path array (distinct from the free-text `skills` prompt
		// section); same best-effort JSON decode as context_files so a corrupt payload degrades to empty.
		SkillFiles:          contextFilesFromJSONOrEmpty(p.SkillFiles),
		MaxConcurrentRuns:   int32(p.MaxConcurrentRuns),
		RepoSlug:            stringOrEmpty(p.RepoSlug),
		DefaultRuntimeImage: stringOrEmpty(p.DefaultRuntimeImage),
		ExecutionMode: func() apiv1.ExecutionMode {
			if p.ExecutionMode == db.ExecutionModeLocal {
				return apiv1.ExecutionMode_EXECUTION_MODE_LOCAL
			}
			return apiv1.ExecutionMode_EXECUTION_MODE_RUNTIME
		}(),
	}
	if p.GitStrategy != "" {
		if fd := proj.ProtoReflect().Descriptor().Fields().ByName("git_strategy"); fd != nil {
			var v protoreflect.EnumNumber
			switch p.GitStrategy {
			case "local":
				v = 1
			case "pr":
				v = 2
			case "none":
				v = 3
			default:
				v = 0
			}
			proj.ProtoReflect().Set(fd, protoreflect.ValueOfEnum(v))
		}
	}
	return proj
}

// stringOrEmpty dereferences a nullable string, returning "" for nil.
func stringOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// contextFilesFromJSONOrEmpty is a best-effort parser for the context_files JSONB column.
func contextFilesFromJSONOrEmpty(data []byte) []string {
	files, err := contextFilesFromJSON(data)
	if err != nil {
		return nil
	}
	return files
}

// isControlRune reports whether r is a C0 control character or DEL. Newline and tab are control characters
// too, and they are equally unstorable in a NAME — a project name is one line — so both are refused here.
func isControlRune(r rune) bool {
	return r < 0x20 || r == 0x7f
}

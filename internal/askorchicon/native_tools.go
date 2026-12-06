package askorchicon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/beardedparrott/orchicon/internal/askmode"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
	"github.com/beardedparrott/orchicon/internal/orchicon"
	"github.com/beardedparrott/orchicon/internal/permpolicy"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// A conversation with no project falls back to the tenant's first project that is active and has a
// project_dir, but ONLY as the relative-path anchor.

// hostSuiteToolNames is the set of host-suite tool names the Ask surface exposes (mirrors
// orchicon.HostTools' suite exactly — parity by construction).
var hostSuiteToolNames = []string{
	"batch_read", "batch_grep", "batch_write",
	"read", "grep", "write", "edit",
	"list", "glob", "bash",
	"todoread", "todowrite",
	"set_workdir",
}

// isHostSuiteTool reports whether name is part of the file/shell suite
// (as opposed to the askorchicon product registry).
func isHostSuiteTool(name string) bool {
	for _, n := range hostSuiteToolNames {
		if n == name {
			return true
		}
	}
	return false
}

// askToolNamePrefix is the MCP-style prefix the ASK SYSTEM PROMPT teaches the
// model to use. BuildSystemPrompt says the product tools are "named
// `orchicon_<tool>`" and renders every enumerated bullet as `orchicon_%s`
// (agent.go, chat.go) — matching the stdio MCP server's naming on the opencode
// path, where the prefix IS the real name.
//
// The NATIVE path does not work that way: this registry is keyed by BARE name
// ("list_projects", "create_work_item", …; verified 0 of 81 entries carry the
// prefix) and the wire definitions AskToolDefs sends are bare too. Nothing
// normalised between the two, so a model that followed the prompt could not call
// a single product tool:
//
//	ask tool "orchicon_list_projects" is not registered
//
// It presented as intermittent because the conversation HISTORY carried past
// successful calls as in-context examples that overrode the prompt's wording.
// When compaction collapsed that history the examples were gone, leaving only
// the prompt's prefixed form — which the dispatcher rejected outright. So the
// trigger was compaction, but the defect is this naming divergence.
const askToolNamePrefix = "orchicon_"

// normalizeAskToolName maps a model-emitted tool name onto its registry key, tolerating the
// MCP-style prefix the prompt advertises.
func normalizeAskToolName(name string) string {
	return askmode.NormalizeToolName(name)
}

// NativeAskTools exposes this service's product tool registry PLUS the native file/shell suite as
// the provider-substrate Ask tool surface (orchicon.AskToolProvider) so native Ask turns can query.
func (s *Service) NativeAskTools() orchicon.AskToolProvider {
	return &nativeAskTools{service: s}
}

// nativeAskTools adapts the askorchicon registry + the HostTools suite
// onto orchicon.AskToolProvider.
type nativeAskTools struct {
	service *Service
}

// Compile-time proof the adapter satisfies the substrate contract.
var _ orchicon.AskToolProvider = (*nativeAskTools)(nil)

// askFileRootToolName is the boundary probe tool: it reports the project_dir the file/shell suite
// is scoped to.
const askFileRootToolName = "ask_file_root"

// askMCPToolsToolName is the SELF-CHECK tool: "which MCP tools am I offered in this turn?".
const askMCPToolsToolName = "ask_mcp_tools"

// askFileRootResolve is the pluggable boundary resolver behind both the ask_file_root tool and
// every host-suite execution.
var askFileRootResolve = AskFileScopeFor

// askFileRootStub installs fn as the boundary resolver for the duration of
// a test and returns its restore func (test-only seam).
func askFileRootStub(fn func(ctx context.Context, pool *db.Pool) (AskFileScope, error)) func() {
	old := askFileRootResolve
	askFileRootResolve = fn
	return func() { askFileRootResolve = old }
}

// AskFileScope is the resolved boundary for the file/shell suite: the directory plus the fact the
// consent model needs — whether that directory is the CONVERSATION's own project (inside ⇒.
type AskFileScope struct {
	Dir              string // the directory the suite is scoped to
	ProjectID        string // the conversation's project id ("" on the fallback)
	FromConversation bool   // true ⇒ Dir came from the conversation's project
}

// askScope* are the ask_file_root envelope's "scope" values: the model and the
// consent layer both branch on this rather than re-deriving "is this mine?".
const (
	askScopeConversation = "conversation"
	askScopeTenantAnchor = "tenant_fallback"
)

// PreApprovedPath reports whether target is inside this scope's PRE-APPROVED directory — the
// operator's "inside it, writes and executions proceed without asking".
func (s AskFileScope) PreApprovedPath(target string) bool {
	if !s.FromConversation || strings.TrimSpace(s.Dir) == "" || strings.TrimSpace(target) == "" {
		return false
	}
	dir := filepath.Clean(s.Dir)
	t := filepath.Clean(target)
	if !filepath.IsAbs(t) {
		t = filepath.Join(dir, t)
	}
	return t == dir || strings.HasPrefix(t, dir+string(filepath.Separator))
}

// conversationProjectRow loads the project row the prompt half (conversationProjectContext) and the
// tool half (AskFileScopeFor) both describe, so the two cannot drift: ONE read, ONE shape.
func conversationProjectRow(ctx context.Context, pool *db.Pool, tenantID, projectID string) (*db.ProjectRow, error) {
	if pool == nil {
		return nil, fmt.Errorf("conversation project: no database pool")
	}
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback(ctx)
	p, err := db.GetProject(ctx, ttx.Tx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// An UNASSIGNED conversation (no project id) falls back to the tenant's first project that is
// active and has a project_dir, but ONLY as the relative-path anchor: FromConversation stays false.
func AskFileScopeFor(ctx context.Context, pool *db.Pool) (AskFileScope, error) {
	if pool == nil {
		return AskFileScope{}, fmt.Errorf("ask file root: no database pool (Ask service not wired)")
	}
	tenantID := tenant.FromContext(ctx)
	if tenantID == "" {
		return AskFileScope{}, fmt.Errorf("ask file root: no tenant in context")
	}
	if projectID := askConversationProjectFromContext(ctx); projectID != "" {
		p, err := conversationProjectRow(ctx, pool, tenantID, projectID)
		if err != nil {
			return AskFileScope{}, fmt.Errorf("ask file root: this conversation's project %q: %w", projectID, err)
		}
		dir := strings.TrimSpace(p.ProjectDir)
		if dir == "" {
			return AskFileScope{}, fmt.Errorf("ask file root: this conversation's project %q has no project directory configured — set one with create_project_directory before using the file/shell suite", projectID)
		}
		return AskFileScope{Dir: dir, ProjectID: projectID, FromConversation: true}, nil
	}
	// Unassigned: the tenant's first project that is active and carries a dir is only the relative-path
	// anchor.
	ttx, err := pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return AskFileScope{}, fmt.Errorf("ask file root: %w", err)
	}
	defer ttx.Rollback(ctx)
	rows, err := db.ListProjects(ctx, ttx.Tx, db.ListProjectsFilter{
		TenantID: tenantID,
		Status:   domain.ProjectActive,
	})
	if err != nil {
		return AskFileScope{}, fmt.Errorf("ask file root: list projects: %w", err)
	}
	for _, p := range rows {
		if dir := strings.TrimSpace(p.ProjectDir); dir != "" {
			return AskFileScope{Dir: dir}, nil
		}
	}
	return AskFileScope{}, fmt.Errorf("ask file root: this conversation has no project and the tenant has no active project with a project_dir configured — create one with create_project / create_project_directory first")
}

// AskFileRoot reports just the boundary directory (kept for callers that only
// need the path).
func AskFileRoot(ctx context.Context, pool *db.Pool) (string, error) {
	s, err := AskFileScopeFor(ctx, pool)
	return s.Dir, err
}

// askHostToolsForRoot builds the file/shell suite for an Ask turn: the suite is UNCONFINED (the
// interactive boundary — any absolute path the operator can reach).
func askHostToolsForRoot(ctx context.Context, svc *Service, scope AskFileScope, convID string) *orchicon.HostTools {
	h := orchicon.NewHostToolsUnrestricted(scope.Dir)
	// ONE scratch per conversation, not per call: a suite is rebuilt for every tool call, but a `podman build`
	// in one call must still be there for the next. It is removed by the server's idle sweep (a conversation
	// has no end event).
	h.SetScratchSession("ask-" + convID)
	// The session's WORKTREE is an additional default root alongside the project dir, restored if this
	// conversation already rebound via set_workdir. ADDITIVE: worktree.Base.ExtraRoots is consulted only
	// under AllowAnyPath (the interactive path), so the confined worker suite that uses NewHostTools is
	// unaffected, and the consent layer's PRE-APPROVED set stays the project dir — rebinding moves the
	// default anchor, never the consent boundary.
	root, extra := askWorkdirFor(convID, scope.Dir)
	h.SetExtraRoots(extra)
	h.SetWorkdir(root)
	h.SetBashEnviron(svc.askGuardEnvironWithContext(ctx, scope, convID))
	// The operator's DURABLE permission policy, consulted through the ONE shared accessor
	// (permpolicy.Store) before any call in the suite is dispatched.
	h.SetPathPolicy(askPermissionPolicy().HostSuiteGuard())
	return h
}

// askPermissionPolicy is the consent core's handle on the persistent permission policy.
func askPermissionPolicy() *permpolicy.Store {
	return permpolicy.NewStore(permpolicy.DefaultPath())
}

// AskToolDefs returns the combined tool surface: product tools first, then the file/shell suite
// (deduped — a product tool never shadows a host one).
func (a *nativeAskTools) AskToolDefs(ctx context.Context) []orchicon.ToolDef {
	if a.service == nil {
		return nil
	}
	// Product tools from the registry (fresh slice; never mutated).
	defs := make([]orchicon.ToolDef, 0, 64)
	have := map[string]bool{}
	if a.service.toolRegistry != nil {
		for _, d := range a.service.toolRegistry.List() {
			if have[d.Name] {
				continue
			}
			have[d.Name] = true
			defs = append(defs, orchicon.ToolDef{
				Name:        d.Name,
				Description: d.Description,
				ParamsJSON:  toolParamsSchema(d),
			})
		}
	}
	// The boundary probe (ask_file_root) is adapter-local — it never joins
	// the shared product registry (Add is cross-request state).
	if !have[askFileRootToolName] {
		have[askFileRootToolName] = true
		defs = append(defs, orchicon.ToolDef{
			Name:        askFileRootToolName,
			Description: "Report the directory the Ask file/shell suite (batch_read/read/grep/write/edit/bash/…) uses for THIS conversation, and whether it is the conversation's own project (scope: conversation — its default scope, PRE-APPROVED, so writes and executions inside it proceed without asking) or only the tenant-wide fallback anchor for a conversation with no project (scope: tenant_fallback — NOT approved, so every write there asks the user first). Reads never ask anywhere. Call it first if a file/shell tool errors so you know which directory it uses and whether writing there needs consent.",
			ParamsJSON:  `{"type":"object"}`,
		})
	}
	// THE SELF-CHECK, offered in every mode: a model that cannot tell "I do not have this" from "it is
	// not configured" will work around a capability it actually has.
	if !have[askMCPToolsToolName] {
		have[askMCPToolsToolName] = true
		defs = append(defs, orchicon.ToolDef{
			Name: askMCPToolsToolName,
			Description: "Report the MCP tools MOUNTED IN THIS TURN: each server with its provenance and tool count, " +
				"and every callable tool name. Use this — not list_mcp_servers, which reports DEFINITIONS — before " +
				"concluding a capability is missing. A tool absent from this list is genuinely not offered; a tool " +
				"listed under hosted_by_a_refused_mode exists but is withheld by the current mode. Never drive an MCP " +
				"server through a shell: structured and binary results (images, files) are flattened to text.",
			ParamsJSON: `{"type":"object"}`,
		})
	}
	// Host suite defs: the SAME definitions the worker path serves
	// (orchicon.HostTools.Defs(), arg shapes and all — one grammar).
	for _, d := range askHostToolsForRoot(ctx, a.service, AskFileScope{}, askConversationFromContext(ctx)).Defs() {
		if have[d.Name] {
			continue
		}
		have[d.Name] = true
		defs = append(defs, d)
	}

	// The conversation's OWN MCP tools (project ∪ conversation), appended BEFORE the mode filter below
	// so there is still exactly ONE filter over the whole surface.
	a.service.refreshAskMCP(ctx)
	for _, d := range a.service.askMCPDefs(ctx) {
		if have[d.Name] {
			continue
		}
		have[d.Name] = true
		defs = append(defs, orchicon.ToolDef{
			Name:        d.Name,
			Description: d.Description,
			ParamsJSON:  d.ParamsJSON,
		})
	}

	// DROP WHAT THIS MODE MAY NOT RUN — see the doc comment. Built as a new slice rather than filtered in place,
	// because `defs` is returned to a caller that keeps it for the turn and mutating it would be a surprise.
	mode := askModeFromContext(ctx)
	offered := make([]orchicon.ToolDef, 0, len(defs))
	for _, d := range defs {
		if ok, _ := modeAllowsTool(mode, d.Name); ok {
			offered = append(offered, d)
		}
	}
	return offered
}

// ExecuteAskToolRich runs one tool call keeping its IMAGES alongside the text (orchicon.AskToolRichProvider).
//
// WHY THIS IS THE ONLY METHOD THAT CHANGES HERE. The host suite's tools (read/write/bash) never produce
// images, so wrapping every one of them would add a conversion and nothing else. Only the MCP branch can
// draw, so only that branch takes the rich path; everything else falls through to the text-only result and
// gets the same answer ExecuteAskTool gives.
func (a *nativeAskTools) ExecuteAskToolRich(ctx context.Context, name, argsJSON string) (orchicon.AskToolOutput, error) {
	if a.service == nil {
		return orchicon.AskToolOutput{}, fmt.Errorf("ask tools unavailable")
	}
	// The mode refusal and the name normalisation are IDENTICAL to the text path — a mode may not do work
	// it is not supposed to do whatever else about the call is true.
	norm := normalizeAskToolName(name)
	if ok, refusal := modeAllowsTool(askModeFromContext(ctx), norm); !ok {
		return orchicon.AskToolOutput{}, errors.New(refusal)
	}
	if a.service.isAskMCPTool(ctx, norm) {
		return a.service.executeAskMCPRich(ctx, norm, argsJSON)
	}
	out, err := a.ExecuteAskTool(ctx, name, argsJSON)
	return orchicon.AskToolOutput{Text: out}, err
}

// ExecuteAskTool runs one tool call.
func (a *nativeAskTools) ExecuteAskTool(ctx context.Context, name, argsJSON string) (string, error) {
	if a.service == nil {
		return "", fmt.Errorf("ask tools unavailable")
	}
	// Tolerate the MCP-style prefix the system prompt advertises BEFORE any name comparison below (see
	// askToolNamePrefix): the model is told `orchicon_list_projects` while the registry is keyed.
	name = normalizeAskToolName(name)
	// The operator's requirement is that a mode NEVER does the work it is not supposed to do "no matter
	// what the user says" — and no amount of asking is a substitute for the call being refused.
	if ok, refusal := modeAllowsTool(askModeFromContext(ctx), name); !ok {
		return "", errors.New(refusal)
	}
	// THE CONVERSATION'S OWN MCP TOOLS, routed from the client's advertised defs (see isAskMCPTool).
	if a.service.isAskMCPTool(ctx, name) {
		return a.service.executeAskMCP(ctx, name, argsJSON)
	}
	// THE SELF-CHECK.
	if name == askMCPToolsToolName {
		out, aerr := toolAskMCPTools(ctx, a.service)
		if aerr != nil {
			return "", aerr
		}
		return string(out), nil
	}
	// The boundary probe: names the project_dir the suite is scoped to AND whether that directory is
	// this conversation's own project or only the tenant-wide anchor.
	if name == askFileRootToolName {
		scope, err := askFileRootResolve(ctx, a.service.pool)
		if err != nil {
			return "", err
		}
		env := map[string]string{"project_dir": scope.Dir}
		// A DENIED directory is stated as denied, and the statement names the entry: the probe is what the
		// model calls first, so "this directory is refused by policy" belongs here rather than only.
		deniedEntry := ""
		if d, derr := askPermissionPolicy().Decide(scope.Dir, permpolicy.Inputs{}); derr == nil && d.Verdict == permpolicy.VerdictDeny {
			deniedEntry = d.Entry
			env["denied"] = "true"
			env["denied_entry"] = d.Entry
		}
		if deniedEntry != "" {
			env["note"] = fmt.Sprintf("This directory is REFUSED by the operator's permission policy (entry %q). A session grant cannot override it: the deny list outranks a grant. Work in a different directory, or ask the operator to remove the entry from the permission policy file.", deniedEntry)
		} else if scope.FromConversation {
			env["scope"] = askScopeConversation
			env["project_id"] = scope.ProjectID
			env["note"] = "This directory IS this conversation's project: it is the conversation's default scope and PRE-APPROVED, so file/shell work inside it proceeds without asking. Reads never ask anywhere; a write or a command OUTSIDE this directory asks the user first."
		} else {
			env["scope"] = askScopeTenantAnchor
			env["note"] = "This conversation has NO project and NOTHING is pre-approved for it. This directory is only the tenant-wide relative-path anchor, NOT this conversation's own project — every write here is outside this conversation's scope and needs the user's consent. Reads never ask anywhere."
		}
		b, merr := json.Marshal(env)
		if merr != nil {
			return "", merr
		}
		return string(b), nil
	}
	// Host suite: the file/shell tools. The root resolves per execution
	// (fresh project state, never a stale cache) — one DB read, cheap.
	if isHostSuiteTool(name) {
		scope, err := askFileRootResolve(ctx, a.service.pool)
		if err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		if argsJSON == "" {
			argsJSON = "{}"
		}
		convID := askConversationFromContext(ctx)
		host := askHostToolsForRoot(ctx, a.service, scope, convID)
		out, err := host.Execute(ctx, name, argsJSON)
		// PERSIST a rebind. The suite is rebuilt on the next call, so without this the anchor would
		// silently revert to the project dir one call after set_workdir reported success — the worst
		// possible outcome, because the tool would have told the operator it worked.
		if name == "set_workdir" && err == nil {
			anchor := host.Anchor()
			if anchor == scope.Dir {
				setAskWorkdir(convID, "") // restored to the project dir: clear the override
			} else {
				setAskWorkdir(convID, anchor)
			}
		}
		return out, err
	}
	// Product tools through the registry.
	if a.service.toolRegistry == nil {
		return "", fmt.Errorf("ask tools unavailable")
	}
	td, ok := a.service.toolRegistry.Get(name)
	if !ok {
		return "", fmt.Errorf("ask tool %q is not registered", name)
	}
	raw, err := td.Fn(ctx, a.service.pool, json.RawMessage(argsJSON))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// toolParamsSchema renders the MCP-style property map as a JSON-schema parameters object for the
// provider wire (mirrors the MCP adapter's property mapping).
func toolParamsSchema(d ToolDefinition) string {
	schema := map[string]any{"type": "object"}
	if len(d.Properties) > 0 {
		props := make(map[string]any, len(d.Properties))
		for k, v := range d.Properties {
			prop := map[string]any{"type": v.Type}
			if v.Type == "" {
				prop["type"] = "string"
			}
			if v.Description != "" {
				prop["description"] = v.Description
			}
			props[k] = prop
		}
		schema["properties"] = props
	}
	if len(d.Required) > 0 {
		schema["required"] = d.Required
	}
	b, err := json.Marshal(schema)
	if err != nil {
		return `{"type":"object"}`
	}
	return string(b)
}

// --- session workdir (set_workdir) -----------------------------------------
//
// The anchor must SURVIVE turns. The host suite is rebuilt on every tool call
// (askHostToolsForRoot), so a rebind stored only on the instance would be discarded the moment the
// next call constructed a fresh suite — the operator would rebind to a worktree and the very next
// read would silently land back in the project dir. This is per-conversation state, kept in the
// same in-memory style the grants/once/fullsend stores already use.
var askWorkdirs = struct {
	sync.Mutex
	byConv map[string]string
}{byConv: map[string]string{}}

// setAskWorkdir records a conversation's rebound anchor ("" clears it).
func setAskWorkdir(convID, dir string) {
	if convID == "" {
		return
	}
	askWorkdirs.Lock()
	defer askWorkdirs.Unlock()
	if dir == "" {
		delete(askWorkdirs.byConv, convID)
		return
	}
	askWorkdirs.byConv[convID] = dir
}

// askWorkdirFor returns the anchor to build the suite with, plus the extra default roots.
//
// The returned root is the conversation's rebound worktree when it still exists, else the project
// dir. Extra roots always include BOTH the project dir and the .orchicon-worktrees entries, so a
// relative path still resolves to a project file when that is where it lives — the rebind changes
// the DEFAULT, never the reach.
func askWorkdirFor(convID, projectDir string) (root string, extra []string) {
	extra = append(extra, projectDir)
	wtBase := filepath.Join(projectDir, ".orchicon-worktrees")
	if entries, err := os.ReadDir(wtBase); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				extra = append(extra, filepath.Join(wtBase, e.Name()))
			}
		}
	}
	askWorkdirs.Lock()
	rebound := askWorkdirs.byConv[convID]
	askWorkdirs.Unlock()
	if rebound == "" {
		return projectDir, extra
	}
	// A rebound worktree that has been removed must not become a dead anchor: every relative
	// operation would fail against a directory that no longer exists.
	if fi, err := os.Stat(rebound); err != nil || !fi.IsDir() {
		setAskWorkdir(convID, "")
		return projectDir, extra
	}
	return rebound, extra
}

package askorchicon

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/beardedparrott/orchicon/internal/db"
)

// ToolIntent represents a detected tool call from the user's message.

// ToolFn is the signature for every tool function.
type ToolFn func(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error)

// PropertySchema describes a single field in a tool's input schema.
type PropertySchema struct {
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
	// Items describes an ARRAY's elements. Needed by any `type: "array"` property: the shipped schema
	// carried an array with no element description (`ask_user.options`), which Gemini rejects with
	// 400 INVALID_ARGUMENT and which therefore broke every agy Ask turn that offered ask_user.
	Items *PropertySchema `json:"items,omitempty"`
}

// ToolDefinition describes a tool available to the agent.
type ToolDefinition struct {
	Name        string
	Description string
	Mutating    bool // if true, requires clarification before execution
	Fn          ToolFn
	Properties  map[string]PropertySchema // input field definitions for MCP schema
	Required    []string                  // required field names for MCP schema
}

// ToolRegistry holds all tools the agent can call.
type ToolRegistry struct {
	tools  []ToolDefinition
	byName map[string]ToolDefinition
}

// NewToolRegistry creates the registry with all available tools.
// recurrenceToolDescription is the ONE description of the recurrence object, shared by create_work_item
// and update_work_item so the two cannot describe the same argument differently.
const recurrenceToolDescription = "A RECURRING work item. An object with frequency " +
	"(minute|hourly|daily|weekly|monthly), interval (>= 1), start_date (YYYY-MM-DD) and start_time (HH:MM), " +
	"plus optional days (Mon..Sun, meaningful for weekly), timezone (an IANA zone such as America/Chicago — " +
	"REQUIRED for a new schedule, because a recurrence is a WALL-CLOCK rule and \"09:00\" is a different " +
	"instant in summer and winter), outputs_mode (standard | idea | none) and window_start/window_end " +
	"(HH:MM, set together). A recurring item MUST be a flat top-level task (kind=task, no parent) and MUST " +
	"be bound to a workflow, or the fire has nothing to start. Omit the field entirely for a one-shot item."

func NewToolRegistry(pool *db.Pool, log *slog.Logger, secretsKEK []byte) *ToolRegistry {
	// Package-level logger for tools whose post-commit side effects (e.g. auto-starting a workflow)
	// need a logger but receive none via the ToolFn signature.
	toolLogger = log
	if toolLogger == nil {
		toolLogger = slog.Default()
	}
	r := &ToolRegistry{
		byName: make(map[string]ToolDefinition),
	}

	// Register all tools.
	for _, td := range allTools(pool, log, secretsKEK) {
		r.tools = append(r.tools, td)
		r.byName[td.Name] = td
	}

	return r
}

// List returns all registered tool definitions.
func (r *ToolRegistry) List() []ToolDefinition {
	return r.tools
}

// Get returns a tool by name.
func (r *ToolRegistry) Get(name string) (ToolDefinition, bool) {
	td, ok := r.byName[name]
	return td, ok
}

// Add registers an additional tool definition (used for tools whose Fn
// depends on service-injected dependencies not available to allTools).
func (r *ToolRegistry) Add(td ToolDefinition) {
	r.tools = append(r.tools, td)
	r.byName[td.Name] = td
}

// IsMutating returns true if the tool performs mutations.
func (r *ToolRegistry) IsMutating(name string) bool {
	td, ok := r.byName[name]
	if !ok {
		return false
	}
	return td.Mutating
}

// Execute runs a tool by name with the given JSON arguments.
func (r *ToolRegistry) Execute(ctx context.Context, pool *db.Pool, name string, args json.RawMessage) (json.RawMessage, error) {
	td, ok := r.byName[name]
	if !ok {
		return nil, nil
	}
	return td.Fn(ctx, pool, args)
}

// allTools returns the complete list of tool definitions.
func allTools(pool *db.Pool, log *slog.Logger, secretsKEK []byte) []ToolDefinition {
	return []ToolDefinition{
		// --- Projects ---
		{
			Name:        "list_projects",
			Description: "List all projects for the current tenant. Supports optional search and status filter.",
			Mutating:    false,
			Fn:          toolListProjects,
		},
		{
			Name:        "get_project",
			Description: "Get a single project by ID. Returns full project details including directory and context files.",
			Mutating:    false,
			Fn:          toolGetProject,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Project ID"}},
			Required:    []string{"id"},
		},
		{
			Name: "create_project",
			Description: "Create a new project. Requires title. Optionally accepts goals, project_dir, " +
				"git_strategy (local|pr|none, default local), init_git (run the platform's git setup for it), " +
				"default_runtime_image, execution_mode (runtime|local, default local). ASK the user for the git " +
				"strategy before creating: local = runs commit to a branch the platform integrates, pr = the same " +
				"plus a pull request, none = ephemeral, no branch. If they pick local or pr, ask whether to " +
				"initialise the repository and pass init_git true if they agree.",
			Mutating: true,
			Fn:       toolCreateProject,
			Properties: map[string]PropertySchema{
				"title":                 {Type: "string", Description: "Project title"},
				"goals":                 {Type: "string", Description: "Project goals (markdown)"},
				"project_dir":           {Type: "string", Description: "Project directory path"},
				"git_strategy":          {Type: "string", Description: "local | pr | none (default local). local and pr need a git repository; none works in place with no branch."},
				"init_git":              {Type: "boolean", Description: "Run the platform's git setup (EnsureGitState: git init, initial commit, integration branch) against project_dir. Only after the user agrees. No-op when the directory already has a repository."},
				"default_runtime_image": {Type: "string", Description: "Default runtime image tag (empty = inherit)"},
				"execution_mode":        {Type: "string", Description: "runtime = always-container (opt-in); local = in-process (default). Omit for local."},
			},
			Required: []string{"title"},
		},
		{
			Name:        "update_project",
			Description: "Update an existing project's fields (title, goals, project_dir, execution_mode). A changed execution_mode applies to subsequent runs; an in-flight run keeps the transport it started with.",
			Mutating:    true,
			Fn:          toolUpdateProject,
			Properties: map[string]PropertySchema{
				"id":                    {Type: "string", Description: "Project ID"},
				"title":                 {Type: "string", Description: "New title"},
				"goals":                 {Type: "string", Description: "New goals"},
				"project_dir":           {Type: "string", Description: "New project directory"},
				"default_runtime_image": {Type: "string", Description: "New default runtime image tag (empty = inherit)"},
				"execution_mode":        {Type: "string", Description: "runtime = always-container (opt-in); local = in-process (default). Omit to leave unchanged; changes apply to subsequent runs."},
			},
			Required: []string{"id"},
		},
		{
			Name:        "delete_project",
			Description: "Delete a project by ID. This is irreversible.",
			Mutating:    true,
			Fn:          toolDeleteProject,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Project ID"}},
			Required:    []string{"id"},
		},
		{
			Name: "create_project_directory",
			Description: "Create a project directory on the filesystem and set it as the project's project_dir. " +
				"Optionally scaffold subdirectories (src, docs, tests, workflows) and initialise a git repository " +
				"(init_git) — which a local/pr project needs before its runs can branch. init_git is a no-op when " +
				"the directory already has a repository, and the project's strategy none means it never runs.",
			Mutating: true,
			Fn:       toolCreateProjectDir,
			Properties: map[string]PropertySchema{
				"project_id": {Type: "string", Description: "Project ID"},
				"scaffold":   {Type: "boolean", Description: "Whether to create scaffold subdirectories"},
				"init_git":   {Type: "boolean", Description: "Run the platform's git setup on the new directory (git init + initial commit + integration branch when a remote exists). Only after the user agrees; no-op when a repository already exists."},
			},
			Required: []string{"project_id"},
		},
		{
			Name:        "archive_project",
			Description: "Archive a project by ID. The project is marked archived and excluded from active work.",
			Mutating:    true,
			Fn:          toolArchiveProject,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Project ID"}},
			Required:    []string{"id"},
		},
		{
			Name:        "list_project_dir",
			Description: "List the top-level entries of a project's project_dir (or a subdirectory of it). Read-only and path-traversal-safe: paths resolve inside the project directory only — use it to see what is in a project, existing or one just created in-conversation.",
			Mutating:    false,
			Fn:          toolListProjectDir,
			Properties: map[string]PropertySchema{
				"project_id": {Type: "string", Description: "Project ID"},
				"path":       {Type: "string", Description: "Optional path inside the project directory — a relative subpath or an absolute path within it. Defaults to the project_dir root."},
			},
			Required: []string{"project_id"},
		},
		{
			Name:        "read_project_file",
			Description: "Read a file inside a project's project_dir (or a subdirectory of it). Read-only and path-traversal-safe: paths resolve inside the project directory only — use it to read files in a project, existing or one just created in-conversation.",
			Mutating:    false,
			Fn:          toolReadProjectFile,
			Properties: map[string]PropertySchema{
				"project_id": {Type: "string", Description: "Project ID"},
				"path":       {Type: "string", Description: "File path — a relative path inside the project directory or an absolute path within it"},
				"max_bytes":  {Type: "number", Description: "Optional max bytes to read (1 to 262144; default 262144)"},
			},
			Required: []string{"project_id", "path"},
		},

		// --- Session (this conversation) ---
		{
			Name:        "get_current_conversation",
			Description: "Read THIS conversation's own session facts: its conversation id, its mode, and the model_ref it resolves to with the source of that value (conversation = the conversation carries its own ref; messaging_link = the conversation is bound to a chat-platform link whose default model applies; tenant_default = it falls back to the tenant's DefaultAskOrchiconModel). Use it to name the current model in full (adapter/provider/model) before asking the user whether to reuse it for a dispatch.",
			Mutating:    false,
			Fn:          toolGetCurrentConversation,
			Properties:  map[string]PropertySchema{},
		},
		{
			// ask_user — the interactive clarifying question the clients render as a card.
			Name: "ask_user",
			Description: "Ask the user a clarifying question and END YOUR TURN. Use this instead of writing a numbered " +
				"list of choices in prose. Provide `question` and 2+ choice-shaped `options` (each {label, description?} " +
				"or a plain string), and set allow_other=true so the operator can also answer in their own words — " +
				"ALWAYS, for an option card, because your options cannot be the whole set of possible answers. Omit " +
				"options entirely (with allow_other=true) for a free-text-only question. It RECORDS the question and returns immediately: " +
				"the user answers in their NEXT message, so ask it and stop — never guess the answer or keep working.",
			Mutating: false,
			Fn:       toolAskUser,
			Properties: map[string]PropertySchema{
				"question": {Type: "string", Description: "The clarifying question to put to the user, in one or two sentences."},
				"options": {
					Type: "array",
					Description: "Two or more choice options. Each is either an object {label, description?} or " +
						"a plain string label. Omit only for a free-text-only question (then set allow_other=true).",
					// AN ARRAY MUST DESCRIBE ITS ELEMENTS. Without this, Gemini rejects the whole
					// tool schema with 400 INVALID_ARGUMENT and every agy Ask turn offering ask_user
					// fails — which is exactly what live QA reported.
					Items: &PropertySchema{Type: "string", Description: "A choice: either a plain label or an object with label and optional description."},
				},
				"allow_other": {Type: "boolean", Description: "Also accept a free-text answer in addition to the options. SET THIS TRUE ON EVERY OPTION CARD: your options are a shortcut, not the whole set of answers, and without this an operator whose answer is not listed can only pick something untrue or abandon the card. Required true when options is empty (a free-text-only question)."},
			},
			Required: []string{"question"},
		},
		{
			Name:        "list_project_branches",
			Description: "Report a project's git identity: whether project_dir is a git work tree, its current branch, its default branch, and the local + origin branch names. Read-only and safe (fixed argv, no shell, cwd pinned to the project dir). Use it to OFFER real branches when confirming which branch a run should clone off and which branch its PR should merge into.",
			Mutating:    false,
			Fn:          toolListProjectBranches,
			Properties: map[string]PropertySchema{
				"project_id": {Type: "string", Description: "Project ID"},
			},
			Required: []string{"project_id"},
		},

		// --- Work Items ---
		{
			Name:        "list_work_items",
			Description: "List work items for a project or tenant. Supports filter by status, kind, search. Returns a bounded, compact list ({count, truncated, note, items}) — branch to get_work_item for full detail, or pass next_page_token to page through the rest. Ephemeral (Quick Work) items are EXCLUDED by default: they are machine-managed and transient, and listing one puts it in front of the operator. Set include_ephemeral=true only to inspect items you created in ephemeral mode.",
			Mutating:    false,
			Fn:          toolListWorkItems,
			Properties:  map[string]PropertySchema{"project_id": {Type: "string", Description: "Optional project ID filter"}, "status": {Type: "string", Description: "Optional status filter"}, "kind": {Type: "string", Description: "Optional kind filter"}, "search": {Type: "string", Description: "Free-text search across title and description"}, "page_token": {Type: "string", Description: "Cursor for the next page — pass the previous response's next_page_token (default: first page)"}, "include_ephemeral": {Type: "boolean", Description: "Include machine-managed ephemeral (Quick Work) items. Default false — they are hidden from every human view."}},
		},
		{
			Name:        "get_work_item",
			Description: "Get a single work item by ID.",
			Mutating:    false,
			Fn:          toolGetWorkItem,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Work item ID"}},
			Required:    []string{"id"},
		},
		{
			Name:        "get_work_item_run_history",
			Description: "Get a recurring work item's per-fire run history (each fire's status, fire time, bound workflow run, and that run's executions + outputs). Returns an empty array for an item that has never fired.",
			Mutating:    false,
			Fn:          toolGetWorkItemRunHistory,
			Properties:  map[string]PropertySchema{"work_item_id": {Type: "string", Description: "Recurring work item ID"}},
			Required:    []string{"work_item_id"},
		},
		{
			Name:        "list_ideas",
			Description: "List the Idea Cloud (feature 5.1): idea-state work items with their automation provenance (spawned_by + spawned_by_run_id) and a read-time SpawnedByTitle badge. Idea-state items are system-managed and excluded from the normal Work Items scope; they only become queryable there via promote_idea. Set state=\"rejected\" to read the REJECTED section instead: previously dismissed idea spawns (durable rejection history — also what the automation dedupe gate checks before spawning). Returns a bounded, compact list ({count, truncated, note, items}) — branch to get_work_item for full detail, or pass next_page_token to page through the rest.",
			Mutating:    false,
			Fn:          toolListIdeas,
			Properties:  map[string]PropertySchema{"project_id": {Type: "string", Description: "Optional project ID filter"}, "search": {Type: "string", Description: "Free-text search across title and description"}, "state": {Type: "string", Description: "Optional idea population: \"active\" (default) = idea-state items awaiting triage; \"rejected\" = previously dismissed idea spawns"}, "sort_by": {Type: "string", Description: "Optional sort field: title, priority, created_at"}, "sort_order": {Type: "string", Description: "Optional sort order: asc or desc"}, "page_token": {Type: "string", Description: "Optional pagination token (id > cursor)"}, "page_size": {Type: "number", Description: "Optional page size"}},
		},
		{
			Name:        "promote_idea",
			Description: "Approve an idea (feature 5.1): transition an idea-state work item to a normal pending work item (leaves idea state, becomes queryable in the normal Work Items scope with normal status semantics, and can be planned/scheduled/run through the existing pipeline). Provenance is retained for display. Audited as work_item.promoted. PromoteIdea is the ONLY sanctioned path out of idea state.",
			Mutating:    true,
			Fn:          toolPromoteIdea,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Idea-state work item ID"}},
			Required:    []string{"id"},
		},
		{
			Name:        "dismiss_idea",
			Description: "Discard an idea (feature 5.1): transition an idea-state work item to cancelled (the soft-delete/cancel terminal, consistent with delete_work_item) so it leaves idea state and drops out of every active view. Provenance is retained as a record of where it came from. Audited as work_item.dismissed.",
			Mutating:    true,
			Fn:          toolDismissIdea,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Idea-state work item ID"}},
			Required:    []string{"id"},
		},
		{
			Name:        "create_work_item",
			Description: "Create a new work item within a project. Requires title and project_id. Optionally accepts kind, parent_id, description, acceptance_criteria, priority, budgets, context_window, workflow_id, scheduled_start_at, auto_start_workflow, runtime_image, context_files, secret_ids, disabled_mcp_servers, ephemeral. An EPHEMERAL item is machine-managed and transient (Quick Work mode): it is hidden from every human work-item view and must be HARD-DELETED with hard_delete_work_item when the job ends — cancelling it would leave exactly the invisible record it exists to avoid. Ephemeral items are top-level only (no parent_id).",
			Mutating:    true,
			Fn:          toolCreateWorkItem,
			Properties: map[string]PropertySchema{
				"title":                {Type: "string", Description: "Work item title"},
				"project_id":           {Type: "string", Description: "Project ID"},
				"parent_id":            {Type: "string", Description: "Optional parent work item ID"},
				"kind":                 {Type: "string", Description: "Work item kind (epic, feature, task, subtask)"},
				"description":          {Type: "string", Description: "Detailed description (markdown)"},
				"acceptance_criteria":  {Type: "string", Description: "Acceptance criteria (markdown)"},
				"priority":             {Type: "number", Description: "Priority (1-5)"},
				"budgets":              {Type: "string", Description: "Budgets as a JSON object (e.g. {\"tool_call_count\": 100, \"max_cost_usd\": 5})"},
				"context_window":       {Type: "number", Description: "Context window size for the run"},
				"workflow_id":          {Type: "string", Description: "Workflow template ID to bind this item to (must be a published workflow in the project to run)"},
				"scheduled_start_at":   {Type: "string", Description: "Scheduled start time (ISO 8601 or 'N minutes from now'). Setting this marks the item scheduled."},
				"auto_start_workflow":  {Type: "boolean", Description: "Start the bound workflow immediately on save (opt-in, default false). Only applies when workflow_id is set and no scheduled_start_at is given; conflicts with a schedule."},
				"runtime_image":        {Type: "string", Description: "Runtime container image tag; empty = base image"},
				"disabled_mcp_servers": {Type: "array", Description: "Names (or ids) of this project's MCP servers to EXCLUDE from every execution of this item — they are never started nor offered to the model. Use list_mcp_servers with the project_id to see the project's servers. Suggest disabling heavy servers the task does not need (e.g. art/image servers like aseprite or pixellab, browser automation) on code-only work: each enabled server injects its whole tool schema into every model turn. Omit = all project servers available.", Items: &PropertySchema{Type: "string", Description: "One server name or id."}},
				"context_files": {Type: "array", Description: "Absolute file or directory paths to include as worker context (same model as project context files)",
					Items: &PropertySchema{Type: "string", Description: "One element."}},
				"ephemeral": {Type: "boolean", Description: "Mark the item machine-managed and transient (Quick Work): hidden from every human view and meant to be hard-deleted when the job ends. Default false. Top-level only — rejected with a parent_id."},
				// ASK, DO NOT GUESS. An operator creating work that needs a credential (a dev-plane
				// token, a provider key) has to be OFFERED the list; leaving the field out meant they
				// had to remember to attach it afterwards. The operator asked for exactly this:
				// "add secrets to the list of questions ... that way I don't forget to include them".
				"secret_ids":     {Type: "array", Description: "Tenant secret IDs to inject into this item's runs: each attached secret reaches the worker as an environment variable named after the secret (in a runtime-mode run through the container env, in a local-mode run through the worker's own process env — every adapter), and the injection is audited as `secret.injected`. A secret that is NOT attached is not delivered, and an attached secret the plane cannot supply FAILS the dispatch loudly. Secrets named PATH, HOME, GIT_*, ORCHICON_* and similar critical variables are refused. ALWAYS ASK the operator which secrets this work needs — list the tenant's secrets first and offer the real names — instead of omitting the field: an item created without the credential it needs fails at run time with no obvious cause. Max 10.", Items: &PropertySchema{Type: "string", Description: "One secret id."}},
				"recurrence":     {Type: "object", Description: recurrenceToolDescription},
				"execution_mode": {Type: "string", Description: "Where this item's runs execute: local (in-process on the host, the default) or runtime (inside a container). Omit to inherit the project's mode. THIS APPLIES TO RECURRING ITEMS TOO — a recurring item set to local fires locally every time. Set it explicitly when the operator asks for a local run."},
			},
			Required: []string{"title", "project_id"},
		},
		{
			Name:        "update_work_item",
			Description: "Update any mutable field on a work item by ID: title, description, acceptance_criteria, acceptance_review, status, priority, budgets, context_window, project_id, workflow_id, parent_id, scheduled_start_at, auto_start_workflow, workflow_run_id, runtime_image, context_files, disabled_mcp_servers, kind. Switching kind (kind: epic|feature|task|subtask) automatically resolves the hierarchy: the parent walks up to the nearest ancestor shallower than the new kind, direct children that can no longer sit under the item move under its parent, and switching to a non-schedulable kind (epic/feature) clears the worker assignment and scheduled start and demotes ready/assigned/scheduled to pending. Switching an epic to another kind requires choosing a parent explicitly.",
			Mutating:    true,
			Fn:          toolUpdateWorkItem,
			Properties: map[string]PropertySchema{
				"id":                   {Type: "string", Description: "Work item ID"},
				"title":                {Type: "string", Description: "New title"},
				"description":          {Type: "string", Description: "New description (markdown)"},
				"acceptance_criteria":  {Type: "string", Description: "New acceptance criteria (markdown)"},
				"acceptance_review":    {Type: "string", Description: "New acceptance review (markdown); empty string clears it (auto-populated by the WorkflowReconciler when a bound run completes)"},
				"status":               {Type: "string", Description: "New status (pending, scheduled, ready, assigned, running, checkpointing, succeeded, failed, cancelled, recovering, skipped). Skipped tells the sequence engine to pass over this item and arm the next sibling."},
				"priority":             {Type: "number", Description: "New priority (1-5)"},
				"budgets":              {Type: "string", Description: "Budgets as a JSON object (e.g. {\"tool_call_count\": 100, \"max_cost_usd\": 5})"},
				"context_window":       {Type: "number", Description: "Context window size for the run"},
				"project_id":           {Type: "string", Description: "Reassign to a different project (target must be active)"},
				"workflow_id":          {Type: "string", Description: "Bind/unbind to a workflow template ID (empty string clears the binding)"},
				"parent_id":            {Type: "string", Description: "New parent work item ID (reparent). Must be the same project and a strictly higher-level kind (epic > feature > task > subtask). Empty string clears the parent (epic only)."},
				"scheduled_start_at":   {Type: "string", Description: "Scheduled start time (ISO 8601 or 'N minutes from now'). Setting this flips the item to scheduled unless it has an active run."},
				"recurrence":           {Type: "object", Description: recurrenceToolDescription},
				"clear_recurrence":     {Type: "boolean", Description: "Remove the item's recurrence, turning it back into a one-shot item."},
				"execution_mode":       {Type: "string", Description: "Where this item's runs execute: local (in-process on the host) or runtime (inside a container). Applies to SUBSEQUENT runs, including every future fire of a recurring item. Omit to leave unchanged."},
				"clear_execution_mode": {Type: "boolean", Description: "Drop this item's override and inherit the project's execution mode again."},
				"auto_start_workflow":  {Type: "boolean", Description: "Start the bound workflow immediately on save. true with no scheduled_start_at clears any existing schedule."},
				"workflow_run_id":      {Type: "string", Description: "The workflow run ID this item is bound to; empty string allows re-scheduling"},
				"runtime_image":        {Type: "string", Description: "Runtime container image tag; empty string resets to the base image"},
				"disabled_mcp_servers": {Type: "array", Description: "Names (or ids) of this project's MCP servers to EXCLUDE from every execution of this item — they are never started nor offered to the model. Use list_mcp_servers with the project_id to see the project's servers. Suggest disabling heavy servers the task does not need (e.g. art/image servers like aseprite or pixellab, browser automation) on code-only work: each enabled server injects its whole tool schema into every model turn. An empty list re-enables all servers; omit to leave unchanged.", Items: &PropertySchema{Type: "string", Description: "One server name or id."}},
				"context_files": {Type: "array", Description: "Absolute file or directory paths to include as worker context (same model as project context files); an empty list clears the selection",
					Items: &PropertySchema{Type: "string", Description: "One element."}},
				"kind": {Type: "string", Description: "New kind (epic, feature, task, subtask). The parent/child hierarchy is resolved automatically (see description)."},
			},
			Required: []string{"id"},
		},
		{
			Name:        "assign_worker",
			Description: "Assign a worker to a work item. Requires the work item ID and the worker's ID and version (from list_workers / get_worker).",
			Mutating:    true,
			Fn:          toolAssignWorker,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Work item ID"}, "worker_id": {Type: "string", Description: "Worker ID"}, "version": {Type: "number", Description: "Worker version"}},
			Required:    []string{"id", "worker_id"},
		},
		{
			Name:        "unassign_worker",
			Description: "Remove the worker binding from a work item.",
			Mutating:    true,
			Fn:          toolUnassignWorker,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Work item ID"}},
			Required:    []string{"id"},
		},
		{
			Name:        "schedule_work_item",
			Description: "Schedule a work item: set its status to scheduled and optionally set a start time. Provide id and optionally scheduled_time (ISO 8601 or 'N minutes from now').",
			Mutating:    true,
			Fn:          toolScheduleWorkItem,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Work item ID"}, "scheduled_time": {Type: "string", Description: "Optional scheduled time (ISO 8601 or 'N minutes from now')"}},
			Required:    []string{"id"},
		},
		{
			Name:        "reorder_work_items",
			Description: "Reorder the direct children of a work item (or top-level items when parent_id is empty) within a project — the sequence chain order. Provide project_id, an optional parent_id, and child_ids in the new order. Only this reorders a sequence; display sort never mutates it.",
			Mutating:    true,
			Fn:          toolReorderWorkItems,
			Properties: map[string]PropertySchema{
				"project_id": {Type: "string", Description: "Project ID"},
				"parent_id":  {Type: "string", Description: "Parent work item ID (empty = top level)"},
				"child_ids": {Type: "array", Description: "Direct child work item IDs in the new order",
					Items: &PropertySchema{Type: "string", Description: "One element."}},
			},
			Required: []string{"project_id", "child_ids"},
		},
		{
			Name:        "control_sequence",
			Description: "Drive a sequence parent manually (a work item that has children IS a sequence run). Provide id and action: start (re-fires the chain from child #1 — destructive, wipes prior child successes), resume (continues from the first non-succeeded child, keeps state; enabled when halted/failed or parked/pending), or stop (parks the chain: parent → pending and clears the scheduled start, so children can be run standalone; an in-flight child finishes naturally).",
			Mutating:    true,
			Fn:          toolControlSequence,
			Properties: map[string]PropertySchema{
				"id":     {Type: "string", Description: "Work item ID (the sequence parent)"},
				"action": {Type: "string", Description: "start, resume, or stop"},
			},
			Required: []string{"id", "action"},
		},
		{
			Name:        "delete_work_item",
			Description: "Soft-delete a work item by ID (status → cancelled). This is reversible via update_work_item. For an IRREVERSIBLE removal of the row itself, use hard_delete_work_item.",
			Mutating:    true,
			Fn:          toolDeleteWorkItem,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Work item ID"}},
			Required:    []string{"id"},
		},
		{
			// THE HARD DELETE the operator asked for.
			Name: "hard_delete_work_item",
			Description: "PERMANENTLY remove a work item and its dependencies. IRREVERSIBLE — the row is gone, " +
				"not cancelled, and cannot be restored. Refused for an item with children (delete them first) " +
				"and for an idea (dismiss it instead). Use this to clean up work an agent created for one job; " +
				"use delete_work_item to cancel something an operator may want back.",
			Mutating:   true,
			Fn:         toolHardDeleteWorkItem,
			Properties: map[string]PropertySchema{"id": {Type: "string", Description: "Work item ID"}},
			Required:   []string{"id"},
		},
		{
			Name:        "archive_work_item",
			Description: "Archive a terminal work item (succeeded/failed/cancelled/skipped) by ID — hides it from every normal work-item view (board/tree/list/sequence/workflows/counts). Only allowed from a terminal state and blocked when the item has children (archive the children first). Reversible via restore_work_item.",
			Mutating:    true,
			Fn:          toolArchiveWorkItem,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Work item ID"}},
			Required:    []string{"id"},
		},
		{
			Name:        "restore_work_item",
			Description: "Restore an archived work item by ID back to the active views, with the terminal status it was archived from. Reverses archive_work_item.",
			Mutating:    true,
			Fn:          toolRestoreWorkItem,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Work item ID"}},
			Required:    []string{"id"},
		},

		// --- Workers ---
		{
			Name:        "list_workers",
			Description: "List all workers for the current tenant. Ephemeral (Quick Work) workers are EXCLUDED by default: they are machine-managed transients, and listing one puts it in front of the operator. Set include_ephemeral=true only to inspect workers you created in ephemeral mode.",
			Mutating:    false,
			Fn:          toolListWorkers,
			Properties: map[string]PropertySchema{
				"include_ephemeral": {Type: "boolean", Description: "Include machine-managed ephemeral (Quick Work) workers. Default false — they are hidden from every human view."},
			},
		},
		{
			Name:        "get_worker",
			Description: "Get a single worker by ID, including its latest version details.",
			Mutating:    false,
			Fn:          toolGetWorker,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Worker ID"}},
			Required:    []string{"id"},
		},
		{
			Name:        "create_worker",
			Description: "Create a new worker AND its first draft version (v1) in one transaction — the version persists model_ref and the prompt fields, so the worker is immediately editable and publishable from the UI. Returns the worker row plus version and version_id. An EPHEMERAL worker is machine-managed and transient (Quick Work mode): hidden from every human view and meant to be removed with delete_worker when the job ends. Pin it to the same model_ref as the agent creating it.",
			Mutating:    true,
			Fn:          toolCreateWorker,
			Properties: map[string]PropertySchema{
				"name":          {Type: "string", Description: "Worker name"},
				"purpose":       {Type: "string", Description: "Worker purpose"},
				"model_ref":     {Type: "string", Description: "Model reference (adapter/provider/model, e.g. opencode/opencode-go/deepseek-v4-flash, or the legacy provider/model e.g. opencode-go/deepseek-v4-flash). Segment 1 selects and routes the per-worker adapter: fresh selections default to the orchicon adapter (e.g. orchicon/commandcode/deepseek/deepseek-v4-flash); legacy 2-segment refs (provider/model) infer and keep dispatching to opencode — existing workers are never repointed. The ref's adapter segment is the single source of truth for dispatch; there is no separate runtime_ref."},
				"description":   {Type: "string", Description: "Optional human-readable description"},
				"version_note":  {Type: "string", Description: "Optional note describing draft version 1"},
				"role":          {Type: "string", Description: "Optional role section for the composed system prompt"},
				"skills":        {Type: "string", Description: "Optional skills section for the composed system prompt"},
				"behavior":      {Type: "string", Description: "Optional behavior section for the composed system prompt"},
				"agents_md":     {Type: "string", Description: "Optional AGENTS.md section for the composed system prompt"},
				"system_prompt": {Type: "string", Description: "Raw system prompt (used only when no role/skills/behavior/agents_md is provided)"},
				"ephemeral":     {Type: "boolean", Description: "Mark the worker machine-managed and transient (Quick Work): hidden from every human view and meant to be removed with delete_worker when the job ends. Default false."},
			},
			Required: []string{"name"},
		},
		{
			Name:        "update_worker",
			Description: "Update a worker's header fields (name, description, purpose). Writes a worker.updated audit entry.",
			Mutating:    true,
			Fn:          toolUpdateWorker,
			Properties: map[string]PropertySchema{
				"id":          {Type: "string", Description: "Worker ID"},
				"name":        {Type: "string", Description: "New name"},
				"description": {Type: "string", Description: "New description"},
				"purpose":     {Type: "string", Description: "New purpose"},
			},
			Required: []string{"id"},
		},
		{
			Name:        "delete_worker",
			Description: "Delete a worker by ID and all of its versions. This is irreversible.",
			Mutating:    true,
			Fn:          toolDeleteWorker,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Worker ID"}},
			Required:    []string{"id"},
		},
		{
			Name:        "list_worker_versions",
			Description: "List all versions of a worker by worker_id, with their status (draft/published/deprecated).",
			Mutating:    false,
			Fn:          toolListWorkerVersions,
			Properties:  map[string]PropertySchema{"worker_id": {Type: "string", Description: "Worker ID"}},
			Required:    []string{"worker_id"},
		},
		{
			Name:        "publish_worker_version",
			Description: "Publish a draft worker version, making it immutable and dispatchable. Provide worker_id and the version number.",
			Mutating:    true,
			Fn:          toolPublishWorkerVersion,
			Properties:  map[string]PropertySchema{"worker_id": {Type: "string", Description: "Worker ID"}, "version": {Type: "number", Description: "Version number to publish"}},
			Required:    []string{"worker_id", "version"},
		},
		{
			Name:        "deprecate_worker_version",
			Description: "Deprecate a published worker version. Provide worker_id and the version number.",
			Mutating:    true,
			Fn:          toolDeprecateWorkerVersion,
			Properties:  map[string]PropertySchema{"worker_id": {Type: "string", Description: "Worker ID"}, "version": {Type: "number", Description: "Version number to deprecate"}},
			Required:    []string{"worker_id", "version"},
		},
		{
			Name:        "set_active_worker_version",
			Description: "Set the active (default) version of a worker. Provide worker_id and a published version number.",
			Mutating:    true,
			Fn:          toolSetActiveWorkerVersion,
			Properties:  map[string]PropertySchema{"worker_id": {Type: "string", Description: "Worker ID"}, "version": {Type: "number", Description: "Published version number to make active"}},
			Required:    []string{"worker_id", "version"},
		},

		// --- Workflows ---
		{
			Name:        "list_workflows",
			Description: "List all workflows for the current tenant. Ephemeral (Quick Work) workflows are EXCLUDED by default: they are machine-managed transients, and listing one puts it in front of the operator. Set include_ephemeral=true only to inspect workflows you created in ephemeral mode.",
			Mutating:    false,
			Fn:          toolListWorkflows,
			Properties: map[string]PropertySchema{
				"include_ephemeral": {Type: "boolean", Description: "Include machine-managed ephemeral (Quick Work) workflows. Default false — they are hidden from every human view."},
			},
		},
		{
			Name:        "get_workflow",
			Description: "Get a single workflow by ID.",
			Mutating:    false,
			Fn:          toolGetWorkflow,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Workflow ID"}},
			Required:    []string{"id"},
		},
		{
			Name:        "get_workflow_version",
			Description: "Get a single workflow version by workflow_id and optional version number (defaults to the latest published). Returns the steps JSON array verbatim — use it to adopt a UI-built workflow configuration as the seed template (bake the steps into internal/db/seed_workflows.go).",
			Mutating:    false,
			Fn:          toolGetWorkflowVersion,
			Properties: map[string]PropertySchema{
				"workflow_id": {Type: "string", Description: "Workflow ID"},
				"version":     {Type: "number", Description: "Optional version number (defaults to latest published)"},
			},
			Required: []string{"workflow_id"},
		},
		{
			Name:        "create_workflow",
			Description: "Create a new workflow AND its first draft version (v1) in one transaction, seeding steps when provided — the workflow is immediately editable and publishable from the UI. Type defaults to template (no project_id) or one_shot (with project_id). description seeds the version-1 note when version_note is empty. Returns the workflow row plus version and version_id. An EPHEMERAL workflow is machine-managed and transient (Quick Work mode): hidden from every human view and meant to be removed with delete_workflow when the job ends.",
			Mutating:    true,
			Fn:          toolCreateWorkflow,
			Properties: map[string]PropertySchema{
				"name": {Type: "string", Description: "Workflow name"},
				"steps": {Type: "array", Description: "Optional JSON array of step objects ({id, name, kind, ref, worker_version, depends_on, config, position_x, position_y}) seeded as draft version 1",
					Items: &PropertySchema{Type: "object", Description: "One step object."}},
				"description":  {Type: "string", Description: "Optional description; stored as the draft version-1 version_note when version_note is empty"},
				"version_note": {Type: "string", Description: "Optional note describing draft version 1"},
				"type":         {Type: "string", Description: "Optional workflow type: one_shot or template"},
				"git_strategy": {Type: "string", Description: "Optional git strategy: local, pr, or none"},
				"inputs":       {Type: "object", Description: "Optional JSON object of run inputs"},
				"outputs":      {Type: "object", Description: "Optional JSON object of run outputs"},
				"project_id":   {Type: "string", Description: "Optional project ID for a project-scoped one_shot workflow (project must be active)"},
				"ephemeral":    {Type: "boolean", Description: "Mark the workflow machine-managed and transient (Quick Work): hidden from every human view and meant to be removed with delete_workflow when the job ends. Default false."},
			},
			Required: []string{"name"},
		},
		{
			Name:        "delete_workflow",
			Description: "PERMANENTLY delete a workflow by ID, together with ALL of its run history: its runs, its step runs, its versions and its edit locks. This is IRREVERSIBLE and the deleted rows CANNOT BE RESTORED. Use it to clean up an ephemeral (Quick Work) workflow when its job ends — cancelling is not available for workflows, so this is the only removal. Guarded: a NON-ephemeral workflow that has RUNS is refused unless confirm_delete_runs=true, because the agent cannot see how much history it is about to destroy.",
			Mutating:    true,
			Fn:          toolDeleteWorkflow,
			Properties: map[string]PropertySchema{
				"id":                  {Type: "string", Description: "Workflow ID"},
				"confirm_delete_runs": {Type: "boolean", Description: "Required to delete a non-ephemeral workflow that has run history. Ignored for ephemeral (Quick Work) workflows."},
			},
			Required: []string{"id"},
		},

		{
			Name:        "publish_workflow_version",
			Description: "Publish a draft workflow version, making it immutable and RUNNABLE. Provide workflow_id and optionally the version number (defaults to the latest draft). A workflow created by create_workflow starts as a DRAFT and cannot be bound or run until it is published — publish it before creating the work item that uses it.",
			Mutating:    true,
			Fn:          toolPublishWorkflowVersion,
			Properties: map[string]PropertySchema{
				"workflow_id": {Type: "string", Description: "Workflow ID"},
				"version":     {Type: "number", Description: "Optional version number to publish (defaults to the latest draft)"},
			},
			Required: []string{"workflow_id"},
		},

		// --- Workflow Runs ---
		{
			Name:        "list_workflow_runs",
			Description: "List workflow runs, optionally filtered by workflow_id, project_id, work_item_id, or status. Returns a bounded, compact list ({count, truncated, note, items}) — pass next_page_token to page through the rest, or get_workflow_run for full detail.",
			Mutating:    false,
			Fn:          toolListWorkflowRuns,
			Properties:  map[string]PropertySchema{"workflow_id": {Type: "string", Description: "Optional workflow ID filter"}, "project_id": {Type: "string", Description: "Optional project ID filter"}, "work_item_id": {Type: "string", Description: "Optional work item ID filter"}, "status": {Type: "string", Description: "Optional status filter"}, "sort_by": {Type: "string", Description: "Optional sort field: id or started_at"}, "sort_order": {Type: "string", Description: "Optional sort order: asc or desc"}, "page_token": {Type: "string", Description: "Cursor for the next page — pass the previous response's next_page_token (default: first page)"}},
		},
		{
			Name:        "get_workflow_run",
			Description: "Get a single workflow run by ID, including its current step and status.",
			Mutating:    false,
			Fn:          toolGetWorkflowRun,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Workflow run ID"}},
			Required:    []string{"id"},
		},
		{
			Name:        "force_progress_workflow_run",
			Description: "Force a stuck running workflow run past its current in-flight step run(s), regardless of their previous status. Use when a run is wedged 'running' even though the worker execution succeeded (e.g. a reconcile error on a later step rolled back an upstream step's terminal mark). Marks active step runs succeeded and lets the reconciler advance the DAG.",
			Mutating:    true,
			Fn:          toolForceProgressWorkflowRun,
			Properties:  map[string]PropertySchema{"run_id": {Type: "string", Description: "Workflow run ID to force-progress"}},
			Required:    []string{"run_id"},
		},
		{
			Name:        "retry_failed_workflow_run",
			Description: "Resume a FAILED workflow run in place: reset the run back to pending, re-arm the failed/skipped/blocked step runs for re-dispatch, and flip the bound work item back to running. Steps that already succeeded are kept — the DAG resumes from where it left off. Only works on a failed run.",
			Mutating:    true,
			Fn:          toolRetryFailedWorkflowRun,
			Properties:  map[string]PropertySchema{"run_id": {Type: "string", Description: "Workflow run ID of the failed run to retry"}},
			Required:    []string{"run_id"},
		},

		// --- Executions ---
		{
			Name:        "list_executions",
			Description: "List executions, optionally filtered by project, status, or workflow run. Returns a bounded, compact list ({count, truncated, note, items}) — pass next_page_token to page through the rest, or get_execution for full detail.",
			Mutating:    false,
			Fn:          toolListExecutions,
			Properties:  map[string]PropertySchema{"project_id": {Type: "string", Description: "Optional project ID filter"}, "status": {Type: "string", Description: "Optional status filter"}, "task_id": {Type: "string", Description: "Optional work item ID filter"}, "page_token": {Type: "string", Description: "Cursor for the next page — pass the previous response's next_page_token (default: first page)"}},
		},
		{
			Name:        "get_execution",
			Description: "Get a single execution by ID, including conversation, output, and error details.",
			Mutating:    false,
			Fn:          toolGetExecution,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Execution ID"}},
			Required:    []string{"id"},
		},
		{
			Name:        "cancel_execution",
			Description: "Cancel a running execution by ID. Provide a reason.",
			Mutating:    true,
			Fn:          toolCancelExecution,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Execution ID"}, "reason": {Type: "string", Description: "Reason for cancellation"}},
			Required:    []string{"id", "reason"},
		},

		// --- Telemetry / Diagnostics ---
		{
			Name:        "diagnose_failure",
			Description: "Diagnose why a workflow or execution failed. Provide the execution ID or workflow run ID to get failure analysis.",
			Mutating:    false,
			Fn:          toolDiagnoseFailure,
			Properties:  map[string]PropertySchema{"execution_id": {Type: "string", Description: "Execution ID to diagnose"}, "workflow_run_id": {Type: "string", Description: "Workflow run ID to diagnose"}},
		},
		{
			Name: "get_usage",
			Description: "Get token usage and cost data. SCOPE IT TO WHAT YOU ARE ASKING ABOUT — pass execution_id for a per-execution figure " +
				"(this is SUM(total_tokens) over that execution's rows, the same number the executions page shows), task_id for a work item, " +
				"workflow_run_id is NOT a filter here so scope by execution_id or task_id, or session_id for one Ask conversation. " +
				"Returns {count, truncated, note, items, summary}: `items` is a bounded page of individual turn records, and `summary` " +
				"carries the total_tokens / cost_usd / record_count over the WHOLE scope (not just the page) plus the scope that was applied. " +
				"An empty items list with a non-zero summary means the scope matched but paging started past it; an empty result with " +
				"record_count 0 means nothing matched THAT scope.",
			Mutating: false,
			Fn:       toolGetUsage,
			Properties: map[string]PropertySchema{
				"project_id":   {Type: "string", Description: "Optional project ID filter"},
				"task_id":      {Type: "string", Description: "Optional work item ID filter"},
				"execution_id": {Type: "string", Description: "Optional execution ID filter — use this for per-execution token/cost totals"},
				"session_id":   {Type: "string", Description: "Optional Ask Orchicon conversation ID filter"},
				"provider":     {Type: "string", Description: "Optional provider filter"},
				"model":        {Type: "string", Description: "Optional model filter"},
				"start_time":   {Type: "string", Description: "Optional RFC3339 lower bound on occurred_at"},
				"end_time":     {Type: "string", Description: "Optional RFC3339 upper bound on occurred_at"},
				"page_token":   {Type: "string", Description: "Cursor for the next page — pass the previous response's next_page_token (default: first page)"},
			},
		},

		// --- Policies ---
		{
			Name:        "list_policies",
			Description: "List all policies for the current tenant, optionally filtered by status.",
			Mutating:    false,
			Fn:          toolListPolicies,
			Properties:  map[string]PropertySchema{"status": {Type: "string", Description: "Optional status filter (draft/published)"}},
		},
		{
			Name:        "get_policy",
			Description: "Get a single policy by ID.",
			Mutating:    false,
			Fn:          toolGetPolicy,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Policy ID"}},
			Required:    []string{"id"},
		},

		// --- Recoveries ---
		{
			Name:        "list_recoveries",
			Description: "List recovery executions, optionally filtered by project or status. Returns a bounded, compact list ({count, truncated, note, items}) — pass next_page_token to page through the rest.",
			Mutating:    false,
			Fn:          toolListRecoveries,
			Properties:  map[string]PropertySchema{"project_id": {Type: "string", Description: "Optional project ID filter"}, "status": {Type: "string", Description: "Optional status filter"}, "page_token": {Type: "string", Description: "Cursor for the next page — pass the previous response's next_page_token (default: first page)"}},
		},

		// --- Categories ---
		{
			Name:        "list_categories",
			Description: "List categories for a target type (worker|workflow|conversation) with assignments. Each target_type has its own independent set.",
			Mutating:    false,
			Fn:          toolListCategories,
			Properties:  map[string]PropertySchema{"target_type": {Type: "string", Description: "Target type: worker, workflow, or conversation"}},
			Required:    []string{"target_type"},
		},
		{
			Name:        "create_category",
			Description: "Create a category for a target type (worker|workflow|conversation). Target type is required and immutable.",
			Mutating:    true,
			Fn:          toolCreateCategory,
			Properties:  map[string]PropertySchema{"target_type": {Type: "string", Description: "Target type"}, "name": {Type: "string", Description: "Category name (1-64 chars)"}, "description": {Type: "string", Description: "Optional description (max 256)"}},
			Required:    []string{"target_type", "name"},
		},
		{
			Name:        "update_category",
			Description: "Update a category name/description. Target type is immutable.",
			Mutating:    true,
			Fn:          toolUpdateCategory,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Category ID"}, "name": {Type: "string", Description: "New name"}, "description": {Type: "string", Description: "New description"}},
			Required:    []string{"id"},
		},
		{
			Name:        "delete_category",
			Description: "Delete a category. Assignments are removed (items move to Uncategorized).",
			Mutating:    true,
			Fn:          toolDeleteCategory,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Category ID"}},
			Required:    []string{"id"},
		},
		{
			Name:        "assign_to_category",
			Description: "Assign an entity to a category. Validates target_type matches the category.",
			Mutating:    true,
			Fn:          toolAssignToCategory,
			Properties:  map[string]PropertySchema{"category_id": {Type: "string", Description: "Category ID"}, "entity_id": {Type: "string", Description: "Entity ID"}, "target_type": {Type: "string", Description: "Target type"}},
			Required:    []string{"category_id", "entity_id", "target_type"},
		},
		{
			Name:        "unassign_from_category",
			Description: "Remove an entity from its category (move to Uncategorized).",
			Mutating:    true,
			Fn:          toolUnassignFromCategory,
			Properties:  map[string]PropertySchema{"entity_id": {Type: "string", Description: "Entity ID"}, "target_type": {Type: "string", Description: "Target type"}},
			Required:    []string{"entity_id", "target_type"},
		},
		{
			Name:        "reorder_categories",
			Description: "Reorder categories within a target_type set. ordered_ids must be a permutation of existing ids.",
			Mutating:    true,
			Fn:          toolReorderCategories,
			Properties: map[string]PropertySchema{"target_type": {Type: "string", Description: "Target type"}, "ordered_ids": {Type: "array", Description: "Category IDs in new order",
				Items: &PropertySchema{Type: "string", Description: "One element."}}},
			Required: []string{"target_type", "ordered_ids"},
		},
		// --- Runtime Images ---
		{
			Name:        "list_runtime_images",
			Description: "List all runtime images for the current tenant (container images workers run in).",
			Mutating:    false,
			Fn:          toolListRuntimeImages,
		},
		{
			Name:        "get_runtime_image",
			Description: "Get a single runtime image by ID, including its build status and spec.",
			Mutating:    false,
			Fn:          toolGetRuntimeImage,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Runtime image ID"}},
			Required:    []string{"id"},
		},
		{
			Name:        "create_runtime_image",
			Description: "Create a new runtime image spec (draft status) with a name, slug, and optional apt packages + toolchain lines. The image is built later via the UI. Accepts optional env (JSON object string) and dockerfile_override.",
			Mutating:    true,
			Fn:          toolCreateRuntimeImage,
			Properties: map[string]PropertySchema{"name": {Type: "string", Description: "Image name"}, "slug": {Type: "string", Description: "Image slug (lowercase words with hyphens)"}, "description": {Type: "string", Description: "Optional description"}, "apt_packages": {Type: "array", Description: "Optional list of apt package names",
				Items: &PropertySchema{Type: "string", Description: "One element."}}, "toolchains": {Type: "array", Description: "Optional toolchain install lines (pip/npm/mise/curl)",
				Items: &PropertySchema{Type: "string", Description: "One element."}}, "env": {Type: "string", Description: "Optional env as JSON object string (e.g. \"{\\\"PLAYWRIGHT_BROWSERS_PATH\\\":\\\"/ms-playwright\\\"}\")"}, "dockerfile_override": {Type: "string", Description: "Optional raw Dockerfile text (empty = generate from structured fields)"}, "tag": {Type: "string", Description: "Optional tag; defaults to \"<slug>:latest\""}},
			Required: []string{"name", "slug"},
		},
		{
			Name:        "update_runtime_image",
			Description: "Update a runtime image spec (draft/failed; ready reverts to draft). Requires id + version (optimistic concurrency). Optionally updates name, slug, description, apt_packages, toolchains, env (JSON object string), dockerfile_override, tag.",
			Mutating:    true,
			Fn:          toolUpdateRuntimeImage,
			Properties: map[string]PropertySchema{"id": {Type: "string", Description: "Runtime image ID"}, "version": {Type: "number", Description: "Current spec version (optimistic concurrency)"}, "name": {Type: "string", Description: "New name"}, "slug": {Type: "string", Description: "New slug"}, "description": {Type: "string", Description: "New description"}, "apt_packages": {Type: "array", Description: "New apt packages",
				Items: &PropertySchema{Type: "string", Description: "One element."}}, "toolchains": {Type: "array", Description: "New toolchain lines",
				Items: &PropertySchema{Type: "string", Description: "One element."}}, "env": {Type: "string", Description: "New env as JSON object string"}, "dockerfile_override": {Type: "string", Description: "New Dockerfile override"}, "tag": {Type: "string", Description: "New tag"}},
			Required: []string{"id", "version"},
		},
		{
			Name:        "build_runtime_image",
			Description: "Build a runtime image via the runtime daemon (docker build). Requires id + version (optimistic concurrency). Streams build logs and returns final status/tag/error/skipped plus aggregated logs. Skipped true when spec is already built.",
			Mutating:    true,
			Fn:          toolBuildRuntimeImage,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Runtime image ID"}, "version": {Type: "number", Description: "Current spec version (optimistic concurrency)"}},
			Required:    []string{"id", "version"},
		},
		{
			Name:        "delete_runtime_image",
			Description: "Delete a runtime image by ID and its local Docker image. This is irreversible.",
			Mutating:    true,
			Fn:          toolDeleteRuntimeImage,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "Runtime image ID"}},
			Required:    []string{"id"},
		},

		// --- Secrets ---
		{
			Name:        "list_secrets",
			Description: "List tenant secrets (encrypted at rest; values never returned).",
			Mutating:    false,
			Fn: func(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
				return toolListSecrets(ctx, pool, secretsKEK, args)
			},
		},
		{
			Name:        "create_secret",
			Description: "Create a tenant secret (AES-256-GCM encrypted at rest). Name must match ^[A-Z][A-Z0-9_]+$.",
			Mutating:    true,
			Fn: func(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
				return toolCreateSecret(ctx, pool, secretsKEK, args)
			},
			Properties: map[string]PropertySchema{"name": {Type: "string", Description: "Secret name (e.g. TAVILY_API_KEY)"}, "value": {Type: "string", Description: "Secret value (plaintext, encrypted at rest)"}, "description": {Type: "string", Description: "Optional description"}},
			Required:   []string{"name", "value"},
		},
		{
			Name:        "update_secret",
			Description: "Update a tenant secret value or description.",
			Mutating:    true,
			Fn: func(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
				return toolUpdateSecret(ctx, pool, secretsKEK, args)
			},
			Properties: map[string]PropertySchema{"id": {Type: "string", Description: "Secret ID"}, "value": {Type: "string", Description: "New secret value"}, "description": {Type: "string", Description: "New description"}},
			Required:   []string{"id"},
		},
		{
			Name:        "delete_secret",
			Description: "Delete a tenant secret by ID.",
			Mutating:    true,
			Fn: func(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
				return toolDeleteSecret(ctx, pool, secretsKEK, args)
			},
			Properties: map[string]PropertySchema{"id": {Type: "string", Description: "Secret ID"}},
			Required:   []string{"id"},
		},

		// --- Settings ---
		{
			Name:        "get_settings",
			Description: "Get the current tenant settings (default models, stall parameters, Antigravity auth method + ToS notice). antigravity_tos_notice is read-only text to show wherever oauth-personal is selected.",
			Mutating:    false,
			Fn:          toolGetSettings,
		},
		{
			Name:        "update_settings",
			Description: "Update tenant settings (default models, stall parameters, nudge, execution budget, context hygiene, reaper). All fields are optional — omitted fields are left unchanged. For nullable stall/cap fields, 0 DISABLES the check and passing the field name in clear_fields resets it to NULL (built-in default).",
			Mutating:    true,
			Fn:          toolUpdateSettings,
			Properties: map[string]PropertySchema{
				"default_worker_model":                {Type: "string", Description: "Default model for workers"},
				"default_ask_orchicon_model":          {Type: "string", Description: "Default model for Ask Orchicon"},
				"stall_no_progress_window_seconds":    {Type: "number", Description: "Seconds without token progress before a session is considered stalled (omit = leave unchanged; 0 = disabled; built-in default = 600)"},
				"stall_no_file_diff_window_seconds":   {Type: "number", Description: "Seconds without file modifications before an advisory liveness probe is sent (omit = leave unchanged; 0 = disabled; built-in default = 1500)"},
				"stall_text_loop_window_seconds":      {Type: "number", Description: "Seconds window for text-loop detection (omit = leave unchanged; 0 = disabled; built-in default = 600)"},
				"stall_repetition_count":              {Type: "number", Description: "Same tool-call signature repeated this many times within the repetition window before aborting (omit = leave unchanged; 0 = disabled; built-in default = 15)"},
				"stall_repetition_window_seconds":     {Type: "number", Description: "Seconds window for repetition detection (omit = leave unchanged; 0 = disabled; built-in default = 300)"},
				"stall_nudge_max":                     {Type: "number", Description: "Max liveness probes sent before an advisory stall escalates to fatal (omit = leave unchanged; 0 = disabled; built-in default = 4)"},
				"stall_nudge_reply_window_seconds":    {Type: "number", Description: "Seconds a probe is awaited before the execution is considered unresponsive (omit = leave unchanged; 0 = disabled; built-in default = 300)"},
				"stall_nudge_cooldown_seconds":        {Type: "number", Description: "Seconds between consecutive probes (omit = leave unchanged; 0 = disabled; built-in default = 60)"},
				"stall_tool_hang_seconds":             {Type: "number", Description: "Seconds a tool call with no events is allowed before tool-hang handling triggers (omit = leave unchanged; 0 = disabled; built-in default = 900)"},
				"stall_ask_no_tool_window_seconds":    {Type: "number", Description: "Ask Orchicon chat turns: seconds of total silence (no tool open) before the stall monitor nudges the model and then aborts (omit = leave unchanged, 0 = disable, clear_fields = built-in default 300s)."},
				"stall_ask_tool_wedge_seconds":        {Type: "number", Description: "Ask Orchicon chat turns: seconds a tool call may stay open with no events before the session is recycled as wedged (omit = leave unchanged, 0 = disable, clear_fields = built-in default 120s)."},
				"max_tool_output_bytes":               {Type: "number", Description: "Per-tool-result cap in BYTES. How much of one tool's output stays in model context — oversized output is truncated head+tail and offloaded to .orchicon/outputs/<execution>/. Omit = leave unchanged; clear_fields resets to built-in default 131072 (128 KiB)."},
				"context_editing_keep_tool_calls":     {Type: "number", Description: "Context editing: keep the newest N tool results verbatim and stub older ones (new tenants default to 20; omit = leave unchanged; 0 or clear_fields = off)."},
				"context_editing_trigger_tokens":      {Type: "number", Description: "Context editing: prompt size (input + cache-read tokens) that triggers clearing a batch of older tool results (omit = leave unchanged; 0 or clear_fields = off / per-round clearing)."},
				"context_editing_clear_at_least_tokens": {Type: "number", Description: "Context editing: minimum tokens a batch clear must free before any stub is written (omit = leave unchanged; 0 or clear_fields = no floor)."},
				"context_editing_exclude_tools":       {Type: "array", Description: "Context editing: tool names whose results are never stubbed (omit = leave unchanged; [] = exclude nothing; clear_fields = built-in default memory tools).", Items: &PropertySchema{Type: "string", Description: "Tool name to exclude from stubbing."}},
				"clear_fields":                        {Type: "array", Description: "Optional list of nullable field names (snake_case, e.g. 'stall_tool_hang_seconds') to reset back to NULL (built-in default).", Items: &PropertySchema{Type: "string", Description: "Snake-case field name to clear to NULL."}},
				"default_budget_overrides":            {Type: "string", Description: "JSON object of default execution-budget gates. An OMITTED gate means NO LIMIT — there are no built-in ceilings, so each one exists only because an operator set it. Example: {\"cost_usd\":10,\"wall_clock_seconds\":7200,\"compact_max_turns\":30}. Empty string = leave unchanged."},
				"execution_reap_grace_seconds":        {Type: "number", Description: "Liveness reaper grace before a stuck running execution is reaped (0 = leave unchanged; built-in default = 60)"},
				"execution_reap_consecutive_failures": {Type: "number", Description: "Liveness probe failures before the reaper acts (0 = leave unchanged; built-in default = 3)"},
				"antigravity_auth_method":             {Type: "string", Description: "Antigravity (agy) ACP auth method: oauth-personal (default) | oauth-business | gemini-api-key | agent-platform. gemini-api-key is the only method that works inside a runtime container (it reads the tenant secret GEMINI_API_KEY; the personal credential lives in the host keyring). Empty = leave unchanged. In a container, oauth-personal is refused up front."},
				"antigravity_share_telemetry":         {Type: "boolean", Description: "Whether Google may receive agy usage telemetry (default false). Omitted = leave unchanged."},
			},
		},

		// --- MCP servers (adapter-settings MCP management) ---
		{
			Name:        "list_mcp_servers",
			Description: "List MCP server definitions, SCOPE-ADDRESSED (Settings → Adapters → MCP): pass project_id and/or conversation_id to list that owner's definitions (project ∪ conversation), or neither to list every definition in the tenant. Credentials never appear — env/header values are ${SECRET_NAME} references; has_secret_stored reports whether any required secret exists.",
			Mutating:    false,
			Fn:          toolListMCPServers,
			Properties: map[string]PropertySchema{
				"project_id":      {Type: "string", Description: "Optional scope: the project whose definitions to list"},
				"conversation_id": {Type: "string", Description: "Optional scope: the Ask conversation whose definitions to list"},
			},
		},
		{
			Name:        "get_mcp_server",
			Description: "Get a single MCP server entry by ID (Settings → Adapters → MCP). Credentials never appear — env/header values are ${SECRET_NAME} references.",
			Mutating:    false,
			Fn:          toolGetMCPServer,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "MCP server ID"}},
			Required:    []string{"id"},
		},
		{
			Name:        "create_mcp_server",
			Description: "Create an OWNER-SCOPED MCP server entry. Exactly one of project_id / conversation_id is required (the definition's owner; immutable after create). Transport is 'stdio' (command + args + env) or 'streamable-http' (url + headers). Catalog entries are one-click added via list_mcp_catalog + create_mcp_server with catalog_slug.",
			Mutating:    true,
			Fn:          toolCreateMCPServer,
			Properties: map[string]PropertySchema{
				"name":      {Type: "string", Description: "Entry name (immutable after create)"},
				"transport": {Type: "string", Description: "'stdio' or 'streamable-http' (default stdio)"},
				"command":   {Type: "string", Description: "stdio: executable"},
				"args": {Type: "array", Description: "stdio: argv array",
					Items: &PropertySchema{Type: "string", Description: "One element."}},
				"env":             {Type: "object", Description: "stdio: env map; values may be ${SECRET_NAME} references"},
				"url":             {Type: "string", Description: "streamable-http: endpoint URL"},
				"headers":         {Type: "object", Description: "streamable-http: headers; values may be ${SECRET_NAME} references"},
				"enabled":         {Type: "boolean", Description: "Enabled flag (default false)"},
				"catalog_slug":    {Type: "string", Description: "Registry provenance slug, e.g. 'github'"},
				"project_id":      {Type: "string", Description: "Owner: the project id (exactly one of project_id / conversation_id)"},
				"conversation_id": {Type: "string", Description: "Owner: the Ask conversation id (exactly one of project_id / conversation_id)"},
			},
			Required: []string{"name"},
		},
		{
			Name:        "update_mcp_server",
			Description: "Update an MCP server entry (name is immutable). Partial update: pass only the fields to change; env/headers merge unless replace_env/replace_headers is true.",
			Mutating:    true,
			Fn:          toolUpdateMCPServer,
			Properties: map[string]PropertySchema{
				"id":        {Type: "string", Description: "MCP server ID"},
				"transport": {Type: "string", Description: "'stdio' or 'streamable-http'"},
				"command":   {Type: "string", Description: "stdio: executable"},
				"args": {Type: "array", Description: "stdio: argv array",
					Items: &PropertySchema{Type: "string", Description: "One element."}},
				"replace_args":    {Type: "boolean", Description: "Replace args entirely (default merges nothing; args only replace when true)"},
				"env":             {Type: "object", Description: "stdio: env map; values may be ${SECRET_NAME}"},
				"replace_env":     {Type: "boolean", Description: "Replace env entirely instead of merging"},
				"url":             {Type: "string", Description: "streamable-http: endpoint URL"},
				"headers":         {Type: "object", Description: "streamable-http: headers"},
				"replace_headers": {Type: "boolean", Description: "Replace headers entirely instead of merging"},
				"enabled":         {Type: "boolean", Description: "Enabled flag"},
				"catalog_slug":    {Type: "string", Description: "Registry provenance slug"},
			},
			Required: []string{"id"},
		},
		{
			Name:        "delete_mcp_server",
			Description: "Delete an MCP server entry (an owner-scoped definition; deleting its owning project/conversation cascades to it). No reference guard: the owner IS the only reference.",
			Mutating:    true,
			Fn:          toolDeleteMCPServer,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "MCP server ID"}},
			Required:    []string{"id"},
		},
		{
			Name:        "install_mcp_server",
			Description: "Explicit-only auto-install for an MCP server entry (catalog entries with an installable command). Detects the runtime (npx/uvx/docker) on the host, runs the install, records the result on the entry. dry_run=true (or the ORCHICON_MCP_INSTALL_DRYRUN=1 env gate) resolves what WOULD run without executing or writing.",
			Mutating:    true,
			Fn:          toolInstallMCPServer,
			Properties:  map[string]PropertySchema{"id": {Type: "string", Description: "MCP server ID"}, "dry_run": {Type: "boolean", Description: "Resolve the install plan without executing (default false)"}},
			Required:    []string{"id"},
		},
		{
			Name:        "list_mcp_catalog",
			Description: "List the built-in curated registry of popular MCP servers (filesystem, github, gitlab, postgres, sqlite, fetch, playwright, sentry, slack, and more) with install specs (npx/uvx/docker/remote_url), default config, docs links, and required secrets. One-click add = read an entry, then create_mcp_server with catalog_slug.",
			Mutating:    false,
			Fn:          toolListMCPCatalog,
		},
		{
			Name:        "set_mcp_server_secret",
			Description: "Store a credential for an MCP server entry via the tenant secrets store (AES-256-GCM at rest, same pattern as provider tokens). The key must be a required secret or an existing env/header key of the entry. Values are never returned.",
			Mutating:    true,
			Fn: func(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
				return toolSetMCPServerSecret(ctx, pool, secretsKEK, args)
			},
			Properties: map[string]PropertySchema{"id": {Type: "string", Description: "MCP server ID"}, "name": {Type: "string", Description: "Env/header key or required secret name (e.g. GITHUB_PERSONAL_ACCESS_TOKEN)"}, "value": {Type: "string", Description: "Secret value (plaintext, encrypted at rest)"}},
			Required:   []string{"id", "name", "value"},
		},
		{
			Name:        "clear_mcp_server_secret",
			Description: "Delete a stored credential for an MCP server entry from the tenant secrets store.",
			Mutating:    true,
			Fn: func(ctx context.Context, pool *db.Pool, args json.RawMessage) (json.RawMessage, error) {
				return toolClearMCPServerSecret(ctx, pool, secretsKEK, args)
			},
			Properties: map[string]PropertySchema{"id": {Type: "string", Description: "MCP server ID"}, "name": {Type: "string", Description: "Env/header key or required secret name"}},
			Required:   []string{"id", "name"},
		},
		// --- Audit ---
		{
			Name:        "list_audit_events",
			Description: "List audit events for the current tenant — the actor-based 'who did what' trail (action, actor, auth method, target, before/after, trace id). Optional filters: action, actor_id, target_type, target_id, start_time, end_time. Returns a bounded, compact list — pass next_page_token to page through the rest. Read-only.",
			Mutating:    false,
			Fn:          toolListAuditEvents,
			Properties: map[string]PropertySchema{
				"action":      {Type: "string", Description: "Optional exact action filter (e.g. work_item.created)"},
				"actor_id":    {Type: "string", Description: "Optional actor identity ID filter"},
				"target_type": {Type: "string", Description: "Optional target type filter (e.g. work_item)"},
				"target_id":   {Type: "string", Description: "Optional target ID filter"},
				"start_time":  {Type: "string", Description: "Optional RFC3339 inclusive lower bound on occurred_at (e.g. 2026-08-15T12:00:00Z)"},
				"end_time":    {Type: "string", Description: "Optional RFC3339 exclusive upper bound on occurred_at (e.g. 2026-08-15T13:00:00Z)"},
				"page_size":   {Type: "number", Description: "Optional page size (max 1000, default 100)"},
				"page_token":  {Type: "string", Description: "Cursor for the next page — pass the previous response's next_page_token (default: first page)"},
			},
		},
	}
}

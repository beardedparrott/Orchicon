package orchicon

// Native prompt assembly: the composite prompt built by the
// scheduler (stable prefix + worker identity + task/AC + project &
// work-item context + instructions) is consumed VERBATIM as the cached
// static prefix. The native layer adds only a thin authoritative block
// (≤ 2 KiB, four topics) and a mutable zone that NEVER precedes the
// cache breakpoint:
//
//	[STATIC PREFIX: composite + NativeStaticLayer + env facts]  Cache:true
//	→ cache breakpoint
//	[MUTABLE ZONE: memory notes + latest todo digest]            Cache:false
//	→ [APPEND-ONLY HISTORY] (TurnRequest.Messages)
//
// Anthropic gets an explicit cache_control breakpoint on the flagged
// blocks only (see buildAnthropicRequest); OpenAI-compatible providers
// get byte-stable prefix ordering, which yields implicit prefix caching.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
)

// NativeStaticLayer is the thin authoritative native block appended to the composite prompt INSIDE
// the cached static prefix.
const NativeStaticLayer = `## Native Session Contract (Orchicon)

### Identity authority
You are an Orchicon worker executing one assigned work item inside a
native in-process session. Your role, task, and acceptance criteria are
in this prompt above — they are authoritative. There is no human on this
session; work autonomously to completion and report via the ORCHICON
WORKER SUMMARY contract given above.

### Tool discipline
Turn economy: every tool round-trip costs a turn and spends your
tool-call budget — 30 file operations as 30 single calls burns both,
batched they cost a handful. If you need 2+ files or 2+ searches, you
MUST use batch_read / batch_grep / batch_write so they ride ONE tool
call, not N calls over N turns (batch_read with ["a.go", "b.go"],
never two read calls).
Never re-read a file whose content is already in your context — every
extra call re-sends the whole conversation. Prefer one turn carrying
several calls over several turns of one call each.

### Todo & memory usage
Maintain the live todo list with todowrite (full replacement array) at
every turn boundary; todoread re-syncs it cheaply. Persist durable
facts, root causes, and decisions with the memory note tool
(orchicon_memory_note) so later steps inherit them; keep transient
scratch in-session only. The durable project memory tools are
memory_search (search first on unfamiliar work), memory_write (one
inheritable fact per entry), memory_read and memory_list (pull entries
back) — they survive per-execution isolation.`

// maxMemoryNotes bounds the session memory-note store (the mutable zone
// stays bounded; oldest notes are dropped past the cap).
const maxMemoryNotes = 64

// todoDigestArgs is the tolerant shape of a todowrite call's arguments:
// {"todos":[{"content":...,"status":...,"priority":...}]}.
type todoDigestArgs struct {
	Todos []struct {
		Content  string `json:"content"`
		Status   string `json:"status"`
		Priority any    `json:"priority"`
	} `json:"todos"`
}

// fingerprintPrefix is the sha256 (first 16 hex chars) of the static prefix bytes — logged on
// change so an operator can correlate a cache miss with a prefix edit.
func fingerprintPrefix(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// AssembleSystem returns the session's static system block for a turn request:
// composite + native layer + env facts (+ follow-up overlay when active), carrying the cache
// breakpoint. Mutable session state (memory digest, notes, todos) rides at the tail of
// AssembleMessages so the system message and all prior conversation turns stay byte-identical
// for prefix caching on every provider.
func (s *Session) AssembleSystem() []SystemBlock {
	static := s.identity.SystemPrompt + "\n\n" + NativeStaticLayer
	if s.envFacts != "" {
		static += "\n\n" + s.envFacts
	}
	// Follow-up mode (2026-09-09): the standing worker contract tells the model "there is no human;
	// work autonomously to completion".
	if s.followUp {
		static += "\n\n" + followUpSystemOverlay
	}
	return []SystemBlock{{Text: static, Cache: true}}
}

// AssembleMessages returns s.history with the mutable session state (memory digest, notes, todos)
// appended at the tail for this request only. s.history is never mutated, so prior turns stay
// byte-identical in the prefix cache as state updates.
func (s *Session) AssembleMessages() []Message {
	zone := s.renderMutableZone()
	if zone == "" {
		return s.history
	}
	out := make([]Message, len(s.history))
	copy(out, s.history)
	if n := len(out); n > 0 && out[n-1].Role == RoleUser {
		last := out[n-1]
		content := make([]Content, len(last.Content), len(last.Content)+1)
		copy(content, last.Content)
		text := zone
		if len(content) > 0 {
			text = "\n\n" + zone
		}
		content = append(content, Content{Text: &text})
		last.Content = content
		out[n-1] = last
		return out
	}
	return append(out, Message{Role: RoleUser, Content: []Content{{Text: &zone}}})
}

// followUpSystemOverlay is appended to the static system prefix in follow-up mode
// (ContinueSession).
const followUpSystemOverlay = `## Follow-up mode (this overrides the worker contract above)

The user is PRESENT on this session and is talking to you right now.
The ORCHICON WORKER SUMMARY and any "work to completion" instructions
above describe the PRIOR run — that run is finished and its summary is
history, not the current objective.

Answer the user's message and DO what it asks: if it names an action
(open a PR, run a command, write code), use your tools (bash / git / gh /
file tools) and actually perform it — do not just describe intent. Keep
your role knowledge from above; drop the autonomous "work to completion"
stance. When the user's request is fully handled, reply with what you
did (no ORCHICON WORKER SUMMARY needed — that gate is disabled in this
mode). If a request is ambiguous, ask a short clarifying question instead
of guessing.`

// renderMutableZone renders the after-breakpoint mutable block from live session state.
func (s *Session) renderMutableZone() string {
	notes := s.MemoryNotes()
	todos := s.TodosDigest()
	digest := s.memoryDigest()
	if len(notes) == 0 && todos == "" && digest == "" {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("## Session State (mutable — tail of prompt)\n")
	if digest != "" {
		// The durable-memory digest is capped (titles+tags only, <=1 KiB) and injected AFTER the cache
		// breakpoint — the static prefix bytes are untouched (D3 / prefix-stability contract).
		sb.WriteString("\n")
		sb.WriteString(digest)
	}
	if len(notes) > 0 {
		sb.WriteString("\n### Memory notes\n")
		for _, n := range notes {
			fmt.Fprintf(&sb, "- %s\n", n)
		}
	}
	if todos != "" {
		sb.WriteString("\n### Current todo list\n")
		sb.WriteString(todos)
	}
	return strings.TrimRight(sb.String(), "\n")
}

// TodosDigest renders the latest todowrite payload as a stable 1-line-per-item digest.
func (s *Session) TodosDigest() string {
	s.noteMu.Lock()
	raw := s.latestTodos
	s.noteMu.Unlock()
	if len(raw) == 0 {
		return ""
	}
	var d todoDigestArgs
	if err := json.Unmarshal(raw, &d); err != nil || d.Todos == nil {
		return ""
	}
	var sb strings.Builder
	for _, t := range d.Todos {
		prio := ""
		switch v := t.Priority.(type) {
		case float64:
			prio = fmt.Sprintf("%d", int64(v))
		case string:
			prio = v
		}
		if prio != "" {
			fmt.Fprintf(&sb, "- [%s] %s (priority %s)\n", t.Status, t.Content, prio)
		} else {
			fmt.Fprintf(&sb, "- [%s] %s\n", t.Status, t.Content)
		}
	}
	return sb.String()
}

// envFactsFields are the per-run manifest fields rendered into the
// environment-facts block (constant within a run).
type envFactsFields struct {
	ProjectDir   string
	WorktreePath string
	RuntimeImage string
	ModelRef     string
}

// envFactsBlock renders the per-run environment facts that are constant within a run (identical
// inputs → identical bytes, so they belong in the cached static prefix).
func envFactsBlock(manifestFields envFactsFields) string {
	image := manifestFields.RuntimeImage
	if image == "" {
		image = "base"
	}
	worktree := manifestFields.WorktreePath
	if worktree == "" {
		worktree = "none — working directly in the project directory"
	}
	return "### Environment facts\n\n" +
		"- OS/arch: " + runtime.GOOS + "/" + runtime.GOARCH + "\n" +
		"- Project directory: " + manifestFields.ProjectDir + "\n" +
		"- Worktree (working dir): " + worktree + "\n" +
		"- Runtime image: " + image + "\n" +
		"- Model: " + manifestFields.ModelRef
}

// memoryNoteToolDef is the native session's memory tool.
func memoryNoteToolDef() ToolDef {
	return ToolDef{
		Name:        "orchicon_memory_note",
		Description: "Persist one durable fact / root cause / decision into this session's memory notes (rendered into the session-state digest after the cache breakpoint, replayed on resume). For facts later steps must inherit — not transient scratch.",
		ParamsJSON:  `{"type":"object","properties":{"text":{"type":"string","description":"The note to persist (one fact, root cause, or decision)."}},"required":["text"]}`,
	}
}

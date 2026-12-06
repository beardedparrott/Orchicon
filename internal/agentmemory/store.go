// Package agentmemory is the durable cross-session agent-memory channel for native Orchicon worker
// sessions: a per-project SQLite FTS5 store at <project_dir>/.orchicon/memory.db.
package agentmemory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// maxBodyHintBytes caps how much of a body is stored when a caller passes
// an oversized body (defensive; the tool layer caps earlier).
const maxBodyHintBytes = 64 * 1024

// schema creates the FTS5 virtual table. Text columns (title, body, tags)
// are indexed; metadata columns are UNINDEXED (stored but not searchable).
const schema = `CREATE VIRTUAL TABLE IF NOT EXISTS memory_entries USING fts5(
  title,
  body,
  tags,
  created_at UNINDEXED,
  updated_at UNINDEXED,
  execution_id UNINDEXED,
  worker_id UNINDEXED,
  tenant_id UNINDEXED,
  project_dir UNINDEXED,
  tokenize = 'porter unicode61'
);`

// ErrNotFound is returned when a memory entry id does not exist (or is
// filtered out by the tenant/project isolation filters).
var ErrNotFound = errors.New("agentmemory: entry not found")

// Entry is one memory entry as returned by Read/Search/List.
type Entry struct {
	ID          int64
	Title       string
	Body        string
	Tags        []string
	Snippet     string // search only: highlighted body snippet
	CreatedAt   time.Time
	UpdatedAt   time.Time
	ExecutionID string
	WorkerID    string
}

// WriteInput describes a memory write (create or replace).
type WriteInput struct {
	TenantID    string
	ProjectDir  string
	ExecutionID string
	WorkerID    string
	Title       string
	Body        string
	Tags        []string
	// ID > 0 replaces the existing entry with that id (delete + re-insert).
	ID int64
}

// Store is one project's memory store (a single *sql.DB on the project's memory.db).
type Store struct {
	db *sql.DB
	mu sync.Mutex
}

// entryCols is the non-snippet SELECT column list shared by every query.
const entryCols = `rowid, title, body, tags, created_at, updated_at, execution_id, worker_id`

// Open opens (creating and migrating if needed) the memory DB at <projectDir>/.orchicon/memory.db.
func Open(projectDir string) (*Store, error) {
	// A RELATIVE projectDir IS REFUSED — see worktree.RunStateDir for the same rule and the measured
	// damage it prevents: a relative value resolves against the process's working directory.
	if !filepath.IsAbs(projectDir) {
		return nil, fmt.Errorf("agentmemory: refusing a relative project dir %q — the memory DB must have an absolute location, or it is created under whatever directory the process happens to have", projectDir)
	}
	dir := filepath.Join(projectDir, ".orchicon")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("agentmemory: mkdir %s: %w", dir, err)
	}
	path := filepath.Join(dir, "memory.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("agentmemory: open %s: %w", path, err)
	}
	// A local single-writer file: WAL keeps readers non-blocking; a busy
	// timeout prevents transient lock contention from failing a tool call.
	db.SetMaxOpenConns(1)
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA synchronous=NORMAL;",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("agentmemory: pragma: %w", err)
		}
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("agentmemory: schema: %w", err)
	}
	return &Store{db: db}, nil
}

// Close closes the underlying database.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Write creates a new entry (in.ID <= 0) or replaces an existing one (in.ID > 0).
func (s *Store) Write(ctx context.Context, in WriteInput) (int64, error) {
	if strings.TrimSpace(in.TenantID) == "" {
		return 0, fmt.Errorf("agentmemory: tenant_id is required")
	}
	if strings.TrimSpace(in.ProjectDir) == "" {
		return 0, fmt.Errorf("agentmemory: project_dir is required")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return 0, fmt.Errorf("agentmemory: title is required")
	}
	body := in.Body
	if len(body) > maxBodyHintBytes {
		body = body[:maxBodyHintBytes]
	}
	tags := ""
	if len(in.Tags) > 0 {
		tags = strings.Join(in.Tags, " ")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if in.ID > 0 {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM memory_entries WHERE rowid = ? AND tenant_id = ? AND project_dir = ?`,
			in.ID, in.TenantID, in.ProjectDir); err != nil {
			return 0, err
		}
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO memory_entries(title, body, tags, created_at, updated_at, execution_id, worker_id, tenant_id, project_dir)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		title, body, tags, now, now, in.ExecutionID, in.WorkerID, in.TenantID, in.ProjectDir)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

// scanEntry scans entryCols (plus any extra dests) into an Entry.
func scanEntry(scan func(dest ...any) error, e *Entry, extra ...any) error {
	var tags, created, updated string
	dests := []any{&e.ID, &e.Title, &e.Body, &tags, &created, &updated,
		&e.ExecutionID, &e.WorkerID}
	dests = append(dests, extra...)
	if err := scan(dests...); err != nil {
		return err
	}
	e.CreatedAt, _ = time.Parse(time.RFC3339, created)
	e.UpdatedAt, _ = time.Parse(time.RFC3339, updated)
	if strings.TrimSpace(tags) != "" {
		e.Tags = strings.Fields(tags)
	}
	return nil
}

// Search ranks entries by bm25 against a plain-text query.
//
// THE WHOLE QUERY IS NOT ONE PHRASE. Matching `q` as a single literal phrase (`"budget ladder"`) means a
// model that asks for "ladder budget" — the same two words, the order a model happens to think them in —
// gets NOTHING, which reads as "there is no memory" while `memory_list` is full of the very entry. So:
// the exact phrase is tried first and its hits keep the top of the ranking, then, for multi-word queries
// only, a second query matches each word on its own (implicit AND, any order, any of title/body/tags) and
// the hits it adds follow the phrase hits, de-duplicated and capped at `limit`.
func (s *Store) Search(ctx context.Context, tenantID, projectDir, q string, limit int) ([]Entry, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, fmt.Errorf("agentmemory: query is required")
	}
	if limit < 1 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	out, err := s.searchMatch(ctx, tenantID, projectDir, quotePhrase(q), limit)
	if err != nil {
		return nil, err
	}
	toks := strings.Fields(q)
	if len(toks) < 2 || len(out) >= limit {
		return out, nil
	}
	more, err := s.searchMatch(ctx, tenantID, projectDir, quoteTokens(toks), limit)
	if err != nil {
		return nil, err
	}
	seen := make(map[int64]bool, len(out))
	for _, e := range out {
		seen[e.ID] = true
	}
	for _, e := range more {
		if len(out) >= limit {
			break
		}
		if !seen[e.ID] {
			out = append(out, e)
			seen[e.ID] = true
		}
	}
	return out, nil
}

// searchMatch runs one FTS5 MATCH against the entry table and scans the ranked rows. `match` is an
// already-built MATCH expression (see quotePhrase / quoteTokens) — callers own the escaping.
func (s *Store) searchMatch(ctx context.Context, tenantID, projectDir, match string, limit int) ([]Entry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+entryCols+`,
		        snippet(memory_entries, 1, '<mark>', '</mark>', '...', 24) AS snippet
		 FROM memory_entries
		 WHERE memory_entries MATCH ? AND tenant_id = ? AND project_dir = ?
		 ORDER BY bm25(memory_entries) LIMIT ?`,
		match, tenantID, projectDir, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var e Entry
		var snippet string
		if err := scanEntry(rows.Scan, &e, &snippet); err != nil {
			return nil, err
		}
		e.Snippet = snippet
		out = append(out, e)
	}
	return out, rows.Err()
}

// Read fetches one entry by id, filtered by tenant + project.
func (s *Store) Read(ctx context.Context, tenantID, projectDir string, id int64) (Entry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+entryCols+` FROM memory_entries WHERE rowid = ? AND tenant_id = ? AND project_dir = ?`,
		id, tenantID, projectDir)
	if err != nil {
		return Entry{}, err
	}
	defer rows.Close()
	if !rows.Next() {
		return Entry{}, ErrNotFound
	}
	var e Entry
	if err := scanEntry(rows.Scan, &e); err != nil {
		return Entry{}, err
	}
	return e, rows.Err()
}

// List returns the most recent entries (rowid DESC), newest first, filtered by tenant + project.
func (s *Store) List(ctx context.Context, tenantID, projectDir string, limit, offset int) ([]Entry, error) {
	if limit < 1 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT rowid, title, tags, created_at FROM memory_entries
		 WHERE tenant_id = ? AND project_dir = ?
		 ORDER BY rowid DESC LIMIT ? OFFSET ?`,
		tenantID, projectDir, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var e Entry
		var tags, created string
		if err := rows.Scan(&e.ID, &e.Title, &tags, &created); err != nil {
			return nil, err
		}
		e.CreatedAt, _ = time.Parse(time.RFC3339, created)
		if strings.TrimSpace(tags) != "" {
			e.Tags = strings.Fields(tags)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Delete removes one entry by id, filtered by tenant + project. Returns
// ErrNotFound when no row matched.
func (s *Store) Delete(ctx context.Context, tenantID, projectDir string, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM memory_entries WHERE rowid = ? AND tenant_id = ? AND project_dir = ?`,
		id, tenantID, projectDir)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// quotePhrase wraps a plain-text query as a single FTS5 phrase so it is matched literally: the raw
// string is escaped by doubling any embedded double quotes, then surrounded by double quotes.
func quotePhrase(q string) string {
	return `"` + strings.ReplaceAll(q, `"`, `""`) + `"`
}

// quoteTokens builds an FTS5 implicit-AND of literal per-token phrases: `"tok1" "tok2"`. Each token goes
// through quotePhrase, so FTS5 operators (OR, NOT, NEAR, the * prefix, ^, :, parentheses, quotes) stay
// literal instead of turning a plain-text query into a syntax error. A token that tokenizes to nothing
// (punctuation only) is an empty phrase, which FTS5 ignores without error.
func quoteTokens(toks []string) string {
	parts := make([]string, len(toks))
	for i, t := range toks {
		parts[i] = quotePhrase(t)
	}
	return strings.Join(parts, " ")
}

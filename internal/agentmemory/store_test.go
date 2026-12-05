package agentmemory

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func openTest(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

func writeT(t *testing.T, s *Store, tenant, dir, title, body string, tags []string) int64 {
	t.Helper()
	id, err := s.Write(context.Background(), WriteInput{TenantID: tenant, ProjectDir: dir, ExecutionID: "exec1", WorkerID: "w1", Title: title, Body: body, Tags: tags})
	if err != nil {
		t.Fatalf("Write(%q): %v", title, err)
	}
	return id
}

// AC: memory tools operational on SQLite FTS5; ranked search; isolation.
func TestStoreWriteSearchReadListDelete(t *testing.T) {
	s, dir := openTest(t)
	id1 := writeT(t, s, "tnt", dir, "Budget ladder defaults", "The warn fraction defaults to 0.25 and escalate compacts.", []string{"budget", "compact"})
	id2 := writeT(t, s, "tnt", dir, "Ollama window", "num_ctx drives the served context window.", []string{"ollama"})

	// Ranked search: exact-phrase match ranks first.
	es, err := s.Search(context.Background(), "tnt", dir, "budget ladder defaults", 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(es) != 1 || es[0].ID != id1 {
		t.Fatalf("Search = %+v, want entry %d", es, id1)
	}
	if es[0].Snippet == "" {
		t.Errorf("Search snippet empty, want highlight")
	}

	// Phrase-quote sanitization: FTS operator chars are literal, no error.
	if _, err := s.Search(context.Background(), "tnt", dir, `warn OR "broken`, 10); err != nil {
		t.Errorf("Search with FTS metachars: %v", err)
	}

	// Isolation: another tenant / project sees nothing.
	if _, err := s.Read(context.Background(), "tnt2", dir, id1); !errors.Is(err, ErrNotFound) {
		t.Errorf("Read cross-tenant = %v, want ErrNotFound", err)
	}
	if es, _ := s.List(context.Background(), "tnt", filepath.Join(dir, "other"), 10, 0); len(es) != 0 {
		t.Errorf("List cross-project = %+v, want empty", es)
	}

	// List newest-first.
	ls, err := s.List(context.Background(), "tnt", dir, 10, 0)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(ls) != 2 || ls[0].ID != id2 || ls[1].ID != id1 {
		t.Errorf("List order = %+v, want [%d %d]", ls, id2, id1)
	}

	// Replace (update = delete + reinsert).
	nid, err := s.Write(context.Background(), WriteInput{TenantID: "tnt", ProjectDir: dir, Title: "Budget ladder defaults", Body: "Updated body with tokenize terms", Tags: []string{"budget"}, ID: id1})
	if err != nil {
		t.Fatalf("Write replace: %v", err)
	}
	e, err := s.Read(context.Background(), "tnt", dir, nid)
	if err != nil {
		t.Fatalf("Read replaced: %v", err)
	}
	if e.Body != "Updated body with tokenize terms" {
		t.Errorf("Replaced body = %q", e.Body)
	}

	// Delete.
	if err := s.Delete(context.Background(), "tnt", dir, nid); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Read(context.Background(), "tnt", dir, nid); !errors.Is(err, ErrNotFound) {
		t.Errorf("Read deleted = %v, want ErrNotFound", err)
	}
}

// AC: memory.db created at <project_dir>/.orchicon/memory.db.
func TestStoreDBLocation(t *testing.T) {
	_, dir := openTest(t)
	matches, _ := filepath.Glob(filepath.Join(dir, ".orchicon", "memory.db"))
	if len(matches) != 1 {
		t.Errorf("memory.db not at project .orchicon dir: %v", matches)
	}
}

// AC1: a multi-word query whose words are NOT adjacent (or are in a different order than stored) must
// still return the entry, and an exact-phrase hit must still rank first.
func TestStoreSearchMultiWord(t *testing.T) {
	s, dir := openTest(t)
	// A: holds the phrase "budget ladder" in its title.
	idA := writeT(t, s, "tnt", dir, "Budget ladder defaults", "The warn fraction defaults to 0.25 and escalate compacts.", []string{"budget", "compact"})
	// B: holds both words but NEVER adjacent, and never in the stored phrase order either.
	idB := writeT(t, s, "tnt", dir, "Ladder notes", "a budget for the ladder rungs", nil)
	// C: unrelated, single-hit only.
	idC := writeT(t, s, "tnt", dir, "Ollama window", "num_ctx drives the served context window.", []string{"ollama"})

	search := func(q string, limit int) []Entry {
		t.Helper()
		es, err := s.Search(context.Background(), "tnt", dir, q, limit)
		if err != nil {
			t.Fatalf("Search(%q): %v", q, err)
		}
		return es
	}
	ids := func(es []Entry) []int64 {
		out := make([]int64, 0, len(es))
		for _, e := range es {
			out = append(out, e.ID)
		}
		return out
	}
	has := func(es []Entry, id int64) bool {
		for _, e := range es {
			if e.ID == id {
				return true
			}
		}
		return false
	}

	// 1. Single word: unchanged behaviour.
	if got := ids(search("ollama", 10)); len(got) != 1 || got[0] != idC {
		t.Errorf("Search(ollama) = %v, want [%d]", got, idC)
	}

	// 2. Exact phrase: the phrase hit ranks FIRST.
	if got := search("budget ladder", 10); len(got) == 0 || got[0].ID != idA {
		t.Errorf("Search(budget ladder) = %v, want %d first", ids(got), idA)
	}

	// 3. THE BUG: same two words, reversed order, not adjacent in the stored text.
	got := search("ladder budget", 10)
	if !has(got, idA) || !has(got, idB) {
		t.Errorf("Search(ladder budget) = %v, want both %d and %d", ids(got), idA, idB)
	}
	if has(got, idC) {
		t.Errorf("Search(ladder budget) = %v, must not include unrelated %d", ids(got), idC)
	}

	// 4. Words spread across title and body/tags.
	if got := ids(search("window ollama", 10)); len(got) != 1 || got[0] != idC {
		t.Errorf("Search(window ollama) = %v, want [%d]", got, idC)
	}

	// 5. Multi-word query with no entry holding every word: empty, no error.
	if got := search("ladder ollama", 10); len(got) != 0 {
		t.Errorf("Search(ladder ollama) = %v, want empty", ids(got))
	}

	// 6. FTS5 operators and unbalanced quotes in the query are LITERAL, never a syntax error.
	for _, q := range []string{`warn OR "broken`, `budget) NOT (ladder`, `"ladder" *`, `-- !`, `NEAR(budget`, `"quoted" entry`} {
		if _, err := s.Search(context.Background(), "tnt", dir, q, 10); err != nil {
			t.Errorf("Search(%q): %v, want no error", q, err)
		}
	}
	// Parentheses glued to real words are separators, not syntax: the entry holding both words is still
	// found. (`budget) NOT (ladder` is deliberately NOT asserted to match — "not" is a WORD once quoted,
	// and no entry contains it, so empty is the correct AND answer.)
	if got := search(`(budget) ladder`, 10); len(got) < 1 {
		t.Errorf("Search((budget) ladder) = %v, want >=1 entry containing both words", ids(got))
	}

	// 7. Limit is honoured even when the AND-fill adds hits.
	if got := search("ladder budget", 1); len(got) != 1 {
		t.Errorf("Search(ladder budget, limit 1) = %v, want exactly 1", ids(got))
	}
	// When the phrase query already fills the limit, it alone answers — so the phrase hit is the winner.
	if got := ids(search("budget ladder", 1)); len(got) != 1 || got[0] != idA {
		t.Errorf("Search(budget ladder, limit 1) = %v, want [%d]", got, idA)
	}
}

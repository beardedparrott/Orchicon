package commands

import (
	"sort"
	"strings"
)

// Candidate is one fuzzy-match target (a project, an adapter, a provider…).
type Candidate struct {
	ID      string
	Name    string
	Aliases []string
}

func (c Candidate) names() []string {
	out := []string{c.Name}
	out = append(out, c.Aliases...)
	return out
}

func (c Candidate) eqFold(s string) bool {
	if c.ID != "" && strings.EqualFold(c.ID, s) {
		return true
	}
	for _, n := range c.names() {
		if n != "" && strings.EqualFold(n, s) {
			return true
		}
	}
	return false
}

// label renders the display name for a "Did you mean" list.
func (c Candidate) label() string {
	if c.Name != "" {
		return c.Name
	}
	return c.ID
}

// Match resolves a user query against candidates: exact id → case-insensitive
// exact name/alias → unique prefix → unique substring. On no hit (or
// ambiguity) best is nil and suggestions are up to 3 close candidates for a
// "Did you mean" line.
func Match(q string, cs []Candidate) (best *Candidate, suggestions []Candidate) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, nil
	}
	// 1. exact id / name.
	for i := range cs {
		if cs[i].eqFold(q) {
			return &cs[i], nil
		}
	}
	// 2. unique prefix.
	var pref []Candidate
	for i := range cs {
		for _, n := range cs[i].names() {
			if n != "" && len(n) >= len(q) && strings.EqualFold(n[:len(q)], q) {
				pref = append(pref, cs[i])
				break
			}
		}
	}
	if len(pref) == 1 {
		return &pref[0], nil
	}
	// 3. unique substring.
	var sub []Candidate
	for i := range cs {
		for _, n := range cs[i].names() {
			if n != "" && strings.Contains(strings.ToLower(n), strings.ToLower(q)) {
				sub = append(sub, cs[i])
				break
			}
		}
	}
	if len(pref) > 1 || len(sub) > 1 {
		// Ambiguity: the plausible hits themselves are the "Did you mean" list.
		return nil, dedupe(append(pref, sub...))
	}
	if len(sub) == 1 {
		return &sub[0], nil
	}
	return nil, topSuggestions(q, cs)
}

// scoredSuggestion is one ranked candidate.
type scoredSuggestion struct {
	c   Candidate
	d   int
	len int
}

// topSuggestions ranks candidates by edit distance and returns up to 3 within
// the tolerance max(3, len(q)/2).
func topSuggestions(q string, cs []Candidate) []Candidate {
	tol := len(q) / 2
	if tol < 3 {
		tol = 3
	}
	var hits []scoredSuggestion
	for _, c := range cs {
		for _, n := range c.names() {
			if n == "" {
				continue
			}
			d := levenshtein(strings.ToLower(q), strings.ToLower(n))
			if d <= tol {
				hits = append(hits, scoredSuggestion{c, d, len(n)})
				break
			}
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].d != hits[j].d {
			return hits[i].d < hits[j].d
		}
		return hits[i].len < hits[j].len
	})
	out := make([]Candidate, 0, 3)
	seen := map[string]bool{}
	for _, h := range hits {
		key := h.c.ID + "\x00" + h.c.Name
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, h.c)
		if len(out) == 3 {
			break
		}
	}
	return out
}

// dedupe keeps candidates unique (by id+name), order-preserving, capped at 3.
func dedupe(cs []Candidate) []Candidate {
	out := make([]Candidate, 0, 3)
	seen := map[string]bool{}
	for _, c := range cs {
		key := c.ID + "\x00" + c.Name
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, c)
		if len(out) == 3 {
			break
		}
	}
	return out
}

// DidYouMean renders the suggestions line, or "" when there are none.
func DidYouMean(s []Candidate) string {
	if len(s) == 0 {
		return ""
	}
	names := make([]string, 0, len(s))
	for _, c := range s {
		names = append(names, c.label())
	}
	return "Did you mean: " + strings.Join(names, ", ") + "?"
}

func levenshtein(a, b string) int {
	if a == b {
		return 0
	}
	ra, rb := []rune(a), []rune(b)
	la, lb := len(ra), len(rb)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	prev := make([]int, lb+1)
	cur := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		cur[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min3(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[lb]
}

func min3(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

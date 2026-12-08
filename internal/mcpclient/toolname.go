package mcpclient

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// MaxToolNameLen is the universal tool-name ceiling enforced by OpenAI Responses,
// OpenAI Chat Completions, Anthropic Messages, and Gemini (^[a-zA-Z0-9_-]{1,64}$).
const MaxToolNameLen = 64

// maxServerNamespaceLen bounds the <server> segment inside mcp__<server>__<tool>
// so the prefix ("mcp__" + server + "__", at most 31 chars) always leaves at
// least 33 characters for the tool segment and any disambiguating hash suffix.
const maxServerNamespaceLen = 24

// reservedOrchiconServer is the platform's own built-in MCP sidecar name
// (internal/askmode/askmode.go: orchiconMCPServer). No third-party MCP server
// may take this namespace, or askmode.IsOpaqueMCPTool would misclassify it as
// the platform sidecar and bypass Brainstorm / Quick Work mode boundaries.
const reservedOrchiconServer = "orchicon"

// ToolName builds the namespaced tool name mcp__<server>__<tool>.
//
// When tool is empty it returns the raw prefix "mcp__" + server + "__" for
// callers that check prefix membership. When tool is non-empty it guarantees
// the returned name is <= MaxToolNameLen (64) characters, matches
// ^[a-zA-Z0-9_-]{1,64}$, and preserves the mcp__<server>__<tool> grammar.
// Short, already-valid names are returned verbatim.
func ToolName(server, tool string) string {
	if tool == "" {
		return "mcp__" + server + "__"
	}
	seg := normalizeServerSeg(server, server, false)
	return wireToolName(seg, server, tool, nil)
}

// ServerNamespaces returns, index-aligned with specs, the unique sanitized server
// segment each spec gets — the SAME allocation the native bridge uses. Adapters
// that hand a server name to an external CLI (agy, claude) must use this rather
// than ServerSpec.ID: a 36-char UUID eats most of the 64-char tool-name budget
// and the CLI rejects every tool whose prefixed name overflows it.
func ServerNamespaces(specs []ServerSpec) []string {
	used := map[string]bool{reservedOrchiconServer: true}
	out := make([]string, len(specs))
	for i, sp := range specs {
		out[i] = allocateServerNamespace(sp, used)
	}
	return out
}

// allocateServerNamespace derives a unique, sanitized, length-bounded server
// segment for spec within one Manager.Start session.
//
// It prefers spec.Name (human-readable, e.g. "GitHub" -> "github") over a
// 36-character UUID spec.ID, never produces the reserved "orchicon" sidecar
// name, never contains "__" (which would break mcp__<server>__<tool> parsing),
// and disambiguates collisions deterministically using spec.ID.
func allocateServerNamespace(spec ServerSpec, used map[string]bool) string {
	raw := strings.TrimSpace(spec.Name)
	if raw == "" {
		raw = strings.TrimSpace(spec.ID)
	}
	seg := normalizeServerSeg(raw, spec.ID, true)
	if strings.EqualFold(seg, reservedOrchiconServer) {
		seg = reservedOrchiconServer + "_" + shortHash(spec.ID, 6)
	}
	if used != nil && used[seg] {
		hash8 := shortHash(spec.ID, 8)
		base := seg
		if maxBase := maxServerNamespaceLen - 9; len(base) > maxBase {
			base = strings.TrimRight(base[:maxBase], "_-")
		}
		if base == "" {
			base = "mcp"
		}
		seg = base + "_" + hash8
		for n := 2; used[seg]; n++ {
			suffix := "_" + hash8 + "_" + strconv.Itoa(n)
			b := seg
			if maxB := maxServerNamespaceLen - len(suffix); maxB > 0 && len(b) > maxB {
				b = strings.TrimRight(b[:maxB], "_-")
			}
			if b == "" {
				b = "mcp"
			}
			seg = b + suffix
		}
	}
	if used != nil {
		used[seg] = true
	}
	return seg
}

// normalizeServerSeg sanitizes raw into a valid server segment of length
// 1..maxServerNamespaceLen with no "__" sequences. When lower is true, ASCII
// uppercase letters are folded to lowercase (used for human-entered server
// names like "GitHub" -> "github").
func normalizeServerSeg(raw, hashKey string, lower bool) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "mcp"
	}
	// Fast path: already valid, no "__", and fits within maxServerNamespaceLen.
	if !lower && len(trimmed) <= maxServerNamespaceLen && isCleanServerSeg(trimmed) {
		return trimmed
	}
	var sb strings.Builder
	sb.Grow(len(trimmed))
	prevUnderscore := false
	for _, r := range trimmed {
		if lower && r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		if isValidToolRune(r) {
			if r == '_' {
				if prevUnderscore {
					continue // collapse "__" inside server segment so "__" stays the delimiter
				}
				prevUnderscore = true
			} else {
				prevUnderscore = false
			}
			sb.WriteRune(r)
		} else {
			if !prevUnderscore {
				sb.WriteByte('_')
				prevUnderscore = true
			}
		}
	}
	seg := strings.Trim(sb.String(), "_-")
	if seg == "" {
		seg = "mcp"
	}
	if len(seg) > maxServerNamespaceLen {
		key := hashKey
		if key == "" {
			key = trimmed
		}
		hash8 := shortHash(key, 8)
		stem := strings.TrimRight(seg[:maxServerNamespaceLen-9], "_-")
		if stem == "" {
			stem = "mcp"
		}
		seg = stem + "_" + hash8
	}
	return seg
}

// wireToolName constructs the final <= 64-char wire tool name
// mcp__<serverSeg>__<toolSeg>, appending a deterministic hash suffix whenever
// the full name exceeds MaxToolNameLen, sanitization altered rawTool, or cand
// collides with a tool already registered in used.
func wireToolName(serverSeg, rawServerID, rawTool string, used map[string]bool) string {
	prefix := "mcp__" + serverSeg + "__"
	cleanTool, changed := sanitizeToolSeg(rawTool)
	cand := prefix + cleanTool
	if !changed && len(cand) <= MaxToolNameLen && (used == nil || !used[cand]) {
		if used != nil {
			used[cand] = true
		}
		return cand
	}

	hash8 := shortHash(rawServerID+"\x00"+rawTool, 8)
	avail := MaxToolNameLen - len(prefix) - 9 // "_" + 8 hex chars
	if avail < 1 {
		avail = 1
	}
	stem := cleanTool
	if len(stem) > avail {
		stem = stem[:avail]
	}
	stem = strings.TrimRight(stem, "_-")
	if stem == "" {
		stem = "t"
	}
	cand = prefix + stem + "_" + hash8

	if used != nil {
		for n := 2; used[cand]; n++ {
			suffix := "_" + hash8 + "_" + strconv.Itoa(n)
			room := MaxToolNameLen - len(prefix) - len(suffix)
			if room < 1 {
				room = 1
			}
			s := cleanTool
			if len(s) > room {
				s = s[:room]
			}
			s = strings.TrimRight(s, "_-")
			if s == "" {
				s = "t"
			}
			cand = prefix + s + suffix
		}
		used[cand] = true
	}
	return cand
}

// sanitizeToolSeg maps rawTool onto [a-zA-Z0-9_-]+ and reports whether any
// character had to be rewritten or synthesized.
func sanitizeToolSeg(raw string) (string, bool) {
	if raw == "" {
		return "tool", true
	}
	clean := true
	for _, r := range raw {
		if !isValidToolRune(r) {
			clean = false
			break
		}
	}
	if clean {
		return raw, false
	}
	var sb strings.Builder
	sb.Grow(len(raw))
	for _, r := range raw {
		if isValidToolRune(r) {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('_')
		}
	}
	out := strings.Trim(sb.String(), "_")
	if out == "" {
		return "tool", true
	}
	return out, true
}

func isCleanServerSeg(s string) bool {
	if s == "" || strings.Contains(s, "__") {
		return false
	}
	for _, r := range s {
		if !isValidToolRune(r) {
			return false
		}
	}
	return true
}

func isValidToolRune(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') ||
		r == '_' || r == '-'
}

func shortHash(input string, hexChars int) string {
	sum := sha256.Sum256([]byte(input))
	h := hex.EncodeToString(sum[:])
	if hexChars > 0 && hexChars < len(h) {
		return h[:hexChars]
	}
	return h
}

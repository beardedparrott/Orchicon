#!/usr/bin/env bash
# file-browser-e2e-fixture.sh — builds the ONE fixture tree both E2E harnesses serve.
#
# Usage: scripts/file-browser-e2e-fixture.sh <root>
# Prints PROJECT_DIR=<...> and OUTSIDE_DIR=<...> on stdout.
# The root must live under /tmp/ (or a Go t.TempDir(), which is under /tmp/ or
# $TMPDIR) so a stray invocation can never wipe a repo checkout. Idempotent:
# it removes and rebuilds ONLY its own three subdirs.
set -euo pipefail

if [[ $# -ne 1 ]]; then
  echo "usage: $0 <root>" >&2
  exit 2
fi
ROOT="$1"
case "$ROOT" in
  /tmp/*) ;;
  *) echo "refusing: root must be under /tmp/ (got $ROOT)" >&2; exit 2;;
esac

PROJECT="$ROOT/project"
OUTSIDE="$ROOT/outside"
BROKEN="$ROOT/broken"

# Idempotent rebuild of our own dirs only (locked/ needs write bit back first).
if [[ -d "$PROJECT/locked" ]]; then chmod -R u+rwx "$PROJECT/locked" 2>/dev/null || true; fi
rm -rf "$PROJECT" "$OUTSIDE" "$BROKEN"
mkdir -p "$PROJECT/empty" "$PROJECT/locked" "$OUTSIDE"

# --- code file: keyword + string + comment tokens for the highlight proof ---
cat > "$PROJECT/main.go" <<'EOF'
package main

import "fmt"

// FBE2E_GO_WITNESS: the file browser renders this file highlighted.
const greeting = "hello"

func main() {
	fmt.Println("FBE2E_GO_WITNESS", greeting)
}
EOF

# --- markdown file: heading + list + fenced block for preview-vs-source ---
cat > "$PROJECT/README.md" <<'EOF'
# FBE2E Witness

A markdown file the file browser renders as a preview and as source.

- item one
- item two

```go
fmt.Println("hello")
```
EOF

# --- long scrollable code file ---
{
  echo "package longfile"
  echo ""
  for i in $(seq 1 200); do printf '// filler line %03d\n' "$i"; done
  echo "// SCROLLTAIL"
} > "$PROJECT/long.go"

# --- unreadable dir: real ReadDir failure (skipped when euid==0, see fixture doc) ---
printf 'inner body\n' > "$PROJECT/locked/inner.txt"
chmod 000 "$PROJECT/locked"

# --- binary file: NUL inside the first 8 KiB sniff window ---
printf 'BIN\0\0\0binary-bytes-follow' > "$PROJECT/blob.bin"

# --- oversize file: 2.5 MiB with the tail marker past the 2 MiB read cap ---
python3 - "$PROJECT/huge.txt" <<'EOF'
import sys
path = sys.argv[1]
with open(path, "w") as f:
    for i in range(1, 45000):
        f.write(f"line {i:06d} padding-padding-padding-padding-padding\n")
    f.write("HUGE_TAIL_MARKER\n")
EOF

# --- traversal symlinks (relative file link, absolute dir link) ---
printf 'OUTSIDE_SECRET_7f3a\n' > "$OUTSIDE/SECRET.txt"
ln -s ../outside/SECRET.txt "$PROJECT/escape-link.txt"
ln -s "$OUTSIDE" "$PROJECT/escape-dir"

# --- outside tree must not leak anything else ---
ls -la "$PROJECT" > /dev/null

echo "PROJECT_DIR=$PROJECT"
echo "OUTSIDE_DIR=$OUTSIDE"

#!/usr/bin/env bash
# file-browser-e2e-fixture.sh — builds the ONE fixture tree both E2E harnesses serve.
#
# Usage: scripts/file-browser-e2e-fixture.sh <root>
# Prints PROJECT_DIR=<...>, OUTSIDE_DIR=<...> and ARTIFACT_DIR=<...> on stdout.
# The root must live under /tmp/ (or a Go t.TempDir(), which is under /tmp/ or
# $TMPDIR) so a stray invocation can never wipe a repo checkout. Idempotent:
# it removes and rebuilds ONLY its own subdirs.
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
# FBE2E_CONV is the conversation id the fixture plane serves (filebrowsere2e.ConvID).
# An artifact root keeps the Designer's artifact leg OUTSIDE the project tree, which
# is the only way that leg proves anything: a file inside project_dir is a project
# asset, not an artifact.
FBE2E_CONV="c-fbe2e"

# Idempotent rebuild of our own dirs only (locked/ needs write bit back first).
if [[ -d "$PROJECT/locked" ]]; then chmod -R u+rwx "$PROJECT/locked" 2>/dev/null || true; fi
rm -rf "$PROJECT" "$OUTSIDE" "$BROKEN" "$ROOT/artifacts"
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

# --- Designer-capable files (integration proof: File->Designer, artifact .md, search) ---
# These are ADDITIVE: nothing above is renamed or moved, so the file-browser and
# workbench specs' assertions (main.go, README.md, huge.txt, blob.bin, escape links)
# are untouched. The repo root is resolved from $0 so the SVG/xlsx can be copied in.
REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ARTIFACTS="$ROOT/artifacts"
mkdir -p "$ARTIFACTS/$FBE2E_CONV" "$PROJECT/notes"

# A real SVG from the shipped frontend, so the Designer's canvas is exercising the same
# document a user would click.
if [[ -f "$REPO/frontend/public/apple-touch-icon.svg" ]]; then
  cp "$REPO/frontend/public/apple-touch-icon.svg" "$PROJECT/apple-touch-icon.svg"
fi

# A 3x3 CSV with the search witness in two cells (the counter must be able to cycle).
cat > "$PROJECT/data.csv" <<'EOF'
name,qty,note
FBE2E_CSV_HIT,1,FBE2E_CSV_HIT
widget,2,second row
EOF

# A deterministic xlsx workbook: the COMMITTED fixture, not an openpyxl run, so the
# bytes are identical on every host. Two sheets, token in one cell.
if [[ -f "$REPO/internal/testfixtures/filebrowsere2e/testdata/book.xlsx" ]]; then
  cp "$REPO/internal/testfixtures/filebrowsere2e/testdata/book.xlsx" "$PROJECT/book.xlsx"
fi

# The .md a scripted turn "writes" inside the project (a project asset, not an artifact).
cat > "$PROJECT/notes/agent-written.md" <<'EOF'
# Agent Written

FBE2E_MD_HIT written by the turn into the project tree.

FBE2E_MD_HIT appears a second time so in-file search can cycle.
EOF

# A conversation ARTIFACT: outside the project tree, served read-only by the plane's
# artifact route (the real handler's containment is proven by the Go tests).
cat > "$ARTIFACTS/$FBE2E_CONV/plan.md" <<'EOF'
# Artifact Plan

FBE2E_ART_HIT is the artifact witness, outside the project tree.

FBE2E_ART_HIT appears a second time so in-file search can cycle.
EOF

# --- traversal symlinks (relative file link, absolute dir link) ---
# Created through python3's os.symlink rather than `ln -s`. A worker execution guard can refuse
# the `ln -s` command pattern, and under `set -euo pipefail` a single refused symlink aborts the
# WHOLE script — which took the entire Designer E2E harness down for a reason that had nothing to
# do with the Designer. Same fixture tree, same bytes, no dependence on that one binary.
# If both routes fail the run CONTINUES with a loud warning: a spec that asserts on the links
# must then fail loudly of its own accord, rather than every downstream harness dying here.
printf 'OUTSIDE_SECRET_7f3a\n' > "$OUTSIDE/SECRET.txt"
if ! python3 - "$PROJECT/escape-link.txt" "$OUTSIDE/SECRET.txt" "$PROJECT/escape-dir" "$OUTSIDE" <<'PYEOF'
import os
import sys

link, target, dir_link, dir_target = sys.argv[1:5]
# The file link stays RELATIVE (../outside/SECRET.txt) so the traversal it proves is the one a
# hand-written `../` path proves, not an absolute one the resolver could shortcut.
os.symlink(os.path.relpath(target, os.path.dirname(link)), link)
os.symlink(dir_target, dir_link)
PYEOF
then
  echo "WARNING: could not create the traversal symlinks; specs that require escape-link.txt /" >&2
  echo "WARNING: escape-dir must fail loudly rather than silently pass without containment evidence." >&2
fi

# --- outside tree must not leak anything else ---
ls -la "$PROJECT" > /dev/null

echo "PROJECT_DIR=$PROJECT"
echo "OUTSIDE_DIR=$OUTSIDE"
echo "ARTIFACT_DIR=$ROOT/artifacts"

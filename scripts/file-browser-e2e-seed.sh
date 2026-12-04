#!/usr/bin/env bash
# file-browser-e2e-seed.sh — seeds the host DEV plane (:8080) for the file-browser GUI E2E spec.
#
# Usage: scripts/file-browser-e2e-seed.sh up|down
#
# `up` builds the fixture tree (scripts/file-browser-e2e-fixture.sh), creates three projects on
# DEV (fbe2e-main with a project_dir, fbe2e-nodir without one, fbe2e-broken whose dir is then
# deleted so listing fails with a real Internal error) and writes $ROOT/env.sh with the ids the
# Playwright spec consumes. `down` deletes the projects and removes the tree.
#
# DEV ONLY: refuses any plane URL other than localhost:8080. No secret is ever written to env.sh.
set -euo pipefail

PLANE="${E2E_PLANE_URL:-http://localhost:8080}"
case "$PLANE" in
  http://localhost:8080|http://127.0.0.1:8080) ;;
  *) echo "refusing: file-browser E2E seed targets the dev plane only (got $PLANE)" >&2; exit 2;;
esac

# Auth: the browser/E2E user JWT minted at seed time from the local-login password
# (E2E_PASSWORD, default below for throwaway dev tenants only). A plane API key may be passed
# instead via E2E_API_KEY (Bearer). User JWTs cover Create/Update/Delete/List/ReadProjectFile.
E2E_PASSWORD="${E2E_PASSWORD:-e2e-test-password-1}"
E2E_USERNAME="${E2E_USERNAME:-orchicon}"
JWT=""
if [[ -n "${E2E_API_KEY:-}" ]]; then
  AUTH_HEADER="Authorization: Bearer $E2E_API_KEY"
else
  JWT="$(curl -s -m 15 -X POST -H "Content-Type: application/json" \
    -d "{\"username\":\"$E2E_USERNAME\",\"password\":\"$E2E_PASSWORD\"}" \
    "$PLANE/auth/local-login" | python3 -c 'import json,sys; print(json.load(sys.stdin)["access_token"])')"
  AUTH_HEADER="Authorization: Bearer $JWT"
fi
ROOT="${E2E_FIXTURE_ROOT:-/tmp/orchicon/file-browser-e2e}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

askrpc() {
  local method="$1" body="$2"
  curl -s -m 15 -X POST -H "Content-Type: application/json" \
    -H "$AUTH_HEADER" -d "$body" "$PLANE/orchicon.api.v1.AskOrchiconService/$method"
}

rpc() {
  local method="$1" body="$2" resp
  resp="$(curl -s -m 15 -X POST -H "Content-Type: application/json" \
    -H "$AUTH_HEADER" -d "$body" "$PLANE/orchicon.api.v1.ProjectService/$method")"
  if ! printf '%s' "$resp" | python3 -c 'import json,sys; json.load(sys.stdin)' 2>/dev/null; then
    echo "seed rpc $method failed: $(printf '%s' "$resp" | head -c 300)" >&2
    return 1
  fi
  printf '%s' "$resp"
}

case "${1:-}" in
  up)
    OUT="$("$SCRIPT_DIR/file-browser-e2e-fixture.sh" "$ROOT")"
    PROJECT_DIR="$(printf '%s\n' "$OUT" | sed -n 's/^PROJECT_DIR=//p')"
    OUTSIDE_DIR="$(printf '%s\n' "$OUT" | sed -n 's/^OUTSIDE_DIR=//p')"
    mkdir -p "$ROOT/broken"

    # Slugs are globally unique: suffix per run so shared-dev leftovers never collide.
    SUFFIX="$(date +%s)"
    # Current CreateProject takes no project_dir; attach dirs via UpdateProject (snake_case).
    MAIN_ID="$(rpc CreateProject "{\"name\":\"fbe2e-main-$SUFFIX\",\"slug\":\"fbe2e-main-$SUFFIX\"}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["project"]["id"])')"
    rpc UpdateProject "{\"id\":\"$MAIN_ID\",\"project_dir\":\"$PROJECT_DIR\"}" > /dev/null
    # A project with NO project_dir: plain CreateProject yields one. Listing on it returns
    # FailedPrecondition; this is AC7 state 5.
    NODIR_ID="$(rpc CreateProject "{\"name\":\"fbe2e-nodir-$SUFFIX\",\"slug\":\"fbe2e-nodir-$SUFFIX\"}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["project"]["id"])')"
    BROKEN_ID="$(rpc CreateProject "{\"name\":\"fbe2e-broken-$SUFFIX\",\"slug\":\"fbe2e-broken-$SUFFIX\"}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["project"]["id"])')"
    rpc UpdateProject "{\"id\":\"$BROKEN_ID\",\"project_dir\":\"$ROOT/broken\"}" > /dev/null
    rm -rf "$ROOT/broken"

    # One conversation per project so the Ask page binds the rail without model calls.
    MAIN_CONV="$(askrpc CreateConversation "{\"model_ref\":\"e2e-fixture\",\"project_id\":\"$MAIN_ID\",\"mode\":\"CONVERSATION_MODE_ITERATION\"}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["conversation"]["id"])')"
    NODIR_CONV="$(askrpc CreateConversation "{\"model_ref\":\"e2e-fixture\",\"project_id\":\"$NODIR_ID\",\"mode\":\"CONVERSATION_MODE_ITERATION\"}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["conversation"]["id"])')"
    BROKEN_CONV="$(askrpc CreateConversation "{\"model_ref\":\"e2e-fixture\",\"project_id\":\"$BROKEN_ID\",\"mode\":\"CONVERSATION_MODE_ITERATION\"}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["conversation"]["id"])')"
    cat > "$ROOT/env.sh" <<EOF
export E2E_PROJECT_ID="$MAIN_ID"
export E2E_NODIR_PROJECT_ID="$NODIR_ID"
export E2E_BROKEN_PROJECT_ID="$BROKEN_ID"
export E2E_MAIN_CONVERSATION_ID="$MAIN_CONV"
export E2E_NODIR_CONVERSATION_ID="$NODIR_CONV"
export E2E_BROKEN_CONVERSATION_ID="$BROKEN_CONV"
export E2E_MAIN_SLUG="fbe2e-main-$SUFFIX"
export E2E_NODIR_SLUG="fbe2e-nodir-$SUFFIX"
export E2E_BROKEN_SLUG="fbe2e-broken-$SUFFIX"
export E2E_PROJECT_DIR="$PROJECT_DIR"
export E2E_OUTSIDE_DIR="$OUTSIDE_DIR"
EOF
    echo "seeded: main=$MAIN_ID nodir=$NODIR_ID broken=$BROKEN_ID dir=$PROJECT_DIR"
    ;;
  down)
    if [[ -f "$ROOT/env.sh" ]]; then
      # shellcheck disable=SC1090
      source "$ROOT/env.sh"
      for id in "${E2E_PROJECT_ID:-}" "${E2E_NODIR_PROJECT_ID:-}" "${E2E_BROKEN_PROJECT_ID:-}"; do
        [[ -n "$id" ]] && rpc DeleteProject "{\"id\":\"$id\"}" > /dev/null || true
      done
      # Conversations cascade with their projects; delete explicitly in case the plane keeps them.
      for id in "${E2E_MAIN_CONVERSATION_ID:-}" "${E2E_NODIR_CONVERSATION_ID:-}" "${E2E_BROKEN_CONVERSATION_ID:-}"; do
        [[ -n "$id" ]] && askrpc DeleteConversation "{\"id\":\"$id\"}" > /dev/null || true
      done
    fi
    if [[ -d "$ROOT/project/locked" ]]; then chmod -R u+rwx "$ROOT/project/locked" 2>/dev/null || true; fi
    rm -rf "$ROOT"
    echo "cleaned $ROOT"
    ;;
  *)
    echo "usage: $0 up|down" >&2; exit 2;;
esac

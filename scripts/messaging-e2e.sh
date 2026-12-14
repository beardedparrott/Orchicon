#!/usr/bin/env bash
# ============================================================================
# E2E acceptance harness for the MESSAGING epic (Slack), task 11/11.
#
# THE CLAIM. "The messaging feature works end to end on a real plane: a real
# Slack connection reports connected, the full RunSelfTest passes every step,
# the turn after the model 'Use' click recorded usage against the selected
# model, and the audit trail + cleanup back that up." Component tests cannot
# prove it — they mock Slack. This walks the real dev plane and its real
# Slack connection and believes nothing until a response says so.
#
# WHAT THIS REFUSES TO CALL A PASS:
#   * a missing operator precondition. If there is no Slack connection (or no
#     test-user token), that is NOT a product failure and NOT a pass — it
#     prints NOT VERIFIED naming the missing item and exits 2.
#   * prod. The port 8091 plane is refused outright.
#   * a leaked credential. Every saved response is redacted and then ASSERTED
#     to contain no xox*/xapp- token prefix.
#
# USAGE
#   scripts/messaging-e2e.sh [options]
#     --kind slack            connector kind under test (default slack)
#     --out DIR               evidence dir (default /tmp/orchicon/messaging-e2e)
#     --url URL               plane URL (default http://localhost:8080)
#     -h | --help
#
# ENVIRONMENT
#   DEV_PLANE_KEY             the dev plane API key. Unset => exit 2,
#                             "NOT VERIFIED: DEV_PLANE_KEY not attached".
#
# EXIT CODES
#   0  every acceptance criterion passed
#   1  a criterion FAILED (the product is broken — map the failing step to
#      its owning task and report it)
#   2  NOT VERIFIED — a precondition is missing or the harness cannot run.
#      Nothing about the product is claimed either way.
# ============================================================================
set -uo pipefail

URL="http://localhost:8080"
KIND="slack"
OUT="/tmp/orchicon/messaging-e2e"

while [ $# -gt 0 ]; do
  case "$1" in
    --kind) KIND="$2"; shift 2 ;;
    --out)  OUT="$2"; shift 2 ;;
    --url)  URL="$2"; shift 2 ;;
    -h|--help) grep '^#' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done

# THE PROD PLANE IS OFF LIMITS. Never point this at :8091.
case "$URL" in
  *:8091*|*localhost:8091*)
    echo "REFUSING: $URL looks like the PROD plane. This harness runs against dev only." >&2
    exit 2 ;;
esac

if [ -z "${DEV_PLANE_KEY:-}" ]; then
  echo "NOT VERIFIED: DEV_PLANE_KEY not attached — the work item did not deliver the dev plane credential." >&2
  exit 2
fi
KEY="$DEV_PLANE_KEY"   # used by reference only; never echoed, never in a file

mkdir -p "$OUT"
rm -f "$OUT"/*.json

# --- helpers ------------------------------------------------------------------

# rpc SERVICE/METHOD JSON — POST with a Bearer header (Connect endpoints are POST-only).
rpc() {
  curl -s -X POST \
    -H "Authorization: Bearer $KEY" \
    -H 'Content-Type: application/json' \
    -d "$2" "$URL/orchicon.api.v1.$1"
}

# save NAME JSON — write the response to the evidence dir, redacted.
N=0
save() {
  N=$((N+1))
  printf '%s' "$2" | sed -E 's/(xox[abpe]-|xapp-)[A-Za-z0-9-]+/<redacted>/g' > "$OUT/$(printf '%02d' "$N")-$1.json"
}

PASS=0; FAIL=0; UNVERIFIED=0
verdict() { # verdict AC LABEL
  case "$1" in
    pass) echo "PASS $2"; PASS=$((PASS+1)) ;;
    fail) echo "FAIL $2"; FAIL=$((FAIL+1)) ;;
    *)    echo "NOT VERIFIED $2"; UNVERIFIED=$((UNVERIFIED+1)) ;;
  esac
}

# jq is required for every assertion below.
command -v jq >/dev/null || { echo "NOT VERIFIED: jq not installed" >&2; exit 2; }

# --- AC1: the plane runs a build containing the messaging epic ---------------

VER=$(curl -s "$URL/versionz" | jq -r '.version // "?"')
save versionz "{\"version\":\"$VER\"}"
KINDS=$(rpc MessagingService/ListConnectorKinds '{}')
save list_connector_kinds "$KINDS"
if [ "$VER" != "v0.7.31" ] && printf '%s' "$KINDS" | jq -e '.kinds | length > 0' >/dev/null 2>&1; then
  verdict pass "AC1: plane reports $VER and MessagingService responds"
else
  verdict fail "AC1: plane reports $VER / MessagingService absent — deploy tasks 1-10 first"
fi

# --- AC2: the Slack connection reports connected -----------------------------

CONNS=$(rpc MessagingService/ListConnections '{}')
save list_connections "$CONNS"
CONN_ID=$(printf '%s' "$CONNS" | jq -r --arg k "$KIND" '[.connections[]? | select(.kind == $k)][0].id // ""')
if [ -z "$CONN_ID" ]; then
  verdict unverified "AC2: no $KIND connection on dev (operator precondition 1: create the app, save the bot + app tokens)"
  echo
  echo "=== remaining criteria inherit this stop: a self-test cannot run without a connection ==="
  exit 2
fi
STATUS=$(rpc MessagingService/GetConnectionStatus "{\"id\":\"$CONN_ID\"}")
save connection_status "$STATUS"
STATE=$(printf '%s' "$STATUS" | jq -r '.status.state // "?"')
if [ "$STATE" = "connected" ]; then
  verdict pass "AC2: GetConnectionStatus => connected"
else
  verdict fail "AC2: GetConnectionStatus => $STATE (want connected)"
fi

# --- AC3: the full self-test passes every step -------------------------------

T0=$(date -u +%FT%TZ)
REPORT=$(rpc MessagingService/RunSelfTest "{\"connection_id\":\"$CONN_ID\",\"include_user_steps\":true}")
T1=$(date -u +%FT%TZ)
save run_self_test "$REPORT"

SKIPPED=$(printf '%s' "$REPORT" | jq -r '[.steps[]? | select(.skipped == true)] | length')
NOTOK=$(printf '%s' "$REPORT" | jq -r '[.steps[]? | select(.skipped != true and .ok != true)] | length')
printf '%s' "$REPORT" | jq -r '.steps[]? | "  step=\(.step) ok=\(.ok) skipped=\(.skipped) duration=\(.duration // "") detail=\(.detail // "")"'
if [ "$SKIPPED" -gt 0 ] && printf '%s' "$REPORT" | jq -e '[.steps[] | select(.skipped and (.detail | test("no test-user token")))] | length > 0' >/dev/null; then
  verdict unverified "AC3: user steps skipped — operator precondition 3: save the test-user xoxp- token (Advanced -> Automated self-test)"
elif [ "$SKIPPED" -gt 0 ]; then
  verdict unverified "AC3: $SKIPPED step(s) skipped (a precondition or an earlier failure)"
elif [ "$NOTOK" -eq 0 ] && [ "$(printf '%s' "$REPORT" | jq -r '.ok')" = "true" ]; then
  verdict pass "AC3: every self-test step ok"
else
  verdict fail "AC3: $NOTOK step(s) failed — see the step report above; map each to its owning task"
fi

# Precondition naming when the link has no default model (the self-test cannot list models).
if printf '%s' "$REPORT" | jq -e '[.steps[] | select(.detail | test("no default model ref"))] | length > 0' >/dev/null; then
  echo "  NOTE: set a default model on the connection or the link (precondition: free model ref, e.g. opencode/opencode-go/<model>)"
fi

# --- AC4: the turn after Use recorded usage against the selected model -------

# The user.model_turn detail carries: "... recorded usage on <ref> (conversation <id>, N prompt / M completion tokens)".
MT_DETAIL=$(printf '%s' "$REPORT" | jq -r '[.steps[] | select(.step == "user.model_turn")][0].detail // ""')
CONV_ID=$(printf '%s' "$MT_DETAIL" | sed -nE 's/.*conversation ([^ ,)]+).*/\1/p')
WANT_REF=$(printf '%s' "$MT_DETAIL" | sed -nE 's/.*recorded usage on ([^ ]+) .*/\1/p')
if [ -z "$CONV_ID" ]; then
  verdict unverified "AC4: no user.model_turn detail to extract a conversation from (the step did not pass)"
else
  USAGE=$(rpc AIGatewayService/GetUsage "$(jq -nc --arg s "$CONV_ID" --arg t0 "$T0" --arg t1 "$T1" \
    '{session_id:$s, start:$t0, end:$t1, page_size:50}')")
  save get_usage "$USAGE"
  WPROV=$(printf '%s' "$WANT_REF" | awk -F/ '{print $(NF-1)}')
  WMODEL=$(printf '%s' "$WANT_REF" | awk -F/ '{print $NF}')
  if [ -n "$WANT_REF" ] && printf '%s' "$USAGE" | jq -e --arg p "$WPROV" --arg m "$WMODEL" \
      '[.records[]? | select(.provider == $p and .model == $m)] | length > 0' >/dev/null 2>&1; then
    verdict pass "AC4: usage recorded on $WANT_REF for conversation $CONV_ID"
  elif [ -z "$WANT_REF" ]; then
    verdict unverified "AC4: could not extract the selected model ref from the detail"
  else
    verdict fail "AC4: no usage row on $WANT_REF for session $CONV_ID in [$T0, $T1]"
  fi
fi

# --- AC5: the audit trail -----------------------------------------------------

AUDIT=$(rpc AuthService/ListAuditEvents "$(jq -nc --arg t "$T0" '{start_time:$t, page_size:200}')")
save audit_events "$AUDIT"
have() { printf '%s' "$AUDIT" | jq -e --arg a "$1" '[.events[]? | select(.action == $a)] | length > 0' >/dev/null 2>&1; }
MISSING=""
have "messaging.selftest.run" || MISSING="$MISSING messaging.selftest.run"
have "messaging.link.paired" || MISSING="$MISSING messaging.link.paired"
# mode/model changes attributed to messaging: the after snapshot carries source=messaging.
SRC_CHG=$(printf '%s' "$AUDIT" | jq -r '[.events[]? | select((.action == "conversation.mode_changed" or .action == "conversation.model_changed") and (.after | contains("\"source\":\"messaging\"")))] | length')
if [ "$SRC_CHG" -eq 0 ]; then MISSING="$MISSING conversation.mode/model_changed(source=messaging)"; fi
if [ -z "$MISSING" ]; then
  verdict pass "AC5: audit rows present for selftest.run, link.paired and messaging-sourced mode/model changes"
else
  verdict fail "AC5: missing audit rows:$MISSING"
fi
# Informational: the secret.injected row is written on the plane that dispatched THIS worker;
# on dev it may legitimately be absent.
SEC=$(printf '%s' "$AUDIT" | jq -r '[.events[]? | select(.action == "secret.injected")] | length')
echo "  (informational: $SEC secret.injected row(s) in the window — written where the worker was dispatched)"

# --- AC6: cleanup ------------------------------------------------------------

LINKS=$(rpc MessagingService/ListLinks "{\"connection_id\":\"$CONN_ID\",\"include_revoked\":true}")
save links_after_cleanup "$LINKS"
TEST_USER=$(printf '%s' "$REPORT" | jq -r '[.steps[] | select(.step == "user.auth")][0].detail // ""' | sed -nE 's/.*test user ([^ ]+) .*/\1/p')
if [ -n "$TEST_USER" ] && printf '%s' "$LINKS" | jq -e --arg u "$TEST_USER" '[.links[]? | select(.platform_user_id == $u)] | length > 0' >/dev/null 2>&1; then
  verdict fail "AC6: the test user's link survived cleanup"
else
  verdict pass "AC6: no link for the test user after cleanup"
fi
CONVS=$(rpc AskOrchiconService/ListConversations '{"page_size":200}')
save conversations_after_cleanup "$CONVS"
if [ -n "$CONV_ID" ] && printf '%s' "$CONVS" | jq -e --arg c "$CONV_ID" '[.conversations[]? | select(.id == $c)] | length > 0' >/dev/null 2>&1; then
  verdict fail "AC6: the self-test conversation $CONV_ID survived cleanup"
else
  verdict pass "AC6: the self-test conversation is gone"
fi
echo "  (this harness creates nothing on the plane; the self-test purges its own link and conversations)"

# --- credential hygiene ------------------------------------------------------

LEAK=$(grep -rlE 'xox[abpe]-|xapp-[A-Za-z0-9]' "$OUT" 2>/dev/null | grep -v '\.sh$' || true)
if [ -n "$LEAK" ]; then
  echo "FAIL hygiene: unredacted token material in $LEAK" >&2
  FAIL=$((FAIL+1))
else
  echo "PASS hygiene: no xox*/xapp- token material in the saved evidence"
fi

echo
echo "summary: $PASS pass, $FAIL fail, $UNVERIFIED not-verified"
if [ "$FAIL" -gt 0 ]; then exit 1; fi
if [ "$UNVERIFIED" -gt 0 ]; then exit 2; fi
exit 0

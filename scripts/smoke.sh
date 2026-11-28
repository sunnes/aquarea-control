#!/usr/bin/env bash
# Smoke test against a running stack.
# Usage: scripts/smoke.sh BASE_URL   e.g. scripts/smoke.sh http://127.0.0.1:8080/aquarea
# The owner password comes from SMOKE_PASSWORD or a silent prompt (never argv, so it stays out
# of `ps` and shell history). Exits non-zero on any failure.
set -euo pipefail
BASE="${1:?usage: smoke.sh BASE_URL (password via SMOKE_PASSWORD or prompt)}"
BASE="${BASE%/}"
PW="${SMOKE_PASSWORD:-}"
if [ -z "$PW" ]; then read -rs -p 'Owner password: ' PW; echo; fi
jar="$(mktemp)"; trap 'rm -f "$jar"' EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }
code() { curl -sS --max-time 10 -o /dev/null -w '%{http_code}' "$@"; }

# JSON-escape the password (backslash first, then double quote).
esc="${PW//\\/\\\\}"; esc="${esc//\"/\\\"}"

[ "$(code "$BASE/api/state")" = 401 ] || fail "unauthenticated /api/state must be 401"
[ "$(printf '{"password":"%s"}' "$esc" | code -c "$jar" -X POST -H 'Content-Type: application/json' \
  --data-binary @- "$BASE/api/login")" = 200 ] || fail "login"
for p in /api/state /api/tasks /api/tasks/status; do
  [ "$(code -b "$jar" "$BASE$p")" = 200 ] || fail "GET $p"
  echo "ok  GET $p"
done
echo "smoke ok"

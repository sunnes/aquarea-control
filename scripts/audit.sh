#!/usr/bin/env bash
# Vulnerability audit; exits non-zero on any finding.
set -euo pipefail
cd "$(dirname "$0")/.."
go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...
if [ -f web/package.json ]; then
  (cd web && npm audit --omit=dev --audit-level=high)
fi

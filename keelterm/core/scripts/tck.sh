#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
: "${TCK_REF:?Set TCK_REF to a reviewed official release tag or commit}"
: "${KEELTERM_DATA:?Set KEELTERM_DATA to a dedicated scratch directory with config.json and working model}"
BIN=${KEELTERM_BIN:-"$PWD/bin/keelterm-linux-amd64-sqlite"}
mkdir -p reports
for v in 1 2; do
  uvx --from "git+https://github.com/agentclientprotocol/acp-tck@$TCK_REF" acp-tck \
    --protocol-version "$v" --timeout 90 --test-timeout 300 \
    --report-json "reports/acp-v$v.json" -- "$BIN" --data "$KEELTERM_DATA" acp
done

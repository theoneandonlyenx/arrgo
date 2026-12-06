#!/usr/bin/env bash
# Fails when generated/dependency artifacts are tracked or frontend output is missing/stale.
set -euo pipefail
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

fail() { echo "ERROR: $*" >&2; exit 1; }

TRACKED="$(git ls-files 'frontend/node_modules/*' 'tmp/*')"
if [ -n "$TRACKED" ]; then
    fail "Generated artifacts are tracked in git:"$'\n'"${TRACKED}"
fi

[ -f internal/web/static/index.html ] \
    || fail "Missing frontend shell internal/web/static/index.html (run 'make build-frontend' first)."

ENTRY="$(sed -n 's/.*src="\/static\/dist\/\(index-[^"]*\.js\)".*/\1/p' internal/web/static/index.html | head -n1)"
[ -n "$ENTRY" ] || fail "internal/web/static/index.html does not reference an entry bundle."

[ -f "internal/web/static/dist/${ENTRY}" ] || fail "Referenced bundle missing: internal/web/static/dist/${ENTRY}"

COUNT="$(find internal/web/static/dist -maxdepth 1 -name 'index-*.js' 2>/dev/null | wc -l | tr -d ' ')"
[ "$COUNT" -eq 1 ] || fail "Expected exactly one entry bundle in dist/, found ${COUNT} (stale bundles?)."

echo "repo-check OK: no generated artifacts tracked; frontend output is current"

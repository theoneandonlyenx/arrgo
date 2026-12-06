#!/usr/bin/env bash
# Verifies the Go and Bun toolchains meet the pinned minimums.
set -euo pipefail
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

fail() { echo "ERROR: $*" >&2; exit 1; }

# ver_ge <a> <b> -> true when a >= b (dot-separated numeric components).
# Portable: no GNU-only sort -V. Strips any suffix after "-" (e.g. "-X:nodwarf5").
ver_ge() {
    local a="${1%%-*}" b="${2%%-*}" i ai bi n
    IFS=. read -ra A <<< "$a"
    IFS=. read -ra B <<< "$b"
    n=$(( ${#A[@]} > ${#B[@]} ? ${#A[@]} : ${#B[@]} ))
    for ((i = 0; i < n; i++)); do
        ai="${A[$i]:-0}"
        bi="${B[$i]:-0}"
        if [ "$ai" -gt "$bi" ]; then return 0; fi
        if [ "$ai" -lt "$bi" ]; then return 1; fi
    done
    return 0
}

GO_MOD_VERSION="$(awk '/^go /{print $2; exit}' go.mod)"
if ! command -v go >/dev/null 2>&1; then
    fail "Go not found. Install Go >= ${GO_MOD_VERSION} (https://go.dev/dl/)."
fi
GO_HAVE="$(go env GOVERSION | sed 's/^go//' | cut -d- -f1)"
if ! ver_ge "$GO_HAVE" "$GO_MOD_VERSION"; then
    fail "Go ${GO_HAVE} is older than the pinned minimum ${GO_MOD_VERSION} (go.mod). Upgrade Go."
fi

BUN_MIN="1.3.0"
if ! command -v bun >/dev/null 2>&1; then
    fail "Bun not found. Install Bun >= ${BUN_MIN} (https://bun.sh/docs/installation)."
fi
BUN_HAVE="$(bun --version)"
if ! ver_ge "$BUN_HAVE" "$BUN_MIN"; then
    fail "Bun ${BUN_HAVE} is older than the minimum ${BUN_MIN}. Upgrade Bun."
fi

echo "toolchain OK: go ${GO_HAVE} (>= ${GO_MOD_VERSION}), bun ${BUN_HAVE} (>= ${BUN_MIN})"

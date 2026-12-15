#!/usr/bin/env bash
# Compare with HEAD, including staged edits and newly generated dependency files.
set -euo pipefail

paths=(go.work go.work.sum ':(glob)**/go.mod' ':(glob)**/go.sum')
failed=0
if ! git diff --exit-code HEAD -- "${paths[@]}"; then
    failed=1
fi
untracked="$(git ls-files --others --exclude-standard -- "${paths[@]}")"
if [[ -n "$untracked" ]]; then
    echo "Untracked Go dependency files:"
    echo "$untracked"
    failed=1
fi
if [[ "$failed" -ne 0 ]]; then
    echo "ERROR: Go dependency files are not synchronized."
    echo "Run 'go work sync' and 'make go-tidy', review and commit the dependency changes, then retry."
    exit 1
fi

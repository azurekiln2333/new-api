#!/usr/bin/env bash
set -euo pipefail

OUTPUT_DIR=$(mktemp -d)
trap 'rm -rf "$OUTPUT_DIR"' EXIT

export CI_PLAN=true
export GITHUB_ENV="$OUTPUT_DIR/github-env"
export GITHUB_OUTPUT="$OUTPUT_DIR/github-output"
export GITHUB_STEP_SUMMARY="$OUTPUT_DIR/step-summary"
touch "$GITHUB_ENV" "$GITHUB_OUTPUT" "$GITHUB_STEP_SUMMARY"

bash .github/scripts/check-scope.sh

if ! grep -Eq '^CI_DIFF_BASE=[0-9a-f]{40}$' "$GITHUB_ENV"; then
  echo 'Expected CI_DIFF_BASE to contain the resolved 40-character base SHA.' >&2
  exit 1
fi

CI_DIFF_BASE=$(sed -n 's/^CI_DIFF_BASE=//p' "$GITHUB_ENV" | tail -n 1)
CHANGED_PATHS=$(git diff --name-only --no-renames "$CI_DIFF_BASE" "$GITHUB_SHA")
if [ "${GITHUB_EVENT_NAME:-}" != pull_request ] || grep -Eq '^\.github/(workflows|scripts)/' <<< "$CHANGED_PATHS"; then
  for job in backend frontend e2e_web db; do
    if ! grep -Fxq "$job=true" "$GITHUB_OUTPUT"; then
      echo "Expected changed-scope output $job=true for full validation inputs." >&2
      exit 1
    fi
  done
elif grep -Eq '\.go$' <<< "$CHANGED_PATHS"; then
  for job in backend e2e_web; do
    if ! grep -Fxq "$job=true" "$GITHUB_OUTPUT"; then
      echo "Expected changed-scope output $job=true for Go changes." >&2
      exit 1
    fi
  done
fi

for job in backend frontend e2e_web db; do
  if ! grep -Eq "^$job=(true|false)$" "$GITHUB_OUTPUT"; then
    echo "Expected changed-scope output $job to be true or false." >&2
    exit 1
  fi
done

# Run the actual publication decision offline. Never call the GitHub CLI here.
bash .github/scripts/test-fork-release.sh

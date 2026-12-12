#!/usr/bin/env bash
set -euo pipefail

: "${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}"
: "${GITHUB_SHA:?GITHUB_SHA is required}"
: "${VERSION:?VERSION is required}"

if [ "$#" -eq 0 ]; then
  echo '::error::No release assets specified' >&2
  exit 1
fi

# gh also resolves unpublished drafts by their pending tag; the REST tag
# endpoint returns 404 and must not cause another release to be created.
RELEASE=$(gh release view "$VERSION" --repo "$GITHUB_REPOSITORY" \
  --json tagName,targetCommitish,isDraft,assets)
jq -e --arg tag "$VERSION" --arg sha "$GITHUB_SHA" \
  '.tagName == $tag and .targetCommitish == $sha and .isDraft == true' \
  <<< "$RELEASE" > /dev/null

for ASSET in "$@"; do
  if [ ! -f "$ASSET" ] || [ ! -s "$ASSET" ]; then
    echo "::error::Missing or empty release asset: $ASSET" >&2
    exit 1
  fi
done

gh release upload "$VERSION" --repo "$GITHUB_REPOSITORY" --clobber "$@"

RELEASE=$(gh release view "$VERSION" --repo "$GITHUB_REPOSITORY" \
  --json tagName,targetCommitish,isDraft,assets)
jq -e --arg tag "$VERSION" --arg sha "$GITHUB_SHA" \
  '.tagName == $tag and .targetCommitish == $sha and .isDraft == true' \
  <<< "$RELEASE" > /dev/null
for ASSET in "$@"; do
  SIZE=$(wc -c < "$ASSET" | tr -d '[:space:]')
  jq -e --arg name "${ASSET##*/}" --argjson size "$SIZE" \
    'any(.assets[]; .name == $name and .size == $size and .state == "uploaded")' \
    <<< "$RELEASE" > /dev/null
done

#!/usr/bin/env bash
set -euo pipefail

: "${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}"
: "${VERSION:?VERSION is required}"

# A workflow_run-triggered caller builds an older image commit than the default
# branch head, so GITHUB_SHA must not be assumed to be the release target.
RELEASE_SHA="${RELEASE_SOURCE_SHA:-$GITHUB_SHA}"
if [[ ! "$RELEASE_SHA" =~ ^[0-9a-f]{40}$ ]]; then
  echo '::error::Release source must be a full commit SHA' >&2
  exit 1
fi
if [ "$(git rev-parse HEAD)" != "$RELEASE_SHA" ]; then
  echo "::error::Checked out $(git rev-parse HEAD), expected $RELEASE_SHA" >&2
  exit 1
fi

if [ "$#" -eq 0 ]; then
  echo '::error::No release assets specified' >&2
  exit 1
fi

# gh also resolves unpublished drafts by their pending tag; the REST tag
# endpoint returns 404 and must not cause another release to be created.
RELEASE=$(gh release view "$VERSION" --repo "$GITHUB_REPOSITORY" \
  --json tagName,targetCommitish,isDraft,assets)
jq -e --arg tag "$VERSION" --arg sha "$RELEASE_SHA" \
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
jq -e --arg tag "$VERSION" --arg sha "$RELEASE_SHA" \
  '.tagName == $tag and .targetCommitish == $sha and .isDraft == true' \
  <<< "$RELEASE" > /dev/null
for ASSET in "$@"; do
  SIZE=$(wc -c < "$ASSET" | tr -d '[:space:]')
  jq -e --arg name "${ASSET##*/}" --argjson size "$SIZE" \
    'any(.assets[]; .name == $name and .size == $size and .state == "uploaded")' \
    <<< "$RELEASE" > /dev/null
done

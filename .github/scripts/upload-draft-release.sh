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

# By default only a draft may be uploaded to. The macOS split workflow
# back-fills its assets after the release is already published; only that
# caller sets UPLOAD_TO_PUBLISHED_MACOS, and only macOS-named files are then
# allowed so a published Linux/Windows asset can never be clobbered.
ALLOW_PUBLISHED="${UPLOAD_TO_PUBLISHED_MACOS:-}"
if [[ "$ALLOW_PUBLISHED" == '1' ]]; then
  jq -e --arg tag "$VERSION" --arg sha "$RELEASE_SHA" \
    '.tagName == $tag and .targetCommitish == $sha and .isDraft == false' \
    <<< "$RELEASE" > /dev/null
  for ASSET in "$@"; do
    NAME="${ASSET##*/}"
    case "$NAME" in
      new-api-macos-* | usage-statistics-macos-* | checksums-macos.txt | \
      *-mac-x64.dmg | *-mac-x64.zip | latest-mac.yml | checksums-electron-macos.txt) ;;
      *)
        echo "::error::Refusing to upload non-macOS asset to a published release: $NAME" >&2
        exit 1
        ;;
    esac
  done
else
  jq -e --arg tag "$VERSION" --arg sha "$RELEASE_SHA" \
    '.tagName == $tag and .targetCommitish == $sha and .isDraft == true' \
    <<< "$RELEASE" > /dev/null
fi

for ASSET in "$@"; do
  if [ ! -f "$ASSET" ] || [ ! -s "$ASSET" ]; then
    echo "::error::Missing or empty release asset: $ASSET" >&2
    exit 1
  fi
done

gh release upload "$VERSION" --repo "$GITHUB_REPOSITORY" --clobber "$@"

RELEASE=$(gh release view "$VERSION" --repo "$GITHUB_REPOSITORY" \
  --json tagName,targetCommitish,isDraft,assets)
if [[ "$ALLOW_PUBLISHED" == '1' ]]; then
  jq -e --arg tag "$VERSION" --arg sha "$RELEASE_SHA" \
    '.tagName == $tag and .targetCommitish == $sha and .isDraft == false' \
    <<< "$RELEASE" > /dev/null
else
  jq -e --arg tag "$VERSION" --arg sha "$RELEASE_SHA" \
    '.tagName == $tag and .targetCommitish == $sha and .isDraft == true' \
    <<< "$RELEASE" > /dev/null
fi
for ASSET in "$@"; do
  SIZE=$(wc -c < "$ASSET" | tr -d '[:space:]')
  jq -e --arg name "${ASSET##*/}" --argjson size "$SIZE" \
    'any(.assets[]; .name == $name and .size == $size and .state == "uploaded")' \
    <<< "$RELEASE" > /dev/null
done

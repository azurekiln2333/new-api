#!/usr/bin/env bash
set -euo pipefail

# Exercise the final step with a complete asset list and simulated API replies.
workflow=.github/workflows/fork-release-assets.yml
macos_workflow=.github/workflows/fork-release-macos.yaml

# Guard: a job-level `if:` (4-space indent, including `>-` multiline) may not
# reference the env context, which GitHub rejects at the job level. Step-level
# env and run blocks may still use it.
for WF in .github/workflows/release.yml .github/workflows/electron-build.yml \
  .github/workflows/fork-release-assets.yml .github/workflows/fork-release-macos.yaml; do
  job_ifs=$(awk '
    /^  [a-z_]+:$/ { injob=1; buf=""; next }
    injob && /^    if:/ { buf=$0; collecting=1; next }
    collecting && /^      [^ ]/ { buf=buf " " $0; next }
    collecting { print buf; collecting=0; injob=0 }
    injob && /^  [a-z_]+:$/ { injob=0 }
    END { if (collecting) print buf }
  ' "$WF")
  if grep -q 'env\.' <<< "$job_ifs"; then
    echo "A job-level if in $WF references the env context, which GitHub rejects" >&2
    exit 1
  fi
done

# Both reusable calls in the Linux/Windows release workflow must opt out of
# the macOS legs so an unschedulable macOS runner can never cancel the run.
release_calls=$(awk '/^  release_binaries:/,/^  publish_release:/' "$workflow")
if [[ $(grep -c 'platforms: linux-windows' <<< "$release_calls") -ne 2 ]]; then
  echo 'Both reusable calls must pass platforms: linux-windows' >&2
  exit 1
fi
# The publish gates must not let a cancelled or failed reusable job through:
# the macOS split removed those legs, so only success (or the published-tag
# skipped recovery branch) may proceed.
gates=$(awk '/^  electron_installers:/,/^    steps:/' "$workflow" | sed -n '/^    if:/,/^    runs-on:/p')
if grep -Eq "result == 'cancelled'|result == 'failure'" <<< "$gates"; then
  echo 'The publish gates must not admit cancelled or failure results' >&2
  exit 1
fi
# The macOS workflow must never mark a release latest and must only upload
# macOS-named assets; the publish step's notes must not be rewritten here.
if grep -q 'make_latest\|--latest' "$macos_workflow"; then
  echo 'The macOS back-fill workflow must not change the downloads latest pointer' >&2
  exit 1
fi

# A main image must not finish between the successful-image lookup and
# --latest. Resolve both queue names as Actions does for a main image run.
image_queue=$(sed -n '/^concurrency:$/,/^$/s/^  group: //p' .github/workflows/docker-fork.yml | sed 's|${{ github.ref }}|refs/heads/main|g')
release_queue=$(sed -n '/^  publish_release:$/,$s/^      group: //p' "$workflow")
if [[ -z "$image_queue" || "$release_queue" != "$image_queue" ]]; then
  echo 'Image publication can race the downloads latest check' >&2
  exit 1
fi
# Extract only the publish run block; the trigger step that follows is a
# separate YAML step and must not leak into the shell body.
script=$(awk '/^          ASSETS=\$\(gh release view/{inf=1} inf{print} /^          \} >> "\$GITHUB_STEP_SUMMARY"$/{exit}' "$workflow" | sed 's/^          //')
[[ -n "$script" ]]
export CUSTOM_VERSION=custom-20261214-abcdef0 RELEASE_SOURCE_SHA=abcdef0123456789abcdef0123456789abcdef01
export GITHUB_REPOSITORY=example/new-api
work=$(mktemp -d)
export GITHUB_STEP_SUMMARY="$work/summary"
export RUNNER_TEMP="$work"
trap 'rm -rf "$work"' EXIT

gh() {
  echo "$*" >> "$work/calls"
  case "$*" in
    *'--json assets'*)
      if [[ $linux == missing ]]; then
        for prefix in new-api usage-statistics; do
          printf '%s\n' "$prefix-arm64-$CUSTOM_VERSION" "$prefix-$CUSTOM_VERSION.exe"
        done
        printf '%s\n' checksums-{linux,windows}.txt latest{,-linux}.yml checksums-electron-{windows,linux}.txt
        printf '%s\n' "New-API-App-$CUSTOM_VERSION-"{windows-x64-setup.exe,windows-x64-portable.exe,linux-x86_64.AppImage,linux-amd64.deb}
      else
        for prefix in new-api usage-statistics; do
          printf '%s\n' "$prefix-$CUSTOM_VERSION" "$prefix-arm64-$CUSTOM_VERSION" "$prefix-$CUSTOM_VERSION.exe"
        done
        printf '%s\n' checksums-{linux,windows}.txt latest{,-linux}.yml checksums-electron-{windows,linux}.txt
        printf '%s\n' "New-API-App-$CUSTOM_VERSION-"{windows-x64-setup.exe,windows-x64-portable.exe,linux-x86_64.AppImage,linux-amd64.deb}
      fi ;;
    *'--json databaseId'*) echo 123 ;;
    *'--json url'*) echo 'https://example.org/release' ;;
    *'docker-fork.yml/runs?'*) echo "$image" ;;
    *'/releases/latest'*)
      if [[ $status != 200 ]]; then
        echo "gh: unavailable (HTTP $status)" >&2
        return 1
      fi
      echo "$latest" ;;
    'workflow run fork-release-macos.yaml '*) ;;
    'release edit '*|'api -X PATCH '*) ;;
    *) echo "Unexpected request: $*" >&2; return 1 ;;
  esac
}
export -f gh
export work image status latest linux
run_publish() {
  : > "$work/calls"
  : > "$GITHUB_STEP_SUMMARY"
  local body
  body=$(sed "s/\$[{}][{}] needs.draft_release.outputs.published }}/$1/g" <<< "$script")
  bash -euo pipefail -c "$body" > "$work/output"
}
linux=full
image=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
status=404
latest=older
run_publish true
grep -Fq 'Downloads latest = none' "$GITHUB_STEP_SUMMARY"
grep -Fq 'newer image' "$work/output"
if grep -Eq 'PATCH|release edit' "$work/calls"; then
  echo 'Recovery modified a published release' >&2
  exit 1
fi
status=403
if run_publish true; then echo 'Permission error was ignored' >&2; exit 1; fi
status=200
run_publish false
grep -Fq 'make_latest=false' "$work/calls"
grep -Fq 'Downloads latest = older' "$GITHUB_STEP_SUMMARY"
grep -Fq 'Promotion requested = no' "$GITHUB_STEP_SUMMARY"
image=$RELEASE_SOURCE_SHA
status=404
if run_publish false; then echo 'Promotion accepted a missing latest release' >&2; exit 1; fi
status=200
if run_publish false; then echo 'Promotion accepted the wrong latest tag' >&2; exit 1; fi
latest=$CUSTOM_VERSION
run_publish false
grep -Fq -- '--latest' "$work/calls"
grep -Fq 'Promotion requested = yes' "$GITHUB_STEP_SUMMARY"

# The trigger is a separate YAML step, so the simulated publish body never
# logs it. Assert statically that a fresh publish (not a same-tag recovery)
# dispatches the macOS workflow with the exact tag and the full source SHA.
trigger_step=$(awk '/name: Trigger the macOS back-fill workflow/,/^$/' "$workflow")
if ! grep -Fq "if: needs.draft_release.outputs.published != 'true'" <<< "$trigger_step"; then
  echo 'The macOS back-fill trigger is not gated to a fresh publish' >&2
  exit 1
fi
grep -Fq 'continue-on-error: true' <<< "$trigger_step"
grep -Fq 'gh workflow run fork-release-macos.yaml' <<< "$trigger_step"
grep -Fq -- '-f "release_tag=$CUSTOM_VERSION"' <<< "$trigger_step"
grep -Fq -- '-f "source_sha=$RELEASE_SOURCE_SHA"' <<< "$trigger_step"

# A missing Linux server binary still blocks publication even though the
# workflow no longer contains any macOS job to blame.
linux=missing
if run_publish false; then
  echo 'A missing Linux server binary was published' >&2
  exit 1
fi
grep -Fq 'Missing release asset' "$work/output"
linux=full
run_publish false
grep -Fq -- '--latest' "$work/calls"

# The publish step must not rewrite the release notes or check macOS assets.
if grep -Fq 'notes-file' "$work/calls"; then
  echo 'The Linux/Windows publish step rewrote the release notes' >&2
  exit 1
fi
if grep -Fq 'macos' <<< "$script"; then
  echo 'The publish step still references macOS assets' >&2
  exit 1
fi

# A later change on main does not prove the release API will reject the image commit.
preflight=$(sed -n '/^          git fetch .*refs\/heads\/main$/,/^          fi$/p' "$workflow")
[[ -n "$preflight" ]]
git() {
  case "$1" in
    fetch) return 0 ;;
    diff) return 1 ;;
    *) return 2 ;;
  esac
}
export -f git
bash -euo pipefail -c "$preflight" > "$work/output"
grep -Fq '::warning::' "$work/output"

# The macOS back-fill script refuses any non-macOS filename against a
# published release and accepts the macOS set.
upload=.github/scripts/upload-draft-release.sh
unset -f git
git() { [[ $1 == rev-parse ]] && echo "$RELEASE_SOURCE_SHA" || return 1; }
export -f git
# jq is not installed on every test host; the draft/published assertion and
# the post-upload asset verification both just need a successful parse here.
jq() { return 0; }
export -f jq
declare -a uploaded_files=()
gh() {
  case "$*" in
    *'--json tagName,targetCommitish,isDraft,assets'*)
      printf '{"tagName":"%s","targetCommitish":"%s","isDraft":false,"assets":[' \
        "$CUSTOM_VERSION" "$RELEASE_SOURCE_SHA"
      local first=1 f sz
      for f in "${uploaded_files[@]:-}"; do
        [[ -n "$f" ]] || continue
        sz=$(wc -c < "$f" | tr -d '[:space:]')
        [[ $first == 1 ]] || printf ','
        first=0
        printf '{"name":"%s","size":%s,"state":"uploaded"}' "${f##*/}" "$sz"
      done
      printf ']}' ;;
    'release upload '*)
      shift; shift; shift # release upload <tag>
      while [[ $# -gt 0 ]]; do
        case "$1" in
          --repo) shift 2 ;;
          --clobber) shift ;;
          *) uploaded_files+=("$1"); shift ;;
        esac
      done ;;
    *) echo "Unexpected request: $*" >&2; return 1 ;;
  esac
}
export -f gh
export VERSION=$CUSTOM_VERSION
export UPLOAD_TO_PUBLISHED_MACOS=1
mkdir -p "$work/assets"
pushd "$work/assets" > /dev/null
for ASSET in "new-api-macos-$CUSTOM_VERSION" "usage-statistics-macos-$CUSTOM_VERSION" \
  checksums-macos.txt "New-API-App-$CUSTOM_VERSION-mac-x64.dmg" \
  "New-API-App-$CUSTOM_VERSION-mac-x64.zip" latest-mac.yml checksums-electron-macos.txt \
  "new-api-$CUSTOM_VERSION"; do
  printf x > "$ASSET"
done
bash "$OLDPWD/$upload" "new-api-macos-$CUSTOM_VERSION" \
  "usage-statistics-macos-$CUSTOM_VERSION" checksums-macos.txt \
  "New-API-App-$CUSTOM_VERSION-mac-x64.dmg" "New-API-App-$CUSTOM_VERSION-mac-x64.zip" \
  latest-mac.yml checksums-electron-macos.txt > "$work/output"
uploaded_files=()
if bash "$OLDPWD/$upload" "new-api-$CUSTOM_VERSION" > "$work/output" 2>&1; then
  echo 'The macOS back-fill uploaded a Linux server binary to a published release' >&2
  exit 1
fi
grep -Fq 'Refusing to upload non-macOS asset' "$work/output"
popd > /dev/null
rm -rf "$work/assets"

#!/usr/bin/env bash
set -euo pipefail

# Exercise the final step with a complete asset list and simulated API replies.
workflow=.github/workflows/fork-release-assets.yml
# A main image must not finish between the successful-image lookup and
# --latest. Resolve both queue names as Actions does for a main image run.
image_queue=$(sed -n '/^concurrency:$/,/^$/s/^  group: //p' .github/workflows/docker-fork.yml | sed 's|${{ github.ref }}|refs/heads/main|g')
release_queue=$(sed -n '/^  publish_release:$/,$s/^      group: //p' "$workflow")
if [[ -z "$image_queue" || "$release_queue" != "$image_queue" ]]; then
  echo 'Image publication can race the downloads latest check' >&2
  exit 1
fi
script=$(sed -n '/^          ASSETS=$(gh release view/,$p' "$workflow" | sed 's/^          //')
[[ -n "$script" ]]
export CUSTOM_VERSION=custom-20261214-abcdef0 RELEASE_SOURCE_SHA=abcdef0123456789abcdef0123456789abcdef01
export GITHUB_REPOSITORY=example/new-api
work=$(mktemp -d)
export GITHUB_STEP_SUMMARY="$work/summary"
export RUNNER_TEMP="$work"
trap 'rm -f "$work/summary" "$work/calls" "$work/output" "$work/notes.md"; rmdir "$work"' EXIT

gh() {
  echo "$*" >> "$work/calls"
  case "$*" in
    *'--json assets'*)
      if [[ $macos == missing ]]; then
        for prefix in new-api usage-statistics; do
          printf '%s\n' "$prefix-$CUSTOM_VERSION" "$prefix-arm64-$CUSTOM_VERSION" "$prefix-$CUSTOM_VERSION.exe"
        done
        printf '%s\n' checksums-{linux,windows}.txt latest{,-linux}.yml checksums-electron-{windows,linux}.txt
        printf '%s\n' "New-API-App-$CUSTOM_VERSION-"{windows-x64-setup.exe,windows-x64-portable.exe,linux-x86_64.AppImage,linux-amd64.deb}
      elif [[ $linux == missing ]]; then
        for prefix in new-api usage-statistics; do
          printf '%s\n' "$prefix-arm64-$CUSTOM_VERSION" "$prefix-macos-$CUSTOM_VERSION" "$prefix-$CUSTOM_VERSION.exe"
        done
        printf '%s\n' checksums-{linux,macos,windows}.txt latest{,-linux,-mac}.yml checksums-electron-{windows,linux,macos}.txt
        printf '%s\n' "New-API-App-$CUSTOM_VERSION-"{windows-x64-setup.exe,windows-x64-portable.exe,linux-x86_64.AppImage,linux-amd64.deb,mac-x64.dmg,mac-x64.zip}
      else
        for prefix in new-api usage-statistics; do
          printf '%s\n' "$prefix-$CUSTOM_VERSION" "$prefix-arm64-$CUSTOM_VERSION" "$prefix-macos-$CUSTOM_VERSION" "$prefix-$CUSTOM_VERSION.exe"
        done
        printf '%s\n' checksums-{linux,macos,windows}.txt latest{,-linux,-mac}.yml checksums-electron-{windows,linux,macos}.txt
        printf '%s\n' "New-API-App-$CUSTOM_VERSION-"{windows-x64-setup.exe,windows-x64-portable.exe,linux-x86_64.AppImage,linux-amd64.deb,mac-x64.dmg,mac-x64.zip}
      fi ;;
    *'--json databaseId'*) echo 123 ;;
    *'--json body'*) printf 'Automated custom build of new-api.\n' ;;
    *'--json url'*) echo 'https://example.org/release' ;;
    *'docker-fork.yml/runs?'*) echo "$image" ;;
    *'/releases/latest'*)
      if [[ $status != 200 ]]; then
        echo "gh: unavailable (HTTP $status)" >&2
        return 1
      fi
      echo "$latest" ;;
    'release edit '*--notes-file*) ;;
    'api -X PATCH '*|'release edit '*) ;;
    *) echo "Unexpected request: $*" >&2; return 1 ;;
  esac
}
export -f gh
export work image status latest macos linux
run_publish() {
  : > "$work/calls"
  : > "$GITHUB_STEP_SUMMARY"
  local body
  body=$(sed "s/\$[{}][{}] needs.draft_release.outputs.published }}/$1/g" <<< "$script")
  bash -euo pipefail -c "$body" > "$work/output"
}
macos=full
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

# A cancelled macOS leg must not block publication: the release promotes with
# Linux/Windows assets only, and the notes gain the missing-macOS line.
macos=missing
run_publish false
grep -Fq -- '--latest' "$work/calls"
grep -Fq 'notes-file' "$work/calls"
macos=full
run_publish false
if grep -Fq 'notes-file' "$work/calls"; then
  echo 'Full assets rewrote the release notes' >&2
  exit 1
fi

# A failed reusable job (runner never acquired) with every required
# Linux/Windows file still publishes and becomes the downloads latest.
# A missing Linux file blocks publication even when the job only "failed" on
# the macOS runner.
linux=missing
if run_publish false; then
  echo 'A missing Linux server binary was published' >&2
  exit 1
fi
grep -Fq 'Missing release asset' "$work/output"
linux=full
run_publish false
grep -Fq -- '--latest' "$work/calls"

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

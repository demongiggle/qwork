#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ $# != 1 && ( $# != 2 || $2 != --dry-run ) ]]; then
  echo "Usage: $0 TAG [--dry-run]" >&2
  exit 2
fi
tag=$1
head=$(git rev-parse HEAD)
check_tree() {
  local status remote_tags
  status=$(git status --porcelain --untracked-files=all)
  if [[ -n "$status" || $(git branch --show-current) != main || $(git rev-parse HEAD) != "$head" ]]; then
    echo "Release requires a clean, unchanged main branch" >&2
    exit 1
  fi
  git fetch --no-tags origin +refs/heads/main:refs/remotes/origin/main
  if [[ "$head" != "$(git rev-parse origin/main)" ]]; then
    echo "Synchronize main with origin/main first" >&2
    exit 1
  fi
  remote_tags=$(git ls-remote --tags --refs origin | cut -f2 | sed 's|^refs/tags/||')
  # A local tag must never substitute for a missing published candidate.
  go run ./cmd/release "$tag" <<< "$remote_tags"
  { git tag --list && printf '%s\n' "$remote_tags"; } | go run ./cmd/release "$tag"
}
check_tree
go test ./... -count=1
check_tree
if [[ ${2:-} == --dry-run ]]; then
  echo "Dry run passed for $tag at $head"
  exit 0
fi
git tag -a "$tag" "$head" -m "qwork $tag"
git push origin "refs/tags/$tag"

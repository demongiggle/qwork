#!/usr/bin/env bash
set -euo pipefail
version=$1
output=$2
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir "$output"
for arch in amd64 arm64; do
  make zip GOARCH="$arch" VERSION="$version" DIST_ROOT="$stage"
  cp "$stage/qwork-linux-$arch/bin/qwork" "$output/qwork-linux-$arch"
  cp "$stage/qwork-windows-$arch/bin/qwork.exe" "$output/qwork-windows-$arch.exe"
  cp "$stage/qwork-$version-"*-"$arch.zip" "$output/"
done
(cd "$output" && sha256sum qwork-* > SHA256SUMS)
python3 -B scripts/verify.py "$output" "$version"

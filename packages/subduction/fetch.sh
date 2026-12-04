#!/bin/sh
# Puts the pinned Subduction server for one architecture (amd64 or arm64) in bin/, for the release build to embed.
# Run by the packages workflow before `go build`. pin.sh changes the four values below (the "subduction nightly"
# workflow runs it).
set -eu
TAG="v0.23.0-nightly.2026-12-03"
VER="0.23.0"
SUM_AMD64="5c68ed01c6a534b69f35645977f205250d3dbef627984f68ae4d35f29b392258"
SUM_ARM64="1d3bae61f738e256f589b30792476dc9ff8c4a4567ac271c2cdf85319cd30f91"
case "$1" in
  amd64) asset="subduction-linux-x86_64-$VER"; sum="$SUM_AMD64" ;;
  arm64) asset="subduction-linux-aarch64-$VER"; sum="$SUM_ARM64" ;;
  *) echo "usage: fetch.sh amd64|arm64" >&2; exit 1 ;;
esac
cd "$(dirname "$0")"
curl -fsSL -o bin/subduction_cli.tmp "https://github.com/inkandswitch/subduction/releases/download/$TAG/$asset"
echo "$sum  bin/subduction_cli.tmp" | sha256sum -c - >/dev/null || { echo "$asset doesn't match its pinned sha256" >&2; rm -f bin/subduction_cli.tmp; exit 1; }
mv bin/subduction_cli.tmp bin/subduction_cli
echo "$TAG" > bin/TAG

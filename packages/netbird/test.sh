#!/bin/sh
# Builds the real server for this machine (fetch.sh) and runs the end-to-end test, which `go test` alone skips. The
# packages workflow runs it on every pull request. Building takes minutes, so it's only done for a VERSION that has no
# release yet.
set -eu
cd "$(dirname "$0")"
tag="netbird-$(cat VERSION)"
if git ls-remote --exit-code --tags "https://github.com/sparkstonepdx/nook-catalog" "refs/tags/$tag" >/dev/null; then
  echo "$tag is released already: nothing to build"
  exit 0
fi
./fetch.sh amd64
go test -count=1 -run TestEndToEnd -v .

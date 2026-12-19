#!/bin/sh
# Runs the real worker on the real runtime: fetches what the release embeds for this machine (fetch.sh), then the
# end-to-end test, which `go test` alone skips. The packages workflow runs it on every pull request.
set -eu
cd "$(dirname "$0")"
case "$(uname -m)" in
  x86_64) architecture=amd64 ;;
  aarch64 | arm64) architecture=arm64 ;;
  *) echo "no workerd build for $(uname -m)" >&2; exit 1 ;;
esac
./fetch.sh "$architecture"
go test -count=1 -run TestEndToEnd -v .

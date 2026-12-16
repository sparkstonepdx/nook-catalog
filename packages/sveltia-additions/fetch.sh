#!/bin/sh
# Puts what the release build embeds in bin/, for one architecture (amd64 or arm64): workerd.gz, Cloudflare's own
# release asset, checked against its pinned sha256, and worker.js, @sveltia/cms-additions bundled into one module
# with the exact packages worker/package-lock.json pins (npm checks each against its integrity hash; no package's
# install script runs). Run by the packages workflow before `go build`. Needs curl, sha256sum, node and npm.
#
# A newer worker: change its version in worker/package.json, run `npm install --package-lock-only --ignore-scripts`
# there, read upstream's release notes for a change to wrangler.jsonc (config.capnp is ours of it), bump VERSION.
# A newer workerd: change the tag and both sums below (sha256sum of each .gz asset of the release), bump VERSION.
set -eu
WORKERD_TAG="v1.20261214.1"
WORKERD_SUM_AMD64="065e22905f5a8ab872fdedf3386bc21a5ee0e301ffd84a83f53e9b422895983e"
WORKERD_SUM_ARM64="f721fae3551a89faffe5f89432865bc49c7816f2c4dd6212fd55a4686ec12f2e"
case "${1:-}" in
  amd64) asset="workerd-linux-64.gz"; sum="$WORKERD_SUM_AMD64" ;;
  arm64) asset="workerd-linux-arm64.gz"; sum="$WORKERD_SUM_ARM64" ;;
  *) echo "usage: fetch.sh amd64|arm64" >&2; exit 1 ;;
esac
cd "$(dirname "$0")"
curl -fsSL -o bin/workerd.gz.tmp "https://github.com/cloudflare/workerd/releases/download/$WORKERD_TAG/$asset"
echo "$sum  bin/workerd.gz.tmp" | sha256sum -c - >/dev/null || { echo "$asset doesn't match its pinned sha256" >&2; rm -f bin/workerd.gz.tmp; exit 1; }
mv bin/workerd.gz.tmp bin/workerd.gz
cd worker
npm ci --ignore-scripts --no-audit --no-fund >/dev/null
# as wrangler bundles a Worker: one ES module, the runtime's own modules left as imports
node node_modules/esbuild/bin/esbuild @sveltia/cms-additions/cloudflare --bundle --format=esm --platform=neutral \
  --conditions=workerd,worker,browser --main-fields=browser,module,main "--external:cloudflare:*" "--external:node:*" \
  --target=es2024 --minify --log-level=warning --outfile=../bin/worker.js

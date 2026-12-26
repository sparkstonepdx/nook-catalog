#!/bin/sh
# Builds what the release embeds, bin/netbird-server.gz, for one architecture (amd64 or arm64), from NetBird's source at
# the commits pinned below: the dashboard, then the server with server.patch and server/ added and the dashboard in it.
# Run by the packages workflow before `go build`. Needs an x86-64 machine with git, go, node, npm, curl, and python3 or
# unzip. The _build folder is kept, so the second architecture reuses the dashboard.
#
# A newer NetBird: change the versions and commits here (git ls-remote --tags), run test.sh, set VERSION (README.md). If
# server.patch doesn't apply, make its few changes by hand in _build/netbird and save `git diff` there over it.
set -eu
SERVER_VERSION="v0.86.0"
SERVER_COMMIT="238c80ebf915cd3492dd06eac0d2db18592d8590"
DASHBOARD_VERSION="v2.104.0"
DASHBOARD_COMMIT="5ac38c8ab4455e7dff50b3fc684dd8abd5051182"
# the dashboard's remote desktop client; the version is in the dashboard's own .github/workflows
IRONRDP="https://github.com/netbirdio/IronRDP/releases/download/v0.0.2"
IRONRDP_JS_SUM="d325a35d6c86d7a83f0ca48079898323ec03d96c6f93ba2f824317476bcda207"
IRONRDP_WASM_SUM="7f83df3fdd07985e90e74f932aa9a0ad4fa3debb07d36b3430004f1b2c20ae33"
# the C compiler for SQLite: one download builds static binaries for both architectures
ZIG="https://files.pythonhosted.org/packages/59/e3/2a34676370a11c36b7cd04ffb2439c1089c0530cf4b01408c77cf7f8d9c3/ziglang-0.17.1-py3-none-manylinux_2_12_x86_64.manylinux2010_x86_64.musllinux_1_1_x86_64.whl"
ZIG_SUM="ea6cc5d87b033cf0aedfbc8f9549a908cae6c50ac31f1698188fa48a74524b54"

architecture="${1:-}"
case "$architecture" in
  amd64) target="x86_64-linux-musl" ;;
  arm64) target="aarch64-linux-musl" ;;
  *) echo "usage: fetch.sh amd64|arm64" >&2; exit 1 ;;
esac
cd "$(dirname "$0")"
package="$PWD"
mkdir -p _build
cd _build

checkout() { # FOLDER REPOSITORY COMMIT
  if [ "$(git -C "$1" rev-parse HEAD 2>/dev/null)" != "$3" ] || [ ! -d "$1/.git" ]; then
    rm -rf "$1"
    git init -q "$1"
    git -C "$1" fetch -q --depth 1 "https://github.com/netbirdio/$2" "$3"
    git -C "$1" -c advice.detachedHead=false checkout -q FETCH_HEAD
  fi
}

download() { # FILE URL SHA256
  if echo "$3  $1" | sha256sum -c - >/dev/null 2>&1; then return; fi
  curl -fsSL -o "$1" "$2"
  echo "$3  $1" | sha256sum -c - >/dev/null || { echo "$2 doesn't match its pinned sha256" >&2; rm -f "$1"; exit 1; }
}

checkout dashboard dashboard "$DASHBOARD_COMMIT"
if [ ! -f dashboard/out/index.html ]; then
  mkdir -p dashboard/public/ironrdp-pkg
  download dashboard/public/ironrdp-pkg/ironrdp_web.js "$IRONRDP/ironrdp_web.js" "$IRONRDP_JS_SUM"
  download dashboard/public/ironrdp-pkg/ironrdp_web_bg.wasm "$IRONRDP/ironrdp_web_bg.wasm" "$IRONRDP_WASM_SUM"
  (cd dashboard && npm ci --ignore-scripts --no-audit --no-fund >/dev/null &&
    NEXT_TELEMETRY_DISABLED=1 NEXT_PUBLIC_DASHBOARD_VERSION="$DASHBOARD_VERSION" npm run build >/dev/null)
fi

if [ ! -x zig/ziglang/zig ]; then
  download zig.whl "$ZIG" "$ZIG_SUM"
  python3 -m zipfile -e zig.whl zig 2>/dev/null || unzip -q zig.whl -d zig
  chmod +x zig/ziglang/zig
fi
printf '#!/bin/sh\nexec "%s/zig/ziglang/zig" cc -target %s "$@"\n' "$PWD" "$target" > "cc-$architecture"
chmod +x "cc-$architecture"

checkout netbird netbird "$SERVER_COMMIT"
cd netbird
git checkout -q -- .
git clean -fdq
git apply "$package/server.patch"
mkdir combined/nook
cp "$package/server/dashboard.go" "$package/server/admin.go" combined/nook/
cp -r ../dashboard/out combined/nook/dashboard
printf 'package nook\n\nimport (\n\t"embed"\n\t"io/fs"\n)\n\n//go:embed all:dashboard\nvar built embed.FS\n\nvar DashboardFiles, _ = fs.Sub(built, "dashboard")\n' > combined/nook/files.go
CC="$package/_build/cc-$architecture" CGO_ENABLED=1 GOOS=linux GOARCH="$architecture" GOTOOLCHAIN=auto go build -trimpath \
  -ldflags "-s -w -linkmode external -extldflags -static -X github.com/netbirdio/netbird/version.version=${SERVER_VERSION#v}" \
  -o ../netbird-server ./combined
cd ..
gzip -n -c netbird-server > "$package/bin/netbird-server.gz.new"
mv "$package/bin/netbird-server.gz.new" "$package/bin/netbird-server.gz"

#!/usr/bin/env bash
# Build the browser bundle into web/dist.
#
#   scripts/build-web.sh [version]
#
# Serve the result with any static file server; there is nothing dynamic in it.
set -euo pipefail

cd "$(dirname "$0")/.."

version="${1:-${SURMISE_VERSION:-dev}}"
out=web/dist

rm -rf "$out"
mkdir -p "$out/vendor"

# The wasm and wasm_exec.js must come from the same toolchain — a mismatched
# pair fails to instantiate — which is why wasm_exec.js is copied here every
# time and never committed.
echo "building $version for js/wasm"
GOOS=js GOARCH=wasm go build -trimpath \
	-ldflags "-s -w -X github.com/nxck2005/surmise/internal/build.version=$version" \
	-o "$out/surmise.wasm" .

goroot=$(go env GOROOT)
if [ -f "$goroot/lib/wasm/wasm_exec.js" ]; then
	cp "$goroot/lib/wasm/wasm_exec.js" "$out/"
elif [ -f "$goroot/misc/wasm/wasm_exec.js" ]; then
	# Go moved this in 1.24; keep working on an older toolchain.
	cp "$goroot/misc/wasm/wasm_exec.js" "$out/"
else
	echo "cannot find wasm_exec.js under $goroot" >&2
	exit 1
fi

# xterm.js is pinned in web/package.json and copied out of node_modules rather
# than fetched from a CDN, so a build is reproducible and the page works with no
# third-party host involved.
# --ignore-scripts: nothing here needs a lifecycle script, and the deploy job
# that runs this holds the Cloudflare token later on.
npm ci --ignore-scripts --prefix web --silent
cp web/node_modules/@xterm/xterm/lib/xterm.js "$out/vendor/"
cp web/node_modules/@xterm/xterm/css/xterm.css "$out/vendor/"
cp web/node_modules/@xterm/addon-fit/lib/addon-fit.js "$out/vendor/"

cp web/index.html web/style.css web/boot.js web/clipboard.js "$out/"
cp web/favicon.svg web/apple-touch-icon.png "$out/"
# Read by Cloudflare at deploy time, not served. A local static server will
# serve it as a file, which is harmless.
cp web/_headers "$out/"

# Cache-bust the wasm. index.html is served with no-cache and names a URL that
# changes with the build, so a deploy is picked up immediately while the wasm
# itself can be cached hard.
stamp=$(sha256sum "$out/surmise.wasm" | cut -c1-12)
sed -i.bak "s|return \"surmise.wasm\";|return \"surmise.wasm?v=$stamp\";|" "$out/boot.js"
rm -f "$out/boot.js.bak"
# sed succeeds whether or not it matched. If boot.js stops spelling the line
# this way, the page would ask for the old cached wasm with the new JS beside
# it, so a miss fails the build instead.
if ! grep -q "surmise.wasm?v=$stamp" "$out/boot.js"; then
	echo "build-web.sh: the wasm cache-bust did not match boot.js" >&2
	exit 1
fi
# The preload to the same URL must carry the same query, or the browser starts
# a second request and the preload is wasted.
sed -i.bak "s|href=\"surmise.wasm\"|href=\"surmise.wasm?v=$stamp\"|" "$out/index.html"
rm -f "$out/index.html.bak"
if ! grep -q "href=\"surmise.wasm?v=$stamp\"" "$out/index.html"; then
	echo "build-web.sh: the wasm preload did not match index.html" >&2
	exit 1
fi

size=$(wc -c <"$out/surmise.wasm")
printf 'built %s\n  wasm: %.1f MB raw\n' "$out" "$(echo "$size" | awk '{print $1/1048576}')"
echo "  serve it with: python3 -m http.server -d $out"

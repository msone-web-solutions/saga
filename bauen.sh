#!/bin/bash
# Builds the web UI (web/ → web/dist) and the Go binary that embeds it.
#   ./bauen.sh            for this machine → ./saga
#   ./bauen.sh package    Linux package (amd64, arm64) → dist/saga-<version>-linux.tar.gz
#                         (old name "paket" still works)
set -euo pipefail
cd "$(dirname "$0")"
(cd web && { [ -d node_modules ] || npm ci --no-audit --no-fund; } && npm run build)
touch web/dist/.gitkeep # Vite empties dist/; go:embed needs the folder even without a build
if [ "${1:-}" = "package" ] || [ "${1:-}" = "paket" ]; then
	version=$(git describe --always --dirty 2>/dev/null || date +%Y%m%d)
	ziel=dist/saga-$version-linux
	rm -rf "$ziel" && mkdir -p "$ziel/docs"
	for a in amd64 arm64; do
		CGO_ENABLED=0 GOOS=linux GOARCH=$a go build -trimpath -ldflags="-s -w" -o "$ziel/saga-linux-$a" .
	done
	cp -r deploy/systemd deploy/proxy deploy/install.sh "$ziel/"
	cp -r images "$ziel/"
	cp docs/*.md README.md SECURITY.md LICENSE THIRD-PARTY-NOTICES.md "$ziel/docs/" 2>/dev/null || true
	tar -C dist -czf "$ziel.tar.gz" "$(basename "$ziel")"
	echo "done: $ziel.tar.gz"
	exit 0
fi
go build -o saga .
echo "done: ./saga (with web UI)"

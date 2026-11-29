#!/bin/bash
# Baut die Weboberfläche (web/ → web/dist) und das Go-Binary, das sie einbettet.
#   ./bauen.sh          für diesen Rechner → ./saga
#   ./bauen.sh paket    Linux-Paket (amd64, arm64) → dist/saga-<version>-linux.tar.gz
set -euo pipefail
cd "$(dirname "$0")"
(cd web && { [ -d node_modules ] || npm ci --no-audit --no-fund; } && npm run build)
touch web/dist/.gitkeep # Vite leert dist/; go:embed braucht den Ordner auch ohne Bau
if [ "${1:-}" = "paket" ]; then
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
	echo "fertig: $ziel.tar.gz"
	exit 0
fi
go build -o saga .
echo "fertig: ./saga (mit Oberfläche)"

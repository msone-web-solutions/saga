#!/bin/bash
# Baut die Weboberfläche (web/ → web/dist) und das Go-Binary, das sie einbettet.
set -euo pipefail
cd "$(dirname "$0")"
(cd web && { [ -d node_modules ] || npm ci --no-audit --no-fund; } && npm run build)
touch web/dist/.gitkeep # Vite leert dist/; go:embed braucht den Ordner auch ohne Bau
go build -o saga .
echo "fertig: ./saga (mit Oberfläche)"

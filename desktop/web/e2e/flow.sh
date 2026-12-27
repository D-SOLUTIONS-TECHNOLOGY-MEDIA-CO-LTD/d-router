#!/bin/bash
# Builds the real app for a browser, with keys in a file, and runs flow.spec.ts on it.
set -euo pipefail
cd "$(dirname "$0")/.."
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
export CGO_ENABLED=0 DROUTER_APP=$out/app DROUTER_CLI=$out/drouter
npm run build
(cd .. && go build -tags server -o "$DROUTER_APP" .)
(cd ../.. && go build -o "$DROUTER_CLI" ./cmd/drouter)
npx playwright test -c playwright.flow.config.ts --trace off "$@"

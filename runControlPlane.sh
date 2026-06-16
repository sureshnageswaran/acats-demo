#!/usr/bin/env bash
# Run the Control Plane UI. Loads .env if present, then runs from the repo root.
set -euo pipefail
cd "$(dirname "$0")"
[ -f .env ] && set -a && . ./.env && set +a
go run ./cmd/controlplane

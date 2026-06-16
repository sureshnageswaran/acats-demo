#!/usr/bin/env bash
# Run the LLM stub (stands in for a model endpoint). Loads .env if present.
set -euo pipefail
cd "$(dirname "$0")"
[ -f .env ] && set -a && . ./.env && set +a
go run ./cmd/llmstub

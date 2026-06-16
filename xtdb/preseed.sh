#!/usr/bin/env bash
# Seed the local XTDB instance from seed.sql. Resolves seed.sql relative to
# this script so it works from any checkout location.
set -euo pipefail
DIR="$(cd "$(dirname "$0")" && pwd)"
psql -h "${XTDB_HOST:-localhost}" -p "${XTDB_PORT:-5432}" -d "${XTDB_DB:-xtdb}" -U "${XTDB_USER:-xtdb}" -f "$DIR/seed.sql"

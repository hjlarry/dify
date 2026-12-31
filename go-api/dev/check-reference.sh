#!/usr/bin/env bash
# Run the locked verifier in its original sibling layout without placing a
# Python checkout in the runtime source tree.
set -euo pipefail
REFERENCE_API="${REFERENCE_API:-}"
cd "$(dirname "$0")/.."
ref=59bbccaa06b23ffe56217a00dce158bc640de818
dir="$(mktemp -d /tmp/dify-go-reference.XXXXXXXX)"
trap 'rm -rf "$dir"' EXIT
mkdir "$dir/go-api"
cp -R harness "$dir/go-api/"
ln -s "$PWD/spec" "$dir/go-api/spec"

case "$1" in
  check-schema)
    if [[ -n "$REFERENCE_API" ]]; then
      ln -s "$REFERENCE_API" "$dir/api"
    elif [[ "$(postgres --version | awk '{print int($3)}')" -lt 18 ]]; then
      # The schema check only needs the original UUIDv7 migration on PG <18.
      git -C .. archive "$ref" 'api/migrations/versions/*-1c9ba48be8e4_*.py' | tar -x -C "$dir"
    fi
    "$dir/go-api/harness/check_schema.sh"
    ;;
  check-reference)
    if [[ "$REFERENCE_API" != /* || ! -f "$REFERENCE_API/pyproject.toml" || ! -x "$REFERENCE_API/.venv/bin/python" ]]; then
      echo 'Set REFERENCE_API to the absolute path of a prepared 1.21.1 api directory. See README.md.' >&2
      exit 1
    fi
    # S11 names the pre-43d8c3715a9 tracing path. Require the moved
    # implementation even when a stale local __pycache__ still exists.
    for path in domain/tracing/trace_run_agg.py services/tracing/delivery.py services/tracing/providers.py extensions/tracing.py; do
      if [[ ! -f "$REFERENCE_API/$path" ]]; then
        echo "Missing 1.21.1 tracing source $path" >&2
        exit 1
      fi
    done
    echo 'S11 api/core/ops/ moved to api/{domain,services}/tracing/ at 43d8c3715a9'
    mkdir -p "$dir/api/core"
    for path in "$REFERENCE_API"/*; do
      [[ "$(basename "$path")" == core ]] || ln -s "$path" "$dir/api/"
    done
    for path in "$REFERENCE_API"/core/*; do
      [[ "$(basename "$path")" == ops ]] || ln -s "$path" "$dir/api/core/"
    done
    ln -s "$REFERENCE_API/services/tracing" "$dir/api/core/ops"
    ln -s "$PWD/../web" "$dir/web"
    ln -s "$PWD/golden" "$dir/go-api/golden"
    cd "$dir/go-api"
    DISABLE_TELEMETRY=true ENTERPRISE_TELEMETRY_ENABLED=false TELEMETRY_FALLBACK_ENDPOINT= \
      "$REFERENCE_API/.venv/bin/python" -B harness/check_reference.py
    ;;
  *) exit 2 ;;
esac

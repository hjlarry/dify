#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
exec uv run --no-project --with pyyaml==6.0.3 python -B harness/verify_slice.py "$@"

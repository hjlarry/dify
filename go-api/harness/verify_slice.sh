#!/usr/bin/env bash
set -euo pipefail

SLICE="${1:-S00}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
GO_API_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${GO_API_DIR}"

echo "============================================================"
echo " Dify go-api Verification Gate — Slice: ${SLICE}"
echo "============================================================"

# 1. Spec & Golden immutability guard (always enforced when lock file exists)
if [[ -f harness/spec_hashes.sha256 ]]; then
  echo "[1/5] Verifying spec/ and golden/ integrity hashes..."
  python3 harness/lock_spec_hashes.py --verify
else
  echo "[1/5] WARNING: harness/spec_hashes.sha256 missing (run 'make lock-spec')."
fi

# 2. Pragmatic DDD boundaries, forbidden scope & anti-stub checks
echo "[2/5] Running DDD boundary, forbidden-scope & anti-stub gate..."
python3 harness/check_architecture.py

# 3. Compile & static analysis
echo "[3/5] Running go build & static analysis..."
go build ./...
go vet ./...
if command -v golangci-lint >/dev/null 2>&1; then
  golangci-lint run ./...
fi

# 4. Race-enabled test suite (incl. cross-language Python->Go crypto parity!)
echo "[4/5] Running go test -race -count=1 ./..."
go test -race -count=1 ./...

# 5. Live Golden HTTP/SSE verification for the target slice
if compgen -G "golden/fixtures/${SLICE}_*.json" >/dev/null; then
  echo "[5/5] Running live Golden HTTP/SSE diff for slice ${SLICE}..."
  PORT="${VERIFY_PORT:-18089}"
  GO_API_ADDR="127.0.0.1:${PORT}" go run ./cmd/api >/tmp/go-api-verify-${SLICE}.log 2>&1 &
  SRV_PID=$!
  trap 'kill ${SRV_PID} >/dev/null 2>&1 || true' EXIT
  for _ in $(seq 1 30); do
    if curl -sf "http://127.0.0.1:${PORT}/healthz" >/dev/null 2>&1; then
      break
    fi
    sleep 0.2
  done
  python3 harness/golden_runner.py --mode verify --target "http://127.0.0.1:${PORT}" --slice "${SLICE}"
else
  echo "[5/5] No live HTTP fixtures for ${SLICE}; unit/race suite complete."
fi

echo "============================================================"
echo " PASS: Slice ${SLICE} cleared ALL verification gates!"
echo "============================================================"

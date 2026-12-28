.PHONY: build test race lint verify-slice crypto-parity lock-spec overnight test-harness check-reference check-schema

SLICE ?= S00
PYTHON = uv run --no-project --with pyyaml==6.0.3 python -B

build:
	go build ./...

test:
	go test ./...

race:
	go test -race -count=1 ./...

lint:
	$(PYTHON) harness/check_architecture.py
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run ./...; \
	else \
		echo "[lint] golangci-lint not installed; running go vet + architecture boundary check"; \
		go vet ./...; \
	fi

crypto-parity:
	go test -count=1 -v -race ./internal/platform/crypto/...

verify-slice:
	./harness/verify_slice.sh "$(SLICE)"

lock-spec:
	$(PYTHON) harness/lock_spec_hashes.py

overnight:
	$(PYTHON) harness/run_overnight.py

test-harness:
	$(PYTHON) -m unittest discover -s harness

check-reference:
	$(PYTHON) harness/lock_spec_hashes.py --verify
	uv run --project ../api --no-sync python -B harness/check_reference.py

check-schema:
	./harness/check_schema.sh

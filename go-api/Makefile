.PHONY: build test race lint verify-slice crypto-parity lock-spec overnight

SLICE ?= S00

build:
	go build ./...

test:
	go test ./...

race:
	go test -race -count=1 ./...

lint:
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run ./...; \
	else \
		echo "[lint] golangci-lint not installed; running go vet + architecture boundary check"; \
		go vet ./...; \
		python3 harness/check_architecture.py; \
	fi

crypto-parity:
	uv run --project ../api python harness/generate_crypto_vectors.py && go test -v -race ./internal/platform/crypto/...

verify-slice:
	./harness/verify_slice.sh $(SLICE)

lock-spec:
	python3 harness/lock_spec_hashes.py

overnight:
	python3 harness/run_overnight.py

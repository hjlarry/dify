# Variables
DOCKER_REGISTRY=langgenius
WEB_IMAGE=$(DOCKER_REGISTRY)/dify-web
API_IMAGE=$(DOCKER_REGISTRY)/dify-api
WORKER_IMAGE=$(DOCKER_REGISTRY)/dify-worker
SANDBOX_RUNTIME_IMAGE=$(DOCKER_REGISTRY)/dify-agent-local-sandbox
VERSION=latest
DOCKER_DIR=docker
DOCKER_MIDDLEWARE_ENV=$(DOCKER_DIR)/middleware.env
DOCKER_MIDDLEWARE_PROJECT=dify-middlewares-dev

# Default target - show help
.DEFAULT_GOAL := help

# Local development
MIDDLEWARE = docker compose -f docker-compose.middleware.yaml --env-file middleware.env -p $(DOCKER_MIDDLEWARE_PROJECT)
.PHONY: dev-setup prepare-env prepare-docker prepare-web prepare-api dev-clean build-native

dev-setup: prepare-docker prepare-web
	@$(MAKE) prepare-api
	@echo "Run ./dev/start-api, ./dev/start-worker and ./dev/start-web in separate terminals."

prepare-env:
	@./dev/prepare-env

prepare-docker: prepare-env
	cd $(DOCKER_DIR) && $(MIDDLEWARE) up -d --wait

prepare-web:
	@test -e web/.env.local || cp web/.env.example web/.env.local
	pnpm install

build-native:
	cd go-api && go build -mod=readonly -o bin/ ./cmd/api ./cmd/worker ./cmd/migrate

prepare-api: prepare-env build-native
	./dev/start-go migrate -mode "$${DIFY_MIGRATION_MODE:-install}"

dev-clean:
	@if [ -f "$(DOCKER_MIDDLEWARE_ENV)" ]; then \
		cd $(DOCKER_DIR) && $(MIDDLEWARE) down; \
	fi

# Run package paths relative to go-api/.
.PHONY: format check lint api-contract-lint type-check type-check-core test test-all
TARGET_TESTS ?= ./...
PATH_TO_CHECK ?= ./...

format:
	cd go-api && go fmt ./...

check type-check type-check-core:
	cd go-api && go vet $(PATH_TO_CHECK)

lint:
	$(MAKE) -C go-api lint

api-contract-lint:
	cd go-api && go test -count=1 -timeout=30m ./internal/acceptance -run '^Test(ReferenceAdmissions|RetainedSurfaceCoverage|WorkerReconciliation)$$'

test:
	cd go-api && go test -timeout=30m $(TARGET_TESTS)

test-all:
	$(MAKE) -C go-api verify-slice SLICE=S14

# Build Docker images
build-web:
	@echo "Building web Docker image: $(WEB_IMAGE):$(VERSION)..."
	docker build -f web/Dockerfile -t $(WEB_IMAGE):$(VERSION) .
	@echo "Web Docker image built successfully: $(WEB_IMAGE):$(VERSION)"

build-api:
	@echo "Building API Docker image: $(API_IMAGE):$(VERSION)..."
	docker build --target api -t $(API_IMAGE):$(VERSION) go-api
	@echo "API Docker image built successfully: $(API_IMAGE):$(VERSION)"

build-worker:
	docker build --target worker -t $(WORKER_IMAGE):$(VERSION) go-api

build-sandbox-runtime:
	@echo "Building sandbox runtime Docker image: $(SANDBOX_RUNTIME_IMAGE):$(VERSION)..."
	docker build -t $(SANDBOX_RUNTIME_IMAGE):$(VERSION) \
		-f dify-agent-runtime/docker/Dockerfile \
		.
	@echo "Sandbox runtime Docker image built successfully: $(SANDBOX_RUNTIME_IMAGE):$(VERSION)"

# Push Docker images
push-web:
	@echo "Pushing web Docker image: $(WEB_IMAGE):$(VERSION)..."
	docker push $(WEB_IMAGE):$(VERSION)
	@echo "Web Docker image pushed successfully: $(WEB_IMAGE):$(VERSION)"

push-api:
	@echo "Pushing API Docker image: $(API_IMAGE):$(VERSION)..."
	docker push $(API_IMAGE):$(VERSION)
	@echo "API Docker image pushed successfully: $(API_IMAGE):$(VERSION)"

push-worker:
	docker push $(WORKER_IMAGE):$(VERSION)

push-sandbox-runtime:
	@echo "Pushing sandbox runtime Docker image: $(SANDBOX_RUNTIME_IMAGE):$(VERSION)..."
	docker push $(SANDBOX_RUNTIME_IMAGE):$(VERSION)
	@echo "Sandbox runtime Docker image pushed successfully: $(SANDBOX_RUNTIME_IMAGE):$(VERSION)"

# Build all images
build-all: build-web build-api build-worker build-sandbox-runtime

# Push all images
push-all: push-web push-api push-worker push-sandbox-runtime

build-push-api: build-api push-api
build-push-worker: build-worker push-worker
build-push-web: build-web push-web
build-push-sandbox-runtime: build-sandbox-runtime push-sandbox-runtime

# Build and push all images
build-push-all: build-all push-all
	@echo "All Docker images have been built and pushed."

# Help target
help:
	@echo "Development Setup Targets:"
	@echo "  make dev-setup      - Run all setup steps for backend dev environment"
	@echo "  make prepare-docker - Set up Docker middleware"
	@echo "  make prepare-web    - Set up web environment"
	@echo "  make prepare-api    - Set up API environment"
	@echo "  make dev-clean      - Stop middleware and preserve local data"
	@echo "  make build-native   - Compile API, Worker and migrate into go-api/bin"
	@echo ""
	@echo "Backend Code Quality:"
	@echo "  make format         - Format Go packages"
	@echo "  make check          - Run go vet (optional PATH_TO_CHECK=./internal/app/...)"
	@echo "  make lint           - Check Go package boundaries and lint"
	@echo "  make api-contract-lint - Check retained routes, jobs and schedules"
	@echo "  make type-check     - Check Go packages with go vet"
	@echo "  make test           - Test Go packages (optional TARGET_TESTS=./internal/app/...)"
	@echo "  make test-all       - Run the complete S14 gate with race detection"
	@echo ""
	@echo "Docker Build Targets:"
	@echo "  make build-web      - Build web Docker image"
	@echo "  make build-api      - Build API and migration Docker image"
	@echo "  make build-worker   - Build Worker Docker image"
	@echo "  make build-sandbox-runtime - Build sandbox runtime Docker image"
	@echo "  make build-all      - Build all Docker images"
	@echo "  make push-all       - Push all Docker images"
	@echo "  make build-push-all - Build and push all Docker images"

.PHONY: help build-web build-api build-worker build-sandbox-runtime build-all
.PHONY: push-web push-api push-worker push-sandbox-runtime push-all
.PHONY: build-push-web build-push-api build-push-worker build-push-sandbox-runtime build-push-all

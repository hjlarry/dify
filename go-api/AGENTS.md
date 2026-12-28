# go-api/AGENTS.md — Dify 1.21.1 Go Rewrite Engineering Contract

Replace the Dify 1.21.1 Python main API and its workers with a Go modular monolith. Keep the existing `web/` client, PostgreSQL data, app IDs, credentials, API keys, published graphs, HTTP/SSE behavior and Plugin Daemon. The final deployment must run without the Python main API, Celery or a proxy back to either. Retire them only after the retained journeys pass. Other services keep their own runtimes.

Port the legacy knowledge stack end to end. Keep KnowledgeFS external and preserve its existing integration boundary. Omit all entries in `spec/FORBIDDEN_SCOPE.yaml`, including migration work for those features. The baseline, acceptance criteria and exclusions apply to all slices.

Read `spec/COMPATIBILITY.md`, `spec/FORBIDDEN_SCOPE.yaml`, `spec/GRAPHON.md` and `spec/TASKS.yaml` before editing any code.

---

## 1. Non-Negotiable Architecture Rules (Pragmatic DDD Modular Monolith)

### 1.1 Bounded Context Vertical Slicing
Organize code by **business bounded context** under `internal/`, NOT by global technical layers:
- `internal/platform/` — Cross-cutting infrastructure primitives (`config`, `db`, `crypto`, `httpserver`, `sse`, `telemetry`). Never imports business contexts.
- `internal/commercial/` — Commercial outbound ports (`SaaSPort`, `EnterprisePort`), Community no-op adapters, Phase 1 zero-change adapters for live `dify-saas` / `dify-enterprise` protocols, and Phase 2 unified gRPC adapters.
- `internal/identity/` — Tenants, accounts, workspace memberships, JWT passport, API token auth, admission middleware.
- `internal/app/` — Apps CRUD, DSL import/export, tags, App-as-MCP (`/mcp/server/:code/mcp`), thin anonymous Share/Embed (`/api/*`).
- `internal/workflow/` — In-process Go Graphon kernel (`engine/`), host node executors (`nodes/`), worker orchestration, draft/single-node debugging and reference tests (`parity/`).
- `internal/conversation/` — Conversations, messages, memory, unified `POST /v1/chat-messages` (covering `advanced-chat`, legacy `chat` in-place compat, and `agent` v2).
- `internal/provider/` — Tenant model/tool credentials (RSA+AES-EAX compatible!), `dify-plugin-daemon` HTTP/SSE client, Model Gateway.
- `internal/knowledge/` — Legacy datasets, ingestion, indexing, retrieval and the existing KnowledgeFS integration boundary.
- `internal/trigger/` — Unified Trigger intake (Webhook, Plugin, Schedule) and Workflow-as-Tool execution.
- `internal/acceptance/` — Cross-context Go acceptance tests for the existing client and Go-only deployment.
- `internal/repo/sqlc/` — Generated `sqlc` queries from `spec/schema.sql`. **Never hand-edit generated files.**

### 1.2 Pragmatic DDD Dependency Direction (Enforced by `depguard` & `verify_slice.sh`)
Inside each bounded context (`internal/<ctx>/`):
- `domain/` — Pure Go entities, value objects, invariants, error sentinels, and outbound `interface` Ports.
  - **STRICT RULE**: `domain/` MUST NOT import `net/http`, `database/sql`, `github.com/jackc/pgx*`, `google.golang.org/grpc`, `internal/*/repo`, `internal/*/transport`, or `internal/*/adapter`.
- `usecase/` — Application orchestration using `domain/` Ports.
- `workflow/engine/` — Standalone execution library shared by API and worker. The kernel owns its interfaces. Only import other Go API code inside this subtree. Keep HTTP, persistence, Redis, Dify adapters and commercial services in the host.
- `repo/` & `adapter/` — Concrete PostgreSQL (`sqlc`/`pgx`), Redis, Plugin Daemon, Sandbox, and gRPC implementations.
- `transport/` — HTTP/SSE handlers and request/response codecs.
- **Pragmatism rule (NO 5-layer boilerplate)**: Simple read/list queries (CQRS Query path) may return `sqlc`/ReadModel structs directly from `repo/` to `transport/` without mechanical 4x DTO copying. Reserve rich Domain Models for complex invariants (`workflow/engine`, `provider`, `identity`, `app` publishing).

### 1.3 Cross-Service Boundaries
- `dify-saas` and `dify-enterprise` remain independent Go services with **zero required changes in Phase 1**: `go-api` isolates them behind `internal/commercial` Ports (`SaaSPort` / `EnterprisePort`). Phase 1 ships thin adapters compatible with their live protocols (`dify-saas` existing Kratos HTTP / optional existing Kratos gRPC proto via `BILLING_API_URL`; `dify-enterprise` existing `/inner/api/*` HTTP via `ENTERPRISE_API_URL`), and Phase 2 can swap only the adapter to unified Proto + gRPC (`proto/dify/v1/commercial.proto`) with zero domain/usecase changes. Community mode injects `commercial.NewCommunityPorts()` behind the exact same Go interfaces.
- `dify-plugin-daemon` is **reused as-is** (never rewrite community model/tool plugins).
- All outbound HTTP calls from user-configured nodes (`http-request`, webhooks, remote files) MUST pass through an SSRF-safe `http.Dialer` (block loopback, RFC1918, link-local, metadata IPs after DNS resolution).

---

## 2. Hard In-Place Compatibility Rules (Dify 1.21.1)

1. **PostgreSQL Schema**: `spec/schema.sql` is a subset of the existing PostgreSQL schema supplemented from 1.21.1 migrations. Use it for sqlc and isolated tests only. Never invent new columns or break existing column types/enums (`apps.mode`, `workflow_runs.status`, `messages.from_source`, etc.).
2. **Multi-Tenant Isolation**: Scope tenant-owned access by tenant ID. For rows without that column join through the owning app or dataset and enforce end-user ownership where applicable. Public code and key lookups derive scope from the stored row.
3. **Crypto & Auth Parity**: Use `internal/platform/crypto` exclusively for tenant credential encryption/decryption (`HYBRID:` RSA-2048 OAEP SHA-1 + AES-128-EAX), password hashing (`PBKDF2-HMAC-SHA256` 10k + optional `PASSWORD_PEPPER` + hex + base64), and `HS256` JWTs.
4. **Error JSON Contract**: For standard JSON errors use `httpserver.WriteError` emitting `{"code": "...", "message": "...", "status": <int>}` matching `../api/libs/external_api.py`. Keep the native exceptions in `spec/COMPATIBILITY.md` §4.
5. **SSE Contract**: Streaming responses MUST emit `data: <json>\n\n` frames and `event: ping\n\n` heartbeats with `Content-Type: text/event-stream`, `Cache-Control: no-cache`, and immediate `http.Flusher` flush per frame.
6. **Legacy `chat` Protection**: `POST /v1/chat-messages` MUST continue serving existing `mode = 'chat'` apps using their existing `app_id` and `api_tokens` without breaking callers (top Paid Team customer runs 4.23M msgs/30d on `chat`).

---

## 3. Overnight Autonomous Agent Guardrails

When executing a slice from `spec/TASKS.yaml`:
1. **Work ONLY on the assigned slice**, including the wiring, adapters, sqlc queries and tests required by its deliverables. Do not refactor unrelated packages.
2. **NEVER modify `AGENTS.md`, `spec/`, `golden/`, or `harness/`** during autonomous slice execution. The outer harness verifies SHA-256 hashes of these files and rejects any run that mutates them.
   Only G00 may populate `internal/workflow/parity/testdata/`. Keep this reference corpus read-only for every other slice.
3. **NEVER implement any forbidden feature** listed in `spec/FORBIDDEN_SCOPE.yaml`.
4. **NEVER leave placeholders**: `TODO`, `FIXME`, `panic("not implemented")`, empty stub handlers, or `t.Skip` in production/test code will fail `harness/verify_slice.sh`.
5. **Cancellation & Concurrency**: Pass `ctx context.Context` through every I/O call, respect `ctx.Done()` in every goroutine/stream loop, and verify zero data races with `go test -race ./...`.
6. **Definition of Done**: Run `./harness/verify_slice.sh <SLICE_ID>` from `go-api/`. The named Go tests must exercise the listed behaviors and assert outcomes. A passing slice is necessary for release. The final acceptance criteria are in `spec/COMPATIBILITY.md` §9.

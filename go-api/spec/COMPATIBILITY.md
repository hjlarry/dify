# Dify 1.21.1 in-place compatibility and acceptance

The reference is `langgenius/dify@59bbccaa06b23ffe56217a00dce158bc640de818`, the parent of the Go bootstrap. Use that revision's Python handlers, migrations, generated clients and existing `web/` as the reference when a summary here is incomplete. Record any intentional change to the baseline separately.

- Replace the main Python API, workers and schedulers. The existing Web client must work against Go. Keep the independent Plugin Daemon, sandbox, Agent service, SaaS and Enterprise integrations.
- Port the entire legacy knowledge lifecycle. KnowledgeFS stays external. Keep its service contracts and the minimum required client integration. Do not recreate its storage or engine in Go.
- Exclude both groups in `FORBIDDEN_SCOPE.yaml` from implementation, data migration and acceptance. Retained SQL columns and shared records may still contain legacy values. Do not drop or rewrite them.
- Use the same PostgreSQL data, keys and storage objects. `schema.sql` is a test and sqlc subset. Never apply this snapshot to a deployed database. Use the source migration for missing DDL and review additions before locking.
- Resolve public codes and keys to trusted owners. Include the tenant in every tenant-owned read and write. Join tables such as `messages`, `conversations` and `app_model_configs` through their parent application. Also enforce end-user and conversation ownership. Revalidate scope when a task resumes in a worker.

---

## 1. Tenant Credential Encryption (`provider_credentials`, `providers`)

Source of truth: `../api/libs/key_providers/rsa_key_provider.py`, `../api/core/helper/encrypter.py`, `../api/libs/rsa.py`, `../api/libs/gmpy2_pkcs10aep_cipher.py`.

- **Storage Format**: Standard Base64 string of raw encrypted bytes.
- **Hybrid Format** (local RSA provider):
  ```text
  raw = "HYBRID:" (7 bytes)
      || RSA_OAEP_SHA1(public_key, aes_key_16B)   (256 bytes for RSA-2048)
      || nonce                                    (16 bytes, random)
      || tag                                      (16 bytes, AES-EAX OMAC tag)
      || ciphertext                               (len(plaintext) bytes, AES-128-EAX)
  ```
- **RSA Parameters**:
  - 2048-bit RSA keypair stored per tenant at `<STORAGE>/privkeys/<tenant_id>/private.pem` (PKCS#1 / PKCS#8 PEM).
  - Padding: PKCS#1 v2.1 OAEP with **SHA-1** hash, **MGF1-SHA-1**, empty label `""`.
  - Redis cache key: `tenant_privkey:<hex(sha3_256("privkeys/<tenant_id>/private.pem"))>`, TTL 120s.
- **AES Parameters**:
  - **AES-128 in EAX mode** (Bellare-Rogaway-Wagner, 16-byte key, 16-byte nonce, 16-byte tag, empty associated data `""`).
  - **WARNING**: NOT AES-GCM! See `internal/platform/crypto/eax.go`.
- **Legacy Non-Hybrid Fallback**: If raw bytes do NOT start with `HYBRID:`, decrypt directly with RSA-OAEP-SHA1.

---

## 2. Account Password Hashing (`accounts.password`, `accounts.password_salt`)

Source of truth: `../api/libs/password.py`.

1. `salt = base64.StdEncoding.DecodeString(account.PasswordSalt)`
2. `dk = PBKDF2(password_utf8, salt, iter=10000, keyLen=32, SHA-256)`
3. If `PASSWORD_PEPPER != ""`:
   `dk = HMAC-SHA256(key=PASSWORD_PEPPER_utf8, msg=dk)`
4. `hexBytes = []byte(strings.ToLower(hex.EncodeToString(dk)))` (64 ASCII hex bytes)
5. Compare constant-time against `base64.StdEncoding.DecodeString(account.Password)`.

---

## 3. Console, WebApp passports and Service API identity

Source of truth: `../api/libs/passport.py`, `../api/libs/token.py`, `../api/controllers/console/auth/login.py` and `../api/controllers/service_api/wraps.py`.

- Algorithm: `HS256` signed with `SECRET_KEY`.
- Console claims include `user_id`, `exp`, `iss`, `sub` (`Console API Passport`).
- WebApp anonymous passport claims include `app_id`, `app_code`, `end_user_id`, `sub` (`Web API Passport`).
- Console login sets the access, refresh and CSRF cookies. Match 1.21.1 cookie names, attributes, refresh rotation, CSRF checks, expiry and logout. Verify workspace switching, disabled access and the initial requests in `web/app/routes/startup-loaders.ts`.
- Support both app keys and scoped resource tokens including `X-Dify-App-ID`. Older `api_tokens.tenant_id` can be NULL. Resolve the tenant from the stored app and keep the original app/user mapping. Reject revoked keys and requests outside the granted scope.

---

## 4. HTTP errors

Source of truth: `../api/libs/external_api.py` (`ErrorResponse`).

```json
{
  "code": "app_not_found",
  "message": "The app no longer exists.",
  "status": 403
}
```
Use the actual handler's status, message and optional `params` and `details`. The envelope above illustrates the fields. Preserve the native exceptions in `../api/controllers/API_SCHEMA_GUIDE.md`.

| Request | Required behavior |
| --- | --- |
| Missing Service API bearer | Canonical 401 JSON, `Cache-Control: no-store`, `WWW-Authenticate: Bearer realm="api"` |
| Console refresh without refresh cookie | 401 with `result: fail` and `message: No refresh token provided` |
| Unknown plugin callback | 404 JSON containing only `error: Endpoint not found` |
| Unknown workflow webhook or MCP identity | Native 404 HTML for webhook, JSON-RPC error with the original valid request ID for MCP |
| WebApp unavailable | Canonical app-not-found JSON, optional trusted client IP, no shared cache |
| Successful 204 | Empty body |

For canonical public access errors, preserve compact sorted UTF-8 JSON bytes and application-owned headers per `../api/controllers/common/access_response.py`. Elsewhere JSON field order is immaterial. Never expose internal errors to a caller.

---

## 5. SSE Streaming Protocol (`/v1/workflows/run`, `/v1/chat-messages`, `/api/*`)

Source of truth: `../api/core/app/apps/workflow/generate_response_converter.py` and `advanced_chat/generate_response_converter.py`.

- Response headers:
  - `Content-Type: text/event-stream; charset=utf-8`
  - `Cache-Control: no-cache`
  - Preserve endpoint-specific headers. `Connection: keep-alive` is hop-by-hop on HTTP/1.1.
  - `X-Accel-Buffering: no` on generation streams
- Normal event frame:
  ```text
  data: {"event":"workflow_started","workflow_run_id":"...","task_id":"...","data":{...}}\n\n
  ```
- Heartbeat frame (check timing separately from payload comparison):
  ```text
  event: ping\n\n
  ```
- Core Workflow events: `workflow_started`, `node_started`, `text_chunk`, `node_finished`, `workflow_finished`, `error`.
- Core Chatflow / Chat events: `workflow_started`, `node_started`, `message`, `message_file`, `message_end`, `message_replace`, `node_finished`, `workflow_finished`, `error`.

Service API and debugger streams use full response converters. Share/Embed uses the public projection. Never expose hidden step inputs, outputs or usage by replaying a full stream to WebApp. Preserve reasoning, retries, iteration, loop and pause events when emitted. Flush each frame promptly. A dropped stream and an explicit stop have distinct effects.

---

## 6. `dify-plugin-daemon` Wire Protocol

Source of truth: `../api/core/plugin/impl/base.py`.

- Base URL: `PLUGIN_DAEMON_URL`
- Auth header: `X-Api-Key: <PLUGIN_DAEMON_KEY>`
- Envelope: `{"code": 0, "message": "", "data": <T>}` for unary calls; newline-delimited `data: {"code":0,"data":<chunk>}` for streaming model/tool invocations.
- Never rewrite community plugins; delegate all plugin-backed model, tool, and trigger invocations to `dify-plugin-daemon`.

---

## 7. Commercial Services Integration (`dify-saas` & `dify-enterprise`)

Outbound DDD ports: `internal/commercial/ports.go` (`SaaSPort`, `EnterprisePort`).

- **Deployment policy** comes from `DEPLOYMENT_EDITION` (`COMMUNITY` by default, `CLOUD` or `ENTERPRISE`). `RBAC_ENABLED` independently selects RBAC checks.
- **Community / Self-Hosted edition**: Zero external commercial dependencies; injects `commercial.NewCommunityPorts()`.
- **Phase 1 — Zero-Change Compatibility with Live `dify-saas` & `dify-enterprise` (Default for In-Place Cutover)**:
  - **`dify-saas`** (Go-Kratos + Proto; source of truth: `../api/services/billing_client/transport.py`, `billing.openapi.json`, `saas.openapi.json`):
    - Env vars: `BILLING_API_URL`, `BILLING_QUOTA_API_URL` (fallback `BILLING_API_URL`), `BILLING_API_SECRET_KEY`.
    - Header: `Billing-Api-Secret-Key: <BILLING_API_SECRET_KEY>`.
    - Adapter speaks the live Kratos HTTP contract (`/v1/subscription/info`, `/v1/quota/reserve`, `/v1/quota/commit`, `/v1/quota/release`, `/v1/account/*`) or directly imports `dify-saas`'s existing Kratos gRPC proto where exposed — requiring **zero code changes** in `dify-saas`.
  - **`dify-enterprise`** (Go; source of truth: `../api/services/enterprise/base.py`, `enterprise_service.py`, `rbac_service.py`):
    - Env vars: `ENTERPRISE_API_URL`, `ENTERPRISE_RBAC_API_URL` (fallback `ENTERPRISE_API_URL`), `ENTERPRISE_API_SECRET_KEY`.
    - Headers: `Enterprise-Api-Secret-Key: <ENTERPRISE_API_SECRET_KEY>`, `X-Inner-Tenant-Id`, `X-Inner-Account-Id`.
    - Adapter speaks the live `/inner/api/*` and `/inner/api/rbac/*` HTTP contract — requiring **zero code changes** in `dify-enterprise`.
- **Phase 2 — Optional Unified Proto / gRPC Transport Cutover**:
  - Target contract: `proto/dify/v1/commercial.proto` (`SAAS_GRPC_ADDR`, `ENTERPRISE_GRPC_ADDR`).
  - Swaps only the concrete adapter inside `internal/commercial/` with zero changes to `go-api` domain or usecase packages.

Use the generated billing client's versioned base URL exactly once. For Cloud app execution reserve quota before entering the app limiter, commit on admission, and release on the failure path per `app_generate_service.py` and `quota_service.py`. Release after commit is a no-op. Test refusal, concurrency limits, redelivery, paid/trial model balances, actual usage and repeated settlement. Preserve Enterprise permission synchronization on creation, workspace RBAC and app access. Never substitute Community allow-all behavior when a configured service fails.

## 8. Retained runtime behavior

Follow [Graphon migration and acceptance](GRAPHON.md) for G00–G10. Use Graphon 0.10.0 as the Python reference. Go API and worker embed the same Go execution kernel. S08 and S09 expose its results through the existing transports.

| Area | Acceptance |
| --- | --- |
| App publishing | Preserve app IDs, existing API keys, DSL, drafts and immutable versions. Concurrent publishes must leave a valid current version. Run a pinned version with its own permissions. |
| Workflow and Chatflow | Verify branches, typed variables, nested execution, streaming, timeout, cancellation and retry. Persist run, node, log and conversation state. A request must not execute twice after a disconnect. |
| Human Input | Support existing forms, pause, delivery, timeout, submission and resume. Verify `/v1/workflow/:workflow_run_id/events` after pause, disconnection and completion, including snapshots and `continue_on_pause`. Only v2 is excluded. |
| Chat | Exercise `chat`, `agent-chat` and `advanced-chat` in blocking and streaming modes. Reuse an existing legacy chat's model configuration, token, end user and conversation. Check history, feedback and stop. |
| External Agents | Share existing workspace assets and private connections across runtimes. Verify agent cards, manage metadata and binding revisions, execute A2A tests and calls, enforce budgets and cancellation, and preserve monitoring and tracing. The execution switch does not hide management. |
| New Agent | Mode `agent` defaults to streaming. Explicit blocking returns 400. Preserve workspace bindings, tool history and inner callbacks for model, tool, file, knowledge and child calls. |
| Triggers and MCP | Resolve stored subscription ownership, preserve callback methods and status, dispatch schedules once across workers and enforce published app permissions. |
| Legacy knowledge | Exercise dataset ACLs and keys, imports, parsing, splitting, indexing, embedding, segment edits, metadata, keyword/vector/hybrid retrieval, rerank and citations. Existing indexes must remain usable. Test retries, update, disable, re-enable and cleanup without stale results. |

## 9. Verification and retirement

Run from `go-api/` with Go and uv. The gate uses PyYAML independently of the main API. The reference check, vector generator, G00 recording and Python benchmark runs need the pinned API development environment. Keep these tools outside the deployed runtime.

- `make check-reference` verifies the Dify and Graphon versions and source paths, checks admission fixtures against 1.21.1 Flask blueprints in-process with an initialized installation and password login enabled, and checks two synthetic event sequences through the real Python response converters. G00 records engine behavior separately. No live customer data or provider is involved.
- `make check-schema` starts an empty, socket-only local PostgreSQL cluster and checks the schema, setup row and generated agent name. Put PostgreSQL server tools on PATH. Versions before 18 need the reference UUIDv7 migration. Without `uuid-ossp`, only this isolated test uses `gen_random_uuid()` for UUIDv4.
- `make test-harness` tests the verifier itself. `make verify-slice SLICE=S00` checks integrity, architecture, build, vet, available lint, uncached Go race tests and HTTP behavior. The gate reruns the selected slice's full prerequisite closure.
- Each `required_tests` entry names a top-level Go test under `internal/<package>` or its subpackages. Assert real results and side effects. For example, S08 and S09 must feed equivalent domain events through the Go converters and compare with `golden/streams/`, then exercise authenticated blocking and streaming runs with a deterministic provider. S00 checks the writer only.
- An `http: true` slice also requires nonempty `golden/fixtures/Sxx_*.json` cases against a fresh local Go binary. Check status, selected headers, complete JSON, or ordered SSE payloads. Ignore only explicitly variable scalar values. Verify ID continuity, first-frame delivery and heartbeat timing in the Go streaming tests. Admission cases alone cannot establish authenticated success.
- For baseline maintenance, review fixture changes against the pinned source, then run `make lock-spec`. During implementation, keep the locked files unchanged. `AGENT_CMD= make overnight` shows reachable completion commits without executing agents. A live restart requires a clean Go tree and reruns the gates before trusting those commits. Keep each verified slice in its own commit using the subject generated by `completion_subject`.

### Final acceptance (S14)

Build the Go API and worker images from a clean checkout. Document the Compose startup command, required settings, service dependencies, migrations, readiness and rollback. Exercise first install and upgrade on isolated data. Verify that the existing Web client and background jobs still work after a restart.

1. Run the existing Web client against Go in an isolated deployment. Sign in, select a workspace, configure a model, create and publish a workflow, call it with its API key and check SSE output, run history and a single quota settlement. Repeat with a pre-existing app and credentials. Verify equivalent access denial for a different workspace.
2. Import a legacy knowledge document, wait for indexing, retrieve it through the Service API and a workflow, edit it, verify updated citations and delete it. Verify an existing dataset and the external KnowledgeFS contract independently.
3. Reconcile the retained 1.21.1 routes, worker jobs and schedules with the running Go deployment. Test restart, stop, reconnect, resume and redelivery. Check Community, Cloud and Enterprise independently. Record any unverified external integrations.
4. Require G10 differential replay and the [Graphon cutover checks](GRAPHON.md#g10-comparison-and-s14-cutover). Run with the Python main API, its workers and scheduler stopped. Ensure retained routes and background jobs complete without forwarding to them or a Python Graphon service. Retire Python entrypoints and deployment dependencies only after these checks succeed. Keep reference tools separate from deployment.

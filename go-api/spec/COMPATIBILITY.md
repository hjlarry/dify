# Dify 1.0 In-Place Compatibility Specification (Byte-Level Wire & DB Contracts)

This specification defines exact byte-level invariants required so `go-api` can replace Python `api/` in-place against an existing Dify 1.0 PostgreSQL database and live callers without breaking keys, tokens, or clients.

---

## 1. Tenant Credential Encryption (`provider_credentials`, `providers`)

Source of truth: `../api/core/helper/encrypter.py`, `../api/libs/rsa.py`, `../api/libs/gmpy2_pkcs10aep_cipher.py`.

- **Storage Format**: Standard Base64 string of raw encrypted bytes.
- **Hybrid Format** (all modern credentials):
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

## 3. JWT Passport (`Authorization: Bearer <jwt>` / Console & WebApp Passport)

Source of truth: `../api/libs/passport.py`.

- Algorithm: `HS256` signed with `SECRET_KEY`.
- Console claims include `user_id`, `exp`, `iss`, `sub` (`Console API Passport`).
- WebApp anonymous passport claims include `app_id`, `app_code`, `end_user_id`, `sub` (`Web API Passport`).

---

## 4. HTTP Error JSON Envelope

Source of truth: `../api/libs/external_api.py` (`ErrorResponse`).

```json
{
  "code": "app_not_found",
  "message": "The app no longer exists.",
  "status": 403
}
```
Optional fields `params` (string) and `details` (object) are omitted when empty.

---

## 5. SSE Streaming Protocol (`/v1/workflows/run`, `/v1/chat-messages`, `/api/*`)

Source of truth: `../api/core/app/apps/workflow/generate_response_converter.py` and `advanced_chat/generate_response_converter.py`.

- Response headers:
  - `Content-Type: text/event-stream; charset=utf-8`
  - `Cache-Control: no-cache`
  - `Connection: keep-alive`
  - `X-Accel-Buffering: no`
- Normal event frame:
  ```text
  data: {"event":"workflow_started","workflow_run_id":"...","task_id":"...","data":{...}}\n\n
  ```
- Heartbeat frame (every 10s while stream is open):
  ```text
  event: ping\n\n
  ```
- Core Workflow events: `workflow_started`, `node_started`, `text_chunk`, `node_finished`, `workflow_finished`, `error`.
- Core Chatflow / Chat events: `workflow_started`, `node_started`, `message`, `message_file`, `message_end`, `message_replace`, `node_finished`, `workflow_finished`, `error`.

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

- **Community / Self-Hosted edition**: Zero external commercial dependencies; injects `commercial.NewCommunityPorts()`.
- **Phase 1 — Zero-Change Compatibility with Live `dify-saas` & `dify-enterprise` (Default for In-Place Cutover)**:
  - **`dify-saas`** (Go-Kratos + Proto; source of truth: `../api/services/billing_client/transport.py`, `billing.openapi.json`, `saas.openapi.json`):
    - Env vars: `BILLING_ENABLED`, `BILLING_API_URL`, `BILLING_QUOTA_API_URL` (fallback `BILLING_API_URL`), `BILLING_API_SECRET_KEY`.
    - Header: `Billing-Api-Secret-Key: <BILLING_API_SECRET_KEY>`.
    - Adapter speaks the live Kratos HTTP contract (`/v1/subscription/info`, `/v1/quota/reserve`, `/v1/quota/commit`, `/v1/account/*`) or directly imports `dify-saas`'s existing Kratos gRPC proto where exposed — requiring **zero code changes** in `dify-saas`.
  - **`dify-enterprise`** (Go; source of truth: `../api/services/enterprise/base.py`, `enterprise_service.py`, `rbac_service.py`):
    - Env vars: `ENTERPRISE_ENABLED`, `ENTERPRISE_API_URL`, `ENTERPRISE_RBAC_API_URL` (fallback `ENTERPRISE_API_URL`), `ENTERPRISE_API_SECRET_KEY`.
    - Headers: `Enterprise-Api-Secret-Key: <ENTERPRISE_API_SECRET_KEY>`, `X-Inner-Tenant-Id`, `X-Inner-Account-Id`.
    - Adapter speaks the live `/inner/api/*` and `/inner/api/rbac/*` HTTP contract — requiring **zero code changes** in `dify-enterprise`.
- **Phase 2 — Optional Unified Proto / gRPC Transport Cutover**:
  - Target contract: `proto/dify/v1/commercial.proto` (`SAAS_GRPC_ADDR`, `ENTERPRISE_GRPC_ADDR`).
  - Swaps only the concrete adapter inside `internal/commercial/` with zero changes to `go-api` domain or usecase packages.

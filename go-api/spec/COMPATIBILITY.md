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

## 7. Unified Commercial gRPC Contract (`dify-saas` & `dify-enterprise`)

Contract file: `proto/dify/v1/commercial.proto`.

- Community edition runs with zero external gRPC dependencies by injecting `commercial.NewCommunityPorts()`.
- Cloud / Enterprise editions inject gRPC clients targeting `SAAS_GRPC_ADDR` and `ENTERPRISE_GRPC_ADDR` sharing the single proto schema.

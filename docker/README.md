# Docker deployment

This stack builds the Go API, migration program and Worker from the adjacent
[go-api](../go-api/) directory and the [Web client](../web/) from the same checkout.
The client calls `/api/passport/status` to resume anonymous sessions. Build and deploy
Web with the API, including during upgrades. A stock 1.21.1 Web image calls the retired
login endpoint. Keep the Plugin Daemon, Agent backend and sandboxes.

The release workflow publishes the `api` target (including `/app/migrate`) and
the `worker` target separately. The repository variables `DIFY_API_IMAGE_NAME`
and `DIFY_WORKER_IMAGE_NAME` default to `langgenius/dify-api` and
`langgenius/dify-worker`. If you use published images, grant the release job
write access to both repositories and use the same release tag for API, Worker
and Web. The Compose build below does not require published images.

- [Start Dify](#start-dify)
- [Roll out Go by workspace alongside Python 1.21.1](dual-backend.md)
- [Upgrade from 1.21.1](#upgrade-from-1211)
- [Configure Dify](#configure-dify)
- [Troubleshoot setup and configuration](#troubleshoot-setup-and-configuration)
- [Review configuration after an upgrade](#review-configuration-after-an-upgrade)
- [Run middleware for development](#run-middleware-for-development)
- [Configure HTTPS and telemetry](#configure-https-and-telemetry)
- [Configure worker queues and webhooks](#configure-worker-queues-and-webhooks)
- [Configure client IP and trusted proxies](#client-ip-and-trusted-proxies)

## Start Dify

Install Docker, Compose **v2.35.0 or later** and OpenSSL. Compose 2.35 or newer
is required for root `.env` overrides to take precedence over service defaults.
For a **new local installation**, run these commands from the repository root.

```sh
cd docker
./init-env
docker compose config --quiet
docker compose up -d --build
docker compose ps --all
docker compose exec -T api wget -qO- http://127.0.0.1:5001/readyz
```

The `init_permissions` and `migrate` services should exit with status 0.
Once the API is healthy, visit [http://localhost/install](http://localhost/install).
Use your published HTTP port if you changed it. Run subsequent commands from
`docker/`. Rebuild after updating the source.

`init-env` generates a sandbox token, database, Redis, Agent and plugin credentials
in `.env`. It writes the application signing key to `envs/core-services/api-worker.env`
and the Agent encryption key to `envs/core-services/dify-agent.env`. Back up all
three private files. The script refuses to replace existing settings or initialize
over local data. To configure a new deployment manually, copy `.env.example`,
fill the required sandbox token and set a persistent `SECRET_KEY` in
`envs/core-services/api-worker.env`. Use independent values from `openssl rand -hex 32`.

Before production use, review every bundled credential, vector store access,
[HTTPS](#configure-https-and-telemetry) and [trusted proxies](#client-ip-and-trusted-proxies).
Root `.env` is visible to multiple services. Keep service-specific secrets in the
narrowest applicable override file.

## Upgrade from 1.21.1

Rehearse with isolated copies first. Follow the [cutover and rollback procedure](../go-api/README.md#rehearse-an-upgrade-and-rollback)
and review [schema prerequisites](../go-api/migrations/README.md). Preserve the original
`SECRET_KEY`, password pepper, tenant keys, file store, PostgreSQL database,
plugin database and storage, Redis state and vector collections. The host path
`./volumes/app/storage` and UID 1001 are unchanged. If you explicitly used
`OPENDAL_FS_ROOT=/app/api/storage`, change it to `/app/storage` inside the new images.

Stop ingress, scheduled producers and old consumers after draining their work.
Keep the old deployment definition for rollback. Check retained pauses, unacknowledged
deliveries and work still in progress. Run the commands below against restored
services with the original queues, Redis broker database and key prefix. For an
external PostgreSQL instance, omit `db_postgres` from the command and profiles.

```sh
docker compose build migrate api worker web
docker compose up -d db_postgres redis
docker compose run --rm --no-deps worker -cutover redis
docker compose run --rm migrate -mode upgrade
docker compose run --rm migrate -mode check
docker compose run --rm --no-deps worker -pauses check
docker compose run --rm --no-deps worker -pauses import
docker compose run --rm --no-deps worker -cutover database
```

Stop and reconcile any failed check. An empty Redis instance without the expected
Kombu bindings cannot attest that the old broker drained. Confirm the pause import
and compare inventory counts with the source. Complete any required one-time key
initialization before enabling writers. Stop the retired containers using the old
Compose project. Set `DIFY_MIGRATION_MODE=check` in `.env` after upgrading, then
run `docker compose up -d --no-build`. Verify existing users, keys, files, graph
runs and knowledge retrieval before opening ingress. Reconcile writes and external
actions before restoring backups on rollback.

The default `install` mode accepts an empty application database or a recognized
Go installation. It refuses an existing Python database without a Go migration
ledger. API and Worker wait for the schema job to succeed. The old
`MIGRATION_ENABLED` setting does not authorize an upgrade.

## Configure Dify

### Choose the configuration file

| File | Purpose | Loaded directly? |
| --- | --- | --- |
| `.env.example` | Minimal template for required deployment inputs | No; copy it to `.env` |
| `.env` | Deployment inputs and explicit overrides, including Compose settings | Yes |
| `envs/**/*.defaults` | Tracked defaults for the matching services | Yes, automatically |
| `envs/**/*.env` | Optional service or provider overrides | Yes, when the matching service references the file |
| `envs/**/*.env.example` | Templates for optional application and provider settings | No; remove `.example`, except for the middleware template below |
| `envs/middleware.env.example` | Template for the separate source-code development stack | No; copy to `middleware.env` in `docker/` |

Keep settings with usable defaults out of the root `.env.example`. To customize a
service, copy its `.defaults` file to the override path named in its comments,
usually replacing `.defaults` with `.env` in the same directory. Edit the copy,
or the existing `.env` if one is already present. Uncomment only the optional
assignments you want to change; leave unused empty values and placeholders
commented. For an optional `.env.example` template, review its comments and fill
in the settings before use.

Find settings in:

- [Core services](envs/core-services/): API, workers, web, plugin daemon, and
  sandboxes. [api-worker.defaults](envs/core-services/api-worker.defaults) contains the
  common API and Worker settings, grouped by function. API process options
  live in `api.defaults`; Worker settings live in `worker.defaults`.
  [urls.defaults](envs/core-services/urls.defaults) contains public console and app
  URLs shared by the Web, API and Worker services.
- [Databases](envs/databases/): PostgreSQL, MySQL, and Redis.
- [Vector stores](envs/vectorstores/): bundled and external vector databases,
  including their API/worker client settings. Providers without a dedicated
  template are documented in `api-worker.defaults`.
- [Infrastructure](envs/infrastructure/): nginx, Certbot, proxies, and supporting services.

### Change public URLs

Configure public console and app URLs once for web, API, and workers:

```bash
cp envs/core-services/urls.defaults envs/core-services/urls.env
```

If `urls.env` already exists, edit it in place. For example:

```dotenv
CONSOLE_API_URL=https://dify.example.com
```

`CONSOLE_API_URL` is the browser-facing console API base URL on both sides: web
uses it for browser requests, and API uses it for generated links such as plugin
icons. Do not include `/console/api`; consumers append it. Empty values use the
current origin and explicitly override the localhost defaults in Docker images.
`CONSOLE_WEB_URL`, `SERVICE_API_URL`, `APP_API_URL`, and `APP_WEB_URL` are configured
in the same file, with separate values when those public endpoints differ.

A custom reverse proxy must route both `/console/api` and `/files` on the
`CONSOLE_API_URL` origin to the API. The browser downloads log exports from there,
even when `FILES_URL` points to another origin. The bundled nginx already does this.

Explicit values in `urls.env` override URL settings in `web.env`, `api-worker.env`,
and other service files. Root `.env` overrides both. Existing service URL overrides
remain supported when `urls.env` is absent or copied without edits. Run
`docker compose up -d` after changes.

### Change a service setting

For example, to set nginx's upload limit to `200M`:

1. Create the optional override file if it does not already exist:

   ```bash
   cp envs/infrastructure/nginx.defaults envs/infrastructure/nginx.env
   ```

2. In `envs/infrastructure/nginx.env`, replace the input setting with:

   ```dotenv
   NGINX_CLIENT_MAX_BODY_SIZE=200M
   ```

   Leave expressions under `Container variable mappings` unchanged. They translate
   input names such as `SANDBOX_WORKER_TIMEOUT` into the container's `WORKER_TIMEOUT`.

3. Apply the change and inspect nginx's active configuration:

   ```bash
   docker compose up -d
   docker compose exec -T nginx nginx -T 2>&1 | grep client_max_body_size
   ```

   The output should contain `client_max_body_size 200M;`.

Use `docker compose up -d` after editing configuration files. Compose recreates
containers whose configuration changed. `docker compose restart` does not reload
environment variables. No extra `--env-file` option is needed for this deployment.

### Change a published port or another Compose setting

Put settings consumed by Compose in root `.env`: `COMPOSE_PROFILES`, published
ports, volume paths, resource limits, and health-check intervals. Service env
files cannot change those parts of the Compose model.

For example, add or update this line in `.env` to use HTTP port `8080`:

```dotenv
EXPOSE_NGINX_PORT=8080
```

Run `docker compose up -d`, then open
[http://localhost:8080/install](http://localhost:8080/install).
Use root `.env` for values shared with the isolated local Agent sandbox, including
its authentication token.

### Change shared plugin credentials

Set both shared plugin credentials in root `.env`, so every service receives the
same values:

| Root `.env` setting | Used by |
| --- | --- |
| `PLUGIN_DAEMON_KEY` | Plugin daemon authentication and its API, worker, and Agent clients |
| `PLUGIN_DIFY_INNER_API_KEY` | API inner-endpoint authentication and its plugin daemon, worker, and Agent clients |

Generate a separate value for each key with `openssl rand -hex 32`, then add the two
assignments to `.env`. If you previously set these keys in a service `.env` file,
move them to root `.env`. Leave the derived container key expressions unchanged
when copying service defaults, including the Agent's derived key expressions.
Editing only `plugin-daemon.env`, `api.env`, or `worker.env` does not update every
consumer and can cause HTTP 401 responses.

Run `docker compose up -d` to apply the credentials to all affected services.
These optional overrides do not need to be added to `.env.example`.

### Select a database or vector store

In root `.env`, set `VECTOR_STORE` and update `COMPOSE_PROFILES` to select the
matching bundled vector store. Compose supplies its connection defaults to the
API and Worker automatically. For example, a new deployment with Qdrant
and PostgreSQL uses:

```dotenv
VECTOR_STORE=qdrant
COMPOSE_PROFILES=qdrant,postgresql
```

Changing `VECTOR_STORE` selects the default for new indexes. Existing knowledge
bases keep using their stored backend, so preserve its connection settings and
keep its service running. If any use bundled Weaviate, retain its profile with
`COMPOSE_PROFILES=weaviate,qdrant,postgresql` for this example.

Bundled Weaviate connection defaults remain available when another provider is
selected. An unchanged bundled service needs no additional connection settings;
existing overrides in `weaviate.env` and `api-worker.env` still
apply, with root `.env` taking precedence.

To customize the connection, copy the provider's `.defaults` file under
`envs/vectorstores/` to its `.env` path if that file does not already exist. Edit
the copy or the existing `.env` file. Elasticsearch's two selectors use
`elasticsearch.env`. Existing provider `.env` and `api-worker.env`
overrides remain supported. Keep `VECTOR_STORE` in root `.env`, since Compose
selects the defaults file before reading service files.

For an external vector store, omit its bundled profile and provide its connection
settings and credentials. For databases with stored user passwords, change the
password in the database before updating the corresponding client setting.
Starting a different database or vector store does not migrate existing data.

For OpenSearch HTTPS connections, `OPENSEARCH_VERIFY_CERTS` defaults to `true`
whenever `VECTOR_STORE=opensearch`, even without the bundled `opensearch` profile.
Keep verification enabled for production and external HTTPS servers, and use
certificates trusted by the client.

The bundled OpenSearch image uses demo certificates. For local development with
those certificates, explicitly set `OPENSEARCH_VERIFY_CERTS=false` in
`envs/vectorstores/opensearch.env` or root `.env`. To keep verification enabled,
configure certificates trusted by the client.

The default profiles are `weaviate,postgresql`. The application database must
be PostgreSQL. Configure `DB_HOST`, `DB_PORT`, `DB_DATABASE`, `DB_USERNAME`,
`DB_PASSWORD` and any `DB_EXTRAS` centrally in `.env` or `envs/databases/db-postgres.env`.
When using an external server, omit `postgresql` from `COMPOSE_PROFILES`.
Set `DB_PLUGIN_DATABASE` separately. The Go programs prefer an explicit `DATABASE_URL`
or `REDIS_URL` to the corresponding split variables. Configure split settings for the
other services as well. A MySQL vector store does not change the application database.

### Configure sandbox credentials

Set `DIFY_AGENT_LOCAL_SANDBOX_AUTH_TOKEN` only in root `.env`, using the secret
generated during setup. Compose supplies it to both the Agent backend and its
local sandbox. Move any existing copy of this token from `dify-agent.env` to root
`.env` and remove the duplicate; keep the same secret during the move.

For the Code sandbox, `init-env` sets `SANDBOX_API_KEY` in root `.env`.
Both callers use that value unless you explicitly set `CODE_EXECUTION_API_KEY`.
For an external sandbox set `CODE_EXECUTION_ENDPOINT` and its corresponding key
for the API and Worker.

### Understand which value takes effect

For services that load root `.env`, precedence is:

1. Root `.env` overrides.
2. Optional service `.env` overrides.
3. Tracked `.defaults` values, followed by application defaults for unset settings.

Other services, including databases, vector stores, and nginx, receive root values
only through `${...}` expressions in their defaults or explicit Compose mappings.
For those inputs, root `.env` takes precedence over the service file. Arbitrary
native container variables do not inherit this precedence: for example, put
Weaviate's `ASYNC_INDEXING` in `envs/vectorstores/weaviate.env`; adding it to root
`.env` alone does not configure the Weaviate container.

Shell variables take precedence when Compose interpolates `${...}` expressions.
An explicit Compose `environment` entry also takes precedence over service env
files. The local Agent sandbox token is one example.

The API, workers, and plugin daemon also read the database and Redis override
files, so shared connection settings reach both the bundled server and its clients.
Changing a PostgreSQL or MySQL initialization password does not rotate credentials
in an existing database; use the database's credential-rotation procedure as well.

## Troubleshoot setup and configuration

Validate the Compose configuration and inspect the affected services:

```bash
docker compose config --quiet
docker compose ps --all
docker compose logs --tail=100 api worker nginx
```

Replace the service names in the logs command with the service you are diagnosing.
A successful `config --quiet` produces no output; it validates the Compose model,
not application readiness.

| Symptom | What to check |
| --- | --- |
| Editing a template has no effect | Copy `.env.example` to `.env`, or a service template to its documented `.env` path. Templates ending in `.example` are not loaded. |
| A service still uses its old value | Run `docker compose up -d`. Check for a higher-priority value in root `.env`, the shell, or an explicit Compose `environment` entry. |
| A port or profile change has no effect | Put the setting in root `.env`; these settings cannot be supplied through a service env file. |
| Service overrides resolve unexpectedly | Check that Docker Compose is v2.35.0 or later and that container-variable mapping expressions are intact. |
| Python sandbox code returns `operation not permitted` | Check the network-setting note in [sandbox.defaults](envs/core-services/sandbox.defaults). Sandbox 0.2.15 restricts the `epoll_pwait` syscall when networking is disabled on both ARM64 and AMD64. The runtime failure has been reproduced on ARM64. |

## Review configuration after an upgrade

Review the new root `.env.example` for required deployment inputs and the matching
`.defaults` files for changed service defaults. Preserve your existing `.env`
files; a copied service file can pin values from an older release.

Review any saved `OPENSEARCH_VERIFY_CERTS=false`: it stays in effect after an
upgrade. Remove the assignment or set it to `true` to enable certificate
verification.

Bundled service templates now use the `.defaults` extension. The Compose generator can create a missing root `.env` from its template.
It leaves secrets and existing overrides alone.

Common API and worker application settings are documented in
[api-worker.defaults](envs/core-services/api-worker.defaults). New customizations
use `envs/core-services/api-worker.env`. Root `.env` retains precedence, including
for settings documented in a provider template. Other service override paths remain
supported; keep local files and edit them in place.

### Migrate the retired shared.env file

`envs/core-services/shared.env` is no longer loaded by any service. Deployments
without this file need no migration. If you have one, move its settings before
starting the updated Compose configuration:

1. Back up `shared.env`, `api-worker.env`, and `urls.env` if they exist.
2. If `api-worker.env` does not exist, rename the old file from `docker/`:

   ```bash
   mv envs/core-services/shared.env envs/core-services/api-worker.env
   ```

   If both files exist, merge only missing settings from `shared.env` into
   `api-worker.env`. Keep existing `api-worker.env` values for duplicate keys,
   including intentional empty values; that preserves their previous precedence.
   Do not replace an existing override file with a defaults template.
3. For public URLs, create `urls.env` from `urls.defaults` only if it does not
   already exist. Move the intended values of `CONSOLE_API_URL`, `CONSOLE_WEB_URL`,
   `SERVICE_API_URL`, `APP_API_URL`, and `APP_WEB_URL` there so web, API, and workers
   share one setting. Remove duplicate public URL assignments from individual
   service files after moving them. Existing root `.env` values can stay there
   and still take precedence over `urls.env`.
4. After preserving all needed settings, archive or remove any remaining
   `shared.env`; leaving it in place has no effect.
5. Apply the updated configuration with `docker compose up -d`. A plain restart
   does not reload environment files.

### Preserve intentional overrides

Review accidental empty assignments left by older template copies. For example,
`CELERY_WORKER_AMOUNT=` overrides the Docker default of `4` and lets the worker
fall back to `1` unless `CELERY_WORKER_CONCURRENCY` is set. Remove accidental
empty values to restore the defaults. The Go processes ignore Gunicorn settings.

To merge new root-template keys into an existing `.env`, optionally run:

```bash
bash dify-env-sync.sh
```

The script backs up `.env` to `env-backup/.env.backup_<timestamp>`, adds missing
keys from `.env.example`, preserves existing values and extra local overrides,
and reports differences for review. It does not synchronize the files in `envs/`.
Review the resulting settings before running `docker compose up -d`.

## Run middleware for development

Use `docker-compose.middleware.yaml` when running the application from source and
you need its supporting services in Docker.

1. Create `middleware.env` if it does not exist:

   ```bash
   cp envs/middleware.env.example middleware.env
   ```

2. Edit database and other middleware settings, then start the services:

   ```bash
   docker compose --env-file middleware.env -f docker-compose.middleware.yaml -p dify up -d
   ```

This separate workflow requires `--env-file middleware.env`. The template defines
`COMPOSE_PROFILES=${DB_TYPE:-postgresql},weaviate`, which selects the database and
Weaviate. Update that value if you need different profiles.

## Configure HTTPS and telemetry

For HTTPS certificates, follow the [Certbot guide](certbot/README.md).

For OpenTelemetry, create `envs/core-services/api-worker.env` from `api-worker.defaults`
if it does not exist. Uncomment `ENABLE_OTEL` and set it to `true`; uncomment
`OTLP_BASE_ENDPOINT` and set it to your collector's endpoint, reachable from
the API and worker containers. The same file documents optional `OTEL_*`
tuning. Apply the changes with `docker compose up -d`.

## Configure worker queues and webhooks

The Go Worker polls durable PostgreSQL jobs and runs maintenance schedules.
The existing `CELERY_WORKER_CONCURRENCY` setting takes precedence over
`CELERY_WORKER_AMOUNT`. Legacy Redis broker and queue settings are for the cutover
audit. See [Worker maintenance](../go-api/README.md#worker-maintenance) for
schedules and configuration. Set `TRIGGER_URL` to the externally reachable API
origin and forward `/triggers` with its request body and signature headers intact.

## Client IP and trusted proxies

Keep port 5001 private. The bundled Nginx overwrites `X-Forwarded-For` with
`$remote_addr`, and sends the public scheme and port. Direct connections from
other containers on shared networks bypass that replacement. Ensure only the
trusted ingress can reach the API when using forwarded headers. A Docker network
marked `internal` still allows connections between its members.

The bundled API enables `RESPECT_XFORWARD_HEADERS_ENABLED` to read the final
forwarded address, scheme and port from this single ingress. Set it to `false`
for a directly exposed API. Standalone Go processes default to `false`.

`NETWORK_ACCESS_TRUSTED_PROXY_CIDRS` controls the optional network access client
IP preview. It can also enable TLS detection for a specific proxy when
single-proxy handling is disabled. Set it only to the ingress proxy addresses
that enforce this policy. An invalid list disables client IP preview.

### Cloudflare or another load balancer before Nginx

With an upstream proxy, configure Nginx to resolve the visitor address before
forwarding it. Otherwise `$remote_addr` is the upstream proxy's address, and its
visitors share a rate-limit bucket. Add an operator-managed
`docker/nginx/conf.d/real-ip.conf`; the existing mount and Nginx include load this
file without changes to the entrypoint.

For a load balancer that supplies a correctly maintained `X-Forwarded-For` chain:

```nginx
# Replace this documentation address with the actual trusted proxy address/CIDR.
set_real_ip_from 192.0.2.10/32;
real_ip_header X-Forwarded-For;
real_ip_recursive on;
```

For Cloudflare connecting directly to Nginx, use `real_ip_header CF-Connecting-IP`
and `set_real_ip_from` entries for Cloudflare's current published IPv4 and IPv6
ranges. Restrict origin access to the intended Cloudflare path; a Tunnel or
Authenticated Origin Pulls with your own certificate can authenticate your zone.
Cloudflare IP ranges alone identify its network, not your zone. If another load
balancer sits between Cloudflare and Nginx, validate the source and sanitize
headers at that load balancer too. Do not trust an arbitrary Cloudflare header
merely because an internal load balancer forwarded it.

Never use `0.0.0.0/0`, `::/0`, or an entire untrusted workload network as the trusted
proxy range. Reload Nginx after updating its configuration. See the
[Nginx real-IP module](https://nginx.org/en/docs/http/ngx_http_realip_module.html),
[Cloudflare IP ranges](https://www.cloudflare.com/ips/), and
[Cloudflare origin protection](https://developers.cloudflare.com/fundamentals/security/protect-your-origin-server/).

### Kubernetes

Restrict API access to the ingress controller and explicitly authorized internal
clients. Configure the ingress to overwrite forwarded headers. Adapt the policy
below to your namespaces, pod labels and API port.

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: api-from-ingress
  namespace: dify
spec:
  podSelector:
    matchLabels:
      app: dify-api
  policyTypes:
    - Ingress
  ingress:
    - from:
        - namespaceSelector:
            matchLabels:
              kubernetes.io/metadata.name: ingress-system
          podSelector:
            matchLabels:
              app: ingress-controller
      ports:
        - protocol: TCP
          port: 5001
```

Both selectors belong to the same `from` entry, so the namespace **and** pod labels
must match. Keep that namespace restricted to trusted workloads. Confirm that
your CNI enforces NetworkPolicy, no other policy broadly allows API access, and
any `hostNetwork` ingress is covered by your CNI's policy behavior. Allow rules
from multiple policies are additive. See the
[Kubernetes NetworkPolicy documentation](https://kubernetes.io/docs/concepts/services-networking/network-policies/).

Inventory internal API callers before applying the policy. Route untrusted
callers through the same sanitizing ingress; directly allowed callers can supply
forwarded headers too. Internal requests without a verified visitor address are
attributed to the calling service, not an end user. Preserve required internal
service connectivity while enforcing this boundary.

Before rollout, verify that two distinct visitor IPs use different limit buckets,
changing client-supplied IP headers does not change the resolved address, and an
untrusted pod cannot connect directly to the API. IP limits still need independent
account/email limits because NAT can share public addresses and attackers can
use multiple real addresses.

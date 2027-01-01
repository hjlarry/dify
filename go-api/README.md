# Dify 1.21.1 Go backend

The Go API serves HTTP and SSE. The worker consumes durable PostgreSQL work and polls schedules. Both execute workflow graphs in process. Build the existing Web client from this checkout for the guest passport change.

Use the [full Docker deployment](../docker/README.md#start-dify) for the standalone Agent backend. This directory also provides a smaller local stack. Before upgrading an existing deployment, review the [cutover and rollback procedure](#rehearse-an-upgrade-and-rollback) and [retirement checks](spec/COMPATIBILITY.md#final-acceptance-s14).

[中文启动与验收记录](ACCEPTANCE.zh-CN.md) covers installation, observed compatibility, known differences and external services requiring verification.

For a staged migration from a complete Python 1.21.1 database, follow the [dual-backend deployment and rollback guide](../docker/dual-backend.md) **before** running a standalone upgrade. The optional overlay keeps the original Python services running and lets each workspace select its version.

## Start an isolated installation

Run from `go-api/` in a clean checkout. Use Docker with Compose v2, OpenSSL, registry access and a free loopback port for each of Web and API. Give each test deployment a distinct Compose project name and empty volumes.

```sh
./deploy/local-env.sh
docker compose config --quiet
docker compose build api worker web
docker compose up -d --no-build
docker compose ps -a
curl -fsS http://127.0.0.1:5001/readyz
```

Open [the installer](http://127.0.0.1:3000/install), set up the owner, install a signed model plugin in Integrations and save default models. Use a model endpoint reachable from the plugin container. For automated testing on a disposable instance, see the [Web journeys](internal/acceptance/web/README.md). They assume a separate local model fixture.

- The setup script creates a private `.env` from [.env.example](.env.example) with seven independent random keys. It refuses to overwrite an existing file. Keep it with the backups. Avoid printing resolved configuration. Use hex credentials for the two URL passwords.
- Change `API_PORT` or `WEB_PORT` in `.env` before starting if necessary. The browser addresses, CORS origins and published ports use the same loopback host. Internal consumers use service DNS. Only API and Web publish ports.
- Set `DEPLOY_ENV` to label API responses. It defaults to `PRODUCTION`. Leave `ADMIN_API_KEY` blank to disable the administrative endpoints. A configured key grants access to workspace administration as well as diagnostics, so keep it private and send it as a bearer token.
- `GET /threads` reports Go goroutine IDs and function names. `GET /db-pool-stat` reports pgxpool capacity, idle and acquired connections. The pool has no overflow. Timeout and recycle values are the connection establishment timeout and maximum lifetime in seconds.
- The one-shot migration service should exit with status 0. `/health` and `/healthz` check the process. `/readyz` checks PostgreSQL and Redis. Inspect `docker compose logs migrate api worker plugin-daemon` if startup stalls. Confirm worker progress with an indexed test document or a scheduled workflow.
- For `STORAGE_TYPE=azure-blob` set `AZURE_BLOB_ACCOUNT_URL` to the HTTPS account endpoint, `AZURE_BLOB_CONTAINER_NAME` to an existing private container, and `AZURE_BLOB_ACCOUNT_NAME` and `AZURE_BLOB_ACCOUNT_KEY` to the shared key settings. The literal `managedidentity` selects the Azure SDK default identity chain. Only loopback allows HTTP. To reproduce the shared key round trip, point those account settings at disposable loopback Azurite and run the 1.21.1 Python interpreter with `-I -B internal/platform/blob/testdata/run_azure.py /path/to/1.21.1/api` from this directory. Azurite 3.35 requires `--skipApiVersionCheck` for the pinned Python client. This test creates and drops its own container and does not exercise managed credentials.
- For `STORAGE_TYPE=google-storage` set `GOOGLE_STORAGE_BUCKET_NAME` to the existing private bucket. Supply `GOOGLE_STORAGE_SERVICE_ACCOUNT_JSON_BASE64` or let the SDK resolve Application Default Credentials. Mount credential files in both services if used. For local interoperability tests only, use fake-gcs-server 1.56.1 on loopback with its `-external-url` and `STORAGE_EMULATOR_HOST` pointing to the same HTTP origin. Run the 1.21.1 interpreter with `-I -B internal/platform/blob/testdata/run_google.py /path/to/1.21.1/api`. The emulator test covers generation preconditions, resumable uploads and pagination. It does not authenticate against a cloud project.
- For `STORAGE_TYPE=oci-storage`, set `OCI_ENDPOINT` to your Object Storage S3 compatibility endpoint, with `OCI_REGION`, `OCI_BUCKET_NAME`, `OCI_ACCESS_KEY` and `OCI_SECRET_KEY`. The adapter uses path addressing and conditional PUT. To check it locally set the credentials and `OCI_ENDPOINT` for a disposable loopback S3 service and run the 1.21.1 interpreter with `-I -B internal/platform/blob/testdata/run_oci.py /path/to/1.21.1/api`. This checks both clients against S3 semantics. It does not provision or contact OCI.
- For `STORAGE_TYPE=aliyun-oss`, preserve `ALIYUN_OSS_PATH` including any leading slash. Set `ALIYUN_OSS_ENDPOINT`, `ALIYUN_OSS_BUCKET_NAME`, `ALIYUN_OSS_ACCESS_KEY` and `ALIYUN_OSS_SECRET_KEY`. For `ALIYUN_OSS_AUTH_VERSION=v4`, supply `ALIYUN_OSS_REGION`. Retain `ALIYUN_CLOUDBOX_ID` where applicable. Run the 1.21.1 interpreter with `-I -B internal/platform/blob/testdata/run_object_storage.py /path/to/1.21.1/api v1` or `v4` to check both SDKs against an in-memory HTTP fixture. It checks the signing scheme and no-overwrite header without validating signatures against Alibaba Cloud.
- For `STORAGE_TYPE=volcengine-tos`, set `VOLCENGINE_TOS_BUCKET_NAME`, `VOLCENGINE_TOS_ENDPOINT`, `VOLCENGINE_TOS_REGION`, `VOLCENGINE_TOS_ACCESS_KEY` and `VOLCENGINE_TOS_SECRET_KEY`. Use `tos` as the last argument of `run_object_storage.py` for local TOS interoperability, including CRC64, conditional PUT and continuation tokens. Managed TOS access requires independent validation.
- For `STORAGE_TYPE=supabase`, set `SUPABASE_URL` to the project URL, `SUPABASE_API_KEY` to the server key and `SUPABASE_BUCKET_NAME` to a private bucket. Create and read access are required for initial provisioning. Public buckets are rejected because storage also holds private keys. The service must support conditional upload, object info and directory listing. Use the 1.21.1 interpreter with `-I -B internal/platform/blob/testdata/run_supabase.py /path/to/1.21.1/api` against a disposable loopback Supabase gateway. The test creates two temporary buckets and checks both clients, including concurrent bucket creation and a zero-length upload.
- For `STORAGE_TYPE=baidu-obs`, supply `BAIDU_OBS_BUCKET_NAME`, `BAIDU_OBS_ENDPOINT`, `BAIDU_OBS_ACCESS_KEY` and `BAIDU_OBS_SECRET_KEY`. The BOS SDK sends `x-bce-forbid-overwrite` for exclusive writes. Run `run_object_storage.py` with `bos` to check both SDKs locally. This fixture also reproduces a 1.21.1 difference on a separate throwaway object. The pinned Python SDK 0.9.79 drops the header, allowing an existing object to be overwritten. The Go adapter preserves it. This test does not authenticate against Baidu Cloud.
- For `STORAGE_TYPE=tencent-cos`, provide `TENCENT_COS_BUCKET_NAME`, `TENCENT_COS_SECRET_ID`, `TENCENT_COS_SECRET_KEY`, `TENCENT_COS_REGION` or `TENCENT_COS_CUSTOM_DOMAIN` (host only) and optional `TENCENT_COS_SCHEME`. Use an unversioned bucket with permission to read its versioning state. COS [conditional creation](https://cloud.tencent.com/document/product/436/7749) requires this. An enabled, suspended or unreadable versioning state blocks exclusive writes. Run `run_object_storage.py` with `cos` for a local protocol check including CRC64. The legacy client exercises ordinary reads and writes. Go also exercises the no-overwrite header.
- For `STORAGE_TYPE=huawei-obs`, supply `HUAWEI_OBS_BUCKET_NAME`, `HUAWEI_OBS_ACCESS_KEY`, `HUAWEI_OBS_SECRET_KEY`, `HUAWEI_OBS_SERVER` and the existing `HUAWEI_OBS_PATH_STYLE` boolean. Use an unversioned bucket and grant read access to versioning status for [conditional writes](https://support.huaweicloud.com/api-obs/obs_04_0080.html). The gateway must return a nonempty versioning configuration with a content length. Unknown, enabled and suspended states block exclusive writes. Use `obs` with `run_object_storage.py` to check the original client and Go SDK against a loopback fixture. Actual cloud authorization remains deployment-specific.
- For `STORAGE_TYPE=clickzetta-volume`, set `CLICKZETTA_VOLUME_USERNAME`, `PASSWORD`, `INSTANCE`, `SERVICE`, `WORKSPACE`, `VCLUSTER` and `SCHEMA` under the same prefix. If unset, these options inherit the corresponding `CLICKZETTA_*` settings. Keep the original volume type (`user`, `external` with `CLICKZETTA_VOLUME_NAME`, or `table`), table prefix and Dify prefix. Table mode stores several categories in the same user volume without their category names. Direct reads and uploads to fresh, server-generated random names are supported. Ambiguous directory scans, including orphan cleanup, are rejected. Allow private temporary disk space for transfers.
- ClickZetta [Volume PUT](https://doc.clickzetta.com/documents/put) can overwrite an existing file. Existing local RSA keys can be read. Operations requiring exclusive creation, including provisioning missing private keys, fail before writing. For deployments needing new keys, plan for Azure Key Vault or storage with conditional creation. Preserve and verify access to existing secrets before changing providers.
- With the local RSA provider, use the same storage settings and private bucket prefix on API and Worker. Filesystem, S3, OpenDAL S3, OCI, Azure Blob, Alibaba Cloud OSS, Baidu BOS, Tencent COS, Huawei OBS, Volcengine TOS, Supabase and Google Cloud Storage store workspace and deployment keys under `privkeys/`. Object storage must support conditional creation. Before switching from an earlier Go build that wrote these keys to disk, copy the matching private keys into the configured private storage and verify that a restarted process can read them. Never expose this prefix through a public file server.
- `docker compose restart api worker` keeps the original credentials, keys and storage. `docker compose down` preserves named volumes. Avoid `down -v` when retaining data.

## Run from source

From the repository root, install Go 1.25.4, Docker Compose, OpenSSL and the Node
and pnpm versions pinned by the workspace. For a new local installation use
`make dev-setup`. It starts the [developer middleware](../docker/docker-compose.middleware.yaml),
builds the Go binaries in `go-api/bin`, installs Web dependencies and prepares the
PostgreSQL schema. Run these commands in three separate terminals.

```sh
./dev/start-api
./dev/start-worker
./dev/start-web
```

Visit [localhost:3000/install](http://localhost:3000/install). The Worker runs
the schedules. Use `make dev-clean` to stop the middleware while keeping data.
For an existing database follow [the upgrade procedure](#rehearse-an-upgrade-and-rollback)
before enabling writers. Set the original application key and storage path first.

The native launchers accept literal `NAME=value` lines in `go-api/.env-local`.
Use unquoted values. No shell expressions are evaluated. An exported variable
takes precedence over that file, followed by the connection and published port
settings in `docker/middleware.env`. The `go-api/.env` file belongs to the separate
container installation above. In an existing environment you can supply your own
PostgreSQL, Redis and provider settings and skip the Docker setup.
`./dev/start-go migrate -mode check` checks the schema without installing it.
`./dev/start-worker -cutover database` reports the durable work inventory.
For native tests put PostgreSQL server tools and `redis-server` on PATH,
then use `make test TARGET_TESTS=./internal/workflow/engine/...` or `make test-all`.

## Deployment boundaries

Build the [Web image](../web/Dockerfile) from the same checkout as the Go services. Its guest session check uses `GET /api/passport/status`. The stock 1.21.1 Web image still requests the retired standalone login route. Roll out the client and API together and invalidate any cached client entry point.

Web share and embed support anonymous visitors to public apps. The guest endpoints reject restricted apps, including when the visitor still holds a passport issued before an access policy change. If the Enterprise policy service fails or returns an unknown mode they return 503. Account and SSO sign-in to a restricted Web app are outside this deployment. Console sign-in and the Enterprise OpenAPI bearer flow have separate access checks.

The [Dockerfile](Dockerfile) has separate `api` and `worker` targets. The API image also contains `/app/migrate`. Both targets run as UID and GID 10001 with shared storage at `/app/storage`. The build pins both base images by digest and uses static binaries, embedded time zone data and paths stripped from the result. For an isolated builder with a Go module mirror, use `docker compose build --build-arg GOPROXY="$GOPROXY" api worker`. The builder must be able to reach the mirror. Use a URL without credentials. The build still verifies the Go modules. Test data, reference generators and the original backend are excluded from the runtime images.

PostgreSQL 16 stores the application and daemon databases separately. Redis 7 handles transient state. The local installation defaults to Qdrant for vector indexes. Keyword tables are stored in PostgreSQL. The Plugin Daemon owns its package store and Python plugin environments. The sandbox has only an internal Compose network. Keep it isolated. Its `ENABLE_NETWORK=true` setting is required by [Sandbox 0.2.15](../docker/envs/core-services/sandbox.defaults) for Python code and template execution, even when a template has no network calls. The example is for local Community testing with signed package uploads. It does not expose a public webhook URL, external email, the separate Agent backend, KnowledgeFS, commercial services or internet access from sandbox jobs. Configure these dependencies for the corresponding journeys.

Creators Platform publishing requires an endpoint that accepts Dify 1.21.1 `.ifpkg` files. Both `dify.app` and `dify.roster-agent` archives contain `manifest.yaml`. The receiver at `dify-creators-platform` revision `419d630` requires `manifest.json` and rejects the original Python exports as well as the Go exports. Check the deployed receiver before enabling publishing. The isolated Compose stack sets `CREATORS_PLATFORM_FEATURES_ENABLED=false` and keeps local exports available. The API outside Compose follows the 1.21.1 default of `true`. The upload target comes from `CREATORS_PLATFORM_API_URL` and `CREATORS_PLATFORM_OAUTH_CLIENT_ID` enables an optional sign-in code.

For a native build, use Go 1.25.4 and build all three programs with

```sh
CGO_ENABLED=0 go build -mod=readonly -trimpath -tags=timetzdata -o ./bin/ ./cmd/api ./cmd/worker ./cmd/migrate
```

Provide service settings as environment variables, using the shared Go environment in [compose.yaml](compose.yaml) as a reference. Replace Compose hostnames with addresses reachable by each process. Set `GO_API_ADDR`, `OPENDAL_FS_ROOT` and the public URLs explicitly. Run `bin/migrate -mode install`, then `bin/migrate -mode check`, then `bin/api` and `bin/worker` in separate processes. Both validate the schema before accepting stateful work.

For 1.21.1 Compose environments the API, worker and one-shot migration also accept `DB_HOST`, `DB_PORT`, `DB_USERNAME`, `DB_PASSWORD`, `DB_DATABASE`, `DB_CHARSET` and PostgreSQL query parameters in `DB_EXTRAS`. The API and worker accept `REDIS_HOST`, `REDIS_PORT`, `REDIS_USERNAME`, `REDIS_PASSWORD`, `REDIS_DB` and `REDIS_USE_SSL` for a standalone endpoint. Supply raw credentials in the split fields. The programs escape them when building connection URLs. A nonempty `DATABASE_URL` or `REDIS_URL` takes precedence over its split settings. Use PostgreSQL as the application database. Redis TLS verifies the server certificate against the system trust store. Deployments using Sentinel or Cluster need a compatible standalone endpoint for this stack.

For a private API behind one trusted ingress, `RESPECT_XFORWARD_HEADERS_ENABLED=true` uses the rightmost `X-Forwarded-For`, `X-Forwarded-Proto` and `X-Forwarded-Port` values for login addresses and public links. Configure the gateway to overwrite all three and the Host header. Use the default `false` for direct connections. Explicit public URLs still take precedence. The optional network access IP preview checks the original socket peer against `NETWORK_ACCESS_TRUSTED_PROXY_CIDRS`.

### Internal administration and mail

`INNER_API` defaults to false. If Enterprise or billing needs internal administration, enable it only behind a private ingress, configure `INNER_API_KEY` and supply that value as `X-Inner-Api-Key`. Keep this key separate from `INNER_API_KEY_FOR_PLUGIN`. The sample Compose installation leaves these endpoints disabled.

Enterprise deployments mint file grants with the administration key at `POST /inner/api/enterprise/file-grants`. Session grants last at most two hours. Run grants require produce scope and a deadline within 24 hours. They expire at the earlier of the requested expiry and five minutes after that deadline. The `/files/appdeploy/` routes check scope and end-user ownership for uploads, tool output and resolution. Treat a returned content URL as a separate bearer credential. It remains valid until its own expiry (`FILES_ACCESS_TIMEOUT`, default 300 seconds) even after the subject is removed, provided the file remains in storage. Keep both kinds of token out of logs.

Remote uploads use the outbound address restrictions, reject embedded credentials and apply a single three-second timeout to metadata and content combined. Error responses omit the original URL. The file size limit applies both to the declared length and to the bytes read.

The Enterprise administration key permits cross-workspace inventory, DSL exports (including secrets on an explicit request), model credential activation and runtime credential resolution. Restrict access to trusted backend callers and exclude these request and response bodies from logs. Resolution returns plaintext to that caller only after every reference succeeds. A plugin key alone cannot use these operations.

Workspace resource deletion keeps the workspace and its members. It removes applications and legacy datasets independently and retires Agents. After a partial failure retry the same request. A 202 response means that background cleanup was accepted. Run the worker with the same storage, Enterprise and billing settings as the API. Enterprise WebApp access removal and Cloud billing cache invalidation happen in the deletion job, so they can finish after the HTTP response. Pending cleanup survives worker restarts.

Use the same mail settings on API and worker. With no provider configured, inner mail is acknowledged without delivery. A configured worker sends one message per recipient list. Billing can send pre-rendered HTML. For Jinja substitutions the worker uses `CODE_EXECUTION_ENDPOINT` and `CODE_EXECUTION_API_KEY`, with network access disabled during rendering. `MAIL_TEMPLATING_TIMEOUT` defaults to three seconds. Use `MAIL_TEMPLATING_MODE=disabled` to pass the body unchanged. The legacy `unsafe` setting gets the same isolated rendering as `sandbox`. Provider retries reuse the message ID. A provider that accepts the email and loses its response could deliver duplicates.

### Console OAuth sign-in

Set `ENABLE_SOCIAL_OAUTH_LOGIN=true` and supply the client ID and secret for GitHub, Google, or both in the API environment. Use `GITHUB_CLIENT_ID` and `GITHUB_CLIENT_SECRET` for GitHub and `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET` for Google. Register `<CONSOLE_API_URL>/console/api/oauth/authorize/github` or `<CONSOLE_API_URL>/console/api/oauth/authorize/google` with the corresponding provider. Use HTTPS for both Console URLs outside local development. Keep `SECRET_KEY` and the Redis database and prefix consistent across instances during upgrades.

Each protected login uses a separate browser cookie and a signed state valid for ten minutes. A direct personal portal return also requires `WEBAPP_ACCOUNT_PASSPORT_ENABLED=true`. A return carrying an S256 challenge resumes on the Console sign-in page. A workspace invitation still needs acceptance after login.

Go rejects an explicitly unverified primary address from GitHub's email list and an explicitly unverified Google email. Provider error details are omitted from redirects. The local tests use simulated GitHub and Google responses.

### CLI device login

For this loopback-only setup, run `difyctl login --server http://127.0.0.1:5001 --no-wait --no-browser --insecure`, open the verification URL in the Console and approve the displayed user code. Use `difyctl login --resume` and `difyctl get workspace` to check access. Use HTTPS and omit `--insecure` on a remote server. The default client is `difyctl`. An approval for the same user, issuer, client and device label replaces that device's earlier token. `OAUTH_TTL_DAYS` defaults to 14 days. The API keeps a device code for 15 minutes with a five-second poll interval.

The default limits are 60 starts per address and 10 approval or denial attempts per browser session each hour. The approval counter uses a digest of the authenticated Console cookie, so browser sessions without a Flask session ID have independent limits. Invalid request errors omit submitted values.

The bundled Compose stack uses Community mode. For external device sign-in, the Enterprise deployment needs `DEPLOYMENT_EDITION=ENTERPRISE`, an active or expiring license, `ENTERPRISE_API_URL`, `ENTERPRISE_API_SECRET_KEY` and a matching signing `SECRET_KEY` on both services. Publish the browser routes on the same origin as the Console. Enterprise returns the user to `CONSOLE_API_URL/openapi/v1/oauth/device/sso-complete`. Use HTTPS for both Console URLs. The approval cookie lasts five minutes and external approval allows ten attempts per email each hour. Assertions require a signed expiry. An external subject cannot claim an active Dify email or receive account workspaces.

To exercise the existing CLI against an isolated Go API, install Bun and the repository's CLI dependencies, then run `go test -tags cliinterop -race -count=1 -run '^TestDeviceCLIJourney$' ./internal/acceptance`. This test uses a temporary configuration directory with the OS keyring disabled. It checks resume after an API restart, workspace discovery, logout and rejection.

### MCP connections

Open `/v1/swagger-ui.html` or `/console/api/swagger-ui.html` on the API server to browse the retained endpoints. The API serves local Swagger UI assets and versioned `openapi.json` documents. Set `SWAGGER_UI_ENABLED=false` to disable the documents and viewers. `SWAGGER_UI_PATH` changes the viewer suffix under each API prefix. The FastOpenAPI paths remain `/fastopenapi/docs` and `/fastopenapi/redoc`. ReDoc uses an external jsDelivr script. See [documentation export and verification](internal/platform/httpserver/apidocs/README.md).

The general MCP endpoint is `/openapi/v1/mcp`. Keep `OPENAPI_ENABLED`, `OPENAPI_MCP_ENABLED` and `ENABLE_OAUTH_BEARER` enabled for OAuth discovery. Register an OAuth client or allow dynamic registration with `OAUTH_DYNAMIC_CLIENT_REGISTRATION_ENABLED`. The defaults allow 20 registrations per IP and 400 total per hour. Metadata URL clients require a host in `OAUTH_CLIENT_METADATA_ALLOWED_HOSTS`. Set the public service API and Console Web origins to the actual URLs used by clients.

The read-only knowledge endpoint is `/openapi/v1/mcp/knowledge`. The older `/mcp/knowledge` path remains available. Both require `KNOWLEDGE_AGENT_ACCESS_ENABLED`, an enabled workspace and a knowledge connection with selected spaces. General OpenAPI credentials cannot replace a knowledge grant. Clients can sign in with OAuth or use a personal token from the Console.

KnowledgeFS runs externally. For a Community development setup, enable `KNOWLEDGE_FS_ENABLED`, `KNOWLEDGE_FS_COMMUNITY_DEV_ENABLED` and `KNOWLEDGE_FS_CAPABILITY_V2_ENABLED`. Configure the service origin, a signing key ID and a private RSA PEM of at least 2048 bits for the API and worker. Use HTTPS outside local testing. Configure KnowledgeFS to trust the issuer, audience and keys published at `/console/api/knowledge-fs/.well-known/jwks.json`. Use the contract pinned by Dify 1.21.1, including the three Tidy read operations. Existing workspaces require active space mappings, authorization revisions and a completed capability-v2 cutover before reads are issued. Setting these environment variables alone does not migrate any data.

The external KnowledgeFS API must also enable `KNOWLEDGE_INTEGRATED_MODE_ENABLED=true` to register integrated provisioning. Its background runtime needs the same `DIFY_INNER_API_KEY` as the Dify API's `INNER_API_KEY_FOR_PLUGIN` and a reachable `DIFY_INNER_API_URL`. An empty workspace can initialize its integration when the local inventory and both remote checks are empty. Existing spaces still require migration evidence.

Enable `KNOWLEDGE_DIRECT_STREAM_ENABLED=true` on the KnowledgeFS API to receive research task progress. The pinned engine returns HTTP 403 on the events endpoint when this option is disabled, even for authorized requests. The Console and Service API query streams use the short-lived token and trace ID returned by query admission. Forward SSE without proxy buffering.

Enable `KNOWLEDGE_DIRECT_UPLOAD_ENABLED=true` in KnowledgeFS and its worker for upload sessions. The pinned SQL implementation binds creation replay to the original grant. A repeat with a fresh grant can return HTTP 409. Keep the session ID to complete or abort an existing upload. The pinned binary handler can also fail during publication after storing a small file. On that internal error the Go API verifies the session's tenant, space, object metadata, size and SHA-256 against the request and stored bytes. Only an exact match permits a separate completion attempt with a new authorization check.

A workspace can stage a file for 24 hours before selecting a space. Staging uses `UPLOAD_FILE_SIZE_LIMIT` in MiB. Paid Cloud workspaces get the larger of that limit and `KNOWLEDGE_UPLOAD_FILE_SIZE_LIMIT_FOR_PAID_PLAN`. Enable the lifecycle worker to clean up expired files and retry failed removals. A claim that already has a remote session must be retried in the original space. The API verifies the original bytes before linking them into the KnowledgeFS object store. The external upload limit and 64 MiB object limit still apply. File scanning is outside the retained feature set.

The same grant constraint applies to quality replays. Poll the accepted replay ID after submission. A duplicate submission with a fresh grant can receive HTTP 409 even with an unchanged request and idempotency key.

The pinned service returns an accepted deletion before its durable cleanup finishes. Run both deletion sweeps and keep object-storage callbacks available. A new worker credential for the same operation can receive HTTP 403 while its previous grant still exists. This can also affect a lost revoke response. Only an explicit completion or matching terminal deletion evidence can settle that work.

A first website, online document or drive import is queued in PostgreSQL with its space creation. Enable both the lifecycle worker and external background execution. The Go worker checks for due imports every two seconds and resumes a returned workflow ID on restart. It rechecks the owner's permissions and the visible datasource credential, and sends only the credential reference to the connector. Configure the embedding, reasoning and reranking models and a supported index backend before importing. A missing model can fail compilation after a source was created.

The queue retries a pending run, rate limit or transport interruption up to 180 times. A failed compilation can also temporarily block the source update while KnowledgeFS cleans up its document. The worker waits for that cleanup using the same workflow ID. Completed and failed tasks discard the queued source payload, retaining the selection digest and outcome for replay. Reusing a creation key with a different first selection returns a conflict.

#### Classic dataset upgrades

Enable both the lifecycle worker and background execution described below. Drain the old broker before starting the Go worker. The Console upgrade endpoints use the 1.21.1 job, document, source and file-lease tables directly. A repeated `Idempotency-Key` retrieves the original snapshot. The worker reclaims abandoned deliveries after 660 seconds. A checkpoint has a 600-second execution budget. A retry of a failed job resumes its current step and preserves completed items.

The worker creates a private space under the recorded maintainer, hands off files, website selections and Notion pages, then copies access settings and tags. Existing apps continue to reference their original dataset. A successful handoff does not imply publication. Check the new space's import and compilation tasks. An active source whose first sync could not be submitted can be retried from the space.

Retrieval stays blocked until all documents marked disabled at snapshot time have their availability restored or confirmed deletion receipts. KnowledgeFS can report `DOCUMENT_DISABLED` when that change interrupts compilation. A metadata retry preserves subsequent user edits to availability. For enabled documents with an unpublished pending revision, the worker defers the metadata patch to avoid invalidating the compiler's row version. Unfinished reconciliation is eligible again after 60 seconds.

While a migration needs a file, a seven-day renewable lease defers cleanup. Release follows the last successful handoff of that file within a job. The lifecycle sweep requeues outstanding requests only after all protections expire or release. The normal cleanup worker then rechecks references before removing any objects.

#### KnowledgeFS index callbacks

The external service can use the Dify `/inner/api/knowledge-fs/vectors` and `/inner/api/knowledge-fs/texts` callbacks with the configured `VECTOR_STORE` and the shared inner API key. Grant access only to trusted processes. The Go bridge uses the HTTP endpoints of Qdrant, Weaviate and Elasticsearch. The Python Qdrant gRPC switch has no effect here. Keep both generations of vector collections available until their points have been retired. Packed search IDs share a single deadline across windows.

To repeat the [native index CI checks](../.github/workflows/knowledge-fs-ci.yml), start the three disposable services defined in that workflow. Set `DIFY_TEST_QDRANT_HOST`, `DIFY_TEST_ELASTICSEARCH_HOST` and `DIFY_TEST_WEAVIATE_HOST` to their host names or IPv4 addresses. Run `go test -race -tags vectorinterop -count=1 -timeout=15m ./internal/acceptance -run '^TestKnowledgeFSNativeIndexes$'` from `go-api/`. The test creates and drops random collections through unauthenticated test endpoints. It checks all four vector kinds, both full-text formats, scoped authorization, retry and deletion.

For the full KnowledgeFS gate, keep the same three isolated servers running and run
`python3 -B dev/check_knowledge_coverage.py` from `go-api/`. This combines Go unit
test coverage with instrumented API and Worker processes. Each executable block
counts once across binaries. Both core and integration files must reach 90% Go
statement coverage. Set `KNOWLEDGE_FS_COVERAGE_BASE` to a local base commit to
also enforce 90% on integration blocks intersecting changed lines in HEAD.
These percentages use Go statement counts and cannot be compared directly
with historical Python line and branch reports.

For Elasticsearch, set `ELASTICSEARCH_HOST`, `ELASTICSEARCH_PORT`, `ELASTICSEARCH_USERNAME` and `ELASTICSEARCH_PASSWORD`. Cloud uses `ELASTICSEARCH_USE_CLOUD=true`, `ELASTICSEARCH_CLOUD_URL` and `ELASTICSEARCH_API_KEY`. HTTPS requires a trusted server certificate. Supply a private CA with `ELASTICSEARCH_CA_CERTS`. The Go client verifies certificates even for older deployments with `ELASTICSEARCH_VERIFY_CERTS=false`. The bridge uses strict mappings and an explicit refresh acknowledgement. Use a vector dimension no larger than 4096.

When using Weaviate for `database-fts@2`, enable `ENABLE_TOKENIZER_GSE_CH=true` and verify the Chinese dictionary actually loads before indexing. With the Linux 1.39.13 image, we mounted the matching go-ego/gse v0.80.3 `data/dict/zh` directory read-only at `/github.com/go-ego/gse@v0.80.3/data/dict/zh`. Check the path in your image's startup log and verify a Chinese-only search. An accepted schema and a successful mixed-language search can both mask a missing dictionary. Retest previously indexed content after correcting a tokenizer installation.

With `VECTOR_STORE=tidb_on_qdrant`, configure the TiDB Cloud API URL and credentials for endpoint discovery. The HTTP bridge uses the workspace binding for Qdrant operations and the cluster's public SQL endpoint over verified TLS for text. The latter requires a multilingual FULLTEXT index and an available TiFlash replica. The optional `/inner/api/knowledge-fs/tidb-binding` route additionally requires the same dedicated 64-hex-digit `KNOWLEDGE_TIDB_BINDING_KEY` on both sides. Keep clocks synchronized within one minute and share the Redis nonce store across API processes. SQL and protocol tests use doubles. Verify provisioning and TiFlash readiness against the target Cloud environment before cutover.

**TiDB Cloud pre-provisioning can incur charges.** Keep both `ENABLE_CREATE_TIDB_SERVERLESS_TASK` and `CREATE_TIDB_SERVICE_JOB_ENABLED` off unless the deployment needs an idle reserve. With both enabled, the hourly job uses `TIDB_API_URL`, `TIDB_PUBLIC_KEY`, `TIDB_PRIVATE_KEY`, `TIDB_PROJECT_ID`, `TIDB_REGION` and the per-cluster `TIDB_SPEND_LIMIT`. It targets `TIDB_SERVERLESS_NUMBER` idle clusters (default 500) in full batches of 20, including the last batch. For example, a target of 1 can create 20 clusters. Enabling `ENABLE_UPDATE_TIDB_SERVERLESS_STATUS_TASK` independently checks readiness every ten minutes. Only unassigned active clusters with usable credentials and a Qdrant endpoint can enter the ready pool.

Each creation request first reserves names and credentials in PostgreSQL. No password enters Redis during batch creation. Rows with an empty `cluster_id` and a status of `CREATING` or `FAILED` still count toward the target. If a request was interrupted, check the display names in the configured TiDB project before reconciling these rows. Keep the creation job disabled during reconciliation. This avoids automatic re-creation after an ambiguous response.

#### KnowledgeFS lifecycle worker

After verifying the integration and freezing legacy ACL writes, set `KNOWLEDGE_FS_LIFECYCLE_WORKER_ENABLED`, `KNOWLEDGE_FS_INTEGRATED_PROVISION_READY` and `KNOWLEDGE_FS_LEGACY_ACL_FREEZE_READY` to true alongside capability v2. The Go worker reads the existing PostgreSQL lifecycle outbox. By default it polls every 15 seconds, claims up to 25 commands per pass and leases each for 60 seconds. Turning off `KNOWLEDGE_FS_ENABLED` prevents new provisioning while keeping cleanup and revocation available with the lifecycle flags enabled. Keep the external runtime running through deletion.

When every selected KnowledgeFS space returns zero candidates, a Workflow
retrieval with text queues one quality report per space. The Worker rechecks
the original principal and app binding, then calls the external classification
endpoint with a fresh grant. Query text and the original retrieval trace ID
can remain in Redis for up to 24 hours. Delivery is best effort. A miss has a
stable event ID across the initial send and three retries (30, 60 and 120
seconds). Each attempt has a 50-second deadline. A space needs a reasoning
model for classification. A failed report never replaces a successful empty
workflow result.

The pinned KnowledgeFS build (`3d3d05b9`) can serve an empty filtered result
from a published space, but its PostgreSQL 16 insert into `failed_queries`
fails with `inconsistent types deduced for parameter $2`
(`packages/api/src/failed-query-repository.ts`, lines 555–563). The external
import test verifies preservation of the original answer trace and renewed
authorization after a Worker restart on this 503. Classification on that
build remains unavailable. An unpublished space can also return a 503 on
retrieval itself. The Workflow reports that failure and queues no miss.

#### Workspace registration and permission cutover

Use `/app/worker knowledge-fs-control-space <action> --help` in the worker image. All commands use the configured Dify database. Treat the input files and the resulting reports as private operator records. Use the original 1.21.1 JSONL shapes in [the embedded schemas](internal/knowledge/domain/control/inputs.json) and timestamps with an explicit timezone. Review the initial state with the following read operations.

```sh
docker compose run --rm --no-deps worker knowledge-fs-control-space dry-run --tenant-id "$TENANT"
docker compose run --rm --no-deps worker knowledge-fs-control-space status --tenant-id "$TENANT"
```

- `register` records an existing remote space with its revision, owner and stable provisioning key. `repair` requires the current resource version. Neither operation grants access again to a revoked member. The worker generates UUIDs for registration and repair, avoiding the invalid literal IDs used by the original commands. For a new workspace without legacy state, use `greenfield-initialize` only after checking its prerequisites.
- For a legacy workspace, preview `inventory` and `backfill` with `--input`. Re-run with `--apply` to persist verified rows. Resolve quarantined records with `quarantine-resolve`. Track each reported issue using `issue-approve` or `issue-resolve`. Use `shadow-start`, `shadow-report`, `shadow-approve`, `shadow-resolve` and `shadow-complete` to record and review the comparison. Check dependencies with `legacy-dashboard` and `legacy-check`. The report, completion, quarantine and dashboard commands accept a preview without `--apply`. Individual review decisions take effect immediately.
- Read the current ledger version before each transition. `freeze` and `cutover` contact the external service and recheck local state before committing the returned evidence. Record `final-delta` after the freeze. Provide a rollback deadline with `cutover`. Record `smoke` results, then use `observe` to start and later finish the observation window. These transitions write immediately. During the allowed window, `rollback` pauses traffic and keeps the legacy ACL read-only.
- Use `orphan-report` for reconciliation. Capability checks may write audit records. Preview `workspace-delete-request` before applying it to an intentionally deleted workspace. Wait for the lifecycle worker to finish. `workspace-delete-finalize` needs terminal state and both `--apply` and `--acknowledge-control-plane-purge` for permanent local removal.

**Irreversible permission cleanup** is a separate, operator-attested procedure. Inspect `cleanup-status --tenant-id "$TENANT" --request-id "$REQUEST"` after each transition. The four commands below read one evidence record from `--input` and default to a preview. Apply only with a reviewed backup, restoration rehearsal, complete workspace manifest and verified zero-use window.

1. `cleanup-request` records the plan and readiness evidence. `cleanup-approve` requires a different approver and a currently valid approval lasting at most 24 hours.
2. `cleanup-start --apply --acknowledge-irreversible` rechecks the cohort and commits one irreversible timestamp across every workspace in the same transaction. Rollback is then blocked.
3. The database operator executes the approved migration separately. The worker never runs that destructive migration. `cleanup-complete --apply --acknowledge-executed` verifies the reviewed digest, matching workspace timestamps and the submitted checks. The returned `destructive_actions_executed` flag reflects that attestation. Identical retries preserve the stored evidence. Conflicting submissions fail.

#### Optional KnowledgeFS background jobs

The sample Community stack leaves this off. In Enterprise and Cloud, the Go worker owns the Redis queues, leases, retries and periodic scans. The external KnowledgeFS runtime still owns execution. Each queue starts a private Node process on demand. The upstream filename and wire mode contain `celery`, but these queues require no Celery service. Drain previous publishers and consumers before switching.

* Use the standard build pinned in [the KnowledgeFS contract](knowledge-fs-contract/README.md). Supply Node >=22.19, the complete KnowledgeFS distribution, native modules and parser dependencies in the worker image. One option is to copy `/app/worker` from the Go worker image into the matching KnowledgeFS image and run it as the entrypoint.
* Enable `KNOWLEDGE_FS_BACKGROUND_WORKER_ENABLED=true` on both API and worker. Use the same Redis database and prefix. On the worker set `KNOWLEDGE_FS_BACKGROUND_ENGINE_PATH` to the absolute path of `celery-worker.mjs` and `KNOWLEDGE_FS_BACKGROUND_DATABASE_URL` to the migrated KnowledgeFS database. Only the child receives that URL as `DATABASE_URL`. Keep the parent on the Dify database.
* Set the KnowledgeFS service and worker's `DIFY_INNER_API_URL` to the Dify API origin and `DIFY_INNER_API_KEY` to the API's `INNER_API_KEY_FOR_PLUGIN`. Match the service's execution settings including its document, deletion, model and vector configuration. Set `DEPLOYMENT_EDITION` explicitly to `ENTERPRISE` or `CLOUD`. Cloud scheduling needs `BILLING_API_URL` and `BILLING_API_SECRET_KEY`.
* For PostgreSQL, enable the `vector` extension in the dedicated KnowledgeFS database before running the pinned migrations. The production executor at `3d3d05b9` needs `KNOWLEDGE_DOCUMENT_COMPILATION_RUNTIME=on`, `DURABLE_DELETION_ENABLED=on` and `DURABLE_DELETION_HMAC_KEY_BASE64` in both environments. Supply the same stable secret as the KnowledgeFS service, in canonical Base64 encoding of at least 32 bytes. Keep the secret in the deployment's secret store. These settings belong to the optional KnowledgeFS deployment.
* The default scan interval is 5 seconds (`KNOWLEDGE_FS_BACKGROUND_POLL_INTERVAL_SECONDS`, 1–60). The execution timeout defaults to 7200 seconds (`KNOWLEDGE_FS_BACKGROUND_TASK_TIMEOUT_SECONDS`, 300–14400). An authenticated 204 from `/inner/api/knowledge-fs/background/health` checks publication readiness only.

To verify real execution, set `KNOWLEDGE_FS_TEST_DIST` to the absolute path of the standard `apps/api/dist` build, make PostgreSQL with pgvector available for tests, and run `go test -race -tags knowledgeinterop -count=1 ./internal/acceptance -run '^TestKnowledgeFSExternal(Worker|Cutover)$'`. These tests migrate disposable databases. The cutover test seeds a pre-existing external space, runs inventory through activation, verifies both remote receipts in KnowledgeFS PostgreSQL and opens the original space through the Console API.

To test a full website import, additionally set `KNOWLEDGE_FS_TEST_ELASTICSEARCH_HOST` and `KNOWLEDGE_FS_TEST_ELASTICSEARCH_PASSWORD` for a **disposable** Elasticsearch 8 cluster with the `elastic` user. Run `go test -race -tags 'knowledgeinterop elasticinterop' -count=1 ./internal/acceptance -run '^TestKnowledgeFSExternal(Import|DocumentCursor)$'`. This starts the Go API and worker, runs the pinned KnowledgeFS server with capability verification and checks publication, upload and download integrity, quality replay, trace visibility, bad case updates and durable deletion. It upgrades Classic files, a website and a Notion selection, restarts the worker and checks the resulting document identities, availability and custom metadata. The cursor test uploads a 55-passage Markdown file, reads the published revision via MCP, and checks all 55 texts and distinct node IDs across pages of 50 and 5. Allow time for the one-minute reconciliation intervals. Only datasource and model plugins return fixture data. Discard the cluster afterwards to remove test indexes.

### Personal tools in published Web apps

Set `CONSOLE_END_USER_AUTH_ENABLED=true` to expose the tool authorization editor. Guest access uses `END_USER_AUTH_ALLOW_ANONYMOUS`, enabled by default in Community and disabled by default in Cloud and Enterprise. The retained Web flow uses browser guests. It requires the existing tenant encryption keys, shared storage, Redis and matching plugin installations on API and worker hosts. Keep both Web and Console OAuth callback origins reachable.

Runs store connection references and check authorization again before each tool invocation. A resumed run uses the current credentials for the original selection. Deleting that selection prevents further use. Service API callers cannot supply personal grants.

Inactive guest cleanup is opt-in. Set `ENABLE_GUEST_CONNECTION_CLEANUP_TASK=true` to scan every `GUEST_CONNECTION_CLEANUP_INTERVAL_MINUTES` (60 by default), in pages of `GUEST_CONNECTION_CLEANUP_BATCH_SIZE` (100). The worker deletes browser guest credentials inactive for more than `GUEST_CONNECTION_INACTIVITY_DAYS` (30). After committing, it attempts OAuth revocation once using the original grant's client and plugin. If revocation fails, the provider may require manual revocation.

### New workspace plugins and models

Local Compose leaves `MARKETPLACE_ENABLED=false`. To provision new workspaces from Marketplace, enable it on API and Worker and set `NEW_USER_DEFAULT_PLUGIN_IDS` to a comma-separated list of plugin IDs, for example `langgenius/openai,langgenius/gemini`. The default `MARKETPLACE_API_URL` is `https://marketplace.dify.ai`. The Worker still applies package and signature policy. The 0.6.17 Daemon accepts at most 64 packages per install. API setup and workspace creation enqueue work in the same transaction that creates the workspace. Existing workspaces are unaffected.

`NEW_USER_DEFAULT_MODELS` uses comma-separated `model_type:provider:model` entries. Use a model type only once. Model names may contain additional colons. These settings run after the initial plugin install, including an already-installed response. With no plugin IDs or no matching active releases, no model settings are applied. Explicit defaults may be saved before credentials exist. Without an explicit LLM setting, the Worker initializes the first usable LLM only when a default is still absent.

The Worker pins resolved versions, follows the Daemon task ID and polls every five seconds with up to 60 retries. If a response is lost before the task ID is stored, the Worker looks for an outstanding Marketplace task with the exact pinned set. The Daemon accepts requests separately from PostgreSQL, so duplicate requests after a crash remain possible. Successful jobs leave the queue. Inspect `go_plugin_defaults.failed_at` and `failure` for terminal failures. As in 1.21.1, valid model preferences can be applied even if one of the plugins fails.

### Extract a plugin migration inventory

With the upgraded database and a private writable directory mounted at `/exports`, run `/app/worker extract-plugins --output_file /exports/plugins.jsonl --workers 10`. The release's scan begins on 2023-04-03 at 08:59:24 UTC. Each workspace read uses one consistent database snapshot. The JSONL contains a tenant ID and sorted plugin IDs from model providers, built-in tools, workflow tool nodes and classic Agent tools. This scan never converts apps or installs plugins. Start with a new filename for a fresh inventory. An existing valid inventory is appended to, with local mode 0600 and atomic publication after the entire scan succeeds.

To resolve versions, run `/app/worker extract-unique-identifiers --input_file /exports/plugins.jsonl --output_file /exports/unique_identifiers.json`. Each distinct ID is looked up once. Inspect both `plugins` and `plugin_not_exist`. An unresolved ID can mean a missing plugin, a failed lookup or disabled marketplace access. In offline mode the result lists all IDs as unresolved without contacting the marketplace.

Use `/app/worker install-plugins --input_file /exports/plugins.jsonl --output_file /exports/installed_plugins.jsonl --workers 100` only when ready to change the listed workspaces. This command requires marketplace access. It reads the inventory itself and resolves current versions again. It checks that all workspace IDs exist, requests signed uploads, prepares runtimes in a temporary daemon tenant, and skips plugins already installed in each destination. A repeated inventory is combined by workspace and plugin ID.

The report is one JSON object, even with the historical `.jsonl` suffix. Check both `not_installed` for unavailable manifests and `plugin_install_failed` for daemon failures. A failed run can leave completed installations in place. If interrupted, inspect outstanding daemon tasks and any reported temporary tenant before retrying. Cleanup is attempted on normal termination and cancellation. It cannot run after a process kill or guarantee completion during daemon outages.

For databases that still have bare provider names, preview `/app/worker migrate-data-for-plugin --dry-run`. Stop writers, back up the database and remove `--dry-run` to apply. This expands model and built-in tool IDs including the Google model and Jina tool aliases. It preserves embedding bytes. A legacy dataset's reranker is considered only when its embedding provider also needs conversion. Existing qualified names and external KnowledgeFS datasets are untouched.

A conflicting unique key aborts the current page. Earlier pages stay committed. Invalid names stay in place and produce a nonzero exit on apply. Inspect the reported table and row ID, resolve conflicts and rerun. A dry run counts syntactically convertible rows and does not exercise uniqueness constraints.

### Normalize legacy model types

Preview `/app/worker data-migrate legacy-model-types --output /exports/model-types.jsonl`. Use separate output paths for preview and apply. The file is replaced at startup and records committed groups as the command progresses. Protect the report and back up the database before adding `--apply`. The report excludes encrypted configuration and cannot restore deleted credentials by itself.

Use `--tables` for any of `provider_models`, `tenant_default_models`, `provider_model_settings` and `provider_model_credentials`. The retired load balancing feature is excluded. Use `--model-types` for `llm`, `text-embedding` or `rerank`. Both flags accept repeated or comma-separated values. `--tenant-id-file` takes one UUID per line. An empty file selects no workspaces. Without a file, each table discovers its own workspaces. `--concurrency` controls parallel workspaces.

For each conflicting group, the newest row by update time and then highest ID wins. Merging credentials also changes affected model references in that workspace. A lock timeout skips the group after five seconds. Resolve contention and repeat the migration. A cache deletion failure occurs after the database commit. Invalidate the listed model cache entries before resuming reads. Both cases produce events and a nonzero exit so operators can distinguish partial completion.

### Migrate historical datasource accounts

Run `/app/worker transform-datasource-credentials --environment offline --dry-run` against a backup first. Verify that the workspace keys are available. Review old accounts before applying. Like 1.21.1, this includes disabled bindings and creates team-visible, non-default credentials. Remove obsolete bindings before migration. Pause writers and omit `--dry-run` to apply. Offline mode leaves plugin installation to the operator. Online mode (the prompt default) checks for missing plugins when the marketplace is enabled. A missing package produces a warning and credentials can still migrate.

The command seals Notion tokens and verifies existing Firecrawl and Jina ciphertext before copying it. It keeps historical Jina storage compatible with the plugin's `api_key` input. Old bindings remain intact. The command commits each workspace and provider independently. An invalid key or conflicting name fails that group. Check the first reported workspace, correct the source and rerun. A prior Go migration keeps its credential ID across renames. An exact match from the Python command is also reused. Plugin installations can persist even if a later database write fails.

### Configure system OAuth clients

On the operator terminal run `docker compose exec worker /app/worker setup-system-tool-oauth-client --provider org/plugin/provider`. Use `setup-system-trigger-oauth-client` or `setup-datasource-oauth-client` for the other registries. Supply a single JSON object at the hidden prompt. The compatible `--client-params` flag can expose the value through shell history and process listings. The command does not log the input or the installation key.

Tools and triggers use the API's `SECRET_KEY`. The legacy datasource table stores system credentials as plain JSONB, so restrict access to the database and backups. Trigger and datasource replacements get a new row ID. A changed tool client keeps its ID and marks matching platform grants across all workspaces for reconnection, clearing their live app and session choices in the same transaction. Existing workspace clients are independent.

### Automatic plugin upgrades

Use `docker compose exec worker /app/worker backfill-plugin-auto-upgrade --dry-run` before migrating legacy upgrade strategies. Remove `--dry-run` to apply to workspaces with one to five categories. `--limit` caps the number of candidates in UUID order. `--batch-size` controls progress reporting only. Repeated `--tenant-id` flags select specific workspaces once each and override both the automatic filter and the limit. Use explicit IDs only on legacy policies. Applying them to already split strategies can replace separate category lists with entries from the tool policy.

Pure legacy defaults inherit the workspace's scheduled slot, latest models and fix-only upgrades for other categories. A customized source list is split using the first 256 installations returned by the daemon, as in 1.21.1. Unmatched IDs are reported and omitted. Back up strategies first and check the installation count. A stale policy snapshot, failed daemon request or database failure leaves that workspace unchanged. The command continues with other workspaces and exits nonzero on failures.

With `MARKETPLACE_ENABLED=true` and `ENABLE_CHECK_UPGRADABLE_PLUGIN_TASK=true`, Workers check workspace strategies every 15 minutes. Strategy times are seconds after UTC midnight. The 1.21.1 window begins 30 seconds before the scheduled minute and lasts 900 seconds. Only Marketplace installations in the selected category and include/exclude list qualify. `latest` follows any version change, including a rollback. `fix_only` requires the same numeric major and minor with a different patch number.

The producer fetches one global manifest when work is due. An unavailable manifest cancels the cycle. An empty or partial response allows batch lookups. Redis caches releases and confirmed misses for one hour. PostgreSQL stores the selected strategies in `go_plugin_upgrades`, staggered in groups of 20 across the interval. The shared limit is 20 active checks. Each process also respects its Worker parallelism. A check can start within three hours. It times out after 30 minutes and a lost lease can be reclaimed after 31 minutes. Completed reservations remain until the original three-hour deadline to suppress duplicates.

Workers check package trust before requesting an upgrade. The Daemon owns the asynchronous operation once accepted. A crash after submission can cause another request if the Daemon still lists the old version when the Worker retries. No live Marketplace or Daemon installation is needed for the offline tests.

### Application trace delivery

Console tracing settings select the app's Langfuse or LangSmith OTLP endpoint.
Ordinary chat and workflow batches use the OpenTelemetry SDK with execution
IDs, timings, status and usage. These spans omit raw prompts and outputs.
Chatflow node spans share the same workflow parent across pauses. The Worker
exports the final workflow under a single message root. Moderation, legacy
Agent tools, retrieval, titles and suggested questions can arrive separately.
A caller trace ID takes precedence over the message or workflow record ID.
A confirmed temporary failure queues the serialized OTLP batch for another
attempt. The Worker reads current credentials on every retry. Disabling the
destination or switching providers cancels the pending send. Queued data
expires after 24 hours in Redis. No endpoint or authorization headers are stored.

`OPS_TRACE_EXPORT_MAX_ATTEMPTS` includes the initial send (default 6). The first
retry waits 10 seconds. Delays double up to 10 minutes. Delivery is best effort.
A worker consumes a retry before posting to avoid replaying an uncertain write.
A crash at this point can lose a batch. Lost responses and partial acknowledgments
are never retried automatically.

Native Agent collection is separately enabled by `OPS_AGENT_TRACE_ENABLED=true`.
It uses durable run state and up to `OPS_AGENT_TRACE_MAX_ATTEMPTS` (default 8)
attempts. Keep `ENABLE_APPLICATION_TRACE_RECONCILE_TASK=true` to reconcile
incomplete runs every 30 seconds. Check the saved provider before approving
a manual retry of an uncertain delivery, which could duplicate spans.

### Enterprise application telemetry

With `DEPLOYMENT_EDITION=ENTERPRISE`, opt in on both API and Worker with
`ENTERPRISE_TELEMETRY_ENABLED=true`. The Worker publishes app creation, edits,
deletion, end-user ratings and workflow signals to `ENTERPRISE_OTLP_ENDPOINT` (collector base URL,
`ENTERPRISE_OTLP_PROTOCOL=http` or `grpc`). `ENTERPRISE_OTLP_HEADERS` accepts
comma-separated key=value pairs. `ENTERPRISE_OTLP_API_KEY` overrides Authorization
with a bearer token. The service name defaults to `langgenius/dify` and follows
`APPLICATION_NAME`. `ENTERPRISE_OTEL_SAMPLING_RATE` defaults to 1 and samples
root spans by the low 64 bits of the correlation UUID. As in 1.21.1, explicit
remote parents are marked sampled, so setting the ratio to 0 still permits
child spans. Metrics are independent of sampling. Set `OTEL_SDK_DISABLED=true`
to disable this exporter.
`DISABLE_TELEMETRY` controls Community installation telemetry separately.

Chat, legacy Agent Chat and Chatflow messages emit token counts, durations,
recorded time to first token and structured logs. Enterprise inference requires
the credential policy service (`ENTERPRISE_PLUGIN_MANAGER_API_URL` and
`ENTERPRISE_PLUGIN_MANAGER_API_SECRET_KEY`) by default. A rejected policy
prevents generation and emits no completed-message event. The release setting
`ENTERPRISE_DISABLE_RUNTIME_CREDENTIAL_CHECK=true` opts out of repeated policy
checks during runtime. Published workflows may then use credentials after a policy
change until revalidated. Publish checks and tenant ownership checks still apply.

Finished workflows and single-node drafts emit correlated spans and structured
detail logs. Approval pauses emit no terminal event. The Worker reopens each
record by workspace, application and execution ID, retrying transient read errors
up to ten times. Workflow- and node-level token series overlap. Filter by
`operation_type` before aggregating. Input, output and nonempty error text become
record references unless content is explicitly enabled.

Events enter Redis after the database commit. Delivery is best effort with a
24-hour queue lifetime, one-hour event ID deduplication and periodic OTLP flush.
Message, title generation and legacy dataset retrieval metrics carry workspace
and app IDs. As in 1.21.1, the IDs on tool, moderation and suggested question
metrics are empty. The Worker still verifies ownership using the queued IDs.
Feedback, preset answers and chat content are excluded before queueing unless
`ENTERPRISE_INCLUDE_CONTENT=true`. Enabling content also allows sensitive data in
structured logs. The tool event omits configured plugin parameters in both modes.
Large payloads use the shared `telemetry/` storage prefix. Set an object lifecycle
beyond the queue lifetime to cover abandoned jobs.

### Worker maintenance

The worker accepts the retained 1.21.1 maintenance commands. Run `/app/worker <command> --help` inside its image to inspect parameters, including extra confirmations for destructive work. The [reference inventory](internal/acceptance/reference/README.md) describes how to check the command surface.

`/app/worker upgrade-db` is equivalent to `/app/migrate -mode upgrade` for a stopped 1.21.1 installation. Both use the same PostgreSQL advisory transaction lock. A concurrent caller waits and verifies the resulting migration ledger. An empty database requires the explicit install mode. Follow [the upgrade procedure](#rehearse-an-upgrade-and-rollback) to drain workers and verify the broker, pauses and job ownership separately.

Run one or more Workers against the same PostgreSQL and Redis deployment. Each uses a Redis lease and a schedule marker to coordinate a run. Calendar jobs use `LOG_TZ` (UTC by default). `CELERY_BEAT_SCHEDULER_TIME` sets the step in calendar days starting at day 1 of each month for the following retention jobs.

| Job | Local time | Enabled by default | Retention |
| --- | --- | --- | --- |
| `ENABLE_TRACE_PAYLOAD_SWEEP_TASK` | 03:30 | Yes | Deletes `trace_payloads/YYYY-MM-DD/` dates strictly before the UTC date two days ago. Drain Celery before cutover. The old `ops_trace/` prefix stays untouched. |
| `ENABLE_CLEAN_OAUTH_ACCESS_TOKENS_TASK` | 05:00 | Yes | `OAUTH_ACCESS_TOKEN_RETENTION_DAYS` (30 days) |
| `ENABLE_CLEAN_EMBEDDING_CACHE_TASK` | 02:00 | No | `PLAN_SANDBOX_CLEAN_DAY_SETTING` (30 days) |
| `ENABLE_CLEAN_MESSAGES` | 04:00 | No | `SANDBOX_EXPIRED_RECORDS_RETENTION_DAYS` (30 days) |
| `ENABLE_CLEAN_UNUSED_DATASETS_TASK` | 03:00 | No | See [inactive legacy knowledge](#inactive-legacy-knowledge) |

Go records API key usage during requests, throttled to one write per minute per key. During cutover, start a Worker before the pending 1.21.1 activity markers expire (one hour after each request). By default the Worker drains them on startup and every `API_TOKEN_LAST_USED_UPDATE_INTERVAL` minutes (30). It preserves newer database timestamps and concurrent Redis updates. Set `ENABLE_API_TOKEN_LAST_USED_UPDATE_TASK=false` after cutover to stop scanning Redis.

Deleting a conversation enqueues cleanup in the same transaction. Workers retry outstanding file removals even after an app disappears. The optional recovery scan picks up existing soft deletes every `CONVERSATION_CLEANUP_TASK_INTERVAL` minutes (5 by default) in batches of `CONVERSATION_CLEANUP_BATCH_SIZE` (100). Disabling `ENABLE_CONVERSATION_CLEANUP_TASK` stops recovery scans only. Retired Agent resources use a separate durable queue.

The Worker checks plugin subscriptions every `TRIGGER_PROVIDER_REFRESH_INTERVAL` minutes (1 by default). `TRIGGER_PROVIDER_REFRESH_BATCH_SIZE` sets the page size (200). The credential and subscription lookahead settings default to 3,600 seconds each. OAuth credentials rotate within the lookahead window. Provider subscriptions refresh only after expiry. Set `ENABLE_TRIGGER_PROVIDER_REFRESH_TASK=false` to turn off both checks. Keep `TRIGGER_URL`, `CONSOLE_API_URL`, Plugin Daemon and workspace keys consistent across processes.

### Message and workflow retention

Review backups and the deployment edition before enabling deletion. `ENABLE_CLEAN_MESSAGES` permanently deletes messages and related feedback, chains, thoughts, file references and retrieval results older than the configured cutoff. It keeps conversations and skips live generations, scheduled runs and paused workflows. A locked message is reconsidered on a later run.

In Community and Enterprise the time window applies to all workspaces. In Cloud only Sandbox workspaces outside the billing exemption list are eligible. Messages qualify if there was no previous subscription or more than `SANDBOX_EXPIRED_RECORDS_CLEAN_GRACEFUL_PERIOD` days (21 by default) have elapsed since expiry. Unavailable exemptions stop cleanup. Unknown subscriptions and malformed expiration values never authorize deletion. This is stricter than treating an invalid timestamp as expired.

Set `ENABLE_WORKFLOW_RUN_CLEANUP_TASK=true` to clean ended workflow runs daily at midnight in `LOG_TZ`. This separate job defaults to off. It uses the same cutoff, exemption list and plan checks. Workflow runs qualify at the grace deadline itself. A zero-day period skips the grace check for a verified Sandbox workspace. The job removes node executions, offload references, app and trigger logs, pause records and finished Worker events. It keeps messages, conversations, uploads and underlying stored files. Pending, running and paused jobs remain available.

The Worker fetches `SANDBOX_EXPIRED_RECORDS_CLEAN_BATCH_SIZE` candidates per batch (1,000), with a randomized delay of up to `SANDBOX_EXPIRED_RECORDS_CLEAN_BATCH_MAX_INTERVAL` milliseconds (200) between committed batches. `SANDBOX_EXPIRED_RECORDS_CLEAN_TASK_LOCK_TTL` sets the renewable Redis lease in seconds (90,000). Each batch commits separately. If a later batch fails, earlier commits remain in effect.

### Preview or run retention once

On a migrated deployment the Worker also accepts the 1.21.1 cleanup commands without starting its background loops. Preview first. Both commands use the current deployment edition and billing settings even if periodic cleanup is disabled.

```sh
docker compose exec worker /app/worker clean-workflow-runs --start-from 2025-01-01 --end-before 2025-02-01 --dry-run
docker compose exec worker /app/worker clean-expired-messages --from-days-ago 60 --before-days 30 --dry-run
```

The JSON result reports scanned, eligible and deleted records. For workflow runs it also counts related records. A dry run deletes nothing. Removing `--dry-run` permanently deletes eligible rows in independently committed batches. A live command uses the same Redis lease as its scheduled job and exits if another sweep holds it. A preview may skip records locked by a concurrent job. Use a quiet window when comparing counts.

Both commands accept a UTC range with an inclusive `--start-from` and exclusive `--end-before` (date or `YYYY-MM-DDTHH:MM:SS`). Use only one window specification. Invalid and ambiguous windows are rejected.

- `clean-workflow-runs` defaults to `--before-days 30` (alias `--days`) and `--batch-size 200`. For a bounded relative window supply `--from-days-ago` and `--to-days-ago`. Its grace period comes from the Worker settings.
- `clean-expired-messages` requires an absolute range or `--before-days`, optionally paired with `--from-days-ago`. Its defaults are `--batch-size 1000` and `--graceful-period 21`.

### Workflow log cleanup by workflow ID

**This job also deletes messages and applies to paid workspaces.** Keep `WORKFLOW_LOG_CLEANUP_ENABLED=false` unless you want this cascade. When enabled, the Worker runs daily at 02:00 in `LOG_TZ` with a separate cutoff of `WORKFLOW_LOG_RETENTION_DAYS` (30) and `WORKFLOW_LOG_CLEANUP_BATCH_SIZE` (100). Set `WORKFLOW_LOG_CLEANUP_SPECIFIC_WORKFLOW_IDS` to comma-separated workflow UUIDs. A blank filter selects **all workflows**. Invalid UUIDs and comma-only lists stop Worker startup while this job is enabled.

Like 1.21.1, the job targets ended runs, independently of Sandbox retention. It removes linked messages even if a message was written more recently. It deletes a conversation and its workflow variables only if no messages remain. Each failed batch rolls back. The next batch waits five minutes after the first failure and ten after the second. Three consecutive failures end the sweep. A later sweep can retry failed rows.

Plan these cutoffs together. When midnight retention deletes a run first, the 02:00 job can no longer find it to remove the messages. The independent 04:00 job uses message creation time and its own subscription checks.

### Restore existing indexes and files

Before starting the API and worker on a restored database, transfer the original storage and vector settings into the backend section of [the environment file](.env.example). Include the original `VECTOR_INDEX_NAME_PREFIX`, `KEYWORD_DATA_SOURCE_TYPE`, `VECTOR_STORE` and endpoints for every backend that still has pinned collections. Keep the same object root or bucket prefix that holds the private keys and uploads. For filesystem storage, mount the restored files at `/app/storage` in both services. Mount any referenced CA or server PEM files read-only. The example stack still starts its private Qdrant service and requires a Qdrant key. An external backend must be reachable from both application containers.

Run `docker compose config --quiet` before startup. Confirm access with a known file download and a scoped query against an existing dataset before allowing writes. Only run a vector migration when intentionally switching providers.

### Migrate legacy knowledge vectors

For Elasticsearch 8, configure both Go services with the [Elasticsearch connection settings](#knowledgefs-index-callbacks). Legacy collections use lowercase index names, `page_content`, `vector` and the original node IDs. The `elasticsearch-ja` variant also requires the ICU and Kuromoji analysis plugins. The example Compose file passes these settings to both Go services. Test the old and new record formats against an empty, disposable loopback instance by setting `VDB_TEST_HTTP` and `VDB_TEST_KEY` for the fixture user `elastic`. From `go-api/`, use the pinned API virtual environment to run `python -I -B internal/knowledge/adapter/testdata/interop/run_elasticsearch.py /path/to/pinned/api`. This check writes and deletes three dedicated indexes.

For Milvus 2.6, use the same `MILVUS_URI` and `MILVUS_DATABASE` as the existing cluster. Both services need a `MILVUS_TOKEN` or `MILVUS_USER` and `MILVUS_PASSWORD`. Allow access to REST v2 on the Milvus endpoint. For TLS use `MILVUS_SECURE=true` and mount any custom `MILVUS_SERVER_PEM_PATH` in both services. Set `MILVUS_SERVER_NAME` when the certificate uses a different DNS name. Existing collections retain their schema. New collections use auto-generated integer primary keys, inner product search and optional BM25 controlled by `MILVUS_ENABLE_HYBRID_SEARCH` and `MILVUS_ANALYZER_PARAMS`. Dense-only collections return no text matches. An interrupted replacement may temporarily leave duplicate rows. Replaying the write clears old primary keys after acknowledgement.

For a round trip with the 1.21.1 Python driver, set `VDB_TEST_HTTP` and `VDB_TEST_KEY` to a disposable loopback Milvus endpoint and its token. Run `python -I -B internal/knowledge/adapter/testdata/interop/run_milvus.py /path/to/pinned/api` in the reference environment. The test creates and drops four dedicated collections.

For OpenSearch, set `OPENSEARCH_HOST` to a hostname and `OPENSEARCH_PORT` to its port. Use `OPENSEARCH_SECURE=true` and keep certificate verification enabled. Basic authentication uses `OPENSEARCH_USER` and `OPENSEARCH_PASSWORD`. Set `OPENSEARCH_AUTH_METHOD=aws_managed_iam`, `OPENSEARCH_AWS_REGION` and `OPENSEARCH_AWS_SERVICE` (`es` or `aoss`) to sign requests with the AWS SDK credential chain over verified TLS. Managed endpoints require separate live acceptance. Serverless generates record IDs and controls refresh timing. Allow writes to become visible before verification.

The OpenSearch 2.19 fixture uses the original random document IDs and confirms that updates keep those IDs. Run `python -I -B internal/knowledge/adapter/testdata/interop/run_opensearch.py /path/to/pinned/api` in the reference environment with `VDB_TEST_HTTP` set to an empty disposable loopback server and `VDB_TEST_KEY` set for the local test user `testing`. It creates and drops three indexes.

For Chroma 0.5.20, set `CHROMA_HOST`, `CHROMA_PORT`, `CHROMA_TENANT` and `CHROMA_DATABASE`. The release uses HTTP on a private network. Supply the original `CHROMA_AUTH_PROVIDER` and `CHROMA_AUTH_CREDENTIALS` for token or basic authentication. The adapter uses the v2 API and preserves lowercase collection names, metadata and the original semantic score (one minus distance). It does not offer full-text search.

Use the 1.21.1 Compose image for the Chroma reference server. Set `VDB_TEST_HTTP` to its disposable loopback endpoint and `VDB_TEST_KEY` to its token. Run `python -I -B internal/knowledge/adapter/testdata/interop/run_chroma.py /path/to/pinned/api` in the reference environment. This check creates and drops three collections.

For Alibaba Cloud RDS MySQL Vector, use `VECTOR_STORE=alibabacloud_mysql` and set the `ALIBABACLOUD_MYSQL_` host, port, user, password and database settings in [.env.example](.env.example). Use a private endpoint. For verified TLS mount the provider CA in each container and set `ALIBABACLOUD_MYSQL_CA_FILE`. Keep the UTF-8 connection charset (default `utf8mb4`), distance function (`cosine` or `euclidean`) and HNSW M consistent with the original service. The database must support the vector functions, functional indexes and ngram parser.

With `VDB_TEST_HTTP=http://127.0.0.1:3306`, `VDB_TEST_USER` and `VDB_TEST_KEY` for a disposable database server, run `python -I -B internal/knowledge/adapter/testdata/interop/run_alibabacloud_mysql.py /path/to/1.21.1/api`. This creates and drops a separate test database. The local MariaDB 11.8.5 fixture uses the original vector DDL with a generated column and the local full-text parser for the two secondary indexes. MySQL 8.0.44 separately exercised the functional and ngram indexes with a non-vector table. These checks leave the combined configuration on managed RDS unverified.

For OceanBase or SeekDB use `VECTOR_STORE=oceanbase` or `seekdb` and set `OCEANBASE_VECTOR_HOST`, `OCEANBASE_VECTOR_PORT`, `OCEANBASE_VECTOR_DATABASE`, `OCEANBASE_VECTOR_USER` and `OCEANBASE_VECTOR_PASSWORD` on a private network. Both entry points persist `oceanbase` and a lowercase collection name. Create a MySQL-mode database first. Provision vector memory on servers that require it. Go leaves cluster-wide memory settings to the operator. Match `OCEANBASE_VECTOR_METRIC_TYPE` to the existing HNSW index. The default is `l2`. The `cosine` and `inner_product` modes also preserve 1.21.1 scoring. In particular, the old driver negates `inner_product`, so the default zero threshold excludes positive raw inner products. Set `OCEANBASE_ENABLE_HYBRID_SEARCH=true` on compatible versions (4.3.5.1 or newer) to add full-text search. The default parser is `ik`. See [.env.example](.env.example) for batching, pooling and HNSW options.

To repeat the OceanBase interoperability check, set `VDB_TEST_HTTP=http://127.0.0.1:2881`, `VDB_TEST_USER` and `VDB_TEST_KEY` for a disposable tenant. Run `python -I -B internal/knowledge/adapter/testdata/interop/run_oceanbase.py /path/to/1.21.1/api` in the reference environment. The reference driver may configure vector memory on an unconfigured server. The test creates and drops a temporary database.

For TiDB Vector (`tidb_vector`), supply `TIDB_VECTOR_HOST`, `TIDB_VECTOR_PORT`, `TIDB_VECTOR_USER`, `TIDB_VECTOR_PASSWORD` and `TIDB_VECTOR_DATABASE`. Use a server with TiFlash for the cosine HNSW index. TLS verifies the server name and chain. For a private CA, mount its PEM bundle into the API and Worker containers and set `TIDB_VECTOR_CA_FILE` to the mounted path. Check TiFlash replica availability before measuring search latency.

Leave `TIDB_VECTOR_ENABLE_FULLTEXT_SEARCH=false` unless the target supports [TiDB full-text indexes](https://docs.pingcap.com/ai/vector-search-full-text-search-sql/). The Go adapter uses the [documented query-first argument order](https://docs.pingcap.com/ai/full-text-search-functions-tidb/) for `FTS_MATCH_WORD`. The 1.21.1 client passed the column first. Tests cover the full-text SQL with a mock. The live TiDB 8.5.4 check covers semantic retrieval, TiFlash index selection and migration. To repeat it, set `VDB_TEST_HTTP=http://127.0.0.1:4000` to identify the disposable cluster's TCP listener, set `VDB_TEST_USER`, `VDB_TEST_KEY` and `SSL_CERT_FILE` to the test credentials and PEM root, then run `python -I -B internal/knowledge/adapter/testdata/interop/run_tidb_vector.py /path/to/1.21.1/api` in the reference environment. Use a certificate valid for the loopback IP.

For MatrixOne, set the original `MATRIXONE_HOST`, `MATRIXONE_PORT`, `MATRIXONE_DATABASE`, `MATRIXONE_USER` and `MATRIXONE_PASSWORD`. Replace the image defaults and restrict access to a private network. A fresh deployment needs database and table creation permissions. The pinned `mo-vector` client uses L2 regardless of `MATRIXONE_METRIC`. Keep the original `vecf64`, IVFFlat and boolean full-text indexes. To check the Python and Go drivers, set `VDB_TEST_HTTP` to the disposable server's loopback address (`http://127.0.0.1:6001` identifies the TCP port), set `VDB_TEST_KEY` to the test `dump` user's password and run `python -I -B internal/knowledge/adapter/testdata/interop/run_matrixone.py /path/to/1.21.1/api`. It creates and removes a random test database. The reference Compose tag `matrixorigin/matrixone:2.1.1` reported `8.0.30-MatrixOne-v2.1.0` during this check.

For Lindorm Search set `VECTOR_STORE=lindorm`, `LINDORM_URL`, `LINDORM_USERNAME`, `LINDORM_PASSWORD` and `LINDORM_QUERY_TIMEOUT` in seconds. Defaults for new datasets are `LINDORM_USING_UGC=true`, `LINDORM_INDEX_TYPE=hnsw` and `LINDORM_DISTANCE_TYPE=l2`. The driver also supports `flat`, `cosinesimil` and `innerproduct`. Retain the former settings when reopening a dedicated index without stored method metadata.

The original collection prefix is preserved. Shared layouts select `ugc_index_<dimension>_<method>_<distance>` and use the lowercased prefix as the routing value. Stored settings take precedence over current defaults. Pending cleanup retains the previous layout. Migration infers the dimension from the first embedding. An empty dataset needs one embedding request to publish a valid route. Dry runs skip it.

For an empty disposable Lindorm endpoint set `VDB_TEST_HTTP` to the loopback tunnel, supply `VDB_TEST_USER` and `VDB_TEST_KEY`, and run `python -I -B internal/knowledge/adapter/testdata/interop/run_lindorm.py /path/to/1.21.1/api` with the default HNSW and L2 settings. The script creates and drops both layouts. Local tests using translated OpenSearch requests check routing and document ownership. Check native `lvector` search, routing and prefilters on the managed engine before deployment.

For Huawei Cloud CSS set `VECTOR_STORE=huawei_cloud` and `HUAWEI_CLOUD_HOSTS` to a comma-separated list of node URLs for one cluster. Use the same scheme and path for every node. Supply `HUAWEI_CLOUD_USER` and `HUAWEI_CLOUD_PASSWORD` together for authentication. HTTPS checks the server certificate. Mount the private CA bundle into the API and Worker containers and set `HUAWEI_CLOUD_CA_CERTS` to its in-container path if needed. Existing deployments that disabled certificate checks must establish trust before cutover.

Use a CSS version supporting [filtered vector search](https://support.huaweicloud.com/intl/zh-cn/usermanual-css/css_01_0123.html) with a cosine GRAPH index. For a disposable CSS cluster on a loopback tunnel set `VDB_TEST_CSS=true`, `VDB_TEST_HTTP`, `VDB_TEST_USER` and `VDB_TEST_KEY`. Run `python -I -B internal/knowledge/adapter/testdata/interop/run_elasticsearch.py /path/to/1.21.1/api`. Local Elasticsearch tests with translated vector operations check row layout and migration. Validate native CSS mapping creation and filtered queries separately.

For Couchbase set `VECTOR_STORE=couchbase`, `COUCHBASE_CONNECTION_STRING`, `COUCHBASE_USER` and `COUCHBASE_PASSWORD`. Create `COUCHBASE_BUCKET_NAME` (default `Embeddings`) and `COUCHBASE_SCOPE_NAME` (default `_default`) in advance. Use a persistent bucket with KV range scans and scoped vector search with prefilters. The account needs collection and search index management plus KV read/write and search permissions. Use `couchbases://` outside trusted test networks.

The driver reuses the case-sensitive collection and its `_search` index. New indexes target only the named collection. The 1.21.1 default mapping can include a second scope and break creation outside `_default`. Search verifies exact dataset and document IDs against KV. Newly written hits can take time to appear. Migration verification scans stored rows directly and uses document versions for deletion. Retry after concurrent edits.

For an isolated Couchbase 7.6.8 test, supply `VDB_TEST_COUCHBASE=couchbase://<private-ip>`, `VDB_TEST_USER`, `VDB_TEST_KEY` and `VDB_TEST_BUCKET`. Run `python -I -B internal/knowledge/adapter/testdata/interop/run_couchbase.py /path/to/1.21.1/api`. Reserve the bucket for the test. It creates and drops `LegacyCollection`, `NewCollection`, `RebuiltCollection` and their search indexes in the default scope.

For ClickZetta set `VECTOR_STORE=clickzetta`, `CLICKZETTA_USERNAME`, `CLICKZETTA_PASSWORD`, `CLICKZETTA_INSTANCE` and the same service, workspace, virtual cluster and schema as the legacy index. Empty values for `CLICKZETTA_SERVICE`, `CLICKZETTA_WORKSPACE`, `CLICKZETTA_VCLUSTER` and `CLICKZETTA_SCHEMA` use `api.clickzetta.com`, `default`, `default_ap` and `public` for vector storage. An installation using the example `quick_start` workspace and `dify` schema should supply those values explicitly. Set `CLICKZETTA_VOLUME_*` separately if the file store uses different credentials.

Grant read access, [MERGE](https://doc.clickzetta.com/documents/SQL_Upsert_Guide) and delete permissions plus table and index creation for new collections. `CLICKZETTA_BATCH_SIZE` defaults to 100. Keep `CLICKZETTA_VECTOR_DISTANCE_FUNCTION` consistent with the vector index (`cosine_distance` or `l2_distance`). Setting `CLICKZETTA_ENABLE_INVERTED_INDEX=false` explicitly selects the legacy LIKE fallback. The original factory's boolean default could mask this setting. Check the analyzer type and mode when creating new text indexes.

Run `python -I -B internal/knowledge/adapter/testdata/interop/run_clickzetta.py /path/to/1.21.1/api` in the reference environment. The local service exercises both SDKs using Arrow and SQLite with translated SQL. Verify index creation, MERGE support and search behavior against a disposable hosted table before moving traffic.

For MyScale set `VECTOR_STORE=myscale`, `MYSCALE_HOST`, `MYSCALE_PORT`, `MYSCALE_USER`, `MYSCALE_PASSWORD`, `MYSCALE_DATABASE` and optional `MYSCALE_FTS_PARAMS`. Ports 443 and 8443 use HTTPS. Restrict the default HTTP port to a trusted network. Grant the account read access to the table list, writes and synchronous `ALTER TABLE ... DELETE` mutations. The driver retains MergeTree tables and adds a private `_dify_write` revision to new metadata. It inserts before deleting observed revisions. Serialize writers for the same node and retry interrupted writes before switching datasets.

To exercise a disposable MyScale server, set `VDB_TEST_HTTP` to its loopback HTTP endpoint and provide `VDB_TEST_USER` and `VDB_TEST_KEY`. Run `python -I -B internal/knowledge/adapter/testdata/interop/run_myscale.py /path/to/1.21.1/api`. The test creates and drops a random database. Plain ClickHouse can verify storage with a test translator but cannot validate the native vector and text indexes, `distance` or `TextSearch`.

For InterSystems IRIS set `VECTOR_STORE=iris`, `IRIS_HOST`, `IRIS_SUPER_SERVER_PORT`, `IRIS_USER`, `IRIS_PASSWORD`, `IRIS_DATABASE` (namespace) and `IRIS_SCHEMA`. Use a private connection to SuperServer. Set the pool bounds with `IRIS_MIN_CONNECTION` and `IRIS_MAX_CONNECTION`. Keep `IRIS_TEXT_INDEX` and `IRIS_TEXT_INDEX_LANGUAGE` consistent with existing indexes. Tables preserve double vectors, cosine HNSW, iFind Rank or its 0.5 fallback, and the unindexed literal text option. Go checks dataset and document metadata before counting hits, including vector hits. Stop concurrent writers while migrating.

Run `internal/knowledge/adapter/testdata/interop/run_iris.py` with the same reference environment and API argument as the Oracle check below. Use `VDB_TEST_HTTP=http://127.0.0.1:1972` and `VDB_TEST_KEY` for the disposable _SYSTEM account in USER. The local run used IRIS Community 2026.1. The old 2025.3 image reported an expired Community license. On 2026.1 the Python driver's document-filtered text query refers to an unavailable JSON_VALUE function. Its metadata LIKE deletion can leave CLOB rows in place. Use ID deletion if rolling back. The test separately checks Python reads, Go filters, transactional rollback, multi-page search and ID deletion.

For Oracle set `VECTOR_STORE=oracle`, `ORACLE_USER`, `ORACLE_PASSWORD` and `ORACLE_DSN` (host:port/service or an Oracle Net descriptor). Provision an Oracle schema with VECTOR support and a `world_lexer` Oracle Text preference of type `WORLD_LEXER`. Existing `embedding_<class_prefix>` tables and manual CONTEXT indexes are reused. Writes serialize per table and synchronize the text index after commit. The text query model is bundled and needs no Python or NLTK at runtime. For Autonomous Database mount the wallet read-only on the API and worker. Set `ORACLE_IS_AUTONOMOUS=true`, the service alias, `ORACLE_CONFIG_DIR` for tnsnames.ora, `ORACLE_WALLET_LOCATION` and `ORACLE_WALLET_PASSWORD`. Use TCPS with certificate verification.

To check a disposable Oracle Free schema, run `internal/knowledge/adapter/testdata/interop/run_oracle.py` in the reference Python environment with the API directory as its argument, NLTK punkt_tab and stopwords installed, `VDB_TEST_HTTP=http://127.0.0.1:1521` for the SQL listener, and `VDB_TEST_KEY` for the dify account in FREEPDB1. This exercises 1.21.1 and Go reads, writes, rollback and migration. The local checks cover Oracle 26ai Free and alias parsing. Autonomous Database wallet login requires a separate check against the deployment.

For Tencent Cloud VectorDB set `VECTOR_STORE=tencent`, `TENCENT_VECTOR_DB_URL` (gRPC endpoint), `TENCENT_VECTOR_DB_USERNAME`, `TENCENT_VECTOR_DB_API_KEY`, and `TENCENT_VECTOR_DB_DATABASE`. HTTPS uses verified TLS. Keep the 1.21.1 RPC resource paths and lowercase collections. String metadata uses the old inverted score. JSON metadata uses the returned score directly. Pause concurrent writers before migration. It checks strong reads and row counts before pruning.

For optional hybrid search run `./deploy/tencent-text/prepare.sh` **before startup**, or pass it an existing pinned `tcvdb_text/data` directory for an offline install. Enable `TENCENT_VECTOR_DB_ENABLE_HYBRID_SEARCH=true` and restart API and Worker. Compose mounts the verified data read-only. When running binaries outside the module directory, set `TENCENT_VECTOR_DB_MODEL_DIR` to that folder. Existing collections without `sparse_vector` stay dense. The default dense setup requires no model files.

Run `"$REFERENCE_API/.venv/bin/python" -I -B internal/knowledge/adapter/testdata/interop/run_tencent.py "$REFERENCE_API"` for RPC compatibility with the pinned 1.21.1 Python driver. This verifies the wire schema, sparse weights, JSON and legacy metadata, reranking inputs, dimension checks and ownership against a loopback service. Validate availability, recall, quotas and fallback behavior on your own service before deployment.

For VikingDB v1 set `VECTOR_STORE=vikingdb`, `VIKINGDB_ACCESS_KEY`, `VIKINGDB_SECRET_KEY`, `VIKINGDB_HOST` (authority only), `VIKINGDB_REGION` and `VIKINGDB_SCHEME`. Set HTTPS for public endpoints. Retain the lowercase collection, `_idx` index, stringified metadata and dataset `group_id`. Keep GET bodies intact in proxies. The checks use [collection reads](https://docs.volcengine.com/docs/vector-database-vikingdb/fetch-data-collection?lang=zh) in batches of 100 and [v1 search exclusions](https://docs.volcengine.com/docs/vector-database-vikingdb/scalar-sort-retrieval?lang=zh) to check index visibility before deleting stale IDs. Pause other writers and wait for indexing. If the provider rejects a large exclusion list, migration fails before cleanup. Vector search continues past filtered candidates. The original driver has no full-text search.

Run `"$REFERENCE_API/.venv/bin/python" -I -B internal/knowledge/adapter/testdata/interop/run_vikingdb.py "$REFERENCE_API"`. The pinned driver passes strings to an SDK requiring enums on index creation. The fixture reproduces the failure, supplies the intended HNSW, L2 and float enums, then verifies both clients against the same local service with the Python signature verifier. Check the actual service's partition routing, key limits and scoring separately.

For Baidu Mochow set `VECTOR_STORE=baidu` and the `BAIDU_VECTOR_DB_` endpoint, account, API key and database. Keep the lowercase collection names. The defaults create one hash partition, three replicas, IP HNSW, a JSON filter index and the case-sensitive BM25 index. Tune the analyzer, parser, automatic build policy and timeouts with the matching settings in `.env.example`. Use HTTPS outside a trusted private network. The migration and overwrite checks require strong reads and paginated [Mochow Select](https://cloud.baidu.com/doc/VDB/s/6mtil6u7h?tab=guide). Quiesce concurrent writers during migration. The ownership check and upsert are separate requests.

Run `"$REFERENCE_API/.venv/bin/python" -I -B internal/knowledge/adapter/testdata/interop/run_baidu.py "$REFERENCE_API"` to compare the 1.21.1 pymochow schema, read existing rows, rebuild and query the same data via the local v1 protocol fixture. Check index readiness, ANN recall and real BM25 tokenization on a disposable provider instance.

For Alibaba Cloud TableStore set `VECTOR_STORE=tablestore`, `TABLESTORE_ENDPOINT` (HTTPS), `TABLESTORE_INSTANCE_NAME`, `TABLESTORE_ACCESS_KEY_ID` and `TABLESTORE_ACCESS_KEY_SECRET`. Keep the case-sensitive collection table and its `_idx` search index. Grant table and index discovery, creation, schema inspection, row reads, conditional writes/deletes, range scans and search. Queries filter `metadata_tags` by dataset and document. Enable `TABLESTORE_NORMALIZE_FULLTEXT_BM25_SCORE=true` for the legacy exponential score and strict threshold. Migration checks the full primary key range before pruning. The search index can still lag behind the table.

Run `"$REFERENCE_API/.venv/bin/python" -I -B internal/knowledge/adapter/testdata/interop/run_tablestore.py "$REFERENCE_API"` against the pinned 1.21.1 checkout. This loopback test exercises both SDKs, the protobuf and PlainBuffer layout, filtered queries, paging, cross-dataset writes and partial responses. Verify permissions, search index readiness and scoring on a disposable provider instance before rollout.

For Upstash, retain `UPSTASH_VECTOR_URL` and `UPSTASH_VECTOR_TOKEN` for the existing index. Use an HTTPS REST URL and a token with read and write access. The legacy driver used one default namespace across datasets. The adapter scopes requests to dataset metadata, preserves the existing vector scores and has no native text scorer. Writes use stable point IDs and [filtered deletion](https://upstash.com/docs/vector/api/endpoints/delete) for legacy aliases. Migrations [page through the namespace](https://upstash.com/docs/vector/api/endpoints/range) and verify all target IDs before removing stale rows. A scan can take time on a shared index. To check both drivers offline, use the pinned Python environment to run `python -I -B internal/knowledge/adapter/testdata/interop/run_upstash.py /path/to/1.21.1/api`. This runs a local REST fixture and does not test hosted credentials or indexing delay.

For AnalyticDB OpenAPI set `VECTOR_STORE=analyticdb`, leave `ANALYTICDB_HOST` empty and supply `ANALYTICDB_REGION_ID`, `ANALYTICDB_INSTANCE_ID`, `ANALYTICDB_KEY_ID`, `ANALYTICDB_KEY_SECRET`, `ANALYTICDB_ACCOUNT`, `ANALYTICDB_PASSWORD`, `ANALYTICDB_NAMESPACE` and `ANALYTICDB_NAMESPACE_PASSWORD`. The driver looks up existing physical IDs before writing, preserves the first ID per node and checks ordered pages before removing stale rows. New collections require vector database and namespace setup permissions. Run `python -I -B internal/knowledge/adapter/testdata/interop/run_analyticdb_cloud.py /path/to/1.21.1/api` in the reference environment for a loopback test of both SDKs. Check permissions, filters and paging on a disposable managed collection before switching production.

For AnalyticDB for PostgreSQL use `VECTOR_STORE=analyticdb` and set `ANALYTICDB_HOST`, `ANALYTICDB_PORT`, `ANALYTICDB_ACCOUNT`, `ANALYTICDB_PASSWORD` and `ANALYTICDB_NAMESPACE` for the SQL driver. Provide a private endpoint with the original `knowledgebase` database and schema, or grant creation privileges. New installations need zhparser, the distributed table syntax and ANN support. Existing collections keep their physical row IDs. The logical node key is `ref_doc_id`. The SQL migration checks distinct node IDs as well as the row count before pruning.

Run `python -I -B internal/knowledge/adapter/testdata/interop/run_analyticdb_sql.py /path/to/1.21.1/api` with an empty disposable PostgreSQL instance, `VDB_TEST_HTTP` set to its loopback TCP address and `VDB_TEST_USER` and `VDB_TEST_KEY` for its administrator. The test creates and drops a new `knowledgebase` database and refuses to reuse one. It runs the 1.21.1 SQL adapter, substitutes pgvector for array distance and a simple text search configuration for zhparser. Managed ANN and segmentation remain unverified.

For Hologres set `VECTOR_STORE=hologres`, `HOLOGRES_HOST`, `HOLOGRES_PORT`, `HOLOGRES_DATABASE`, `HOLOGRES_ACCESS_KEY_ID`, `HOLOGRES_ACCESS_KEY_SECRET` and `HOLOGRES_SCHEMA` for a trusted PostgreSQL-compatible endpoint. Keep the [HGraph distance and build parameters](https://www.alibabacloud.com/help/en/hologres/user-guide/hgraph-index-usage-guide) and [tokenizer](https://www.alibabacloud.com/help/en/hologres/user-guide/full-text-search/) consistent with the original collection. Setup uses a [separate DDL transaction](https://www.alibabacloud.com/help/en/hologres/developer-reference/sql-transaction-capabilities). Writes use batches of 100. Earlier successful writes can remain after a failed batch. Retrying the same IDs is safe. Go orders results before limiting them and projects the numeric `TEXT_SEARCH` score. The 0.4.2 SDK's all-columns projection left the embedding in the position that Dify read as the score.

To check against the 1.21.1 SDK set `VDB_TEST_HTTP` to the loopback TCP listener and provide `VDB_TEST_USER`, `VDB_TEST_KEY` and `VDB_TEST_DATABASE`. Run `python -I -B internal/knowledge/adapter/testdata/interop/run_hologres.py /path/to/1.21.1/api --postgres` in the reference environment on an empty disposable PostgreSQL instance with pgvector available for installation. This fixture exercises actual SDK writes and Go retrieval and migration, uses PostgreSQL text ranking and captures the vendor index SQL. Omit `--postgres` to test an isolated Hologres instance with schema creation privileges. Managed index creation and tokenization remain unverified.

For `opengauss` or `vastbase`, set the corresponding `OPENGAUSS_` or `VASTBASE_` host, port, database, user, password and pool limits. Use a private PostgreSQL-compatible endpoint with the vendor's vector types. The Go adapters use the original `embedding_` tables. Replacements delete only matching IDs in the current dataset and insert in one transaction. Document restrictions apply before the search limit. openGauss uses cosine HNSW through 2,000 dimensions. Enable `OPENGAUSS_ENABLE_PQ` only with a working PQ library. The 7.0.0-RC1 lite image supported HNSW and text search. When its missing PQ library blocked index creation, the replacement rolled back. Vastbase uses `floatvector`, graph indexes through 16,384 dimensions and the native full-text index with BM25. Its SQL and index naming have contract tests. Live Vastbase execution remains unverified.

To repeat the cross-driver check, set `VDB_TEST_DRIVER` to the backend, `VDB_TEST_HTTP` to the loopback TCP listener (for example `http://127.0.0.1:6600`), `VDB_TEST_USER`, `VDB_TEST_KEY` and `VDB_TEST_ADMIN_DB` (default `dify`). Run `python -I -B internal/knowledge/adapter/testdata/interop/run_gauss.py /path/to/1.21.1/api` in the reference environment. Use a disposable instance that allows the test account to create and drop its own test database.

The `pgvecto-rs` and `relyt` adapters use the `vectors` extension. Supply the original host, port, database, user and password with the `PGVECTO_RS_` or `RELYT_` prefix. Each backend keeps its original table names and distance operator. Updates preserve independent physical row IDs. To exercise the two layouts, use a disposable PostgreSQL 16 database with `vectors` 0.3.0, set `VDB_TEST_HTTP` to `http://127.0.0.1:<postgres-port>` (only the host and port are used), `VDB_TEST_DATABASE` to the test database and `VDB_TEST_KEY` to its postgres password. Run `python -I -B internal/knowledge/adapter/testdata/interop/run_pgvecto_rs.py /path/to/pinned/api` in the reference environment. The fixture creates and drops three tables per layout. The local Relyt exercise checks SQL and record compatibility. Managed Relyt still needs live acceptance.

Choose the target via `VECTOR_STORE` (`qdrant`, `weaviate`, `pgvector`, `pgvecto-rs`, `relyt`, `opengauss`, `vastbase`, `hologres`, `analyticdb`, `milvus`, `opensearch`, `chroma`, `upstash`, `tablestore`, `baidu`, `vikingdb`, `tencent`, `iris`, `oracle`, `clickzetta`, `couchbase`, `huawei_cloud`, `lindorm`, `myscale`, `matrixone`, `tidb_vector`, `oceanbase`, `seekdb`, `alibabacloud_mysql`, `elasticsearch` or `elasticsearch-ja`). Configure the target, the Plugin Daemon and the original embedding providers. Run `/app/worker vdb-migrate --scope knowledge --dry-run` to inspect the high-quality datasets and validate source IDs without model calls or index writes. It does not test target credentials or vector dimensions. The default `--scope all` covers the same retained data. The removed annotation feature is out of scope.

Pause indexing and source edits, drain outstanding knowledge jobs and back up the database and target collections. Removing `--dry-run` starts migration and can incur model charges. The command skips datasets already pinned to that backend. It uses the Qdrant collection binding when present, otherwise the configured vector prefix and dataset ID. It embeds enabled, completed segments of active completed documents and the child chunks of hierarchical documents with an applicable parent rule.

The worker writes in pages of 256 and defers stale-point cleanup until it has rechecked the source and verified the target IDs. Cleanup is dataset-scoped, including when the correct set is empty. A final check under the dataset lock precedes the `index_struct` change. It leaves the old backend in place. The command continues to other datasets on individual errors and exits nonzero if any failed. Target writes and model charges cannot be rolled back. For an unpinned dataset the environment may already point readers at the target. Keep traffic paused until verification. Resolve the reported stage and rerun to finish incomplete migrations.

### Add Qdrant payload indexes

Run `/app/worker add-qdrant-index` to create a keyword index for `metadata.doc_id` on each collection in `dataset_collection_bindings`. Override the field with `--field metadata.document_id`. The worker uses the configured HTTP(S) `QDRANT_URL`, `QDRANT_API_KEY` and `QDRANT_CLIENT_TIMEOUT`. Embedded local paths and gRPC-only deployments are unsupported. It waits for completion, skips missing collections without provisioning them and reports other failures with a nonzero exit after processing the remaining bindings.

### Recover legacy metadata definitions

Run `/app/worker old-metadata-migration` on the upgraded database if historical documents have JSON metadata without field definitions or bindings. This scans all workspaces. It adds missing custom fields as strings and links each to the source documents. Existing types and document JSON stay unchanged. The newest document containing a key supplies the field creator, with the document ID breaking timestamp ties. Each binding retains the document creator.

The command locks one dataset at a time, commits fields and bindings together, and can be rerun. It ignores the five built-in fields and documents outside the owning workspace. Use a maintenance window for large datasets. A malformed non-object value or an overlong key stops the run at the affected dataset.

### Inactive legacy knowledge

`ENABLE_CLEAN_UNUSED_DATASETS_TASK` defaults to false. When enabled, the Worker checks at 03:00 on the configured retention days. Check the two settings before enabling this job. The 1.21.1 code applies them in the following order.

1. `PLAN_SANDBOX_CLEAN_DAY_SETTING` applies to **all** workspaces. The default 30-day pass records newly disabled, unarchived documents for notification.
2. `PLAN_PRO_CLEAN_DAY_SETTING` applies to Sandbox and non-Cloud workspaces. The default 7-day pass adds no notification records. A failed Cloud plan lookup skips that workspace for this pass.

Eligibility requires an older dataset with older active, completed documents, no newer such documents and no newer query. The Worker rechecks the conditions under a dataset lock and skips outstanding indexing work. Disabling retains documents, segments and uploads. Index cleanup runs through retryable jobs for the affected nodes, so a shared vector collection stays available to other datasets. Re-enabling a document schedules index publication again.

Set `ENABLE_MAIL_CLEAN_DOCUMENT_NOTIFY_TASK=true` to send a weekly digest on Monday at 10:00 in `LOG_TZ` (UTC by default). The job is off by default and requires a mail transport. It sends one localized digest to each active Cloud Team or Professional owner. Sandbox and non-Cloud records are marked handled without mail. Failed deliveries, missing owners and failed subscription checks remain pending for the next run. The Worker acknowledges only the records it read. A crash after sending and before acknowledgement may cause a duplicate.

### Dataset queue alerts

Set `ENABLE_DATASETS_QUEUE_MONITOR=true` to check the Go dataset queue every `QUEUE_MONITOR_INTERVAL` minutes (30 by default). A warning is logged when the count reaches `QUEUE_MONITOR_THRESHOLD` (200). This counts due, unfinished PostgreSQL jobs, including expired leases. Delayed retries and live leases are excluded. Pending Celery deliveries must be drained before cutover.

To receive alerts, configure `MAIL_TYPE`, `MAIL_DEFAULT_SEND_FROM`, the matching SMTP, Resend or SendGrid settings, and a comma-separated `QUEUE_MONITOR_ALERT_EMAILS` list. The local Compose stack has no mail provider by default.

### Community installation events

The local Compose stack and acceptance tests disable outbound installation telemetry. Standalone processes use the 1.21.1 defaults. Set `DISABLE_TELEMETRY=true`, `DO_NOT_TRACK=true`, `CI=true` or an empty `TELEMETRY_ENDPOINT` on both API and Worker to opt out. This setting is independent of OpenTelemetry tracing.

When enabled in Community, setup posts the instance ID, installation time and version, edition, platform, deployment type, schema version and send time. The Worker checks every `TELEMETRY_HEARTBEAT_INTERVAL_MINUTES` (30 by default) and reports once per UTC day. It retries a missing install receipt before the next heartbeat. The primary endpoint is `https://otel.dify.ai/v1/events`. Network errors can fall back to `https://otel.dify.cn/v1/events`. Set `TELEMETRY_FALLBACK_ENDPOINT` to an empty string to disable fallback. `TELEMETRY_TIMEOUT_SECONDS` defaults to 3 per request.

### Choose the credential key provider

The default `KEY_PROVIDER_TYPE=local` uses the shared private storage described above. For an Azure-backed deployment, use `KEY_PROVIDER_TYPE=azure-keyvault`, an HTTPS `AZURE_KEYVAULT_VAULT_URL` and the same workload identity configuration on API, Worker and maintenance processes. The Go SDK uses DefaultAzureCredential. Supply the identity separately from Compose settings. The local example provisions no Azure resources by default.

The configured identity needs access to the deployment and workspace keys, including version listing, wrap and unwrap operations. Provisioning needs creation access. Set `AZURE_KEYVAULT_KEY_SIZE` to 2048, 3072 or 4096. Optional `AZURE_KEYVAULT_ROTATION_INTERVAL_DAYS` (at least 7) requires rotation policy update access. The API records the version used to wrap each credential. Keep historical versions available. Changing providers does not migrate existing ciphertext. The Go tests use the Azure SDK's simulated transport. The wire format was also checked with the 1.21.1 Python versioned test client. A live vault still needs deployment-specific validation.

### Initialize a migrated deployment key

Run `docker compose exec worker /app/worker provision-deployment-credential-key` after migration. It requires one installation row with a stable UUID and the original storage namespace. A fresh installation creates its key during setup. For Azure the command verifies the logical deployment key and its active version, and creates it only if both the reference and key are missing. For local RSA the command checks the private file. Repeating this command verifies an existing key or recovers its public reference if a previous attempt stopped after writing the private file. It creates a key only when both the reference and the file are absent.

If an existing reference has no matching private key, initialization fails. Restore the matching file from backup before retrying. The command does not rotate workspace keys or print the installation reference.

### Reset self-hosted workspace keys

**This is destructive and installation-wide.** Use `docker compose exec worker /app/worker reset-encrypt-key-pair --dry-run` to count workspaces. Before proceeding, stop all writers and back up PostgreSQL and the key store together. Run a one-off Worker with the same storage and settings. The command asks for confirmation unless given `--yes`. Cloud and unknown editions are rejected.

As in 1.21.1, a reset rotates each tenant key and removes custom `providers`, `provider_models`, and built-in, API and MCP tool provider records. It preserves system providers, the deployment key, apps and their API tokens. Separate credential rows and workflow secrets are not re-encrypted. Old local ciphertext can become unreadable. Re-enter credentials and verify the affected workflows before resuming traffic.

Local and S3 storage stage replacements before committing the new public keys. If interrupted, keep writers stopped. Run the same command with `--recover-only` to finish committed local key publication and verify matching files without another purge. A failure before the database commit leaves the existing keys in place. Azure rotates by creating versions in the vault. Previous versions remain available and a SQL rollback cannot undo an external version creation.

### Maintain application records

After backing up the database and stopping writers, use `docker compose exec worker /app/worker convert-to-agent-apps` only for legacy Agent Assistant data. It changes matching `chat` apps and all their conversations to `agent-chat`, including deleted history. The command uses 1.21.1's serialized config patterns and requires that the config belongs to that app. Each batch of up to 1,000 apps commits atomically. A rerun skips already converted apps.

Run `docker compose exec worker /app/worker fix-app-site-missing` to recreate missing sites for retained apps. It leaves existing sites and internal Agent execution apps alone. The app keeps its original audit fields. Site language comes from the workspace owner or the earliest remaining member, with an English fallback.

The command scans by app ID. A deleted workspace, a missing member or another repair winning the lock counts as skipped. Each repair commits independently. A failed insert is reported with a nonzero exit and can be retried after correcting the data.

### Migrate legacy workspace roles

Run `/app/worker rbac-migrate-member-roles --tenant-id UUID --dry-run` first. This reads built-in role IDs from the configured RBAC service for each workspace. Enable `DATASET_OPERATOR_ENABLED` for workspaces with that legacy role. Stop membership changes, export current bindings and review additional roles before applying. **Omitting `--dry-run` replaces all roles on each changed account with the single mapped role**, including when a member already has the target role plus a custom role. Without a tenant filter all workspaces with members are selected.

The defaults are 5,000 database rows per page, 200 accounts per role lookup and one writer. Adjust `--db-batch-size`, `--api-batch-size` and `--workers` as needed. An incomplete lookup stops that batch. Earlier API writes are independent and remain in place. Rerunning skips members who have exactly the target role.

### Migrate legacy dataset permissions

Run `/app/worker rbac-migrate-dataset-permissions --tenant-id UUID` or its `data-migrate` alias. By default both print the proposed calls without contacting RBAC. Filter by `--dataset-id UUID` to select a single dataset. Both filters are optional. The default `--batch-size` is 500 datasets.

Pause permission edits and export current RBAC policies before `--apply`. **Audit existing grants separately.** The 1.21.1 CLI help warns that replacing the whitelist clears personal policies. The actual request sets only the automatic inclusion switch. RBAC `0529e671` retains existing members, even for `only_me`. The Go command sends the same request and warns on apply. A server with different replacement semantics may clear grants. The command uses the dataset creator as operator. Only `all_team_members` enables automatic inclusion. For `partial_members`, the worker restores the default policy once per effective legacy grant, excluding rows from other workspaces and revoked rows even if still present in the legacy table. Remote writes commit individually. On failure, check the reported dataset, correct the cause and replay that dataset before resuming.

### Upgrade legacy `only_me` whitelist scopes

Run `/app/worker data-migrate rbac-migrate-resource-whitelist-scopes --tenant-id UUID` to inspect app and dataset scopes in RBAC. Narrow this to `--resource-type app` or `--resource-type dataset` and optionally `--resource-id UUID`. Omitting tenant and resource filters selects all workspaces. This reads the **RBAC scope**, independently of the legacy dataset permission column.

Review the proposed changes before using `--apply`. **This step opens previously private resources to workspace members.** It enables automatic inclusion and replaces non-administrators' policies with the default policy. The command checks current RBAC roles to exclude system owners and administrators. Both `--batch-size` and `--member-batch-size` default to 500. Pause role and resource edits during migration.

If the toggle succeeded but a later member batch failed, the normal scan skips that resource on retry. After correcting the failure, supply `--apply --resume-members --tenant-id UUID --resource-type app --resource-id UUID` (or use `dataset`) to replay member policies for that single resource. Recovery requires automatic inclusion and scope `all` and leaves the switch alone.

### Migrate Agent roles and access

Run `/app/worker rbac-migrate-agent-permissions --tenant-id UUID` first. This asks RBAC for custom roles using `agent.manage` and reports proposed permission and policy changes. **Role templates are shared. Even a single-workspace apply can change global templates.** The worker reports a template only once across workspace pages. Omitting the tenant selects all workspaces.

Review any specific backing-app whitelists in the preview. Existing Agent whitelist configurations and archived agents are skipped. For uninitialized agents with a known scope, `--apply` assigns default access to workspace members except system owners and administrators, syncs creator bindings when available and turns on automatic inclusion last. Without a creator the workspace owner acts as operator. A backing-app restriction is reported and does not limit the new Agent whitelist.

Pause role and Agent edits and back up RBAC settings before applying. Each service write commits independently. After a failure correct the cause and rerun to pick up remaining uninitialized agents. Check the role and scope skip reasons. `--batch-size`, `--agent-batch-size` and `--member-batch-size` each default to 500.

### Repair RBAC resource access

Preview `/app/worker rbac-retry-resource-access --tenant-id UUID --resource-type all --dry-run`. You can select `app`, `dataset` or `agent` individually. A workspace owner is required. Omit `--dry-run` to queue an access sync for every selected resource. The queue needs a Go worker with RBAC enabled and matching Redis settings. A queued count only confirms scheduling. On each page the worker rechecks the resource's automatic inclusion setting before appending current members to its default policy.

### Maintain console accounts

Run these commands from a trusted operator terminal with the same database, Redis and password settings as the API.

- `docker compose exec worker /app/worker create-tenant --email user@example.com --name Example --language en-US` registers an account and prints its random initial password to standard output once. Protect the output. Registration and workspace creation must be enabled, subject to seat and workspace capacity. An existing Enterprise default membership satisfies the workspace requirement. Enterprise must commit the account before attempting that join. If subsequent provisioning fails, resolve the membership and use `reset-password` on the registered account.
- `docker compose exec worker /app/worker reset-password --email user@example.com` prompts twice with terminal echo disabled. Use the prompts or protected standard input to keep passwords out of process listings. The CLI also accepts the 1.21.1 flags `--new-password` and `--password-confirm`. Successful resets clear the stored address's login failure counter.
- `docker compose exec worker /app/worker reset-email --email user@example.com` prompts for the address and confirmation or accepts `--new-email` and `--email-confirm`. It preserves account status and third-party integrations. It refuses another account's address or delivery alias.
- `docker compose exec worker /app/worker backfill-account-normalized-email --batch-size 1000` previews changes. Add `--apply` to update accounts in pages. Concurrent address changes are skipped. The duplicate report contains personal data and reflects stored values, including during preview. Review duplicate groups separately. The command never merges accounts.

Both reset commands prefer an exact address. Duplicate exact matches fail. If there is no exact match, the oldest normalized match wins as in 1.21.1. Use the exact stored address for accounts sharing a delivery alias.

### Back up and clear free-plan logs

```sh
docker compose exec worker /app/worker clear-free-plan-tenant-expired-logs --tenant_ids "$TENANT_ID" --days 30 --batch 100 --dry-run
```

Repeat `--tenant_ids` to select workspaces. For the original broad scan from April 2023 onward, use `--all-tenants` instead. Verify the deployment edition and preview before removing `--dry-run`. Community and Enterprise process the selected workspaces without checking billing. Cloud applies the same Sandbox, exemption and subscription grace checks as scheduled retention. It rechecks eligibility after each batch upload. This operation shares leases with the scheduled cleanup jobs.

The command writes JSON arrays to `free_plan_tenant_expired_logs/<tenant>/<table>/` in application storage. Treat these backups as private data and set an appropriate retention policy on the destination. It selects old messages, empty conversations by update time, node executions, workflow runs and workflow app logs. The preview includes conversations that will become empty. Each page is read back from storage and compared with a fresh database snapshot before deletion. Active work, drift or storage failures prevent removal of affected data. Earlier successful pages stay committed. Retrying can create another timestamped backup. The original log projections omit internal fields, so keep full database backups for disaster recovery.

### Copy storage objects to S3

Configure the destination with `STORAGE_TYPE=s3` and the deployment's S3 settings. Keep the original files accessible through `STORAGE_LOCAL_PATH` for `--source local` or the OpenDAL filesystem or S3 settings for `--source opendal` (default). This command supports S3 destinations. Other 1.21.1 cloud drivers still need separate migration. Use an isolated, access-controlled destination. The default selection includes `privkeys`, `upload_files`, `image_files`, `tools`, `website_files`, `keyword_files` and `ops_trace`. Pass repeated `--path` options to select prefixes. Include custom storage paths and other runtime object directories separately.

Run `/app/worker migrate-oss --source local --dry-run` to inspect counts. Back up both systems and drain writers before applying. Allow read access to the destination for verification and temporary disk space for one remote source object. The worker keeps source files, uses conditional creates by default and verifies each copy by length and SHA-256. Only verified copies under the selected `upload_files` root switch matching source rows. Selecting a subdirectory alone copies bytes only. `--no-update-db` disables metadata changes. Existing objects are skipped, including those copied by an earlier run. To retry a failed metadata switch, review the destination, then use `--overwrite` with the same prefixes to copy and verify again. A failed copy returns a nonzero status. On partial failure the worker asks whether to update the verified subset. `--force` accepts both confirmations.

### Inspect file usage and reclaim objects

`/app/worker file-usage --src 'messages.%' --limit 100 --offset 0 --json` reports occurrences in the 15 legacy diagnostic columns. Use `--file-id` or `--key` to narrow the report. As in 1.21.1 a key must first exist, then the command matches key suffixes. An empty result is insufficient evidence for deletion. Offloaded values and other registered owners have separate checks.

To remove database metadata, first run `/app/worker clear-orphaned-file-records --dry-run`. Back up the database and pause writers. Apply by omitting `--dry-run` and confirming the counts. The command rechecks dangling message links and upload ownership in batches of 100. It reads full conversation history, active workflow and ingestion payloads, file leases, and opaque workflow files. Missing or oversized opaque data retains the affected batch and increments `incomplete_scan`. Locked and changed rows stay in place. Earlier batches remain committed on error. Tool file records and storage objects stay intact. Run the preview again after resolving contention or missing storage.

Preview `/app/worker remove-orphaned-files-on-storage --dry-run` before deleting blobs. Back up storage, stop all API, worker, retention and file writers, and drain operations. Keep them stopped until `/app/worker remove-orphaned-files-on-storage --writers-stopped` exits. This checks only `image_files/`, `tools/` and `upload_files/`. It rechecks upload, tool and workflow pause owners after confirmation. The second read cannot protect against a writer that starts later. An incomplete scan aborts the command. A nonzero exit during deletion can leave some objects removed. Review the counts and repeat the preview. `--force` skips the prompt, and still requires the writer pause.

### Clean orphaned draft variables

Run `docker compose exec worker /app/worker cleanup-orphaned-draft-variables --dry-run` to count variables and file references for missing apps. The report shows the ten largest groups. The command leaves active apps and queued app deletions alone. Use `--max-apps` and `--batch-size` to limit each pass. Remove `--dry-run` to confirm interactively, or supply `--force` for an unattended pass. It keeps failed file references for retry and exits unsuccessfully when cleanup is incomplete.

### Transfer workflows between workspaces

Use the v1 JSON package for workflow and advanced-chat drafts, custom API tools, workflow tools and MCP connections. Keep both the selection and the package on a private mounted volume. Run the export commands against the source database and the import command against the destination.

```sh
/app/worker app-migration-wizard
/app/worker app-migration-template --output /private/selection.json
# Edit selection.json before running the next command.
/app/worker export-app-migration --input /private/selection.json --output /private/workflows.json
/app/worker import-app-migration --input /private/workflows.json --target-tenant "$DESTINATION_ID" --id-strategy generate-new-id --conflict-strategy fail
```

The wizard and the scripted export are independent. The template selects every supported app in the named workspace. For a subset, set `apps.all` to false and fill in `apps.ids`. As in 1.21.1, `apps.modes` validates the accepted names but does not narrow that selection. Specify `source_tenant.id` as well as its name to disambiguate duplicate names. Files are written with mode 0600. Use `--overwrite` to replace an existing output.

By default the export omits API credentials, clears secret environment variable values in the exported DSL and lists MCP references as dependencies. On import, an API declaration without credentials uses `auth_type=none`, including on update. Check these settings before running a migrated app. With `include_secrets` enabled, the file can contain readable secrets, addresses and headers. Transfer it privately and remove the copy after validation. MCP import restores a supplied tool catalog without contacting the server. Refresh missing catalogs, reauthorize OAuth clients and verify uploaded icons in the destination. Built-ins, plugins, datasets and file objects must already be available there.

The earliest owner runs the import unless `--operator-email` selects another target member. The package defaults to `preserve-id` and `fail`. The wizard proposes `update`. Use `generate-new-id` to copy apps within a shared database. API and MCP providers receive destination IDs on creation. Workflow tools and their backing apps support preserved IDs. The command publishes a backing workflow if needed and leaves ordinary callers as drafts. Review the mapping and unresolved references before publishing callers. `--create-app-api-token-on-import` creates an app key only when none exists. `--no-create-app-api-token-on-import` leaves keys untouched.

Each resource commits separately. On failure, inspect the partial report before retrying. `skip` retains matched resources and `update` overwrites them. A retry with generated IDs can create more apps. A split match between different destination tools stops the command. Test a restored copy of the destination before moving live workspaces.

### Export live app logs as an operator

Use the Worker in a trusted administrative session. This command resolves the owner from the supplied ID and reads live logs without a Console session.

```sh
docker compose exec worker /app/worker export-app-logs --app-id "$APP_ID" --start-from 2025-01-01 --end-before 2025-02-01 --filename /tmp/logs.csv
docker compose cp worker:/tmp/logs.csv ./logs.csv
```

Choose one of `--app-id` and `--agent-id`. For roster Agents the visible app ID resolves to its bound Agent. Times are UTC, start inclusive and end exclusive. Use a date or `YYYY-MM-DDTHH:MM:SS`. Repeat `--account-id` or `--end-user-id` to select internal identities. Only conversation exports accept annotation filters. The retired annotation feature contributes no annotations.

A successful local export atomically replaces the destination with a private UTF-8 CSV. For a new object in configured application file storage, use `--use-cloud-storage --filename relative/key.csv`. This path uses regular storage even on Cloud. The Worker stages the complete CSV before publication, keeps the existing object on a key collision and reports progress every five seconds.

### Cloud workflow archives

For paid Cloud workspaces, configure both API and Worker with `ARCHIVE_STORAGE_ENABLED=true`, `ARCHIVE_STORAGE_ENDPOINT`, `ARCHIVE_STORAGE_ACCESS_KEY`, `ARCHIVE_STORAGE_SECRET_KEY`, `ARCHIVE_STORAGE_ARCHIVE_BUCKET` and `ARCHIVE_STORAGE_EXPORT_BUCKET`. Set `ARCHIVE_STORAGE_REGION` and `ARCHIVE_STORAGE_ADDRESS_STYLE` if the endpoint requires them. The local Community stack leaves this feature disabled.

The Worker reads indexed V2 Parquet bundles and writes a temporary ZIP containing one CSV per table. Provision temporary disk for a monthly ZIP and the largest compressed table object. Configure the export bucket lifecycle to expire temporary files under `workflow-runs/downloads/v1/` after the 24-hour download window. Never apply that lifecycle to the archive bucket. An owner deletion request immediately hides the month’s downloads. Previously signed URLs can remain usable until their objects are deleted or the signatures expire. The Worker removes the catalog rows after verifying object removal.

### Create workflow archives

Run the Worker commands against a migrated database. Cloud checks the current plan for each workspace. Only Team and Professional are eligible. Community and Enterprise support manual storage maintenance without a Cloud subscription. The download API remains Cloud-only.

```sh
docker compose exec worker /app/worker archive-workflow-runs-plan --start-from 2025-01-01 --end-before 2025-02-01
docker compose exec worker /app/worker archive-workflow-runs --start-from 2025-01-01 --end-before 2025-02-01 --tenant-prefixes 0,1 --dry-run
```

The plan counts all terminal workflow runs and their node executions by the first digit of the tenant UUID. The preview encodes eligible source rows to temporary Parquet files and measures the bytes, including previously archived rows. Neither command needs object storage. Remove `--dry-run` to publish to the archive bucket. Use a stable UTC range, inclusive start and exclusive end. The default is `--before-days 90`. For a relative window, provide both `--from-days-ago` and `--to-days-ago`. Reuse the two `fixed_archive_window` values as the start and end for retries.

Filter with either `--tenant-ids` or `--tenant-prefixes`. The default page size is 10,000 runs. Reduce `--batch-size` for large graphs. `--limit` counts eligible runs, including previously archived ones. `--workers` defaults to one and controls parallelism across workspace months. For sharded scans pair a zero-based `--run-shard-index` with `--run-shard-total` from 1 to 16. Only one writer or download can hold a workspace month at once. Retry a busy month with the same window.

The writer creates the seven data objects before publishing the immutable V2 manifest. It repairs missing index and catalog entries on retry. Preserve shard indexes even after a permanent deletion so a later scan does not recreate those archives. If a partial upload differs from the current data, the command stops for reconciliation. Never overwrite a published bundle. Archiving always retains the source rows.

To rebuild the database listing after an upgrade, run `docker compose exec worker /app/worker backfill-workflow-run-archive-bundles --year 2025 --month 1 --dry-run`. Scope it with tenant IDs or prefixes. Without a tenant filter, listing objects scans the entire V2 prefix. A limit selects the first matching manifests in key order. Remove `--dry-run` to upsert their metadata. The command leaves object storage unchanged, preserves pending owner deletions and reports failed bundles separately. Downloads and source changes verify the data objects themselves.

### Remove and restore archived workflow history

Use the catalog month in UTC and start with a preview. Both commands require a readable archive bucket. A real operation also needs permission to create and remove marker objects in that bucket.

```sh
docker compose exec worker /app/worker delete-archived-workflow-runs --target-month 2025-01 --limit 100 --dry-run
docker compose exec worker /app/worker restore-workflow-runs --target-month 2025-01 --limit 100 --dry-run
```

Scope a run with `--tenant-ids` if needed. Without it, a page can contain any workspace in the month. Delete accepts `--all-pages` and paired shard flags. A mixed shard layout requires a serial scan without shard flags. Remove `--dry-run` only after verifying the scope. For another page, pass the previous `next_catalog_id` as `--after-catalog-id` with the same command, month, tenants and shard. Use `preview_next_catalog_id` only to continue a preview. An empty page ends a scan.

Each bundle is verified and committed independently. On error inspect `failed_catalog_id`, resolve any drift, then retry the same direction from the last successful cursor. An interrupted operation can leave a started marker on either side of the database commit. Repeating it finishes the markers without duplicating rows. Restore accepts an empty deleted scope or a complete identical history. Active jobs, pending mail, unconfirmed external effects, in-progress app deletion and owner removal of an archive can prevent changes. Restoring history never restarts an execution or recreates a transient event stream. Preserve referenced files and offloaded objects independently of the seven history tables.

For a V1 `archive.v1.0.zip`, replace `--target-month` with `--run-id <uuid>` and omit the V2 cursor, shard and all-page flags. Supply `--tenant-ids` to enforce the workspace boundary. The run must have matching `workflow_archive_logs` rows. The Worker accepts up to 512 MiB each for the compressed and expanded single-run archive, checks the seven JSONL members and fills only the seven nullable columns added since V1. Deletion requires identical live history. Use `--restore-sample-interval 1` to preview recovery immediately after deletion. A V1 restore inserts missing rows only when the remaining ones match, then removes the archive logs in the same transaction. Keep the ZIP until verification is complete.

## Rehearse an upgrade and rollback

Use an **isolated copy**. Database compatibility alone does not establish a safe cutover. Read the [migration prerequisites](migrations/README.md) and the [Graphon cutover checks](spec/GRAPHON.md#g10-comparison-and-s14-cutover) first.

1. Stop ingress and new scheduling at the chosen boundary. Capture the outstanding API requests, workers, scheduled deliveries, paused runs and broker contents. Drain the original producers and consumers. Account for unacknowledged jobs and in-flight provider calls before transferring ownership. Keep the old broker intact. The Go worker does not consume Celery messages.

   For an isolated standalone Redis copy, export the original `CELERY_BROKER_URL`, `REDIS_KEY_PREFIX` and any queue overrides in the shell. Run the check before importing pauses.

   ```sh
   docker compose run --rm --no-deps \
     -e CELERY_BROKER_URL -e REDIS_KEY_PREFIX -e CELERY_WORKER_QUEUES -e CELERY_QUEUES -e OPS_TRACE_QUEUE \
     worker -cutover redis
   ```

   Confirm the broker database and prefix independently. The command reads the four default Kombu priority list sizes and both unacknowledged delivery indexes in one Redis transaction. It checks retained defaults across editions plus the configured queue names. Include any additional queues from the old fleet in `CELERY_WORKER_QUEUES`. It exits nonzero on outstanding deliveries, a missing binding namespace or a read failure. Never add the old broker credentials to the long-running Go services. For a different transport, custom priority steps or Sentinel, reconcile with that broker's own tooling. In all cases account separately for tasks already acknowledged by old workers and in-progress external operations.
2. Take a consistent backup of the database, uploads, deployment and tenant private keys, plugin storage and database, external vector collections and runtime settings. Restore them to a private project under new service names or volumes. Use matching vector backend and keyword storage settings. Preserve the original secret and password pepper. Never attach both deployments to the same writable copy.
3. For the sample topology, create a separate Compose project with `COMPOSE_PROJECT_NAME`, unique loopback ports, `MIGRATION_MODE=upgrade` and the restored credentials. Build the images, start only the dependencies needed for restoration and restore the application database as `dify`. Restore the plugin database as `dify_plugin` before starting the daemon. Ensure UID 10001 can read and write the copied objects. Verify the original revision is `2c85aed4013a`.
4. With external ingress, API and workers still stopped, run the following one-shot commands. Review the pause count and resolve any incompatible pause before import. Import only after accounting for the original deliveries.

```sh
docker compose build api worker web
docker compose up -d postgres redis qdrant
docker compose run --rm migrate -mode upgrade
docker compose run --rm migrate -mode check
docker compose run --rm --no-deps worker -pauses check
docker compose run --rm --no-deps worker -pauses import
docker compose run --rm --no-deps worker -cutover database
```

   Only when finishing the original staged Builder rollout, after the schema upgrade and **before any new onboarding writer has ever run**, use `docker compose run --rm --no-deps worker finalize-builder-origin-backfill --confirm-before-cutover`. Skip it on a normal 1.21.1 deployment. New onboarding accounts can intentionally have no first workspace date. The command takes the original Redis `db_upgrade_lock`, keeps all recorded origins and commits up to 1,000 accounts at a time. Keep writers stopped when retrying.

   The database check uses only `DATABASE_URL` and one read-only snapshot. Run it after the pause import while all producers and consumers remain stopped. The command exits nonzero for retained scheduled, running or paused runs without Go ownership, mismatched job records, detached active pauses, live messages, active Agent calls, unfinished Go executions, uncertain effects and unowned trigger or document work. Reconcile those with the original delivery and upstream provider before proceeding. Never retry an uncertain effect blindly. The report also lists queued Go work and adopted pauses. These survive restart, so check the counts against the handoff and verify their outcomes after startup. Counts can overlap. A clean database report alone cannot account for broker deliveries or external work.

5. Start the isolated stack with `docker compose up -d --no-build`. Verify readiness, log in with the existing account and exercise existing keys, files, workflows, indexes, pauses and jobs before and after a restart. The [populated upgrade fixture](internal/acceptance/web/README.md#upgrade-a-populated-copy) uses synthetic data for this rehearsal. Its private manifest is for disposable testing only.
6. To roll back, close ingress, pause dispatch and stop both new services. Reconcile any newly accepted writes, queued jobs and external actions before restoring the original snapshot or switching back to the preserved original deployment. Verify the original consumers resume exactly once. A blind database restore loses writes since the backup and cannot undo external calls.

## Verification

Run the commands below with PostgreSQL server tools, Redis and the prerequisites from [the engineering contract](AGENTS.md). They use disposable databases and local HTTP fixtures. The Web journeys and independent service checks are separate.

```sh
go test -race -count=1 -timeout=30m ./internal/acceptance
go test -count=1 ./cmd/worker/testdata/interop
```

Use `make verify-slice SLICE=S14` for the full release gate. It runs the unchanged `./harness/verify_slice.sh S14` with a 30-minute per-package test timeout. The acceptance package can exceed Go's ten-minute default.

### Reproduce the 1.21.1 reference

The Python API and Graphon 0.10.0 are used only by explicit comparison tools. From `go-api/`, export the API, Agent and CLI guide from a Git clone containing the baseline commit. Use an empty private directory outside the repository and a clean environment without production configuration.

```sh
ref=59bbccaa06b23ffe56217a00dce158bc640de818
reference="$(mktemp -d)"
git -C .. archive "$ref" api dify-agent skills/difyctl | tar -x -C "$reference"
export REFERENCE_API="$reference/api"
uv sync --frozen --project "$REFERENCE_API" --dev
make check-reference
make check-schema
go test -tags docinterop -count=1 -run '^TestDocumentationExport$' ./internal/acceptance
```

The checker stages the frozen harness, current fixtures and source links in a temporary directory. The S11 tracing reference still names `api/core/ops`. Commit `43d8c3715a9` moved it into `api/domain/tracing` and `api/services/tracing`. The checker requires those files and the registration module and maps the old path to the service directory in the temporary layout. On PostgreSQL before 18, `make check-schema` can also read the original UUIDv7 migration from Git without installing Python packages. Use the same `REFERENCE_API` for [inventory comparisons](internal/acceptance/reference/README.md) and [Graphon timings](benchmarks/graphon/README.md).
